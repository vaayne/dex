package session

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/notify"
	"github.com/vaayne/dex/internal/task"
)

// AccountAutomationExecution binds Automations to the initiating user's engine and grants.
type AccountAutomationExecution struct {
	Pin             func(context.Context, *sqlc.Queries, sqlc.Automation, sqlc.Session) (string, ScheduledProject, error)
	Check           func(context.Context, *sqlc.Queries, sqlc.Session, string) (string, error)
	Submit          func(context.Context, sqlc.Session, engine.Input, string) (*engine.Submission, error)
	Host            func(context.Context, *sqlc.Queries, string, string) error
	Project         func(context.Context, string, string, string, string) (string, error)
	CanNotify       func(context.Context, *sqlc.Queries, sqlc.Session, string) (bool, error)
	Notify          func(string, string)
	Artifacts       func(string) (*artifact.Service, error)
	ShapeAttachment notify.ShapeAttachment
	Denied          error
}

func (s *Service) ConfigureAccountAutomations(execution *AccountAutomationExecution) {
	s.accountAutomation = execution
}

// AccountAutomationTarget resolves a personal Session. Pin checks its Runner.
func AccountAutomationTarget(ctx context.Context, q *sqlc.Queries, a sqlc.Automation, denied error) (sqlc.Session, error) {
	switch a.Session {
	case "new", "reuse":
		return sqlc.Session{}, nil
	case "session":
		if !a.TargetSessionID.Valid {
			return sqlc.Session{}, ErrNotFound
		}
	default:
		return sqlc.Session{}, denied
	}
	conv, err := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{
		UserID: a.UserID, BotID: a.BotID, SessionID: a.TargetSessionID.Int64,
	})
	if err != nil {
		return conv, err
	}
	if conv.AbortPending != 0 {
		return conv, denied
	}
	ok, err := AutomationTargetEligible(ctx, q, conv, a.BotID)
	if err == nil && !ok {
		err = denied
	}
	return conv, err
}

func (s *Service) acceptsAccountInput(p sqlc.ListPendingSubmissionsRow) bool {
	source := p.Source
	return source == db.SourceTask || source == db.SourceAutomation && s.accountAutomation != nil ||
		source == db.SourceReset && s.accountTasks != nil && s.accountTasks.Clear != nil ||
		source == db.SourceEvent && s.accountEvents != nil ||
		s.accountWeb != nil && p.AccountWeb && (source == db.SourceDream || source == db.SourceUser) ||
		source == db.SourceWake && (strings.HasPrefix(p.ID, task.AttentionWakeRootPrefix) || s.accountWeb != nil && isMonitorEvent(p.ID) || s.accountTasks.SubmitSession != nil && strings.HasPrefix(p.ID, "background:")) ||
		source == db.SourceUser && (s.accountChannels != nil && p.AccountChannel || s.accountTasks.FollowCLI != nil && p.DispatchedCli) ||
		s.accountTasks.SubmitSession != nil && (source == db.SourceParent || source == db.SourceChild || source == db.SourceUser && !p.AccountChannel && !p.AccountWeb)
}

func (s *Service) admitAccountAutomation(parent context.Context, p sqlc.ListPendingSubmissionsRow) error {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	current, err := pendingInput(ctx, s.q, p.ID)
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
	auth := s.accountAutomation
	grant, err := auth.Check(ctx, s.q, conv, current.ID)
	if err != nil {
		return s.accountTaskAdmissionError(parent, current.ID, err)
	}
	input := engine.Input{
		RequestID: current.ID, Content: current.Content, Kind: nativeKind(current.Source), WhenBusy: current.WhenBusy,
		Origin: "automation", Source: "dex:" + conv.BotID + "/automation",
		ModelSuffix: BoundRoutineCheckSuffix,
		BeforeAdmission: func(ctx context.Context) error {
			if _, err := auth.Check(ctx, s.q, conv, current.ID); err != nil {
				return err
			}
			return checkAdmission(ctx, s.q, current.ID)
		},
	}
	sub, err := auth.Submit(ctx, conv, input, grant)
	if err != nil {
		return s.accountTaskAdmissionError(parent, current.ID, err)
	}
	if err := s.markAdmitted(ctx, current.ID); err != nil {
		return err
	}
	s.signal(conv.ID)
	s.waitForNative(conv.ID, current.ID, sub)
	return nil
}
