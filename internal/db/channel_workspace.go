package db

import (
	"context"
	"database/sql"
	"errors"
	"uuid"

	"github.com/vaayne/dex/internal/db/sqlc"
)

type channelWorkspaceKey struct{}

type channelWorkspace struct {
	user, runtime, grant string
	authorize            func(context.Context, *sqlc.Queries) error
}

// WithChannelWorkspace binds the settings request to the current account grant.
func WithChannelWorkspace(ctx context.Context, q *sqlc.Queries, user, runtime string) (context.Context, error) {
	grant, err := q.AccountBotAccess(ctx, sqlc.AccountBotAccessParams{UserID: user, RuntimeID: runtime})
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, channelWorkspaceKey{}, channelWorkspace{user: user, runtime: runtime, grant: grant}), nil
}

// WithChannelApprovalAuthority also checks the authorizing input in the settings transaction.
func WithChannelApprovalAuthority(ctx context.Context, authorize func(context.Context, *sqlc.Queries) error) context.Context {
	scope, _ := ctx.Value(channelWorkspaceKey{}).(channelWorkspace)
	scope.authorize = authorize
	return context.WithValue(ctx, channelWorkspaceKey{}, scope)
}

// ChannelWorkspaceGrant identifies the account grant that started a setup flow.
func ChannelWorkspaceGrant(ctx context.Context) string {
	scope, _ := ctx.Value(channelWorkspaceKey{}).(channelWorkspace)
	return scope.grant
}

// RequireActiveChannel checks the same grant inside a channel settings write.
func RequireActiveChannel(ctx context.Context, q *sqlc.Queries, id string) error {
	scope, ok := ctx.Value(channelWorkspaceKey{}).(channelWorkspace)
	if !ok {
		return RequireBotExists(ctx, q, id)
	}
	if scope.runtime != id {
		return ErrBotMissing
	}
	current, err := q.AccountBotAccess(ctx, sqlc.AccountBotAccessParams{UserID: scope.user, RuntimeID: scope.runtime})
	if errors.Is(err, sql.ErrNoRows) || err == nil && current != scope.grant {
		return ErrBotMissing
	}
	if err != nil {
		return err
	}
	if scope.authorize != nil {
		return scope.authorize(ctx, q)
	}
	return nil
}

// SaveChannelBinding records the authority that installed the transport.
func SaveChannelBinding(ctx context.Context, q *sqlc.Queries, runtime, platform string) error {
	grant := ChannelWorkspaceGrant(ctx)
	if grant == "" {
		return nil
	}
	return q.SaveAccountChannelBinding(ctx, sqlc.SaveAccountChannelBindingParams{
		RuntimeID: runtime, Platform: platform, Generation: uuid.NewV7().String(), BotGrant: grant,
	})
}

// DeleteChannelBinding invalidates the transport as part of removing its settings.
func DeleteChannelBinding(ctx context.Context, q *sqlc.Queries, runtime, platform string) error {
	if ChannelWorkspaceGrant(ctx) == "" {
		return nil
	}
	return q.DeleteAccountChannelBinding(ctx, sqlc.DeleteAccountChannelBindingParams{RuntimeID: runtime, Platform: platform})
}
