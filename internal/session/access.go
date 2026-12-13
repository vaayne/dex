package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/dream"
	"github.com/recally-io/dex/internal/engine"
)

var (
	ErrSessionNotFound = errors.New("session not found")
	errSessionInvalid  = errors.New("invalid session request")
)

// botSession is the control row for an operation, not a UI projection. Use the
// writer's queries when ownership and the operation must share a snapshot.
func botSession(ctx context.Context, q *sqlc.Queries, botID string, id int64) (sqlc.Session, error) {
	conv, err := q.GetBotSession(ctx, sqlc.GetBotSessionParams{BotID: botID, SessionID: id})
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return conv, err
}

func (s *Service) writableSession(ctx context.Context, botID string, id int64) (sqlc.Session, error) {
	conv, err := botSession(ctx, s.q, botID, id)
	if err == nil && !Writable(conv.ChannelKey) {
		err = ErrNotFound
	}
	return conv, err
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

// toolCaller validates the execution owner of a tool call and returns its conversation.
func (s *Service) toolCaller(ctx context.Context, r engine.TaskContext) (sqlc.Session, error) {
	conv, _, err := ToolSource(ctx, s.q, r)
	return conv, err
}

// ToolSource binds a native or ACP invocation to its initiating receipt. A committed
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

// liveSource returns the input that started the caller's run while it is still active.
func liveSource(ctx context.Context, q *sqlc.Queries, r engine.TaskContext) (sqlc.Submission, error) {
	_, source, err := liveToolSource(ctx, q, r)
	return source, err
}

func liveToolSource(ctx context.Context, q *sqlc.Queries, r engine.TaskContext) (sqlc.Session, sqlc.Submission, error) {
	conv, source, err := ToolSource(ctx, q, r)
	if err == nil {
		err = CheckToolWrite(ctx, q, conv, source)
	}
	return conv, source, err
}

// CheckToolWrite checks the pair read by ToolSource in the caller's transaction.
// The caller still owns its operation-specific policy (e.g. Owner or Task ACL).
func CheckToolWrite(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, source sqlc.Submission) error {
	if source.SessionID != conv.ID || source.Status != "pending" || source.StopRequested != 0 {
		return fmt.Errorf("%w: the source run is no longer active", errSessionInvalid)
	}
	if source.ChannelRevoked != 0 {
		return ErrChannelUnauthorized
	}
	if err := db.RequireBotExists(ctx, q, conv.BotID); err != nil {
		return err
	}
	return checkRunScope(ctx, q, conv, source.ID)
}

// A stopped delivery may still have a pending submission. Use the caller's
// transaction so Stop cannot race the write that starts more work.
func checkRunScope(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, id string) error {
	if !hasDeliveryScope(conv) {
		return nil
	}
	if _, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: id, SessionID: conv.ID}); err != nil {
		return errors.Join(ErrTaskConflict, err)
	}
	return nil
}

// sessionParent returns the caller that owns its direct child sessions. Dreams cannot delegate.
func (s *Service) sessionParent(ctx context.Context, r engine.TaskContext) (sqlc.Session, error) {
	conv, err := s.toolCaller(ctx, r)
	if err != nil {
		return conv, err
	}
	if !strings.HasPrefix(r.Key, r.BotID+"/") {
		return conv, fmt.Errorf("%w: a durable tool key is required", errSessionInvalid)
	}
	if strings.HasPrefix(conv.ChannelKey, dream.Channel) {
		return conv, fmt.Errorf("%w: dream sessions cannot manage child sessions", errSessionInvalid)
	}
	return conv, nil
}
