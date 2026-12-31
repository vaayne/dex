package pairing

import (
	"context"
	"errors"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// ErrNotPaired means the account and peer have no current binding.
var ErrNotPaired = errors.New("channel is not paired")

// RequirePairedChannel checks that the account and peer have a current binding.
func RequirePairedChannel(ctx context.Context, q *sqlc.Queries, channelID, peer, accountID string) error {
	paired, err := q.ChannelPaired(ctx, sqlc.ChannelPairedParams{ChannelID: channelID, Peer: peer, AccountID: accountID})
	if err == nil && !paired {
		return ErrNotPaired
	}
	return err
}
