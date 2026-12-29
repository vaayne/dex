package account

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"

	"github.com/vaayne/dex/internal/db/sqlc"
)

func CheckEventGrant(ctx context.Context, q *sqlc.Queries, user, bot, grant string) error {
	var auth chatAuthorization
	if err := json.Unmarshal([]byte(grant), &auth); err != nil {
		return ErrDenied
	}
	runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: user, BotID: bot})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	if auth.CLI != nil {
		return authorizeChatModel(ctx, q, user, runtime, auth.CLI.Model, grant)
	}
	if err := authorizeChatModel(ctx, q, user, runtime, auth.Primary.Model, grant); err != nil {
		return err
	}
	if auth.Fallback.Version != "" {
		return authorizeChatModel(ctx, q, user, runtime, auth.Fallback.Model, grant)
	}
	return nil
}
