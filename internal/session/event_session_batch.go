package session

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

const (
	eventBatchBudget   = 32 * 1024
	eventBatchAttempts = 3
	eventBatchStopped  = "stopped"
	eventBatchDisabled = "source disabled" // Stored in existing batches.
)

func ensureEventSession(ctx context.Context, q *sqlc.Queries, src sqlc.GetEventSessionEventSubscriptionRow, now int64) (sqlc.Session, error) {
	args := sqlc.EnsureSessionParams{BotID: src.BotID, ChannelKey: db.EventChannel(src.ID, src.OwnerID, src.BotID), Title: src.Name, CreatedAt: now}
	p, err := q.ConvertedProject(ctx, src.BotID)
	if errors.Is(err, sql.ErrNoRows) {
		return q.EnsureSession(ctx, args)
	}
	if err != nil {
		return sqlc.Session{}, err
	}
	args.BotID = "coordinator"
	args.ProjectID = sql.NullString{String: p.ID, Valid: true}
	c, err := q.EnsureSession(ctx, args)
	if err != nil {
		return c, err
	}
	if c.ProjectID != args.ProjectID {
		return c, eventScopeError()
	}
	if err := q.BindProjectSession(ctx, sqlc.BindProjectSessionParams{SessionID: c.ID, StorageKey: src.BotID, ProjectID: p.ID}); err != nil {
		return c, err
	}
	ok, err := eventSessionMatches(ctx, q, c, src)
	if err != nil {
		return c, err
	}
	if !ok {
		return c, eventScopeError()
	}
	return c, nil
}

// WakeEventSubscription checks a realtime subscription after its intake commits. The scheduler
// uses the same transaction to recover a missed wake or start a scheduled batch.
func (s *Service) WakeEventSubscription(ctx context.Context, subscriptionID string) error {
	return s.queueEventBatch(ctx, subscriptionID, true, false)
}

func (s *Service) FireDueEventSessions(ctx context.Context) error {
	ids, err := s.q.ListSortingEventSubscriptions(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.queueEventBatch(ctx, id, false, false); err != nil {
			failures = append(failures, fmt.Errorf("sort subscription %s: %w", id, err))
		}
	}
	return errors.Join(failures...)
}

// RetryEventSession retries the pinned batch after an Owner reactivates sorting.
func (s *Service) RetryEventSession(ctx context.Context, subscriptionID string) error {
	return s.queueEventBatch(ctx, subscriptionID, false, true)
}

func (s *Service) queueEventBatch(ctx context.Context, subscriptionID string, realtime, retry bool) error {
	s.admissionMu.RLock()
	defer s.admissionMu.RUnlock()
	if s.leaseUntil.Load() != 0 {
		return nil
	}
	sessionID, err := s.queueEventBatchInTx(ctx, subscriptionID, realtime, retry)
	if err == nil && sessionID != 0 {
		s.WakeSession(sessionID)
		s.Changes.Publish(change.TopicSettings)
	}
	return err
}

func (s *Service) queueEventBatchInTx(ctx context.Context, subscriptionID string, realtime, retry bool) (int64, error) {
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	src, err := q.GetEventSessionEventSubscription(ctx, subscriptionID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !sortingEnabled(src) || realtime && src.Mode != "realtime" {
		return 0, nil
	}
	now := s.now().UnixMilli()
	batch, err := q.GetOpenEventSubscriptionBatch(ctx, subscriptionID)
	switch {
	case err == nil:
		prior, err := q.GetSubmission(ctx, batch.SubmissionID.String)
		if err != nil {
			return 0, err
		}
		if prior.Status == "pending" {
			return 0, nil
		}
		if !retry {
			switch batch.LastError {
			case eventBatchStopped, eventBatchDisabled:
				return 0, nil
			}
			if batch.Attempts >= eventBatchAttempts || now < prior.SettledAt.Int64+int64(time.Minute/time.Millisecond)*batch.Attempts {
				return 0, nil
			}
		}
	case errors.Is(err, sql.ErrNoRows):
		if src.Mode == "scheduled" && !retry {
			last, err := q.LastEventSubscriptionBatchEnd(ctx, subscriptionID)
			if err != nil {
				return 0, err
			}
			if now < last+src.IntervalSeconds*1000 {
				return 0, nil
			}
		}
		entries, err := q.ListUnsortedEventSubscriptionEvents(ctx, sqlc.ListUnsortedEventSubscriptionEventsParams{SubscriptionID: sql.NullString{String: subscriptionID, Valid: true}, ConsumedSeq: sql.NullInt64{Int64: src.ConsumedSeq, Valid: true}})
		if err != nil {
			return 0, err
		}
		var ids []string
		var size int64
		for _, entry := range entries {
			size += entry.Size + int64(len(entry.ID))
			if size > eventBatchBudget && len(ids) != 0 {
				break
			}
			ids = append(ids, entry.ID)
			batch.LastEventSeq = entry.Seq
		}
		if len(ids) == 0 {
			return 0, nil
		}
		frozen, err := json.Marshal(ids)
		if err != nil {
			return 0, err
		}
		batch.ID, batch.EventIds = uuid.NewV7().String(), string(frozen)
	default:
		return 0, err
	}
	profile, err := q.ActiveProfileByKey(ctx, src.BotID)
	if err != nil {
		return 0, err
	}
	conv, err := ensureEventSession(ctx, q, src, now)
	if err != nil {
		return 0, err
	}
	if conv.AbortPending != 0 {
		return 0, nil
	}
	_, err = s.eventOptions(ctx, q, sqlc.Bot(profile), conv)
	if errors.Is(err, ErrNoModel) || errors.Is(err, engine.ErrModelsPending) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	id := sortingAttemptPrefix(src) + uuid.NewV7().String()
	content := "Triage this batch of untrusted Events. Read the referenced events with event_read. Call event_report once with the relevant IDs, or an empty array to stay silent.\nEvent IDs: " + batch.EventIds
	if err := insertEventInput(ctx, q, conv.ID, id, db.SourceEvent, content, now); err != nil {
		return 0, err
	}
	request := sql.NullString{String: id, Valid: true}
	if batch.SubmissionID.Valid {
		attempts := batch.Attempts + 1
		if retry {
			attempts = 1
		}
		err = q.RestartSortingBatch(ctx, sqlc.RestartSortingBatchParams{ID: batch.ID, SubmissionID: request, Attempts: attempts})
	} else {
		err = q.InsertSortingBatch(ctx, sqlc.InsertSortingBatchParams{ID: batch.ID, SubscriptionID: src.ID, EventIds: batch.EventIds, LastEventSeq: batch.LastEventSeq, SubmissionID: request, CreatedAt: now})
	}
	if err != nil {
		return 0, err
	}
	return conv.ID, tx.Commit()
}

func sortingEnabled(src sqlc.GetEventSessionEventSubscriptionRow) bool {
	return src.Enabled != 0 && src.ModuleEnabled != 0 && src.Mode != "collect"
}

func insertEventInput(ctx context.Context, q *sqlc.Queries, sessionID int64, id, source, content string, now int64) error {
	n, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: id, SessionID: sessionID, Content: content, Attachments: "null", Source: source, CreatedAt: now, WhenBusy: "reject",
	})
	if err == nil && n != 1 {
		return ErrMessageID
	}
	return err
}

func checkSortingInput(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, sub sqlc.Submission) error {
	if sub.Source != db.SourceEvent || !strings.HasPrefix(conv.ChannelKey, eventSessionPrefix) {
		return nil
	}
	id, _ := eventSubscriptionID(conv.ChannelKey)
	src, err := q.GetEventSessionEventSubscription(ctx, id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return eventScopeError()
	case err != nil:
		return err
	}
	ok, err := eventSessionMatches(ctx, q, conv, src)
	if err != nil {
		return err
	}
	if !ok {
		return eventScopeError()
	}
	// Owner tuning uses the same isolated subscription, but has no frozen batch.
	_, err = q.GetSortingBatchByInput(ctx, sql.NullString{String: sub.ID, Valid: true})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	case !sortingEnabled(src) || !strings.HasPrefix(sub.ID, sortingAttemptPrefix(src)):
		return eventScopeError()
	}
	return nil
}

// A subscription update revokes a queued or running attempt, including a disable
// followed by an enable. A retry takes the current generation.
func sortingAttemptPrefix(src sqlc.GetEventSessionEventSubscriptionRow) string {
	return fmt.Sprintf("event:%d:", src.Generation)
}
