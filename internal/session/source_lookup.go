package session

import (
	"context"
	"database/sql"
	"errors"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// SourceReceipt describes stored business input, including input awaiting native admission.
// Staged means a channel adapter owns uploads outside the business input.
type SourceReceipt struct {
	ID        string
	SessionID int64
	Pending   bool // A pending input for typing status.
	Staged    bool
}

// StagedSource describes an adapter's receipt. A stage can own uploads without
// confirming receipt of the source. A committed input can own several sources.
type StagedSource struct {
	BotID        string
	SubmissionID string // Set when a business submission owns this source.
	Received     bool
	OwnsUploads  bool
}

// SubmissionSourceIn finds the receipt owned by a user.
// An empty ID means no receipt exists. A staged source does not count here.
func SubmissionSourceIn(ctx context.Context, q *sqlc.Queries, userID, source string) (string, error) {
	id, err := q.GetSubmissionBySource(ctx, sqlc.GetSubmissionBySourceParams{UserID: userID, SourceKey: sql.NullString{String: source, Valid: true}})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// ReceivedSource reports whether this Bot's user has a receipt for the platform source.
// A credential can move between Bots of the same user and keep its receipts.
func (s *Service) ReceivedSource(ctx context.Context, botID, source string) (bool, error) {
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return false, err
	}
	id, err := SubmissionSourceIn(ctx, s.q, bot.OwnerID, source)
	if err != nil || id != "" || s.lookupStagedSourceIn == nil {
		return id != "", err
	}
	staged, err := s.lookupStagedSourceIn(ctx, s.q, bot.OwnerID, source, false)
	return staged.Received, err
}

// LookupSource finds stored input for a bot. It rejects another bot's source.
func (s *Service) LookupSource(ctx context.Context, botID, source string) (SourceReceipt, error) {
	bot, err := s.q.GetBot(ctx, botID)
	if errors.Is(err, sql.ErrNoRows) {
		return SourceReceipt{}, ErrNotFound
	}
	if err != nil {
		return SourceReceipt{}, err
	}
	id, err := SubmissionSourceIn(ctx, s.q, bot.OwnerID, source)
	if err != nil {
		return SourceReceipt{}, err
	}
	if id == "" {
		if s.lookupStagedSourceIn == nil {
			return SourceReceipt{}, nil
		}
		staged, err := s.lookupStagedSourceIn(ctx, s.q, bot.OwnerID, source, true)
		if err != nil {
			return SourceReceipt{}, err
		}
		if staged.BotID != "" && staged.BotID != botID {
			return SourceReceipt{}, ErrNotFound
		}
		if staged.SubmissionID == "" {
			return SourceReceipt{Staged: staged.OwnsUploads}, nil
		}
		id = staged.SubmissionID
	}
	sub, err := s.q.GetSubmission(ctx, id)
	if err != nil {
		return SourceReceipt{}, err
	}
	if _, err := botSession(ctx, s.q, botID, sub.SessionID); err != nil {
		return SourceReceipt{}, err
	}
	return SourceReceipt{ID: id, SessionID: sub.SessionID, Pending: sub.Status == "pending" && sub.ChannelRevoked == 0}, nil
}
