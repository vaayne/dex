package node

import (
	"context"

	"github.com/vaayne/dex/internal/durable/storage/sqlite"
)

type SqliteStorageOptions = sqlite.Options

func OpenNodeSqliteStorage(ctx context.Context, path string, options SqliteStorageOptions) (*sqlite.Storage, error) {
	return sqlite.Open(ctx, path, options)
}
