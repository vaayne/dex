package policy

import (
	"context"
	"database/sql"
	"errors"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/session"
)

// LookupStagedSourceIn separates durable member receipts from speech claims.
// A speech claim can own a file before its update is safe to acknowledge.
func LookupStagedSourceIn(ctx context.Context, q *sqlc.Queries, source string, includeUnreceived bool) (session.StagedSource, error) {
	member, err := q.GetTelegramAlbumMember(ctx, source)
	if err == nil {
		staged := session.StagedSource{ChannelID: member.ChannelID, Received: true, OwnsUploads: true}
		// The batch receipt owns the file as soon as it commits, even if Finish has not run.
		if includeUnreceived && member.BatchSource != "" {
			staged.SubmissionID, err = session.SubmissionSourceIn(ctx, q, member.BatchSource)
		}
		return staged, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return session.StagedSource{}, err
	}
	if !includeUnreceived {
		return session.StagedSource{}, nil
	}
	effect, err := q.GetTelegramEffect(ctx, "stt:"+source)
	if errors.Is(err, sql.ErrNoRows) {
		return session.StagedSource{}, nil
	}
	if err != nil {
		return session.StagedSource{}, err
	}
	return session.StagedSource{ChannelID: effect.ChannelID, OwnsUploads: effect.InputJson != "{}"}, nil
}

// CheckInputIn checks that staged input is still valid while Session holds the writer.
func CheckInputIn(ctx context.Context, q *sqlc.Queries, channelID, peer string, input session.Message) error {
	if input.SpeechSource != "" {
		effect, err := q.GetTelegramEffect(ctx, input.SpeechSource)
		if err != nil {
			return err
		}
		if effect.ChannelID != channelID || effect.State == "discarded" {
			return errors.New("speech input discarded before admission")
		}
	}
	if input.AlbumSource != "" {
		sealed, err := q.IsTelegramAlbumSealed(ctx, sqlc.IsTelegramAlbumSealedParams{
			ChannelID: channelID, BatchSource: input.AlbumSource, Peer: peer,
			AccountID: input.ChannelContext.AccountID, SenderID: input.ChannelContext.SenderID,
		})
		if err != nil {
			return err
		}
		if !sealed {
			return errors.New("album was discarded before admission")
		}
	}
	return nil
}

// DiscardStagedIn revokes staged Main input in the same transaction as Stop or Clear.
func DiscardStagedIn(ctx context.Context, q *sqlc.Queries, botID string) error {
	rows, err := q.ListBotChannels(ctx, botID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Platform != "telegram" {
			continue
		}
		if err := q.DiscardTelegramInputEffects(ctx, row.ID); err != nil {
			return err
		}
		if err := q.DiscardPrivateTelegramAlbums(ctx, row.ID); err != nil {
			return err
		}
	}
	return nil
}
