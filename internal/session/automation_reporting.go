package session

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/notify"
	tasksvc "github.com/recally-io/dex/internal/task"
)

// ToolReportCheck stores a provisional report. Settlement decides the final outcome.
func (s *Service) ToolReportCheck(ctx context.Context, caller engine.TaskContext, report CheckReport) error {
	_, source, err := ToolSource(ctx, s.q, caller)
	if err != nil {
		return err
	}
	if source.Source != db.SourceAutomation {
		return errors.New("automation_report is only available during an Automation run")
	}
	report.Summary = strings.TrimSpace(report.Summary)
	report.ChangeKey = strings.TrimSpace(report.ChangeKey)
	if report.Outcome != "changed" && report.Outcome != "unchanged" && report.Outcome != "failed" {
		return errors.New("outcome must be changed, unchanged, or failed")
	}
	if report.Summary == "" || utf8.RuneCountInString(report.Summary) > 1000 || utf8.RuneCountInString(report.ChangeKey) > 200 {
		return errors.New("summary must have 1 to 1000 characters; change key must have at most 200")
	}
	changed, err := s.q.ReportAutomationRun(ctx, sqlc.ReportAutomationRunParams{ID: caller.SourceRequestID, Outcome: report.Outcome, Summary: report.Summary, ChangeKey: report.ChangeKey})
	if err != nil {
		return err
	}
	if changed > 0 {
		s.Changes.Publish(change.TopicAutomations)
		return nil
	}
	prior, err := s.q.GetAutomationRun(ctx, caller.SourceRequestID)
	if err != nil {
		return err
	}
	if prior.Outcome == report.Outcome && prior.Summary == report.Summary && prior.ChangeKey == report.ChangeKey {
		return nil
	}
	return errors.New("this automation run already has a report or has ended")
}

// A user can stop or withdraw a run. Keep its existing receipt and history, but do not alert.
func routineCanceled(status, reason string) bool {
	return status == "unanswered" && (reason == "stopped" || reason == "withdrawn" || reason == "aborted" || reason == "reset")
}

// Native settlement uses stable codes. Admission errors can also reach this path as raw text;
// omit provider and Runner details from the Automation result and its alert.
func routineExecutionReason(reason string) string {
	switch reason {
	case "model_error", "no_model", "interrupted", "restart_limit", "nothing_to_answer",
		"faulted", "orphaned", "turn_limit", "stopped", "withdrawn", "aborted", "reset":
		return reason
	default:
		return "automation execution failed"
	}
}

// settlement carries only the signals to publish after the receipt commits.
// A zero sessionID means Stop or another worker already settled the input.
type settlement struct {
	sessionID, parent int64
	outboxPeer        string
	automation        bool
}

func (s *Service) settleInput(ctx context.Context, id string, event engine.Outcome) (settlement, error) {
	// Filesystem reads for an automation attachment must happen before SQLite's write lock.
	attachment := s.automationAttachment(ctx, id, event)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return settlement{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	ledger := tasksvc.NewLedger(q)
	result, err := s.settleIn(ctx, q, ledger, id, event, 0, attachment)
	if err != nil || result.sessionID == 0 {
		return settlement{}, err
	}
	if err := tx.Commit(); err != nil {
		return settlement{}, err
	}
	s.tasks.Notify(ledger)
	s.activityChanged()
	return result, nil
}

// settleIn writes the outcome of one input in the transaction of q.
func (s *Service) settleIn(ctx context.Context, q *sqlc.Queries, ledger *tasksvc.Ledger, id string, event engine.Outcome, withdrawn int, attachment *notify.Attachment) (settlement, error) {
	now := s.now().UnixMilli()
	dropped := event.Reason == engine.CLIRunnerDropped || droppedAfterTurn(event.Reason)
	event.Reason = cliFailureMessage(event.Reason)
	sub, err := q.SettleSubmission(ctx, sqlc.SettleSubmissionParams{ID: id, Status: event.Status, Answer: sql.NullString{String: event.Answer, Valid: event.Status == "done"}, Reason: sql.NullString{String: event.Reason, Valid: event.Reason != ""}, SettledAt: sql.NullInt64{Int64: now, Valid: true}})
	if errors.Is(err, sql.ErrNoRows) {
		return settlement{}, nil
	}
	if err != nil {
		return settlement{}, err
	}
	conv, err := q.GetSession(ctx, sub.SessionID)
	if err != nil {
		return settlement{}, err
	}
	result := settlement{sessionID: conv.ID, automation: sub.Source == db.SourceAutomation}
	continued := isCLIContinuationID(id)
	if continued {
		// The wake owns execution. The original turn owns all business effects.
		id = cliContinuationOriginal(id)
		sub, err = q.CompleteContinuedSubmission(ctx, sqlc.CompleteContinuedSubmissionParams{
			ID: id, SessionID: conv.ID, DroppedReason: sql.NullString{String: engine.CLIRunnerDropped, Valid: true},
			Status: sub.Status, Answer: sub.Answer, Reason: sub.Reason, SettledAt: sub.SettledAt,
			ExitAction: sub.ExitAction, ReportedFinal: sub.ReportedFinal,
		})
		if err != nil {
			return settlement{}, err
		}
		event.RunInputIDs = []string{id}
	} else if event.Status == "unanswered" && event.Reason == engine.CLIRunnerDropped {
		eligible, scoped, err := cliContinuationScope(ctx, q, conv, sub)
		if err != nil {
			return settlement{}, err
		}
		if eligible {
			wakeID := cliResumePrefix + id
			if err := cliWrite(q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
				ID: wakeID, SessionID: conv.ID, Source: db.SourceWake, WhenBusy: "reject", Attachments: "[]", CreatedAt: now,
				Content: "The Runner disconnected during the previous turn. Check the workspace and external state before you continue. Do not repeat external writes with uncertain results. Continue the work in this session and reply normally.",
			})); err != nil {
				return settlement{}, err
			}
			if scoped {
				if err := tasksvc.BindInput(ctx, q, wakeID); err != nil {
					return settlement{}, err
				}
			}
			return result, nil
		}
	}
	// An answer that ran closes its question. One that never produced a reply opens it again.
	if event.Status == "done" {
		err = q.ConsumeQuestion(ctx, sqlc.ConsumeQuestionParams{SubmissionID: sql.NullString{String: id, Valid: true}, Now: sql.NullInt64{Int64: now, Valid: true}})
	} else {
		err = reopenQuestion(ctx, q, id)
	}
	if err != nil {
		return settlement{}, err
	}
	if result.automation {
		reason := routineExecutionReason(event.Reason)
		if err = q.FinalizeAutomationRun(ctx, sqlc.FinalizeAutomationRunParams{ID: id, ExecutionStatus: event.Status, Failure: reason}); err != nil {
			return settlement{}, err
		}
		if !routineCanceled(event.Status, event.Reason) {
			if err = queueAutomationOutbox(ctx, q, id, conv.ID, now, attachment, s.channelPolicy.ShapeAttachment); err != nil {
				return settlement{}, err
			}
		}
	}
	// A disconnect does not invalidate a final notice or report. Ordinary
	// failures still reach the channel or parent after a final tool call.
	respectFinal := dropped || continued
	if !respectFinal || sub.ExitAction != "notify_user" {
		if result.outboxPeer, err = s.writeOutboxOnSettle(ctx, q, sub, conv, event, now, continued); err != nil {
			return settlement{}, err
		}
	}
	if conv.ParentID.Valid && (!respectFinal || sub.ReportedFinal == 0) {
		if result.parent, err = sendResult(ctx, q, conv, sub, event, withdrawn); err != nil {
			return settlement{}, err
		}
	}
	if scoped, err := deliveryScope(ctx, q, conv, id); err != nil {
		return settlement{}, err
	} else if scoped {
		if _, err := ledger.ReconcileReceipt(ctx, id, now); err != nil {
			return settlement{}, err
		}
	}
	return result, nil
}
