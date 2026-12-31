package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

var errSessionInvalid = errors.New("invalid session request")
var errProjectExecution = fmt.Errorf("%w: project execution is unavailable", ErrRejected)

// botSession is the control row for an operation, not a UI projection. Use the
// writer's queries when ownership and the operation must share a snapshot.
func botSession(ctx context.Context, q *sqlc.Queries, botID string, id int64) (sqlc.Session, error) {
	conv, err := q.GetBotSession(ctx, sqlc.GetBotSessionParams{BotID: botID, SessionID: id})
	if conv.ProjectID.Valid {
		_, err = projectContext(ctx, q, conv)
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return conv, err
}

func (s *Service) nonDreamSession(ctx context.Context, botID string, id int64) (sqlc.Session, error) {
	conv, err := botSession(ctx, s.q, botID, id)
	if err != nil {
		return conv, err
	}
	if dreaming, err := InDream(ctx, s.q, conv); err != nil || dreaming {
		return conv, cmp.Or(err, ErrNotFound)
	}
	return conv, nil
}

// Acquire SQLite's writer before reading, so that the checks and the writes of one operation
// cannot interleave with another writer.
func (s *Service) writeTransaction(ctx context.Context) (*sql.Tx, *sqlc.Queries, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE sessions SET id = id WHERE 0"); err != nil {
		return nil, nil, errors.Join(err, tx.Rollback())
	}
	return tx, s.q.WithTx(tx), nil
}

// ToolSource binds a native or CLI invocation to its initiating receipt. A committed
// tool operation may replay after settlement. CheckToolWrite gates new work only.
func ToolSource(ctx context.Context, q *sqlc.Queries, r engine.TaskContext) (sqlc.Session, sqlc.Submission, error) {
	conv, err := q.GetSessionByExecution(ctx, sqlc.GetSessionByExecutionParams{BotID: r.BotID, ExecutionID: sql.NullInt64{Int64: r.ConversationID, Valid: true}})
	if err != nil {
		return conv, sqlc.Submission{}, err
	}
	source, err := q.GetSubmission(ctx, r.SourceRequestID)
	if err == nil && source.SessionID != conv.ID {
		err = errSessionInvalid
	}
	return conv, source, err
}

func liveToolSource(ctx context.Context, q *sqlc.Queries, r engine.TaskContext) (sqlc.Session, sqlc.Submission, error) {
	conv, source, err := ToolSource(ctx, q, r)
	if err == nil {
		err = CheckToolWrite(ctx, q, conv, source)
	}
	return conv, source, err
}

func liveWorkSource(ctx context.Context, q *sqlc.Queries, r engine.TaskContext) (sqlc.Session, sqlc.Submission, error) {
	conv, source, err := ToolSource(ctx, q, r)
	if err == nil {
		err = CheckWorkWrite(ctx, q, conv, source)
	}
	return conv, source, err
}

// CheckToolWrite checks the pair read by ToolSource in the caller's transaction.
// The caller still owns its operation-specific policy (e.g. Owner or Task ACL).
func CheckToolWrite(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, source sqlc.Submission) error {
	if conv.ProjectID.Valid {
		return errProjectExecution
	}
	return CheckWorkWrite(ctx, q, conv, source)
}

// CheckWorkWrite validates live work in the current Session, including its Project.
func CheckWorkWrite(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, source sqlc.Submission) error {
	if _, err := projectContext(ctx, q, conv); err != nil {
		return err
	}
	if isolatedEventSession(conv.ChannelKey) {
		return eventScopeError()
	}
	return checkLiveToolInput(ctx, q, conv, source)
}

// checkLiveToolInput checks the receipt shared by regular and scoped Event tools.
func checkLiveToolInput(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, source sqlc.Submission) error {
	if source.SessionID != conv.ID || source.Status != "pending" || source.StopRequested != 0 {
		return fmt.Errorf("%w: the source run is no longer active", errSessionInvalid)
	}
	if source.ChannelRevoked != 0 {
		return ErrChannelUnauthorized
	}
	if source.Source == db.SourceUser && isChannelOrigin(source.Origin) {
		var actor ChannelContext
		if err := json.Unmarshal([]byte(source.ChannelContext), &actor); err != nil {
			return err
		}
		if actor.BindingVersion != 0 {
			if actor.TargetID != 0 && actor.TargetID != conv.ID {
				return ErrChannelUnauthorized
			}
			if err := actor.CheckDelivery(ctx, q, actor.OwnerID, source.Origin); err != nil {
				return err
			}
		}
	}
	if err := db.RequireBotExists(ctx, q, conv.BotID); err != nil {
		return err
	}
	return checkRunScope(ctx, q, conv, source)
}

// A stopped delivery may still have a pending submission. Use the caller's
// transaction so Stop cannot race the write that starts more work.
// User input is never blocked by Task scope; Stop is checked via StopRequested
// and task_* tools enforce ActiveTaskInput independently.
func checkRunScope(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, source sqlc.Submission) error {
	if source.Source == db.SourceUser {
		return nil
	}
	if scoped, err := deliveryScope(ctx, q, conv, source.ID); err != nil || !scoped {
		return err
	}
	if _, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: source.ID, SessionID: conv.ID}); err != nil {
		return errors.Join(ErrTaskConflict, err)
	}
	return nil
}

// sessionParent returns the caller that owns its direct child sessions. Dreams cannot delegate.
func (s *Service) sessionParent(ctx context.Context, r engine.TaskContext) (sqlc.Session, error) {
	conv, source, err := ToolSource(ctx, s.q, r)
	if err != nil {
		return conv, err
	}
	return conv, s.checkSessionParent(ctx, conv, source, r)
}

func (s *Service) checkSessionParent(ctx context.Context, conv sqlc.Session, source sqlc.Submission, r engine.TaskContext) error {
	if isolatedEventSession(conv.ChannelKey) || eventInputOrigin(conv, source) == EventReportOrigin {
		return eventScopeError()
	}
	if !strings.HasPrefix(r.Key, r.BotID+"/") {
		return fmt.Errorf("%w: a durable tool key is required", errSessionInvalid)
	}
	if dreaming, err := InDream(ctx, s.q, conv); err != nil || dreaming {
		return cmp.Or(err, fmt.Errorf("%w: dream sessions cannot manage child sessions", errSessionInvalid))
	}
	return nil
}
