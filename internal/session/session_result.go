package session

import (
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

// sendResult writes the result of a parent turn to the parent session in the transaction of q. It
// returns the parent session, or zero when the turn sends no result.
func (s *Service) sendResult(ctx context.Context, q *sqlc.Queries, turn string, event engine.Outcome, withdrawn int) (int64, error) {
	link, err := q.GetTurnParent(ctx, turn)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	parent, scoped, err := scopedResultTarget(ctx, q, link.ChildID, link.ParentID.Int64, turn)
	if err != nil || parent == 0 {
		return 0, err
	}
	outcome, send := resultOutcome(event)
	if !send {
		return 0, nil
	}
	if outcome == "done" && event.AnswerID == 0 {
		return 0, errors.New("completed native input has no answer ID")
	}
	body := sessionResult{Session: strconv.FormatInt(link.ChildID, 10), Title: link.Title, Turn: turn, Outcome: outcome, Reason: event.Reason, Withdrawn: withdrawn}
	if outcome == "done" {
		var cut bool
		if body.Answer, cut = cutRunes(event.Answer, textLimit); cut {
			body.Answer += fmt.Sprintf("\n[The answer is cut. Read the rest with session_read: id %d, turn %s, offset %d.]", link.ChildID, turn, textLimit)
		}
	}
	content, err := json.Marshal(struct {
		Result sessionResult `json:"session-result"`
	}{body})
	if err != nil {
		return 0, err
	}
	created, err := q.CreateTurnResult(ctx, sqlc.CreateTurnResultParams{ID: "result:" + turn, TurnID: turn, Content: string(content), CreatedAt: s.now().UnixMilli(), NativeAnswerID: sql.NullInt64{Int64: event.AnswerID, Valid: outcome == "done"}})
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
func scopedResultTarget(ctx context.Context, q *sqlc.Queries, childID, parentID int64, turn string) (int64, bool, error) {
	parent, err := q.GetSession(ctx, parentID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	child, err := q.GetSession(ctx, childID)
	if err != nil {
		return 0, false, err
	}
	if child.ScopeRole == "" && parent.ScopeRole == "" {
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
		(parent.ScopeRole != tasksvc.RoleWorker && (parent.ScopeRole != tasksvc.RoleDelivery || parent.ID != t.ResponsibleSessionID.Int64)) {
		return 0, false, nil
	}
	return parent.ID, true, nil
}
