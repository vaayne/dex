package task

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/db/sqlc"
)

// Review is an immutable decision on the Timeline. Item numbers survive edits.
type Review struct {
	Type            string       `json:"type"`
	Summary         string       `json:"summary"`
	Gap             string       `json:"gap"`
	Next            string       `json:"next"`
	Details         string       `json:"details,omitempty"`
	PreviousEntryID int64        `json:"previousEntryId,omitzero"`
	PlanEntryID     int64        `json:"planEntryId,omitzero"`
	Items           []ReviewItem `json:"items"`
}

type ReviewItem struct {
	Number          int    `json:"number"`
	Change          string `json:"change"`
	Sample          string `json:"sample"`
	Before          string `json:"before,omitempty"`
	After           string `json:"after"`
	BeforeURL       string `json:"beforeUrl,omitempty"`
	AfterURL        string `json:"afterUrl,omitempty"`
	MobileBeforeURL string `json:"mobileBeforeUrl,omitempty"`
	MobileAfterURL  string `json:"mobileAfterUrl,omitempty"`
}

type FeedbackItem struct {
	Number int    `json:"number"`
	Action string `json:"action"`
	Text   string `json:"text,omitempty"`
	Owner  string `json:"owner,omitempty"`
	Resume string `json:"resume,omitempty"`
}

type ReviewMeta struct {
	Generation    int64          `json:"reviewGeneration,omitzero"`
	Review        *Review        `json:"review,omitempty"`
	ReviewEntryID int64          `json:"reviewEntryId,omitzero"`
	Items         []FeedbackItem `json:"items,omitempty"`
}

func ReadReview(meta string) (ReviewMeta, error) {
	var m ReviewMeta
	err := json.Unmarshal([]byte(meta), &m)
	return m, err
}

func latestReview(ctx context.Context, q *sqlc.Queries, t sqlc.Task) (int64, *Review, error) {
	row, err := q.LatestTaskReview(ctx, sqlc.LatestTaskReviewParams{TaskID: t.ID, Generation: t.Generation})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	m, err := ReadReview(row.MetaJson)
	return row.ID, m.Review, err
}

func (s *Summary) loadReview(ctx context.Context, q *sqlc.Queries) error {
	t := s.Task
	if t.Status != StatusInProgress && t.Status != StatusInReview {
		return nil
	}
	id, r, err := latestReview(ctx, q, t)
	if err != nil {
		return err
	}
	if r != nil && (r.Type == "plan") == (t.Status == StatusInProgress) {
		if r.Type == "plan" {
			closed, err := q.PlanQuestionClosed(ctx, sqlc.PlanQuestionClosedParams{TaskID: t.ID, EntryID: id})
			if err != nil || closed {
				return err
			}
		}
		s.ReviewEntryID, s.Review = id, r
	}
	return nil
}

// checkEvidence resolves each fixed version without reading the file into memory.
func (r *Review) checkEvidence(store *artifact.Service) error {
	for _, item := range r.Items {
		for _, ref := range []string{item.BeforeURL, item.AfterURL, item.MobileBeforeURL, item.MobileAfterURL} {
			if ref == "" {
				continue
			}
			path, _, _ := strings.Cut(ref, "#")
			parts := strings.Split(path, "/")
			if len(parts) != 6 || store == nil {
				return ErrInvalid
			}
			n, err := strconv.Atoi(parts[5])
			if err != nil || n < 1 || path != artifact.VersionURL(parts[3], n) {
				return ErrInvalid
			}
			_, f, err := store.Open(parts[3], n)
			if err != nil {
				return fmt.Errorf("%w: evidence unavailable", ErrInvalid)
			}
			if err := f.Close(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *Ledger) reviewMeta(ctx context.Context, t sqlc.Task, r *Review, plan bool) (string, error) {
	if r == nil {
		data, err := json.Marshal(ReviewMeta{Generation: t.Generation})
		return string(data), err
	}
	if t.Status != StatusInProgress || plan && r.Type != "plan" || !plan && r.Type != "delivery" && r.Type != "diagnostic" ||
		strings.TrimSpace(r.Summary) == "" || strings.TrimSpace(r.Gap) == "" || strings.TrimSpace(r.Next) == "" || len(r.Items) == 0 || len(r.Items) > 3 {
		return "", ErrInvalid
	}
	seen := map[int]bool{}
	for _, i := range r.Items {
		if i.Number < 1 || seen[i.Number] || strings.TrimSpace(i.Change) == "" || strings.TrimSpace(i.Sample) == "" || strings.TrimSpace(i.After) == "" {
			return "", ErrInvalid
		}
		seen[i.Number] = true
	}
	if err := r.checkEvidence(l.Artifacts); err != nil {
		return "", err
	}
	id, prior, err := latestReview(ctx, l.q, t)
	if err != nil {
		return "", err
	}
	var previousID, planID int64
	if prior != nil {
		if prior.Type == r.Type {
			previousID = id
		}
		if !plan {
			planID = prior.PlanEntryID
			if prior.Type == "plan" {
				planID = id
			}
		}
	}
	if r.PreviousEntryID != 0 && r.PreviousEntryID != previousID || r.PlanEntryID != 0 && r.PlanEntryID != planID {
		return "", ErrRevision
	}
	r.PreviousEntryID, r.PlanEntryID = previousID, planID
	if plan {
		// An open question belongs to the previous snapshot. Resolve it before replacement.
		_, err := l.q.GetCurrentQuestion(ctx, t.ResponsibleSessionID.Int64)
		if err == nil {
			return "", ErrConflict
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	data, err := json.Marshal(ReviewMeta{Generation: t.Generation, Review: r})
	if len(data) > 32000 {
		return "", ErrInvalid
	}
	return string(data), err
}

func (l *Ledger) feedback(ctx context.Context, t sqlc.Task, p PostEntryParams) (string, string, error) {
	s := Summary{Task: t}
	if err := s.loadReview(ctx, l.q); err != nil {
		return "", "", err
	}
	if s.Review == nil || s.ReviewEntryID != p.ReviewEntryID {
		return "", "", ErrRevision
	}
	allowed := map[int]bool{}
	for _, i := range s.Review.Items {
		allowed[i.Number] = true
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Review feedback for entry %d (no action authorization)", p.ReviewEntryID)
	changes := false
	for _, i := range p.Items {
		if !allowed[i.Number] {
			return "", "", ErrInvalid
		}
		delete(allowed, i.Number)
		switch i.Action {
		case "agree":
			if i.Text != "" || i.Owner != "" || i.Resume != "" {
				return "", "", ErrInvalid
			}
		case "comment", "defer":
			changes = true
			if strings.TrimSpace(i.Text) == "" || i.Action == "defer" && (strings.TrimSpace(i.Owner) == "" || strings.TrimSpace(i.Resume) == "") {
				return "", "", ErrInvalid
			}
		default:
			return "", "", ErrInvalid
		}
		fmt.Fprintf(&b, "\n#%d %s %s", i.Number, i.Action, i.Text)
		if i.Action == "defer" {
			fmt.Fprintf(&b, " (owner %s, resume when %s)", i.Owner, i.Resume)
		}
	}
	if !changes {
		return "", "", ErrInvalid
	}
	data, err := json.Marshal(ReviewMeta{ReviewEntryID: p.ReviewEntryID, Items: p.Items})
	return b.String(), string(data), err
}

// BindPlanQuestion records the link in the question transaction. The original decision stays immutable.
func (l *Ledger) BindPlanQuestion(ctx context.Context, t sqlc.Task, entryID int64, questionID string, now int64) error {
	s := Summary{Task: t}
	if err := s.loadReview(ctx, l.q); err != nil {
		return err
	}
	if s.Review == nil || s.Review.Type != "plan" || s.ReviewEntryID != entryID {
		return ErrRevision
	}
	data, err := json.Marshal(map[string]any{"planEntryId": entryID, "questionId": questionID})
	if err != nil {
		return err
	}
	_, err = l.record(ctx, System, t, sqlc.InsertTaskEntryParams{Kind: KindUpdate, Content: fmt.Sprintf("Requested a decision on plan #%d", entryID), MetaJson: string(data), CreatedAt: now})
	return err
}
