package session

import (
	"context"
	"encoding/json/v2"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

// QueueAccountDream pins a hidden consolidation input to its Bot owner's workspace.
func (s *Service) QueueAccountDream(ctx context.Context, botID, id, content string, pin func(context.Context, *sqlc.Queries, sqlc.Session) (AccountWebGrant, error)) error {
	s.admissionMu.RLock()
	defer s.admissionMu.RUnlock()
	if s.leaseUntil.Load() != 0 {
		return engine.ErrMaintenance
	}
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	bot, err := q.GetBot(ctx, botID)
	if err != nil {
		return err
	}
	now := s.now().UnixMilli()
	conv, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{
		UserID: bot.OwnerID, BotID: botID, ChannelKey: sessionPrefix + id, CreatedAt: now,
	})
	if err != nil {
		return err
	}
	pinned, err := pin(ctx, q, conv)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(pinned)
	if err != nil {
		return err
	}
	n, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: id, SessionID: conv.ID, Content: content, Attachments: "null", Source: db.SourceDream,
		Origin: "dream", WhenBusy: "reject", CreatedAt: now,
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrMessageID
	}
	if err := q.SaveAccountWebInput(ctx, sqlc.SaveAccountWebInputParams{SubmissionID: id, RequestID: id, Grant: string(encoded)}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.signal(conv.ID)
	s.Wake()
	return nil
}
