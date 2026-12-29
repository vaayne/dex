package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

// actionCompact is the only action of session_actions today.
const actionCompact = "compact"

var errStopReplay = errors.New("stop already recorded")

// errActionSelf means the tool named the calling session where a tool must act on another one. A
// Stop of oneself would run after the turn it should interrupt.
var errActionSelf = errors.New("a session cannot stop or fork itself")

var ErrCLICompact = errors.New("switch to an API model to compact this session")

// ToolSessionStop interrupts an allowed target and withdraws its queued input.
func (s *Service) ToolSessionStop(ctx context.Context, r engine.TaskContext, a StopArgs) (ActionRef, error) {
	caller, err := s.sessionParent(ctx, r)
	if err != nil {
		return ActionRef{}, err
	}
	if a.Session == "" {
		return ActionRef{}, fmt.Errorf("%w: the session argument is required", errSessionInvalid)
	}
	if selfTarget(caller, a.Session) {
		return ActionRef{}, errActionSelf
	}
	if prior, err := s.q.GetOperation(ctx, sqlc.GetOperationParams{UserID: caller.UserID, Key: r.Key}); err == nil {
		return s.stoppedRef(ctx, r, a.Session, prior)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return ActionRef{}, err
	}
	target, err := s.toolControlTarget(ctx, s.q, r, a.Session)
	if err != nil {
		return ActionRef{}, err
	}
	conv := target.session
	if conv.UserID != caller.UserID {
		return ActionRef{}, ErrNotFound
	}
	if err := s.cancelAuthorizedSession(ctx, conv.BotID, conv.ID, nil, func(ctx context.Context, q *sqlc.Queries, ledger *tasksvc.Ledger, now int64) error {
		created, err := q.CreateOperation(ctx, sqlc.CreateOperationParams{
			UserID: caller.UserID, Key: r.Key, BotID: r.BotID, SessionID: conv.ID, Action: "stop", SourceRequestID: r.SourceRequestID,
		})
		if err != nil {
			return err
		}
		if created == 0 {
			return errStopReplay
		}
		if err := s.recheckControl(r, a.Session, target)(ctx, q); err != nil {
			return err
		}
		if target.task.ID == "" {
			return nil
		}
		actor := tasksvc.Bot(r.BotID)
		return ledger.StopManagedDelivery(ctx, target.task, actor, now)
	}); err != nil && !errors.Is(err, errStopReplay) {
		return ActionRef{}, err
	}
	prior, err := s.q.GetOperation(ctx, sqlc.GetOperationParams{UserID: caller.UserID, Key: r.Key})
	if err != nil {
		return ActionRef{}, err
	}
	return s.stoppedRef(ctx, r, a.Session, prior)
}

func (s *Service) stoppedRef(ctx context.Context, r engine.TaskContext, id string, prior sqlc.Operation) (ActionRef, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || prior.Action != "stop" || prior.BotID != r.BotID ||
		prior.SessionID != n || prior.SourceRequestID != r.SourceRequestID {
		return ActionRef{}, ErrOperationID
	}
	conv, err := s.q.GetSession(ctx, n)
	if err != nil {
		return ActionRef{}, err
	}
	ref, err := s.ref(ctx, s.q, conv)
	return ActionRef{Ref: ref, Message: "The turn of this session stopped and its queued input was withdrawn. Side effects of that turn remain: read the session before you delegate again."}, err
}

// selfTarget reports whether the session argument names the caller. An empty argument names the
// caller of session_compact.
func selfTarget(caller sqlc.Session, arg string) bool {
	return arg == "" || arg == strconv.FormatInt(caller.ID, 10)
}

// ToolSessionCompact compacts this conversation after the current turn settles, and a child session
// at once. A summary takes minutes, so it never runs inside the turn that asked for it. The session
// keeps its model, its Runner, and its transcript; older context becomes a summary.
func (s *Service) ToolSessionCompact(ctx context.Context, r engine.TaskContext, a CompactArgs) (ActionRef, error) {
	caller, err := s.sessionParent(ctx, r)
	if err != nil {
		return ActionRef{}, err
	}
	if len(a.Instructions) > maxMessageBytes {
		return ActionRef{}, fmt.Errorf("%w: instructions have at most %d bytes", errSessionInvalid, maxMessageBytes)
	}
	instructions := strings.TrimSpace(a.Instructions)
	if selfTarget(caller, a.Session) {
		return s.queueCompact(ctx, r, caller, instructions)
	}
	target, err := s.toolControlTarget(ctx, s.q, r, a.Session)
	if err != nil {
		return ActionRef{}, err
	}
	conv := target.session
	if err := s.compact(ctx, conv.BotID, conv.ID, instructions, r.Key, s.recheckControl(r, a.Session, target)); err != nil {
		return ActionRef{}, err
	}
	ref, err := s.ref(ctx, s.q, conv)
	return ActionRef{Ref: ref, Message: "The compaction of this session started and the session keeps running. The summary replaces its older context at the next boundary."}, err
}

// queueCompact saves one action row for this conversation. Follow-up input and the dispatcher apply
// it after this turn settles, so the summary covers a finished turn only.
func (s *Service) queueCompact(ctx context.Context, r engine.TaskContext, caller sqlc.Session, instructions string) (ActionRef, error) {
	err := func() error {
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
		tx, q, err := s.writeTransaction(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		conv, _, err := liveToolSource(ctx, q, r)
		if err != nil {
			return err
		}
		if conv.ID != caller.ID {
			return errSessionInvalid
		}
		if dreaming, err := InDream(ctx, q, conv); err != nil || dreaming {
			return cmp.Or(err, ErrNotFound)
		}
		if !conv.ExecutionID.Valid {
			return ErrNothingToCompact
		}
		bot, err := q.GetBot(ctx, conv.BotID)
		if err != nil {
			return err
		}
		options, err := s.admissionOptions(ctx, q, bot, conv)
		if err != nil {
			return err
		}
		if options.CLI {
			if s.engine == nil {
				return ErrCLICompact
			}
			if caps, ok := s.engine.Catalog.CachedOARCapabilities(options.Model.Provider); !ok || !caps.Compact {
				return ErrCLICompact
			}
		}
		args, err := json.Marshal(queuedCompact{Instructions: instructions})
		if err != nil {
			return err
		}
		created, err := q.CreateSessionAction(ctx, sqlc.CreateSessionActionParams{
			Key: r.Key, SessionID: conv.ID, Action: actionCompact, Args: string(args), CreatedAt: s.now().UnixMilli(),
		})
		if err != nil {
			return err
		}
		if created == 0 {
			prior, err := q.GetSessionAction(ctx, r.Key)
			if err != nil {
				return err
			}
			if prior.SessionID != conv.ID || prior.Action != actionCompact || prior.Args != string(args) {
				return ErrOperationID
			}
		}
		return tx.Commit()
	}()
	if err != nil {
		return ActionRef{}, err
	}
	// The row keeps the authority of this turn, and the session may have settled already.
	s.WakeSession(caller.ID)
	ref, err := s.ref(ctx, s.q, caller)
	return ActionRef{Ref: ref, Message: "The compaction is queued: it runs after this turn settles. Use no other tool to make it run."}, err
}

type queuedCompact struct {
	Instructions string `json:"instructions,omitempty"`
}

// applySessionActions runs the queued actions of one session in the order they were saved. The
// caller starts it for a session outside its delivery gate, so a compaction never runs inside a
// turn: it waits for a session with no input at all.
func (s *Service) applySessionActions(ctx context.Context, id int64) {
	if s.leaseUntil.Load() != 0 {
		return
	}
	if _, busy := s.applying.LoadOrStore(id, struct{}{}); busy {
		return
	}
	defer s.applying.Delete(id)
	for {
		rows, err := s.q.ListSessionActions(ctx, id)
		if err != nil {
			slog.WarnContext(ctx, "list session actions", "session", id, "reason", err.Error())
			return
		}
		if len(rows) == 0 {
			return
		}
		row := rows[0]
		done, err := s.runSessionAction(ctx, row)
		if err != nil {
			slog.WarnContext(ctx, "apply session action", "session", id, "action", row.Action, "reason", err.Error())
		}
		if !done {
			// A row that waits for the input of its session needs no retry: delivering that input
			// settles, and the settlement dispatches again. A retry would hold the gate of the session
			// behind a backoff and delay the very input the row waits for.
			if err != nil {
				s.retrySession(ctx, id)
			}
			return
		}
		if err := s.q.DeleteSessionAction(ctx, row.Key); err != nil {
			slog.WarnContext(ctx, "delete session action", "session", id, "action", row.Action, "reason", err.Error())
			return
		}
	}
}

// runSessionAction applies one row. done reports whether the row leaves the queue: it applied, or it
// can never apply. Not done means a later settlement retries it, or the session is gone.
func (s *Service) runSessionAction(ctx context.Context, row sqlc.SessionAction) (bool, error) {
	conv, err := s.q.GetSession(ctx, row.SessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if dreaming, err := InDream(ctx, s.q, conv); err != nil {
		return false, err
	} else if dreaming {
		return true, nil
	}
	pending, err := s.q.PendingCount(ctx, conv.ID)
	if err != nil {
		return false, err
	}
	if pending > 0 || conv.AbortPending != 0 {
		return false, nil
	}
	switch row.Action {
	case actionCompact:
		var args queuedCompact
		if err := json.Unmarshal([]byte(row.Args), &args); err != nil {
			return true, fmt.Errorf("decode the arguments: %w", err)
		}
		err := s.Compact(ctx, conv.BotID, conv.ID, strings.TrimSpace(args.Instructions), row.Key)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, ErrNothingToCompact), errors.Is(err, ErrNotFound), errors.Is(err, ErrNoModel),
			errors.Is(err, ErrCLICompact), errors.Is(err, ErrCLIAction):
			return true, err
		default:
			return false, err
		}
	default:
		return true, fmt.Errorf("unknown action %q", row.Action)
	}
}
