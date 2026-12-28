package vault

import (
	"context"
	"errors"
	"strings"

	"github.com/vaayne/dex/internal/db/sqlc"
)

const channelPrefix = "channel:"

// ChannelCredentialName identifies one field of a platform configuration in a Bot workspace.
func ChannelCredentialName(workspace, platform, field string) string {
	return channelPrefix + workspace + "/" + platform + "/" + field
}

// ResolveChannelCredential reads a Vault reference or returns the previous settings format.
func (store *Store) ResolveChannelCredential(ctx context.Context, name, field string) (string, error) {
	if !strings.HasPrefix(field, channelPrefix) {
		return field, nil
	}
	if store == nil || name != field {
		return "", errors.New("saved channel credential is unavailable")
	}
	value, err := store.Credential(ctx, name)
	if err != nil {
		return "", err
	}
	if value == "" {
		return "", errors.New("saved channel credential is missing")
	}
	return value, nil
}

// SaveChannelCredential writes or clears one field in the settings transaction.
func (store *Store) SaveChannelCredential(ctx context.Context, q *sqlc.Queries, name, value string) (string, error) {
	if value == "" {
		return "", DeleteCredentials(ctx, q, name)
	}
	if store == nil {
		return "", errors.New("channel credential store is unavailable")
	}
	if err := store.PutCredential(ctx, q, name, value); err != nil {
		return "", err
	}
	return name, nil
}
