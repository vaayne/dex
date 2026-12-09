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

// acceptsInput is the one rule for user input, project and model changes. Main and top-level Web sessions
// always accept it, and so does a child session: a person may write to it while it runs.
func acceptsInput(key string, parent sql.NullInt64) bool {
	return parent.Valid || Writable(key)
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
	return toolCallerIn(ctx, s.q, r)
}

func toolCallerIn(ctx context.Context, q *sqlc.Queries, r engine.TaskContext) (sqlc.Session, error) {
	conv, _, err := toolSource(ctx, q, r)
	return conv, err
}

func toolSource(ctx context.Context, q *sqlc.Queries, r engine.TaskContext) (sqlc.Session, sqlc.Submission, error) {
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
	if err := db.RequireActive(ctx, q, r.BotID); err != nil {
		return sqlc.Session{}, sqlc.Submission{}, err
	}
	conv, source, err := toolSource(ctx, q, r)
	if err == nil && source.Status != "pending" {
		err = fmt.Errorf("%w: the source run is no longer active", errSessionInvalid)
	}
	return conv, source, err
}

// maxSessionDepth is the deepest child level. A child at this level cannot create children, which
// stops runaway delegation. Main and top-level Sessions are level 0.
const maxSessionDepth = 3

// sessionParent returns the conversation of a caller that may manage child sessions. A dream
// cannot, whatever tools it has. A child can, unless it is at maxSessionDepth.
func (s *Service) sessionParent(ctx context.Context, r engine.TaskContext) (sqlc.Session, error) {
	conv, err := s.toolCaller(ctx, r)
	if err != nil {
		return conv, err
	}
	if strings.HasPrefix(conv.ChannelKey, dream.Channel) {
		return conv, fmt.Errorf("%w: a dream does not manage child sessions", errSessionInvalid)
	}
	if _, depth, err := sessionRoot(ctx, s.q, conv); err != nil {
		return conv, err
	} else if depth >= maxSessionDepth {
		return conv, fmt.Errorf("%w: a child session at level %d cannot create or manage child sessions", errSessionInvalid, maxSessionDepth)
	}
	return conv, nil
}

// sessionRoot returns the conversation without a parent above conv, and the level of conv.
func sessionRoot(ctx context.Context, q *sqlc.Queries, conv sqlc.Session) (sqlc.Session, int, error) {
	depth := 0
	for conv.ParentID.Valid {
		var err error
		if conv, err = q.GetSession(ctx, conv.ParentID.Int64); err != nil {
			return conv, depth, err
		}
		depth++
	}
	return conv, depth, nil
}
