// Package event records Source events and matches trusted Monitors.
package event

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/task"
)

// ErrInvalid means the Event or batch did not pass validation.
var ErrInvalid = errors.New("invalid event")

// Object identifies one upstream object inside a source namespace.
type Object struct {
	Type string `json:"type"`
	Key  string `json:"key"`
}

// ArtifactReference identifies an immutable version published by the Source's Plugin.
type ArtifactReference struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
	Title   string `json:"title"`
}

const MaxArtifactReferences = 8

// Event is one change normalized by a Source adapter. OccurredAt is in Unix milliseconds.
type Event struct {
	SourceID, BotID                string
	ReceiptKey, ChangeKey, Type    string
	Objects                        []Object
	Artifacts                      []ArtifactReference
	Revision, Title, URL, Summary  string
	AuthorLogin, AuthorAssociation string
	OccurredAt                     int64
	// TrustedMonitor is set by the host after it verifies the upstream event.
	TrustedMonitor bool
}

// Receipt identifies the committed Event.
type Receipt struct {
	EventID   string
	Duplicate bool
}

// Service owns intake and holds in the control database.
type Service struct {
	db    *sql.DB
	q     *sqlc.Queries
	tasks *task.Service

	Changes  *change.Broker                // Set before use.
	OnSource func(context.Context, string) // Runs after commit. A scheduled scan recovers missed wakes.
}

func New(conn *sql.DB, tasks *task.Service) *Service {
	return &Service{db: conn, q: sqlc.New(conn), tasks: tasks}
}

// Accept commits one Event. A successful return is safe to acknowledge.
func (s *Service) Accept(ctx context.Context, event Event) (Receipt, error) {
	receipts, err := s.AcceptBatch(ctx, []Event{event}, nil)
	if err != nil {
		return Receipt{}, err
	}
	return receipts[0], nil
}

const maxBatchSize = 100

// AcceptBatch validates up to 100 Events before any write and returns receipts in input order.
// If save is set, it runs inside the same transaction, even when all Events are
// duplicates or the batch is empty. Save may write caller state through q; it must not use q
// after it returns or make external changes. Any error aborts the batch.
func (s *Service) AcceptBatch(ctx context.Context, events []Event, save func(context.Context, *sqlc.Queries) error) ([]Receipt, error) {
	if len(events) > maxBatchSize {
		return nil, fmt.Errorf("%w: batch limit is %d events", ErrInvalid, maxBatchSize)
	}
	objects := make([]string, len(events))
	for i, event := range events {
		refs, err := prepare(event)
		if err != nil {
			return nil, fmt.Errorf("event[%d]: %w", i, err)
		}
		objects[i] = refs
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	receipts := make([]Receipt, len(events))
	for i, event := range events {
		receipt, err := accept(ctx, q, event, objects[i])
		if err != nil {
			return nil, fmt.Errorf("event[%d]: %w", i, err)
		}
		receipts[i] = receipt
	}
	if save != nil {
		if err := save(ctx, q); err != nil {
			return nil, fmt.Errorf("save caller state: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if s.OnSource != nil {
		seen := make(map[string]bool)
		for i, item := range events {
			id := item.SourceID
			if !receipts[i].Duplicate && !seen[id] {
				seen[id] = true
				s.OnSource(ctx, id)
			}
		}
	}
	return receipts, nil
}

func prepare(event Event) (string, error) {
	if !validKey(event.SourceID) || !validKey(event.BotID) || !validKey(event.ReceiptKey) ||
		!validKey(event.Type) || !validKey(event.ChangeKey) || event.OccurredAt <= 0 ||
		len(event.Objects) > 16 || len(event.Artifacts) > MaxArtifactReferences || len(event.Revision) > 512 ||
		!validText(event.Title, 200) || !validText(event.Summary, 2000) ||
		!validText(event.AuthorLogin, 128) || !validText(event.AuthorAssociation, 128) ||
		event.TrustedMonitor && (event.Revision == "" || len(event.Objects) == 0) {
		return "", ErrInvalid
	}
	if event.URL != "" {
		u, err := url.Parse(event.URL)
		if len(event.URL) > 2048 || err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
			return "", ErrInvalid
		}
	}
	for _, object := range event.Objects {
		if !validKey(object.Type) || !validKey(object.Key) {
			return "", ErrInvalid
		}
	}
	refs, err := json.Marshal(event.Objects)
	return string(refs), err
}

func validKey(value string) bool {
	return value != "" && len(value) <= 512 && utf8.ValidString(value) && strings.TrimSpace(value) == value
}

func validText(value string, limit int) bool {
	return utf8.ValidString(value) && utf8.RuneCountInString(value) <= limit
}

func accept(ctx context.Context, q *sqlc.Queries, event Event, refs string) (Receipt, error) {
	namespace := "source:" + event.SourceID
	id := uuid.NewV7().String()
	// Claim the receipt first to acquire the SQLite writer before checking the change key.
	n, err := q.ClaimEventReceipt(ctx, sqlc.ClaimEventReceiptParams{Namespace: namespace, ReceiptKey: event.ReceiptKey, EventID: id})
	if err != nil {
		return Receipt{}, err
	}
	if n == 0 {
		saved, err := q.GetEventByReceipt(ctx, sqlc.GetEventByReceiptParams{Namespace: namespace, ReceiptKey: event.ReceiptKey})
		return Receipt{EventID: saved.ID, Duplicate: true}, err
	}
	change := sql.NullString{String: event.ChangeKey, Valid: true}
	saved, err := q.GetEventByChange(ctx, sqlc.GetEventByChangeParams{Namespace: namespace, ChangeKey: change})
	if err == nil {
		err := q.SetEventReceiptTarget(ctx, sqlc.SetEventReceiptTargetParams{EventID: saved.ID, Namespace: namespace, ReceiptKey: event.ReceiptKey})
		return Receipt{EventID: saved.ID, Duplicate: true}, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Receipt{}, err
	}
	artifacts := "[]"
	if len(event.Artifacts) != 0 {
		data, err := json.Marshal(event.Artifacts)
		if err != nil {
			return Receipt{}, err
		}
		artifacts = string(data)
	}
	now := time.Now().UnixMilli()
	if _, err := q.StoreEvent(ctx, sqlc.StoreEventParams{
		ID: id, Namespace: namespace, ChangeKey: change, EventType: event.Type, Objects: refs,
		Revision: event.Revision, Summary: event.Summary, SourceUrl: event.URL, OccurredAt: event.OccurredAt, ReceivedAt: now,
		AuthorLogin: event.AuthorLogin, AuthorAssociation: event.AuthorAssociation, Artifacts: artifacts,
		SourceID: sql.NullString{String: event.SourceID, Valid: true}, Title: event.Title,
		TrustedBotID: sql.NullString{String: event.BotID, Valid: event.TrustedMonitor},
	}); err != nil {
		return Receipt{}, err
	}
	if event.TrustedMonitor {
		if err := q.MatchSourceMonitors(ctx, sqlc.MatchSourceMonitorsParams{BotID: event.BotID, Now: now}); err != nil {
			return Receipt{}, err
		}
	}
	return Receipt{EventID: id}, nil
}

// ClearExpiredBodies clears display fields of unreferenced Source events after 30 days.
func (s *Service) ClearExpiredBodies(ctx context.Context, now time.Time) (int64, error) {
	return s.q.ClearExpiredEventBodies(ctx, now.Add(-30*24*time.Hour).UnixMilli())
}
