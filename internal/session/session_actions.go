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

	"github.com/google/uuid"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

// actionCompact is the only action of session_actions today.
const actionCompact = "compact"

// errActionSelf means the tool named the calling session where a tool must act on another one. A
// Stop of oneself would run after the turn it should interrupt.
var errActionSelf = errors.New("a session cannot stop itself: session_stop interrupts a child, and this turn ends first")

// ErrAcpCompact means that the CLI lists its commands and has no compact command. Dex sends no
// command that the CLI does not advertise, because the CLI would read it as ordinary text.
var ErrAcpCompact = errors.New("the CLI of this session lists no compact command; switch the session to an API model to compact it")

// ErrAcpCompactOwner means that a caller without an Owner input asked to compact an ACP session. A
// CLI compaction arrives as an input of that session, and the turn it runs would hold Owner authority.
// A delegated caller must not grant that, so it does not compact the CLI: the Owner compacts the
// session from Web instead, where the input is an Owner input.
var ErrAcpCompactOwner = errors.New("only an Owner input compacts an ACP session: the CLI runs the compaction as its next turn, and a delegated turn must not carry Owner authority; compact it from Web instead")

// ToolSessionStop interrupts a child session at once. It never takes this conversation: a Stop that
// waited for the current turn could not interrupt the turn that asked for it. Stop withdraws the
// input the child has not admitted yet, and leaves the side effects of the turn it interrupts.
func (s *Service) ToolSessionStop(ctx context.Context, r engine.TaskContext, a StopArgs) (ActionRef, error) {
	parent, err := s.sessionParent(ctx, r)
	if err != nil {
		return ActionRef{}, err
	}
	if a.Session == "" {
		return ActionRef{}, fmt.Errorf("%w: the session argument is required", errSessionInvalid)
	}
	child, err := s.childOf(ctx, s.q, parent, a.Session)
	if err != nil {
		if selfTarget(parent, a.Session) {
			return ActionRef{}, errActionSelf
		}
		return ActionRef{}, err
	}
	if err := s.Stop(ctx, child.BotID, child.ID, nil); err != nil {
		return ActionRef{}, err
	}
	ref, err := s.ref(ctx, s.q, child)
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
	parent, err := s.sessionParent(ctx, r)
	if err != nil {
		return ActionRef{}, err
	}
	if len(a.Instructions) > maxMessageBytes {
		return ActionRef{}, fmt.Errorf("%w: instructions have at most %d bytes", errSessionInvalid, maxMessageBytes)
	}
	instructions := strings.TrimSpace(a.Instructions)
	if selfTarget(parent, a.Session) {
		return s.queueCompact(ctx, r, parent, instructions)
	}
	child, err := s.childOf(ctx, s.q, parent, a.Session)
	if err != nil {
		return ActionRef{}, err
	}
	if err := s.compactNow(ctx, child, instructions, r.Key, false); err != nil {
		return ActionRef{}, err
	}
	ref, err := s.ref(ctx, s.q, child)
	return ActionRef{Ref: ref, Message: "The compaction of this session started and the session keeps running. The summary replaces its older context at the next boundary."}, err
}

// queueCompact saves one action row for this conversation. Follow-up input and the dispatcher apply
// it after this turn settles, so the summary covers a finished turn only.
func (s *Service) queueCompact(ctx context.Context, r engine.TaskContext, caller sqlc.Session, instructions string) (ActionRef, error) {
	var owner bool
	err := func() error {
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
		tx, q, err := s.writeTransaction(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		conv, source, err := liveToolSource(ctx, q, r)
		if err != nil {
			return err
		}
		if conv.ID != caller.ID {
			return errSessionInvalid
		}
		owner = s.ownerInput(source)
		if ok, err := Writable(ctx, q, conv); err != nil || !ok {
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
		if options.ACP {
			if !acceptsAcpCompact(s.engine.Catalog.ACPCommands(options.Model.Provider)) {
				return ErrAcpCompact
			}
			if !owner {
				return ErrAcpCompactOwner
			}
		}
		args, err := json.Marshal(CompactArgs{Instructions: instructions})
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
	// The row exists only because the turn that saved it could ask for an ACP compaction, so applying
	// it keeps that authority rather than inventing a new one.
	s.WakeSession(caller.ID)
	ref, err := s.ref(ctx, s.q, caller)
	return ActionRef{Ref: ref, Message: "The compaction is queued: it runs after this turn settles. Use no other tool to make it run."}, err
}

// compactNow compacts a session outside the turn that asked for it.
func (s *Service) compactNow(ctx context.Context, target sqlc.Session, instructions, requestID string, owner bool) error {
	return s.compactAs(ctx, target.BotID, target.ID, instructions, requestID, owner)
}

// submitAcpCompact sends the compact command of the CLI as the next input of an ACP session. The
// runtime already treats such a prompt as a compaction, so this sends exactly what a user types. A
// CLI that advertises its commands without one is an error: the prompt would reach the model.
func (s *Service) submitAcpCompact(ctx context.Context, target sqlc.Session, options engine.Options, instructions, requestID string) error {
	if !acceptsAcpCompact(s.engine.Catalog.ACPCommands(options.Model.Provider)) {
		return ErrAcpCompact
	}
	if !target.ExecutionID.Valid {
		return ErrNothingToCompact
	}
	content := "/compact"
	if instructions != "" {
		content += " " + instructions
	}
	if requestID == "" {
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		requestID = id.String()
	}
	// The compact input queues like any other input: delivering it here would wait for a turn that the
	// CLI still runs. It arrives as the Web input that the Owner could type, so the CLI treats it as the
	// command it is; compactAs admits only an Owner caller to this path.
	message := Message{ID: compactInputID(requestID), Content: content, WhenBusy: "followUp"}
	_, err := s.enqueue(ctx, target.BotID, target.ChannelKey, "", db.SourceUser, "web", message, true)
	return err
}

// compactInputID keys the ACP compact input of one request, so a replay sends it once.
func compactInputID(requestID string) string {
	return "compact:" + requestID
}

// acceptsAcpCompact reports whether the CLI can take the compact command. An advertised list is
// authoritative. A CLI that advertises no commands leaves the prompt to its adapter, which is how a
// typed /compact already arrives.
func acceptsAcpCompact(commands []engine.ACPCommand) bool {
	if len(commands) == 0 {
		return true
	}
	for _, command := range commands {
		if strings.TrimPrefix(command.Name, "/") == "compact" {
			return true
		}
	}
	return false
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
			// Nothing else wakes this session: the input that would have is what the action waits for.
			s.retrySession(ctx, id)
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
	if ok, err := Writable(ctx, s.q, conv); err != nil {
		return false, err
	} else if !ok {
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
		var args CompactArgs
		if err := json.Unmarshal([]byte(row.Args), &args); err != nil {
			return true, fmt.Errorf("decode the arguments: %w", err)
		}
		// The row exists only because an Owner input saved it, when the ACP path needed that check.
		err := s.compactNow(ctx, conv, strings.TrimSpace(args.Instructions), row.Key, true)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, ErrNothingToCompact), errors.Is(err, ErrNotFound), errors.Is(err, ErrNoModel),
			errors.Is(err, ErrAcpCompact), errors.Is(err, ErrAcpAction):
			return true, err
		default:
			return false, err
		}
	default:
		return true, fmt.Errorf("unknown action %q", row.Action)
	}
}
