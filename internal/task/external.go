package task

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/vaayne/dex/internal/db/sqlc"
)

type ExternalWait struct {
	EventType     *string `json:"eventType,omitempty"`
	IntervalHours *int64  `json:"intervalHours,omitempty"`
	Namespace     *string `json:"namespace,omitempty"`
	ObjectKey     *string `json:"objectKey,omitempty"`
	ObjectType    *string `json:"objectType,omitempty"`
	PullRequest   *string `json:"pullRequest,omitempty"`
	Reason        string  `json:"reason"`
	Revision      *string `json:"revision,omitempty"`
	Target        string  `json:"target"`
}

// ID distinguishes two registrations with identical conditions during a slow lookup.
type waitState struct {
	ExternalWait
	ID         string `json:"id"`
	Baseline   string `json:"baseline,omitempty"`
	CheckError string `json:"checkError,omitempty"`
}

var githubPR = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9-]+)/([A-Za-z0-9_-][A-Za-z0-9._-]*)/pull/([1-9][0-9]*)/?$`)

func (w *ExternalWait) prepare(now int64) (sql.NullInt64, error) {
	w.Target, w.Reason = strings.TrimSpace(w.Target), strings.TrimSpace(w.Reason)
	var never sql.NullInt64
	if w.Target == "" || w.Reason == "" || utf8.RuneCountInString(w.Target) > 512 || utf8.RuneCountInString(w.Reason) > 2048 {
		return never, ErrInvalid
	}
	fields := []*string{w.Namespace, w.EventType, w.ObjectType, w.ObjectKey, w.Revision}
	count := 0
	for _, v := range fields {
		if v != nil {
			if *v == "" || strings.TrimSpace(*v) != *v || len(*v) > 512 {
				return never, ErrInvalid
			}
			count++
		}
	}
	if count != 0 && count != len(fields) {
		return never, fmt.Errorf("%w: incomplete trusted event", ErrInvalid)
	}
	if w.PullRequest != nil && (len(*w.PullRequest) > 512 || !githubPR.MatchString(*w.PullRequest)) {
		return never, fmt.Errorf("%w: expected a GitHub PR URL", ErrInvalid)
	}
	if w.IntervalHours != nil && (*w.IntervalHours < 0 || *w.IntervalHours > 8760) {
		return never, ErrInvalid
	}
	if count > 0 || w.PullRequest == nil {
		if w.IntervalHours != nil && *w.IntervalHours != 0 {
			return never, ErrInvalid
		}
		return never, nil
	}
	if w.IntervalHours == nil {
		w.IntervalHours = new(int64(24))
	}
	if *w.IntervalHours == 0 {
		return never, nil
	}
	return nullableTime(now), nil
}

func (l *Ledger) changeWait(ctx context.Context, actor Actor, source string, t sqlc.Task, p UpdateParams, now int64) (sqlc.Task, error) {
	if !isManager(actor, source, t) {
		allowed, err := actor.canSubmitReview(ctx, l.q, t)
		if err != nil {
			return t, err
		}
		if !allowed || p.ResumeExternal {
			return t, ErrForbidden
		}
	}
	if t.Status != StatusInProgress || !t.ResponsibleSessionID.Valid || t.AttentionReason == "legacy_scope_unknown" || p.ResumeExternal && p.ExternalWait != nil {
		return t, ErrInvalid
	}
	if p.ResumeExternal {
		if t.ExternalWait == "" {
			return t, ErrConflict
		}
		return l.resumeWait(ctx, t, actor, "External wait cleared.", now)
	}
	state := waitState{ExternalWait: *p.ExternalWait, ID: uuid.NewV7().String()}
	next, err := state.prepare(now)
	if err != nil {
		return t, err
	}
	t, _, err = l.append(ctx, actor, t, t.Status, t.Title, sqlc.InsertTaskEntryParams{Kind: KindUpdate, Content: "Waiting for " + state.Target + " · " + state.Reason, CreatedAt: now})
	if err != nil {
		return t, err
	}
	return l.storeWait(ctx, t, state, next)
}

func (l *Ledger) storeWait(ctx context.Context, t sqlc.Task, state waitState, next sql.NullInt64) (sqlc.Task, error) {
	raw, err := json.Marshal(state)
	if err != nil {
		return t, err
	}
	return l.q.SetExternalWait(ctx, sqlc.SetExternalWaitParams{ID: t.ID, Generation: t.Generation, ExternalWait: string(raw), NextCheckAt: next})
}

func (l *Ledger) clearWait(ctx context.Context, t sqlc.Task) (sqlc.Task, error) {
	return l.q.SetExternalWait(ctx, sqlc.SetExternalWaitParams{ID: t.ID, Generation: t.Generation})
}

func (l *Ledger) resumeWait(ctx context.Context, t sqlc.Task, actor Actor, message string, now int64) (sqlc.Task, error) {
	t, err := l.clearWait(ctx, t)
	if err != nil {
		return t, err
	}
	t, entry, err := l.append(ctx, actor, t, t.Status, t.Title, sqlc.InsertTaskEntryParams{Kind: KindUpdate, Content: message, CreatedAt: now})
	if err != nil {
		return t, err
	}
	if _, err = l.queueDecision(ctx, t.AssigneeBotID, t, WakeItem{Reason: WakeTimelineEntry, CauseID: fmt.Sprintf("entry:%d", entry.ID), Output: message}, "steer", now); err != nil {
		return t, err
	}
	return l.q.GetTask(ctx, t.ID)
}

// Query only the public API. Never follow redirects or use local credentials.
func readGitHub(ctx context.Context, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/"+path, nil)
	if err != nil {
		return err
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("GitHub request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub returned HTTP %d", res.StatusCode)
	}
	return json.UnmarshalRead(io.LimitReader(res.Body, 4<<20), dst)
}

func pullSnapshot(ctx context.Context, url string) (string, bool, error) {
	parts := githubPR.FindStringSubmatch(url)
	if parts == nil {
		return "", false, ErrInvalid
	}
	path := parts[1] + "/" + parts[2] + "/pulls/" + parts[3]
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var pr struct {
		State          string `json:"state"`
		Comments       int    `json:"comments"`
		ReviewComments int    `json:"review_comments"`
		Head           struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := readGitHub(ctx, path, &pr); err != nil {
		return "", false, err
	}
	if pr.State == "closed" {
		return "", true, nil
	}
	if pr.State != "open" || pr.Head.SHA == "" {
		return "", false, fmt.Errorf("invalid GitHub PR response")
	}
	// A review without a comment can approve the PR.
	var last int64
	for page := 1; ; page++ {
		var reviews []struct {
			ID int64 `json:"id"`
		}
		if err := readGitHub(ctx, fmt.Sprintf("%s/reviews?per_page=100&page=%d", path, page), &reviews); err != nil {
			return "", false, err
		}
		for _, review := range reviews {
			last = max(last, review.ID)
		}
		if len(reviews) < 100 {
			break
		}
	}
	return fmt.Sprintf("%s/%d/%d/%d", pr.Head.SHA, pr.Comments, pr.ReviewComments, last), false, nil
}

func (s *Service) checkWait(ctx context.Context, t sqlc.Task, now int64) error {
	var state waitState
	if err := json.Unmarshal([]byte(t.ExternalWait), &state); err != nil {
		return err
	}
	message := "A trusted event matched the external wait."
	var next sql.NullInt64
	if state.Namespace == nil {
		if state.PullRequest == nil || state.IntervalHours == nil || *state.IntervalHours <= 0 {
			return fmt.Errorf("%w: due external wait has no source", ErrInvalid)
		}
		snapshot, closed, err := pullSnapshot(ctx, *state.PullRequest)
		changed := closed || state.Baseline != "" && state.Baseline != snapshot
		if err == nil && changed {
			message = "The GitHub pull request changed. Check " + *state.PullRequest
		} else {
			next = nullableTime(now + *state.IntervalHours*time.Hour.Milliseconds())
			if err != nil {
				state.CheckError = err.Error()
			} else {
				state.Baseline = snapshot
				state.CheckError = ""
			}
		}
	}
	// Fetch outside the writer. A concurrent steering post or replacement wins.
	err := s.write(ctx, func(l *Ledger, _ int64) error {
		current, err := l.q.GetTask(ctx, t.ID)
		if err != nil {
			return err
		}
		if current.Generation != t.Generation || current.ExternalWait != t.ExternalWait || current.NextCheckAt != t.NextCheckAt {
			return nil
		}
		if next.Valid {
			_, err = l.storeWait(ctx, current, state, next)
		} else {
			_, err = l.resumeWait(ctx, current, System, message, now)
		}
		return err
	})
	if err == nil && next.Valid && s.onChange != nil {
		s.onChange()
	}
	return err
}
