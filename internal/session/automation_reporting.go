package session

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/notify"
	tasksvc "github.com/vaayne/dex/internal/task"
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
	if err := StoreAutomationReport(ctx, s.q, caller.SourceRequestID, report); err != nil {
		return err
	}
	s.Changes.Publish(change.TopicAutomations)
	return nil
}

// StoreAutomationReport saves the report after the caller authorizes its source.
func StoreAutomationReport(ctx context.Context, q *sqlc.Queries, id string, report CheckReport) error {
	report.Summary = strings.TrimSpace(report.Summary)
	report.ChangeKey = strings.TrimSpace(report.ChangeKey)
	if report.Outcome != "changed" && report.Outcome != "unchanged" && report.Outcome != "failed" {
		return errors.New("outcome must be changed, unchanged, or failed")
	}
	if report.Summary == "" || utf8.RuneCountInString(report.Summary) > 1000 || utf8.RuneCountInString(report.ChangeKey) > 200 {
		return errors.New("summary must have 1 to 1000 characters; change key must have at most 200")
	}
	changed, err := q.ReportAutomationRun(ctx, sqlc.ReportAutomationRunParams{ID: id, Outcome: report.Outcome, Summary: report.Summary, ChangeKey: report.ChangeKey})
	if err != nil {
		return err
	}
	if changed > 0 {
		return nil
	}
	prior, err := q.GetAutomationRun(ctx, id)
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
	eventBatch        bool
	eventUser         string
	automationUser    string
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
	if s.accountTasks != nil {
		if err := q.LockTaskWriter(ctx); err != nil {
			return settlement{}, err
		}
		event, err = s.authorizeAccountOutcome(ctx, q, id, event)
		if err != nil {
			return settlement{}, err
		}
	}
	ledger := s.tasks.Ledger(q)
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
		if s.accountAutomation != nil {
			result.automationUser = conv.UserID
		}
		if s.accountAutomation != nil && event.Reason == s.accountAutomation.Denied.Error() {
			err = q.DiscardRevokedAutomationResult(ctx, sqlc.DiscardRevokedAutomationResultParams{ID: id, Reason: sql.NullString{String: event.Reason, Valid: true}})
		} else {
			reason := routineExecutionReason(event.Reason)
			err = q.FinalizeAutomationRun(ctx, sqlc.FinalizeAutomationRunParams{ID: id, ExecutionStatus: event.Status, Failure: reason})
		}
		if err != nil {
			return settlement{}, err
		}
		notify := s.accountAutomation == nil
		if s.accountAutomation != nil && event.Reason != s.accountAutomation.Denied.Error() {
			notify, err = s.accountAutomation.CanNotify(ctx, q, conv, id)
			if err != nil {
				return settlement{}, err
			}
		}
		if notify && !routineCanceled(event.Status, event.Reason) {
			shape := s.channelPolicy.ShapeAttachment
			if s.accountAutomation != nil {
				shape = s.accountAutomation.ShapeAttachment
			}
			if err = queueAutomationOutbox(ctx, q, id, conv.ID, now, attachment, shape); err != nil {
				return settlement{}, err
			}
		}
	}
	if sub.Source == db.SourceUser && isChannelOrigin(sub.Origin) && s.accountChannels != nil {
		if result.outboxPeer, err = s.queueAccountChannelReply(ctx, q, conv, sub, event, now); err != nil {
			return settlement{}, err
		}
	} else if (!result.automation || s.accountAutomation == nil) && (sub.Source != db.SourceEvent || s.accountEvents == nil) {
		if result.outboxPeer, err = s.writeOutboxOnSettle(ctx, q, sub, conv, event, now); err != nil {
			return settlement{}, err
		}
	}
	switch {
	case sub.Source == db.SourceEvent:
		result.eventBatch = true
		if s.accountEvents != nil {
			result.eventUser = conv.UserID
		}
		result.parent, err = s.settleEventBatch(ctx, q, conv, sub, event, now)
		if err != nil {
			return settlement{}, err
		}
	case eventInputOrigin(conv, sub) == EventResearchOrigin:
		result.parent, err = settleEventResearch(ctx, q, conv, sub, event, now)
		if err != nil {
			return settlement{}, err
		}
	case (conv.ParentID.Valid || sub.SessionSenderID.Valid) && (!result.automation || s.accountAutomation == nil):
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
