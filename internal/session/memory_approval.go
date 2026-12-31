package session

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

const (
	summaryAction  = "share_memory"
	summaryTTL     = 15 * time.Minute
	approveSummary = "Approve this change"
)

type summaryApproval struct {
	BotID       string               `json:"botId"`
	ExecutionID int64                `json:"executionId"`
	Change      engine.SummaryChange `json:"change"`
	Expires     time.Time            `json:"-"`
}

func (a summaryApproval) preview() string {
	audience := "all Projects using Bot " + a.BotID
	if a.Change.Scope == "global_summary" {
		audience = "all Projects across all Bots"
	}
	// A single quoted line survives the question wrapper and channel whitespace
	// normalization. Make repeated spaces unambiguous without escaping ordinary prose.
	text := strings.ReplaceAll(strconv.Quote(a.Change.Text), "  ", ` \u0020`)
	operation := "Replace"
	if a.Change.Text == "" {
		operation = "Clear"
	}
	return fmt.Sprintf("%s %s SUMMARY.md for %s? Requested by Bot %s. Full new text (quoted, escapes shown): %s", operation, a.Change.Scope, audience, a.BotID, text)
}

func (s *Service) RequestSummary(ctx context.Context, call engine.TaskContext, change engine.SummaryChange) (string, error) {
	if err := s.engine.CheckSummary(ctx, call.BotID, change.Text); err != nil {
		return "", err
	}
	proposal := summaryApproval{BotID: call.BotID, ExecutionID: call.ConversationID, Change: change}
	data, err := json.Marshal(proposal)
	if err != nil {
		return "", err
	}
	q, err := s.askQuestion(ctx, call, AskUserArgs{Question: proposal.preview(), Options: []string{approveSummary, "Cancel"}}, &questionAction{kind: summaryAction, botID: call.BotID, approve: approveSummary, approval: string(data)})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`{"status":"pending_approval","questionId":%q}`, q.ID) + CLITurnEnds, nil
}

func (d *answerDecision) decideSummary(row sqlc.Question, approved bool, now time.Time) {
	if !approved {
		d.setOutcome("dex: Not approved. Shared memory is unchanged.")
		return
	}
	var proposal summaryApproval
	if json.Unmarshal([]byte(row.Approval.String), &proposal) != nil || proposal.BotID != row.BotID || row.ActionBotID.String != row.BotID || row.ApproveText.String != approveSummary || proposal.preview() != row.Text {
		d.setOutcome("dex: Invalid proposal. Shared memory is unchanged.")
		return
	}
	proposal.Expires = time.UnixMilli(row.CreatedAt).Add(summaryTTL)
	if !now.Before(proposal.Expires) {
		d.setOutcome("dex: Approval expired. Shared memory is unchanged.")
		return
	}
	// This receipt consumes the decision before touching the filesystem. If
	// control stops here, recovery must never retry or claim a successful write.
	d.setOutcome("dex: Approved once. Publication unconfirmed. Verify with memory_read.")
	d.summary = &proposal
}

func (s *Service) finishSummary(ctx context.Context, conv sqlc.Session, m Message, d answerDecision) {
	proposal := d.summary
	outcome := "dex: Approved. Shared memory updated."
	ref := engine.Ref{BotID: conv.BotID, ID: conv.ExecutionID.Int64}
	if !conv.ExecutionID.Valid || proposal.ExecutionID != ref.ID || proposal.BotID != ref.BotID || conv.ProjectID.Valid {
		outcome = "dex: Session changed. Shared memory is unchanged."
	} else if err := s.engine.PublishSummary(ctx, ref, proposal.Change, proposal.Expires); err != nil {
		slog.WarnContext(ctx, "shared memory publication refused", "question", m.AnswersQuestion, "error", err)
		outcome = "dex: Approved, but shared memory could not be updated. Review the current summary before requesting approval again."
	}
	if err := s.recordSummaryOutcome(ctx, m, d, outcome); err != nil {
		slog.ErrorContext(ctx, "shared memory result unconfirmed", "question", m.AnswersQuestion, "error", err)
	}
}

func (s *Service) recordSummaryOutcome(ctx context.Context, m Message, d answerDecision, outcome string) error {
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	n, err := q.SetSummaryOutcome(ctx, sqlc.SetSummaryOutcomeParams{ID: m.AnswersQuestion, SubmissionID: sql.NullString{String: m.ID, Valid: true}, Expected: d.Outcome, Outcome: sql.NullString{String: outcome, Valid: true}})
	if err != nil || n != 1 {
		return errors.Join(ErrQuestionClosed, err)
	}
	content := strings.TrimSuffix(d.Content, d.Outcome.String) + outcome
	n, err = q.SetSummaryAnswer(ctx, sqlc.SetSummaryAnswerParams{ID: m.ID, Expected: d.Content, Content: content})
	if err != nil || n != 1 {
		return errors.Join(ErrQuestionClosed, err)
	}
	return tx.Commit()
}
