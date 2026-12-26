package session

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

// AskApproval freezes the preview and payload under the registered action.
func (s *Service) AskApproval(ctx context.Context, call engine.TaskContext, kind, preview, payload string) error {
	action := s.PluginApproval(kind)
	if action == nil || kind == deleteAction || payload == "" {
		return ErrQuestionInvalid
	}
	_, err := s.askQuestion(ctx, call, AskUserArgs{Question: preview, Options: []string{action.Label, "Cancel"}}, &questionAction{kind: kind, botID: call.BotID, approve: action.Label, approval: payload})
	return err
}

// Claim before I/O. A crash or a failed result commit must leave the outcome unknown.
func (s *Service) runApprovedAction(ctx context.Context, input *sqlc.Submission) error {
	row, err := s.q.GetQuestionByAnswer(ctx, sql.NullString{String: input.ID, Valid: true})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !row.Approval.Valid || s.PluginApproval == nil {
		return nil
	}
	action := s.PluginApproval(row.Action.String)
	if action == nil || row.Outcome.String != action.Unknown {
		return nil
	}
	n, err := s.q.ClaimApprovedAction(ctx, sqlc.ClaimApprovedActionParams{Action: row.Action, ID: row.ID, Answer: row.AnswerSubmissionID, Outcome: row.Outcome})
	if err != nil || n == 0 {
		return err
	}
	result := action.Expired
	if s.now().Sub(time.UnixMilli(row.CreatedAt)) < action.Lifetime {
		result = action.Run(ctx, row.BotID, row.Text, row.Approval.String)
	}
	input.Content = strings.TrimSuffix(input.Content, action.Unknown) + result
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := q.SetActionOutcome(ctx, sqlc.SetActionOutcomeParams{ID: row.ID, Outcome: sql.NullString{String: result, Valid: true}}); err != nil {
		return err
	}
	if err := q.SetActionAnswer(ctx, sqlc.SetActionAnswerParams{ID: input.ID, Content: input.Content}); err != nil {
		return err
	}
	return tx.Commit()
}
