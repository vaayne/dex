package event

import (
	"context"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// AccountAuthorization binds intake, sorting and held decisions to the original grants.
type AccountAuthorization struct {
	Pin    func(context.Context, *sqlc.Queries, string, string) (string, error)
	Check  func(context.Context, *sqlc.Queries, string, string, string) error
	Denied error
}
