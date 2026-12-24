package session

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

const (
	pluginApprovalAction = "plugin_approval"
	approvePlugin        = "Run once"
	pluginApproved       = "Dex approved one execution. Call the proposed tool again with the same arguments in this turn."
)

// ErrPluginApprovalUsed means another call may have entered the VM.
var ErrPluginApprovalUsed = errors.New("this approval was already used")

// ApprovePluginTool opens a question or claims its approval from the live answer input.
// The caller checks the plugin grant using the same SQLite transaction as the claim.
func (s *Service) ApprovePluginTool(ctx context.Context, call engine.TaskContext, proposal, fingerprint string, checkGrant func(context.Context, *sqlc.Queries) error) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	conv, source, err := liveToolSource(ctx, q, call)
	if err != nil {
		return false, err
	}
	if !strings.HasPrefix(call.Key, call.BotID+"/") || conv.AbortPending != 0 || !s.ownerInput(source) {
		return false, fmt.Errorf("%w: plugin approval needs a live Owner input", ErrQuestionInvalid)
	}
	if err := checkGrant(ctx, q); err != nil {
		return false, err
	}

	answerID := sql.NullString{String: source.ID, Valid: true}
	row, err := q.GetQuestionByAnswer(ctx, answerID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if row.Action.String == pluginApprovalAction {
		if row.BotID != conv.BotID || row.SessionID != conv.ID || row.Status != "answered" || row.Outcome.String != pluginApproved {
			return false, fmt.Errorf("%w: the Owner did not approve this execution", ErrQuestionInvalid)
		}
		if row.Approval.String != fingerprint {
			return false, fmt.Errorf("%w: the arguments, package, or grant changed; request approval again", ErrQuestionInvalid)
		}
		// Commit before entering the VM. Even a crash with no result leaves this
		// approval spent. A completed call has its own receipt under call.Key.
		n, err := q.CreateOperation(ctx, sqlc.CreateOperationParams{
			Key: pluginApprovalAction + "/" + row.ID, BotID: conv.BotID, SessionID: conv.ID,
			SourceRequestID: source.ID, Action: pluginApprovalAction, Result: strconv.Quote(call.Key),
		})
		if err != nil {
			return false, err
		}
		if n != 1 {
			return false, ErrPluginApprovalUsed
		}
		return true, tx.Commit()
	}

	options := []string{approvePlugin, "Cancel"}
	// Keep the full generated proposal, including whitespace in JSON strings.
	encoded, err := json.Marshal(options)
	if err != nil {
		return false, err
	}
	action := &questionAction{kind: pluginApprovalAction, approve: approvePlugin, approval: fingerprint}
	if prior, err := q.GetQuestionByOperation(ctx, call.Key); err == nil {
		if prior.BotID == conv.BotID && prior.SessionID == conv.ID && prior.SourceSubmissionID == source.ID &&
			prior.Status == "open" && prior.Action.String == pluginApprovalAction && prior.Approval.String == fingerprint {
			return false, nil
		}
		return false, fmt.Errorf("%w: the call already requested approval", ErrQuestionInvalid)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	_, sessionID, err := s.askIn(ctx, q, call, proposal, options, string(encoded), action)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	s.Changes.Publish(change.TopicSessions, change.TopicBoard)
	s.signal(sessionID)
	return false, nil
}
