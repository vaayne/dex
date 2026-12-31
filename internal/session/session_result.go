package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

// sessionResult is the body of a result that a child session sends to its parent.
type sessionResult struct {
	Session string `json:"session"`
	Bot     string `json:"bot,omitempty"`
	Title   string `json:"title"`
	Turn    string `json:"turn"`
	// Outcome is done, failed, or interrupted.
	Outcome string `json:"outcome"`
	// Report is set only by session_report: progress or final.
	Report string `json:"report,omitempty"`
	Answer string `json:"answer,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Withdrawn counts the queued inputs that a restart took out of the child session.
	Withdrawn int `json:"withdrawn,omitzero"`
}

// resultOutcome maps the outcome of a native input to the outcome of a result. A stopped run sends
// no result: the caller of Stop knows.
func resultOutcome(event engine.Outcome) (string, bool) {
	switch {
	case event.Reason == "stopped", event.Reason == "aborted", event.Reason == "withdrawn":
		return "", false
	case event.Status == "done":
		return "done", true
	case event.Reason == "interrupted":
		return "interrupted", true
	}
	return "failed", true
}

// A delegation sends its outcome back to its parent. A child working on its
// own only reports internal failures that have no user or Automation route.
func sendResult(ctx context.Context, q *sqlc.Queries, child sqlc.Session, sub sqlc.Submission, event engine.Outcome, withdrawn int) (int64, error) {
	outcome, send := resultOutcome(event)
	if !send {
		return 0, nil
	}
	// A final report ends the turn and already carried its outcome to the parent. A completed
	// settlement would only repeat it: what the run still holds as an answer is the text beside
	// the tool call that reported, not an answer of its own. A failed or interrupted settlement
	// still sends its result, because the report did not cover it.
	if outcome == "done" && sub.ReportedFinal != 0 {
		return 0, nil
	}
	turn := sub.ID
	id := "result:" + turn
	if !sub.ParentRequestID.Valid {
		// A wake may carry a Web or channel route. It is still an internal input.
		internal := sub.Source == db.SourceWake || sub.Source == db.SourceTask || sub.Source == db.SourceChild
		if event.Status != "unanswered" || !internal {
			return 0, nil
		}
		if scoped, err := deliveryScope(ctx, q, child, sub.ID); err != nil || scoped {
			return 0, err
		}
		id = "err:" + turn
	}
	if outcome == "done" && event.AnswerID == 0 {
		return 0, errors.New("completed native input has no answer ID")
	}
	body := sessionResult{Turn: turn, Outcome: outcome, Reason: event.Reason, Withdrawn: withdrawn}
	if outcome == "done" {
		var cut bool
		if body.Answer, cut = cutRunes(event.Answer, textLimit); cut {
			body.Answer += fmt.Sprintf("\n[The answer is cut. Read the rest with session_read: id %d, turn %s, offset %d.]", child.ID, turn, textLimit)
		}
	}
	answer := sql.NullInt64{Int64: event.AnswerID, Valid: outcome == "done"}
	if sub.SessionSenderID.Valid {
		// A result belongs to one request. Never return an answer shared with another input.
		if len(event.RunInputIDs) > 0 && (len(event.RunInputIDs) != 1 || event.RunInputIDs[0] != sub.ID) {
			body.Answer, body.Outcome, body.Reason = "", "failed", "the run included another input"
		}
		return storeInternalResult(ctx, q, child, sub.SessionSenderID.Int64, id, body, sub.SettledAt.Int64)
	}
	return storeResult(ctx, q, child, id, body, answer, sub.SettledAt.Int64)
}

func storeInternalResult(ctx context.Context, q *sqlc.Queries, sender sqlc.Session, target int64, id string, body sessionResult, now int64) (int64, error) {
	if err := db.SessionBotExists(ctx, q, target); errors.Is(err, sql.ErrNoRows) || errors.Is(err, db.ErrBotMissing) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	body.Session, body.Bot, body.Title = strconv.FormatInt(sender.ID, 10), sender.BotID, sender.Title
	content, err := json.Marshal(struct {
		Result sessionResult `json:"session-result"`
	}{body})
	if err != nil {
		return 0, err
	}
	n, err := q.CreateInternalSessionResult(ctx, sqlc.CreateInternalSessionResultParams{
		ID: id, SessionID: target, Content: string(content), CreatedAt: now,
		ResultChildID: sql.NullInt64{Int64: sender.ID, Valid: true},
	})
	if err != nil || n == 0 {
		return 0, err
	}
	return target, nil
}

// storeResult writes reports and settlement outcomes to the same internal inbox.
// Only a completed delegation carries a native Answer key for Run deduplication.
func storeResult(ctx context.Context, q *sqlc.Queries, child sqlc.Session, id string, body sessionResult, answer sql.NullInt64, now int64) (int64, error) {
	parent, scoped, err := scopedResultTarget(ctx, q, child, body.Turn)
	if err != nil || parent == 0 {
		return 0, err
	}
	body.Session, body.Title = strconv.FormatInt(child.ID, 10), child.Title
	content, err := json.Marshal(struct {
		Result sessionResult `json:"session-result"`
	}{body})
	if err != nil {
		return 0, err
	}
	created, err := q.CreateTurnResult(ctx, sqlc.CreateTurnResultParams{
		ID: id, TurnID: body.Turn, Content: string(content), CreatedAt: now, NativeAnswerID: answer,
	})
	if err != nil || created == 0 {
		return 0, err
	}
	if scoped {
		if err := tasksvc.BindInput(ctx, q, id); err != nil {
			return 0, err
		}
	}
	return parent, nil
}

// scopedResultTarget checks both ends of the direct-parent link. The old turn
// may have settled, but it must still belong to the current generation.
func scopedResultTarget(ctx context.Context, q *sqlc.Queries, child sqlc.Session, turn string) (int64, bool, error) {
	parent, err := q.GetSession(ctx, child.ParentID.Int64)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if parent.ProjectID != child.ProjectID {
		return 0, false, ErrNotFound
	}
	if scoped, err := deliveryScope(ctx, q, child, turn); err != nil || !scoped {
		return parent.ID, false, err
	}
	t, err := q.TaskForScopedReceipt(ctx, turn)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if current, ok, err := tasksvc.DeliveryTask(ctx, q, parent.ID); err != nil || !ok || current.ID != t.ID {
		return 0, false, err
	}
	return parent.ID, true, nil
}

// ToolReportParent writes a report wake for the direct parent session.
func (s *Service) ToolReportParent(ctx context.Context, r engine.TaskContext, a ReportParentArgs) (string, error) {
	if strings.TrimSpace(a.Content) == "" {
		return "", errors.New("session_report requires non-empty content")
	}
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	conv, source, err := ToolSource(ctx, q, r)
	if err != nil {
		return "", err
	}
	if source.SessionSenderID.Valid {
		return "", ErrNotFound
	}
	if eventInputOrigin(conv, source) != "" {
		return "", eventScopeError()
	}
	toParent := conv.ParentID.Valid && source.Source != db.SourceAutomation
	target := conv.ParentID.Int64
	resultID := "report:" + r.Key
	if !toParent && conv.ProjectID.Valid {
		key, err := channelProfile(ctx, q, conv)
		if err != nil {
			return "", err
		}
		if key == "" || isProjectMain(conv) {
			return "", ErrNotFound
		}
		main, err := q.ConvertedProject(ctx, key)
		if err != nil {
			return "", err
		}
		target = main.MainSessionID
	}
	if !toParent {
		if conv.ChannelKey == MainKey {
			return "", errors.New("Main cannot report to itself")
		}
		if allowed, err := reportsToMain(ctx, q, conv, source); err != nil || !allowed {
			return "", cmp.Or(err, ErrNotFound)
		}
		resultID = "report:main:" + r.Key
		if source.Source == db.SourceAutomation {
			resultID = "report:automation:" + source.ID
		}
		if !conv.ProjectID.Valid {
			bot, err := q.GetBot(ctx, conv.BotID)
			if err != nil {
				return "", err
			}
			main, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{
				BotID: bot.ID, ChannelKey: MainKey, Title: bot.Name, CreatedAt: s.now().UnixMilli(),
			})
			if err != nil {
				return "", err
			}
			target = main.ID
		}
	}
	if err := db.SessionBotExists(ctx, q, target); err != nil {
		return "", err
	}
	if prior, err := q.GetSubmission(ctx, resultID); err == nil {
		if prior.SessionID != target || prior.ResultChildID.Int64 != conv.ID || prior.Source != db.SourceChild {
			return "", ErrOperationID
		}
		return resultID, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if err := CheckWorkWrite(ctx, q, conv, source); err != nil {
		return "", err
	}
	bodyText, cut := cutRunes(a.Content, textLimit)
	if cut {
		bodyText += fmt.Sprintf("\n[The report is cut. Read the session with session_read: id %d.]", conv.ID)
	}
	report := "progress"
	if boolDefaultTrue(a.Final) {
		report = "final"
	}
	body := sessionResult{Turn: source.ID, Report: report, Outcome: "done", Answer: bodyText}
	var parent int64
	if toParent {
		parent, err = storeResult(ctx, q, conv, resultID, body, sql.NullInt64{}, s.now().UnixMilli())
	} else {
		parent, err = storeInternalResult(ctx, q, conv, target, resultID, body, s.now().UnixMilli())
	}
	if err != nil {
		return "", err
	}
	if parent == 0 {
		return "", ErrTaskConflict
	}
	if report == "final" && toParent {
		// The report ended the run. Mark every input that run settled, so none of their settlements
		// queues the same outcome again; a steered input is not the one that reported.
		inputs := r.RunInputIDs
		if len(inputs) == 0 {
			inputs = []string{source.ID}
		}
		for _, input := range inputs {
			if _, err := q.MarkSubmissionReportedFinal(ctx, input); err != nil {
				return "", err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	s.WakeSession(parent)
	return resultID, nil
}
