package db

import (
	"context"
	"database/sql"

	"github.com/recally-io/dex/internal/db/sqlc"
)

// RequestSessionStop runs in the caller's transaction. The caller decides
// which inputs to withdraw and signals the affected Sessions after commit.
func RequestSessionStop(ctx context.Context, q *sqlc.Queries, id, now int64) error {
	if err := q.RequestExecutionAbort(ctx, id); err != nil {
		return err
	}
	if err := q.DismissQuestions(ctx, sqlc.DismissQuestionsParams{SessionID: id, Now: sql.NullInt64{Int64: now, Valid: true}}); err != nil {
		return err
	}
	if err := q.CancelPendingQuestionOutboxBySession(ctx, id); err != nil {
		return err
	}
	_, err := q.CancelMonitorsBySession(ctx, sqlc.CancelMonitorsBySessionParams{SessionID: id, UpdatedAt: now})
	return err
}
