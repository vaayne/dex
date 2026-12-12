// Package dbtest provides real control transaction fixtures for integration tests.
package dbtest

import (
	"context"
	"database/sql"
	"time"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
)

// DeleteBot commits the control transaction without runtime actions to reproduce a late writer or
// a crash immediately after commit. Only call it on a temporary test workspace.
func DeleteBot(ctx context.Context, conn *sql.DB, id string) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := DeleteBotIn(ctx, tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

func DeleteBotIn(ctx context.Context, tx *sql.Tx, id string) error {
	if err := sqlc.New(tx).LockBotWriter(ctx); err != nil {
		return err
	}
	_, err := db.DeleteBotData(ctx, tx, db.DeleteBotOptions{BotID: id, Now: time.Now(), RecordPendingCleanup: true})
	return err
}
