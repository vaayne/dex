package session

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func standaloneSession(ctx context.Context, q *sqlc.Queries, c sqlc.Session) (bool, error) {
	if !strings.HasPrefix(c.ChannelKey, sessionPrefix) {
		return false, nil
	}
	return unboundSession(ctx, q, c)
}

func unboundSession(ctx context.Context, q *sqlc.Queries, c sqlc.Session) (bool, error) {
	if c.ParentID.Valid {
		return false, nil
	}
	owner, err := q.GetSessionOwner(ctx, c.ID)
	if err != nil || owner.DreamID != "" || owner.AutomationID != "" {
		return false, err
	}
	_, scoped, err := tasksvc.ActiveDeliveryTask(ctx, q, c.ID)
	if err != nil || scoped {
		return false, err
	}
	history, err := q.HasTaskDeliveryHistory(ctx, c.ID)
	return !history, err
}

var errPromptToolCaller = errors.New("saved Prompt tools require a live direct Owner input in Main or an ordinary Session")

// CheckPromptCaller checks the initiating receipt and the Session's ownership.
func (s *Service) CheckPromptCaller(ctx context.Context, q *sqlc.Queries, call engine.TaskContext) error {
	c, source, err := liveToolSource(ctx, q, call)
	if err != nil || !s.ownerInput(source) || source.SessionSenderID.Valid {
		return errPromptToolCaller
	}
	if c.ChannelKey != MainKey && !strings.HasPrefix(c.ChannelKey, sessionPrefix) {
		return errPromptToolCaller
	}
	if allowed, err := unboundSession(ctx, q, c); err != nil || !allowed {
		return cmp.Or(err, errPromptToolCaller)
	}
	if taskID, err := taskForInput(ctx, q, source.ID); err != nil || taskID != "" {
		return cmp.Or(err, errPromptToolCaller)
	}
	return nil
}

func (s *Service) mainOwnerInput(c sqlc.Session, source sqlc.Submission) bool {
	return c.ChannelKey == MainKey && !c.ParentID.Valid && s.ownerInput(source)
}

func (s *Service) queueIndependentTurn(ctx context.Context, q *sqlc.Queries, caller sqlc.Session, source sqlc.Submission, target sqlc.Session, key, message string) error {
	created, err := q.CreateParentTurn(ctx, sqlc.CreateParentTurnParams{
		ID: turnID(key), SessionID: target.ID, Content: message, WhenBusy: "followUp",
		ParentRequestID: sql.NullString{String: source.ID, Valid: true},
		SessionSenderID: sql.NullInt64{Int64: caller.ID, Valid: true}, CreatedAt: s.now().UnixMilli(),
	})
	if err == nil && created == 0 {
		return errRepeatedTurn
	}
	return err
}

func (s *Service) sendIndependent(ctx context.Context, r engine.TaskContext, a SendArgs) (Ref, error) {
	id, err := strconv.ParseInt(a.ID, 10, 64)
	if err != nil {
		return Ref{}, ErrNotFound
	}
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return Ref{}, err
	}
	defer func() { _ = tx.Rollback() }()
	prior, priorErr := q.GetSubmission(ctx, turnID(r.Key))
	if priorErr != nil && !errors.Is(priorErr, sql.ErrNoRows) {
		return Ref{}, priorErr
	}
	lookup := liveToolSource
	if priorErr == nil {
		lookup = ToolSource
	}
	caller, source, err := lookup(ctx, q, r)
	if err != nil {
		return Ref{}, err
	}
	if !s.mainOwnerInput(caller, source) || caller.ID == id {
		return Ref{}, ErrNotFound
	}
	if a.Mode == "steer" {
		return Ref{}, fmt.Errorf("%w: independent requests must use queue", errSessionInvalid)
	}
	if priorErr == nil {
		if prior.SessionSenderID.Int64 != caller.ID || prior.SessionID != id ||
			prior.ParentRequestID.String != source.ID || prior.Content != a.Message {
			return Ref{}, ErrOperationID
		}
		target, err := q.GetSession(ctx, id)
		if err != nil {
			return Ref{}, err
		}
		return s.ref(ctx, q, target)
	}
	target, err := q.GetSession(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Ref{}, ErrNotFound
	}
	if err != nil {
		return Ref{}, err
	}
	if target.ChannelKey != MainKey || target.BotID == caller.BotID {
		if ok, err := standaloneSession(ctx, q, target); err != nil || !ok {
			return Ref{}, cmp.Or(err, ErrNotFound)
		}
	}
	if err := db.RequireBotExists(ctx, q, target.BotID); err != nil {
		return Ref{}, err
	}
	if err := s.queueIndependentTurn(ctx, q, caller, source, target, r.Key, a.Message); err != nil {
		return Ref{}, err
	}
	ref, err := s.ref(ctx, q, target)
	if err != nil {
		return Ref{}, err
	}
	if err := tx.Commit(); err != nil {
		return Ref{}, err
	}
	s.WakeSession(target.ID)
	return ref, nil
}

type controlTarget struct {
	session sqlc.Session
	task    sqlc.Task
}

func (target controlTarget) matches(current controlTarget) bool {
	return target.session.ID == current.session.ID &&
		target.task.ID == current.task.ID && target.task.Generation == current.task.Generation
}

func (s *Service) controlTarget(ctx context.Context, q *sqlc.Queries, caller sqlc.Session, source sqlc.Submission, arg string) (controlTarget, error) {
	if eventInputOrigin(caller, source) != "" {
		return controlTarget{}, eventScopeError()
	}
	if selfTarget(caller, arg) {
		return controlTarget{session: caller}, nil
	}
	id, err := strconv.ParseInt(arg, 10, 64)
	if err != nil {
		return controlTarget{}, ErrNotFound
	}
	c, err := q.GetSession(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return controlTarget{}, ErrNotFound
	}
	if err != nil {
		return controlTarget{}, err
	}
	if isolatedEventSession(c.ChannelKey) {
		return controlTarget{}, eventScopeError()
	}
	if c.ParentID.Valid && c.ParentID.Int64 == caller.ID {
		return controlTarget{session: c}, nil
	}
	if caller.ChannelKey != MainKey || caller.BotID != c.BotID {
		return controlTarget{}, ErrNotFound
	}

	t, active, err := tasksvc.ActiveDeliveryTask(ctx, q, id)
	if err != nil {
		return controlTarget{}, err
	}
	if active {
		if t.ResponsibleSessionID.Int64 != id {
			return controlTarget{}, ErrNotFound
		}
		actor, err := tasksvc.BotForInput(ctx, q, caller, source)
		if err != nil {
			return controlTarget{}, err
		}
		input := ToolInput(source, s.UserOrigin)
		if source.SessionSenderID.Valid {
			input = db.SourceWake
		}
		role, err := tasksvc.CanAct(ctx, q, actor, input, t)
		if err != nil || role != tasksvc.RoleManager {
			return controlTarget{}, cmp.Or(err, ErrNotFound)
		}
		return controlTarget{session: c, task: t}, nil
	}
	if s.mainOwnerInput(caller, source) {
		if standalone, err := standaloneSession(ctx, q, c); err != nil || standalone {
			return controlTarget{session: c}, err
		}
	}
	return controlTarget{}, ErrNotFound
}

func (s *Service) toolControlTarget(ctx context.Context, q *sqlc.Queries, r engine.TaskContext, arg string) (controlTarget, error) {
	caller, source, err := liveToolSource(ctx, q, r)
	if err != nil {
		return controlTarget{}, err
	}
	return s.controlTarget(ctx, q, caller, source, arg)
}

type controlCheck func(context.Context, *sqlc.Queries) error

func (s *Service) recheckControl(r engine.TaskContext, arg string, target controlTarget) controlCheck {
	return func(ctx context.Context, q *sqlc.Queries) error {
		current, err := s.toolControlTarget(ctx, q, r, arg)
		if err != nil {
			return err
		}
		if !target.matches(current) {
			return ErrTaskConflict
		}
		return nil
	}
}

func reportsToMain(ctx context.Context, q *sqlc.Queries, c sqlc.Session, source sqlc.Submission) (bool, error) {
	if c.ChannelKey == MainKey || source.SessionSenderID.Valid || eventInputOrigin(c, source) != "" {
		return false, nil
	}
	if scoped, err := deliveryScope(ctx, q, c, source.ID); err != nil || scoped {
		return false, err
	}
	if source.Source == db.SourceAutomation {
		dreaming, err := InDream(ctx, q, c)
		return !dreaming, err
	}
	return standaloneSession(ctx, q, c)
}
