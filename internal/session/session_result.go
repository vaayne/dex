package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	tasksvc "github.com/recally-io/dex/internal/task"
)

// sessionResult is the body of a result that a child session sends to its parent.
type sessionResult struct {
	Session string `json:"session"`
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
func (s *Service) sendResult(ctx context.Context, q *sqlc.Queries, child sqlc.Session, sub sqlc.Submission, event engine.Outcome, withdrawn int) (int64, error) {
	outcome, send := resultOutcome(event)
	if !send {
		return 0, nil
	}
	delegated := sub.ParentRequestID.Valid
	if !delegated && (event.Status != "unanswered" || hasDeliveryScope(child) || sub.Origin == "automation" || s.UserOrigin(sub.Origin)) {
		return 0, nil
	}
	turn := sub.ID
	parent, scoped, err := scopedResultTarget(ctx, q, child, turn)
	if err != nil || parent == 0 {
		return 0, err
	}
	if outcome == "done" && event.AnswerID == 0 {
		return 0, errors.New("completed native input has no answer ID")
	}
	body := sessionResult{Session: strconv.FormatInt(child.ID, 10), Title: child.Title, Turn: turn, Outcome: outcome, Reason: event.Reason, Withdrawn: withdrawn}
	if outcome == "done" {
		var cut bool
		if body.Answer, cut = cutRunes(event.Answer, textLimit); cut {
			body.Answer += fmt.Sprintf("\n[The answer is cut. Read the rest with session_read: id %d, turn %s, offset %d.]", child.ID, turn, textLimit)
		}
	}
	content, err := json.Marshal(struct {
		Result sessionResult `json:"session-result"`
	}{body})
	if err != nil {
		return 0, err
	}
	if !delegated {
		_, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
			ID: "err:" + turn, SessionID: parent, Content: string(content), Attachments: "null",
			Origin: cmp.Or(sub.Origin, "web"), Producer: ProducerSubSession, Kind: "session_result", CreatedAt: sub.SettledAt.Int64,
		})
		return parent, err
	}
	created, err := q.CreateTurnResult(ctx, sqlc.CreateTurnResultParams{ID: "result:" + turn, TurnID: turn, Content: string(content), CreatedAt: sub.SettledAt.Int64, NativeAnswerID: sql.NullInt64{Int64: event.AnswerID, Valid: outcome == "done"}})
	if err != nil || created == 0 {
		return 0, err
	}
	if scoped {
		if err := tasksvc.BindInput(ctx, q, "result:"+turn); err != nil {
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
	if !hasDeliveryScope(child) && !hasDeliveryScope(parent) {
		return parent.ID, false, nil
	}
	t, err := q.TaskForScopedReceipt(ctx, turn)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if parent.ScopeTaskID.String != t.ID || parent.ScopeGeneration != t.Generation ||
		(parent.IsChild == 0 && parent.ID != t.ResponsibleSessionID.Int64) {
		return 0, false, nil
	}
	return parent.ID, true, nil
}
