package event

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"time"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/task"
)

// ListHeld returns the newest 100 events that wait for the owner.
func (s *Service) ListHeld(ctx context.Context) ([]sqlc.ListHeldEventsRow, error) {
	return s.q.ListHeldEvents(ctx)
}

// AttachHeld adds a held event to the timeline of an open Task and links its free objects there,
// so later events of those objects route to the Task. An object linked to another Task keeps its link.
// The owner decision does not resolve a wait or wake a Session, because the event arrived before it.
func (s *Service) AttachHeld(ctx context.Context, eventID, botID, taskID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	ledger := task.NewLedger(q)
	now := time.Now().UnixMilli()
	// The decision is the first write, so the transaction takes the SQLite writer before it reads.
	if err := decideHold(ctx, q, eventID, "attached", now); err != nil {
		return err
	}
	event, err := q.GetEvent(ctx, eventID)
	if err != nil {
		return err
	}
	var objects []Object
	if err := json.Unmarshal([]byte(event.Objects), &objects); err != nil {
		return err
	}
	if err := ledger.AttachEvent(ctx, botID, taskID, task.EventEntry{
		ID: eventID, Namespace: event.Namespace, Content: event.Content, Objects: taskObjects(objects),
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
	if err := decideHold(ctx, s.q, eventID, "dismissed", time.Now().UnixMilli()); err != nil {
		return err
	}
	s.Changes.Publish(change.TopicBoard)
	return nil
}

func decideHold(ctx context.Context, q *sqlc.Queries, eventID, decision string, now int64) error {
	n, err := q.DecideEventHold(ctx, sqlc.DecideEventHoldParams{
		EventID: eventID, Decision: sql.NullString{String: decision, Valid: true}, DecidedAt: sql.NullInt64{Int64: now, Valid: true},
	})
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}
