package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

// AccountTaskExecution binds the receipt worker to an account's native engine.
type AccountTaskExecution struct {
	ToolSource      func(context.Context, *sqlc.Queries, engine.TaskContext) (sqlc.Session, sqlc.Submission, error)
	Check           func(context.Context, *sqlc.Queries, sqlc.Session, string) (string, error)
	Submit          func(context.Context, sqlc.Session, engine.Input) (*engine.Submission, error)
	CheckSession    func(context.Context, *sqlc.Queries, sqlc.Session) error
	SubmitSession   func(context.Context, sqlc.Session, engine.Input) (*engine.Submission, error)
	Stop            func(context.Context, sqlc.Session) error
	Clear           func(context.Context, sqlc.Session, string, string) error
	Compact         func(context.Context, sqlc.Session, string, string, func(context.Context) error) error
	Continue        func(context.Context, sqlc.Session, string, func()) error
	Withdraw        func(context.Context, sqlc.Session, string) (engine.Withdrawal, error)
	Activity        func(context.Context, string, []engine.Ref) map[engine.Ref]engine.Activity
	MaskVault       func(context.Context, sqlc.Session, string) (string, error)
	Fork            func(context.Context, sqlc.Session, int64, bool, func(string) (engine.Move, error)) (engine.Ref, bool, error)
	FollowCLI       func(context.Context, sqlc.Session, string) (*engine.Submission, error)
	Recover         func(context.Context, string, []engine.Ref, ...engine.RecoveryWithdrawal) error
	RecoveryOutcome func(context.Context, sqlc.Session, string) (engine.Recovered, error)
	Denied          error
}

func (s *Service) ConfigureAccountTasks(execution AccountTaskExecution) {
	s.accountTasks = &execution
}

func (s *Service) followDispatchedCLI(ctx context.Context, pending sqlc.ListPendingSubmissionsRow) error {
	conv, err := s.q.GetSession(ctx, pending.SessionID)
	if err != nil {
		return err
	}
	if conv.AbortPending != 0 {
		return errStopPending
	}
	sub, err := s.accountTasks.FollowCLI(ctx, conv, pending.ID)
	if errors.Is(err, engine.ErrNotFound) {
		// Retirement migrations can persist a failure without a native input.
		// Keep that result as the replay barrier when no Harness receipt exists.
		attempt, err := s.q.GetCliAttempt(ctx, pending.ID)
		if err != nil {
			return err
		}
		if attempt.Answer.Valid {
			return s.settle(ctx, pending.ID, engine.Outcome{Status: "done", Answer: attempt.Answer.String})
		}
		return s.settle(ctx, pending.ID, engine.Outcome{Status: "unanswered", Reason: cmp.Or(attempt.Failure.String, engine.CLIUnknownOutcome)})
	}
	if err != nil {
		return err
	}
	s.sessionGate(conv.ID).cliBlocked.Store(true)
	s.waitForNative(conv.ID, pending.ID, sub)
	return nil
}

func (s *Service) admitAccountSession(parent context.Context, pending sqlc.ListPendingSubmissionsRow) error {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	current, err := pendingInput(ctx, s.q, pending.ID)
	if errors.Is(err, errInputSettled) {
		return nil
	}
	if err != nil {
		return err
	}
	conv, err := s.q.GetSession(ctx, current.SessionID)
	if err != nil {
		return err
	}
	if conv.AbortPending != 0 {
		return errStopPending
	}
	var attachments []engine.Attachment
	if err := json.Unmarshal([]byte(current.Attachments), &attachments); err != nil {
		return s.settle(parent, current.ID, engine.Outcome{Status: "unanswered", Reason: err.Error()})
	}
	input, err := inputForSession(ctx, s.q, conv, engine.Options{})
	if err != nil {
		return err
	}
	input.OwnerInput = s.ownerInput(current)
	input.RequestID, input.Content, input.Kind, input.Origin = current.ID, current.Content, nativeKind(current.Source), cmp.Or(nativeOrigin(current), "web")
	input.Source = fmt.Sprintf("dex:%s/chat/%d", conv.BotID, conv.ID)
	input.Attachments, input.WhenBusy = attachments, current.WhenBusy
	input.Changed = func() {
		s.Changes.PublishFor(conv.UserID, change.TopicSessions, change.TopicBoard)
	}
	if current.Source == db.SourceParent || current.Source == db.SourceChild {
		input.ModelSuffix = systemTurnSuffix
	}
	if current.Source == db.SourceUser && isChannelOrigin(current.Origin) {
		return s.accountTaskAdmissionError(parent, current.ID, s.accountTasks.Denied)
	}
	input.BeforeAdmission = func(ctx context.Context) error {
		if s.accountTasks.CheckSession != nil {
			if err := s.accountTasks.CheckSession(ctx, s.q, conv); err != nil {
				return err
			}
		}
		if err := checkAdmission(ctx, s.q, current.ID); err != nil {
			return err
		}
		return s.checkAccountRunnerOnline(ctx, conv, engine.Options{}, current.CreatedAt)
	}
	sub, err := s.accountTasks.SubmitSession(ctx, conv, input)
	if err != nil {
		return s.accountTaskAdmissionError(parent, current.ID, err)
	}
	if err := s.markAdmitted(ctx, current.ID); err != nil {
		return err
	}
	s.activityChanged()
	s.signal(conv.ID)
	s.waitForNative(conv.ID, current.ID, sub)
	return nil
}

func (s *Service) admitAccountTask(parent context.Context, pending sqlc.ListPendingSubmissionsRow) error {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	current, err := pendingInput(ctx, s.q, pending.ID)
	if errors.Is(err, errInputSettled) {
		return nil
	}
	if err != nil {
		return err
	}
	conv, err := s.q.GetSession(ctx, current.SessionID)
	if err != nil {
		return err
	}
	if conv.AbortPending != 0 {
		return errStopPending
	}
	if current.Source == db.SourceWake {
		if !current.SourceKey.Valid || current.SourceKey.String != current.ID || current.UserID != conv.UserID {
			return s.accountTaskAdmissionError(parent, current.ID, s.accountTasks.Denied)
		}
		err := s.submitAccountTask(parent, ctx, conv, engine.Input{
			RequestID: current.ID, Content: current.Content, Kind: nativeKind(current.Source),
			Origin: engine.IndependentRequestOrigin + current.ID, WhenBusy: "reject",
			Source: "dex:" + conv.BotID + "/task-attention", ModelSuffix: systemTurnSuffix,
		})
		if errors.Is(err, engine.ErrBusy) {
			// Keep the receipt pending and let later user inputs proceed.
			// The active turn's settlement wakes the Session again.
			return nil
		}
		return err
	}
	active, err := s.q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: current.ID, SessionID: conv.ID})
	if err != nil {
		return s.accountTaskAdmissionError(parent, current.ID, err)
	}
	if current.Source != db.SourceTask || active.UserID != conv.UserID || active.ResponsibleSessionID.Int64 != conv.ID {
		return s.accountTaskAdmissionError(parent, current.ID, s.accountTasks.Denied)
	}
	_, err = s.accountTasks.Check(ctx, s.q, conv, current.ID)
	if errors.Is(err, ErrNoModel) {
		return s.settle(parent, current.ID, engine.Outcome{Status: "unanswered", Reason: tasksvc.DeliveryModelMissing})
	}
	if err != nil {
		return s.accountTaskAdmissionError(parent, current.ID, err)
	}
	taskContext, err := tasksvc.DecisionContext(ctx, s.q, active)
	if err != nil {
		return err
	}
	input := engine.Input{
		RequestID: current.ID, Content: current.Content, Kind: nativeKind(current.Source), WhenBusy: current.WhenBusy,
		Source: "dex:" + conv.BotID + "/task/" + active.ID, TaskDelivery: true, TaskContext: taskContext,
		ModelSuffix: systemTurnSuffix,
	}
	if current.AdmittedAt.Valid {
		if err := json.Unmarshal([]byte(current.Attachments), &input.Attachments); err != nil {
			return err
		}
	} else {
		_, _, files, err := s.taskWakeSnapshot(ctx, s.q, current)
		if err != nil {
			return err
		}
		input.Attachments = files
	}
	input.RefreshContent = func(ctx context.Context) (string, error) {
		return s.freezeTaskWake(ctx, current.ID, input.Attachments)
	}
	return s.submitAccountTask(parent, ctx, conv, input)
}

func (s *Service) submitAccountTask(parent, ctx context.Context, conv sqlc.Session, input engine.Input) error {
	id := input.RequestID
	input.BeforeAdmission = func(ctx context.Context) error {
		if _, err := s.accountTasks.Check(ctx, s.q, conv, id); err != nil {
			return err
		}
		if err := checkAdmission(ctx, s.q, id); err != nil {
			return err
		}
		if sub, sErr := s.q.GetSubmission(ctx, id); sErr == nil {
			return s.checkAccountRunnerOnline(ctx, conv, engine.Options{}, sub.CreatedAt)
		}
		return nil
	}
	sub, err := s.accountTasks.Submit(ctx, conv, input)
	if err != nil {
		return s.accountTaskAdmissionError(parent, id, err)
	}
	if err := s.markAdmitted(ctx, id); err != nil {
		return err
	}
	s.activityChanged()
	s.signal(conv.ID)
	s.waitForNative(conv.ID, id, sub)
	return nil
}

func (s *Service) accountTaskAdmissionError(ctx context.Context, id string, err error) error {
	if errors.Is(err, errInputSettled) {
		return nil
	}
	if errors.Is(err, s.accountTasks.Denied) || errors.Is(err, sql.ErrNoRows) {
		return s.settle(ctx, id, engine.Outcome{Status: "unanswered", Reason: s.accountTasks.Denied.Error()})
	}
	return s.admissionError(ctx, id, err)
}

func (s *Service) reconcileAccountTaskStop(ctx context.Context, id int64) error {
	conv, err := s.q.GetSession(ctx, id)
	if err != nil {
		return err
	}
	if conv.AbortPending != 0 {
		callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Second)
		defer cancel()
		s.stopBackground(callCtx, []int64{id})
		if conv.ExecutionID.Valid {
			if err := s.accountTasks.Stop(callCtx, conv); err != nil && !errors.Is(err, engine.ErrNotFound) {
				if errors.Is(err, engine.ErrModelsPending) || errors.Is(err, engine.ErrMaintenance) {
					return errStopPending
				}
				return err
			}
		}
		if err := s.q.FinishExecutionAbort(callCtx, id); err != nil {
			return err
		}
		s.sessionGate(id).cliBlocked.Store(false)
	}
	pending, err := s.q.ListParentInputStops(ctx, id)
	if err != nil {
		return err
	}
	for _, request := range pending {
		outcome := engine.NotAdmitted
		if conv.ExecutionID.Valid && s.accountTasks.Withdraw != nil {
			outcome, err = s.accountTasks.Withdraw(ctx, conv, request)
			if err != nil {
				return err
			}
		}
		if err := s.finishParentInputStop(ctx, request, outcome); err != nil {
			return err
		}
		if outcome != engine.Placed {
			s.sessionGate(id).cliBlocked.Store(false)
			s.signal(id)
		}
	}
	return nil
}

func (s *Service) authorizeAccountOutcome(ctx context.Context, q *sqlc.Queries, id string, event engine.Outcome) (engine.Outcome, error) {
	if event.Status == "unanswered" && (event.Reason == s.accountTasks.Denied.Error() || event.Reason == ErrNoModel.Error() || event.Reason == tasksvc.DeliveryModelMissing) {
		return event, nil
	}
	current, err := q.GetSubmission(ctx, id)
	if err != nil || current.Status != "pending" {
		return event, err
	}
	if current.Source == db.SourceUser && current.Origin == "web" && s.accountTasks.FollowCLI != nil {
		if receipt, err := q.GetCliAttempt(ctx, id); err == nil && receipt.Unsent == 0 {
			// Project existing CLI results without admitting new work or sending a reply.
			return event, nil
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return event, err
		}
	}
	conv, err := q.GetSession(ctx, current.SessionID)
	if err != nil {
		return event, err
	}
	if s.accountWeb != nil && (current.Source == db.SourceDream || current.Source == db.SourceUser && current.Origin == "web") {
		binding, err := q.AccountWebInput(ctx, sqlc.AccountWebInputParams{ID: id, SessionID: conv.ID, UserID: conv.UserID})
		if err == nil {
			err := s.checkAccountWeb(ctx, q, conv, id, binding.Grant)
			if errors.Is(err, s.accountTasks.Denied) {
				return engine.Outcome{Status: "unanswered", Reason: s.accountTasks.Denied.Error()}, nil
			}
			return event, err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return event, err
		}
	}
	check := s.accountTasks.Check
	switch {
	case current.Source == db.SourceWake && s.accountWeb != nil && isMonitorEvent(current.ID):
		check = func(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, _ string) (string, error) {
			pinned, err := s.accountMonitorGrant(ctx, q, conv, current)
			return pinned.Grant, err
		}
	case current.Source == db.SourceAutomation && s.accountAutomation != nil:
		check = s.accountAutomation.Check
	case current.Source == db.SourceEvent && s.accountEvents != nil:
		check = s.accountEventGrant
	case (current.Source == db.SourceParent || current.Source == db.SourceChild || current.Source == db.SourceWake && strings.HasPrefix(current.ID, "background:")) && s.accountTasks.CheckSession != nil:
		check = func(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, _ string) (string, error) {
			return "", s.accountTasks.CheckSession(ctx, q, conv)
		}
	case current.Source == db.SourceUser && !isChannelOrigin(current.Origin) && s.accountTasks.CheckSession != nil:
		check = func(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, _ string) (string, error) {
			return "", s.accountTasks.CheckSession(ctx, q, conv)
		}
	case current.Source == db.SourceUser && s.accountChannels != nil:
		check = s.accountChannelGrant
	}
	if _, err := check(ctx, q, conv, id); errors.Is(err, s.accountTasks.Denied) {
		return engine.Outcome{Status: "unanswered", Reason: s.accountTasks.Denied.Error()}, nil
	} else if err != nil {
		return event, err
	}
	return event, nil
}
