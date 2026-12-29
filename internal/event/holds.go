package event

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"time"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/task"
)

// ListHeld returns the newest 100 events that wait for the owner.
func (s *Service) ListHeld(ctx context.Context) ([]sqlc.ListHeldEventsRow, error) {
	return s.ListUserHeld(ctx, "owner")
}

func (s *Service) ListUserHeld(ctx context.Context, user string) ([]sqlc.ListHeldEventsRow, error) {
	return s.q.ListHeldEvents(ctx, user)
}

// AttachHeld adds a held event to the timeline of an open Task and links its free objects there. An object linked to another Task keeps its link.
// The owner decision does not resolve a wait or wake a Session, because the event arrived before it.
func (s *Service) AttachHeld(ctx context.Context, eventID, botID, taskID string) error {
	return s.AttachUserHeld(ctx, "owner", eventID, botID, taskID)
}

func (s *Service) AttachUserHeld(ctx context.Context, user, eventID, botID, taskID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	ledger := task.NewLedger(q)
	now := time.Now().UnixMilli()
	// The decision is the first write, so the transaction takes the SQLite writer before it reads.
	if err := decideHold(ctx, q, user, eventID, "attached", now); err != nil {
		return err
	}
	event, err := q.GetEvent(ctx, eventID)
	if err != nil {
		return err
	}
	if s.Account != nil {
		if err := s.checkHeldGrant(ctx, q, event); err != nil {
			return err
		}
		target, err := q.GetUserTask(ctx, sqlc.GetUserTaskParams{ID: taskID, UserID: user})
		if err != nil {
			return err
		}
		if _, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: user, BotID: target.AssigneeBotID}); err != nil {
			return err
		}
	}
	var objects []task.Object
	if err := json.Unmarshal([]byte(event.Objects), &objects); err != nil {
		return err
	}
	if err := ledger.AttachEvent(ctx, botID, taskID, task.EventEntry{
		ID: eventID, Namespace: event.Namespace, Content: cmp.Or(event.Content, event.Summary, event.Title), Objects: objects,
	}, now); err != nil {
		return err
	}
	if err := q.SetEventTask(ctx, sqlc.SetEventTaskParams{TaskID: sql.NullString{String: taskID, Valid: true}, ID: eventID}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.tasks.Notify(ledger)
	return nil
}

// DismissHeld removes a held event from Board. The event stays recorded.
func (s *Service) DismissHeld(ctx context.Context, eventID string) error {
	return s.DismissUserHeld(ctx, "owner", eventID)
}

func (s *Service) DismissUserHeld(ctx context.Context, user, eventID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if err := decideHold(ctx, q, user, eventID, "dismissed", time.Now().UnixMilli()); err != nil {
		return err
	}
	if s.Account != nil {
		event, err := q.GetEvent(ctx, eventID)
		if err != nil {
			return err
		}
		if err := s.checkHeldGrant(ctx, q, event); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	scope := ""
	if s.Account != nil {
		scope = user
	}
	s.Changes.PublishFor(scope, change.TopicBoard)
	return nil
}

func (s *Service) checkHeldGrant(ctx context.Context, q *sqlc.Queries, row sqlc.Event) error {
	// Historical events can predate subscriptions. The hold and destination
	// checks still require the initial account to own both records.
	if row.UserID == "owner" && !row.SubscriptionID.Valid && row.AccountGrant == "" {
		return nil
	}
	subscription, err := q.GetUserEventSubscription(ctx, sqlc.GetUserEventSubscriptionParams{ID: row.SubscriptionID.String, UserID: row.UserID})
	if err != nil {
		return err
	}
	return s.Account.Check(ctx, q, row.UserID, subscription.BotID, row.AccountGrant)
}

func decideHold(ctx context.Context, q *sqlc.Queries, user, eventID, decision string, now int64) error {
	n, err := q.DecideEventHold(ctx, sqlc.DecideEventHoldParams{
		EventID: eventID, UserID: user, Decision: sql.NullString{String: decision, Valid: true}, DecidedAt: sql.NullInt64{Int64: now, Valid: true},
	})
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}
