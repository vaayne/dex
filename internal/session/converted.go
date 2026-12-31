package session

import (
	"context"
	"database/sql"
	"errors"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

// Converted Sessions keep a private profile even when the Project executes
// under the shared Coordinator.
func executionProfile(ctx context.Context, q *sqlc.Queries, c sqlc.Session, bot sqlc.Bot) (sqlc.Bot, error) {
	if c.BotID != "coordinator" || !c.ProjectID.Valid {
		return bot, nil
	}
	binding, err := q.SessionStorage(ctx, c.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return bot, nil
	}
	if err != nil {
		return sqlc.Bot{}, err
	}
	profile, err := q.GetExecutionProfile(ctx, binding.StorageKey)
	return sqlc.Bot(profile), err
}

func eventSessionMatches(ctx context.Context, q *sqlc.Queries, c sqlc.Session, src sqlc.GetEventSessionEventSubscriptionRow) (bool, error) {
	if c.ChannelKey != db.EventChannel(src.ID, src.OwnerID, src.BotID) {
		return false, nil
	}
	if !c.ProjectID.Valid {
		return c.BotID == src.BotID, nil
	}
	b, err := q.SessionStorage(ctx, c.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	p, err := q.ConvertedProject(ctx, b.StorageKey)
	return err == nil && p.ID == b.ProjectID && b.StorageKey == src.BotID, err
}

func reportMain(ctx context.Context, q *sqlc.Queries, target string, now int64) (sqlc.Session, error) {
	p, err := q.ConvertedProject(ctx, target)
	if errors.Is(err, sql.ErrNoRows) {
		bot, err := q.GetBot(ctx, target)
		if err != nil {
			return sqlc.Session{}, err
		}
		return q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: target, ChannelKey: MainKey, Title: bot.Name, CreatedAt: now})
	}
	if err != nil {
		return sqlc.Session{}, err
	}
	main, err := botSession(ctx, q, "coordinator", p.MainSessionID)
	if err != nil {
		return main, err
	}
	binding, err := q.SessionStorage(ctx, main.ID)
	if err != nil {
		return main, err
	}
	if binding.StorageKey != target || binding.ProjectID != p.ID {
		return main, errProjectExecution
	}
	return main, nil
}

// UploadStorage resolves an Owner request through the Session. No caller
// can select a converted storage key using a path parameter.
func (s *Service) UploadStorage(ctx context.Context, id string, sessionID int64) (string, error) {
	c, err := botSession(ctx, s.q, id, sessionID)
	if err != nil {
		return "", err
	}
	if id != "coordinator" || !c.ProjectID.Valid {
		return id, nil
	}
	b, err := s.q.SessionStorage(ctx, c.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return id, nil
	}
	return b.StorageKey, err
}

// A converted channel belongs only to the Project that took over the Main.
// A binding in another Project never inherits a notification destination.
func channelProfile(ctx context.Context, q *sqlc.Queries, c sqlc.Session) (string, error) {
	if c.BotID != "coordinator" || !c.ProjectID.Valid {
		return c.BotID, nil
	}
	b, err := q.SessionStorage(ctx, c.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	p, err := q.ConvertedProject(ctx, b.StorageKey)
	if err != nil {
		return "", err
	}
	if p.ID != c.ProjectID.String {
		return "", nil
	}
	return b.StorageKey, nil
}

func eventParent(main, child sqlc.Session) bool {
	return (main.ChannelKey == MainKey || isProjectMain(main)) && main.BotID == child.BotID && main.ProjectID == child.ProjectID && child.ParentID.Valid && child.ParentID.Int64 == main.ID
}
