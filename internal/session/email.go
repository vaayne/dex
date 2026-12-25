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

const (
	emailAction   = "email"
	emailLifetime = 10 * time.Minute
	emailUnknown  = "dex: Approved. Email delivery is unknown. Check with the recipient before retrying."
)

// ToolAskEmail stores the exact preview and the corresponding host-built message.
func (s *Service) ToolAskEmail(ctx context.Context, call engine.TaskContext, preview, payload string) error {
	const approve = "Send this email"
	_, err := s.askQuestion(ctx, call, AskUserArgs{Question: preview, Options: []string{approve, "Cancel"}}, &questionAction{kind: emailAction, botID: call.BotID, approve: approve, approval: payload})
	return err
}

// Only the first admission of a committed Owner answer can submit mail.
// Keep the unknown result on a crash, including a failed result commit.
func (s *Service) deliverEmail(ctx context.Context, input *sqlc.Submission) error {
	row, err := s.q.GetQuestionByAnswer(ctx, sql.NullString{String: input.ID, Valid: true})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if row.Action.String != emailAction || !row.Approval.Valid || row.Outcome.String != emailUnknown {
		return nil
	}
	n, err := s.q.ClaimApprovedEmail(ctx, sqlc.ClaimApprovedEmailParams{ID: row.ID, Answer: row.AnswerSubmissionID, Outcome: row.Outcome})
	if err != nil || n == 0 {
		return err
	}
	result := "dex: Email approval expired or unavailable. Nothing sent."
	if s.SendEmail != nil && s.now().Sub(time.UnixMilli(row.CreatedAt)) < emailLifetime {
		result = s.SendEmail(ctx, row)
	}
	input.Content = strings.TrimSuffix(input.Content, emailUnknown) + result
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := q.SetEmailOutcome(ctx, sqlc.SetEmailOutcomeParams{ID: row.ID, Outcome: sql.NullString{String: result, Valid: true}}); err != nil {
		return err
	}
	if err := q.SetEmailAnswer(ctx, sqlc.SetEmailAnswerParams{ID: input.ID, Content: input.Content}); err != nil {
		return err
	}
	return tx.Commit()
}
