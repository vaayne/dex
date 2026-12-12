// Package event records external facts and routes them in the same transaction.
package event

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/task"
)

// ErrInvalid means the Event or batch did not pass validation.
var ErrInvalid = errors.New("invalid event")

// Object identifies one upstream object inside a source namespace.
type Object struct {
	Type string `json:"type"`
	Key  string `json:"key"`
}

// Event is one change normalized by a source adapter. Times are Unix milliseconds.
type Event struct {
	Namespace, ReceiptKey, ChangeKey, Type string
	Objects                                []Object
	Revision, Content, SourceURL           string
	AuthorLogin, AuthorAssociation         string
	OccurredAt                             int64
	// HeadObservedAt proves Revision is the current head of the single object.
	// It is the upstream snapshot time, not the time a check or review completed.
	HeadObservedAt int64
	// TaskBotID and Title request a Task for an unmatched Event with one object.
	TaskBotID, Title        string
	CreateTask, ResolveWait bool
	// Holds request an Owner decision. They never create a Task or resolve a wait.
	HoldUnmatched, HoldConflicts bool
}

// Receipt identifies the committed Event and its routing result.
type Receipt struct {
	EventID, TaskID, Disposition string
	Duplicate                    bool
	ResolvedWaits                int64
	// Alerted is true when the Event added a Task wake to Main.
	Alerted bool
	// Held is true when the Event waits for the Owner on Board.
	Held bool
}

// Service owns intake and holds in the control database.
type Service struct {
	db    *sql.DB
	q     *sqlc.Queries
	tasks *task.Service

	Changes *change.Broker // Set before use.
}

func New(conn *sql.DB, tasks *task.Service) *Service {
	return &Service{db: conn, q: sqlc.New(conn), tasks: tasks}
}

// Accept commits one Event and its routing result. A successful return is safe to acknowledge.
func (s *Service) Accept(ctx context.Context, event Event) (Receipt, error) {
	receipts, err := s.AcceptBatch(ctx, []Event{event}, nil)
	if err != nil {
		return Receipt{}, err
	}
	return receipts[0], nil
}

const maxBatchSize = 100

// AcceptBatch validates up to 100 Events before any write and returns receipts in input order.
// If save is set, it runs after routing, inside the same transaction, even when all Events are
// duplicates or the batch is empty. Save may write caller state through q; it must not use q
// after it returns or make external changes. Any error aborts the batch. Task notifications follow commit.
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
	ledger := task.NewLedger(q)
	receipts := make([]Receipt, len(events))
	for i, event := range events {
		receipt, err := accept(ctx, q, ledger, event, objects[i])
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
	s.tasks.Notify(ledger)
	for _, receipt := range receipts {
		if receipt.Held {
			s.Changes.Publish(change.TopicBoard)
			break
		}
	}
	return receipts, nil
}

func prepare(event Event) (string, error) {
	if !validKey(event.Namespace) || !validKey(event.ReceiptKey) || !validKey(event.Type) ||
		event.ChangeKey != "" && !validKey(event.ChangeKey) || event.OccurredAt <= 0 ||
		len(event.Objects) > 16 || len(event.Revision) > 512 || len(event.SourceURL) > 4096 ||
		utf8.RuneCountInString(event.Content) > 32000 {
		return "", ErrInvalid
	}
	if event.HeadObservedAt != 0 && (event.HeadObservedAt < 0 || !event.ResolveWait || len(event.Objects) != 1 || !validKey(event.Revision)) {
		return "", ErrInvalid
	}
	// A multi-object Event cannot use the title. Keep accepting those deliveries without a title limit.
	if event.CreateTask && event.TaskBotID != "" && len(event.Objects) == 1 && (event.Title == "" || utf8.RuneCountInString(event.Title) > 160) {
		return "", ErrInvalid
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
	return value != "" && len(value) <= 512 && strings.TrimSpace(value) == value
}

func accept(ctx context.Context, q *sqlc.Queries, ledger *task.Ledger, event Event, refs string) (Receipt, error) {
	id := uuid.NewV7().String()
	// Claim the receipt first to acquire the SQLite writer before reading the routing state.
	n, err := q.ClaimEventReceipt(ctx, sqlc.ClaimEventReceiptParams{Namespace: event.Namespace, ReceiptKey: event.ReceiptKey, EventID: id})
	if err != nil {
		return Receipt{}, err
	}
	if n == 0 {
		saved, err := q.GetEventByReceipt(ctx, sqlc.GetEventByReceiptParams{Namespace: event.Namespace, ReceiptKey: event.ReceiptKey})
		return duplicateReceipt(saved), err
	}
	change := sql.NullString{String: event.ChangeKey, Valid: event.ChangeKey != ""}
	if change.Valid {
		saved, err := q.GetEventByChange(ctx, sqlc.GetEventByChangeParams{Namespace: event.Namespace, ChangeKey: change})
		if err == nil {
			err := q.SetEventReceiptTarget(ctx, sqlc.SetEventReceiptTargetParams{EventID: saved.ID, Namespace: event.Namespace, ReceiptKey: event.ReceiptKey})
			return duplicateReceipt(saved), err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Receipt{}, err
		}
	}
	now := time.Now().UnixMilli()
	// The Timeline and wait foreign keys need the Event row before routing begins.
	if err := q.StoreEvent(ctx, sqlc.StoreEventParams{
		ID: id, Namespace: event.Namespace, ChangeKey: change, EventType: event.Type, Objects: refs,
		Revision: event.Revision, Content: event.Content, SourceUrl: event.SourceURL, OccurredAt: event.OccurredAt, ReceivedAt: now,
		AuthorLogin: event.AuthorLogin, AuthorAssociation: event.AuthorAssociation, HeadObservedAt: event.HeadObservedAt,
	}); err != nil {
		return Receipt{}, err
	}
	route, err := ledger.RouteEvent(ctx, task.EventRoute{
		ID: id, Namespace: event.Namespace, Content: event.Content, Objects: taskObjects(event.Objects),
		Type: event.Type, Revision: event.Revision, BotID: event.TaskBotID, Title: event.Title, OccurredAt: event.OccurredAt, HeadObservedAt: event.HeadObservedAt, CreateTask: event.CreateTask, ResolveWait: event.ResolveWait,
	}, now)
	if err != nil {
		return Receipt{}, err
	}
	receipt := Receipt{EventID: id, TaskID: route.TaskID, ResolvedWaits: route.ResolvedWaits, Alerted: route.Alerted}
	switch {
	case route.Conflict:
		receipt.Disposition = "conflict"
	case route.TaskID != "":
		receipt.Disposition = "attached"
	default:
		receipt.Disposition = "unmatched"
	}
	if receipt.Disposition != "unmatched" {
		if err := q.SetEventRoute(ctx, sqlc.SetEventRouteParams{
			ID: id, TaskID: sql.NullString{String: route.TaskID, Valid: route.TaskID != ""}, Disposition: receipt.Disposition,
		}); err != nil {
			return Receipt{}, err
		}
	}
	receipt.Held = route.Conflict && event.HoldConflicts || receipt.Disposition == "unmatched" && event.HoldUnmatched
	if receipt.Held {
		if err := q.HoldEvent(ctx, sqlc.HoldEventParams{EventID: id, HeldAt: now}); err != nil {
			return Receipt{}, err
		}
	}
	return receipt, nil
}

func taskObjects(objects []Object) []task.Object {
	refs := make([]task.Object, len(objects))
	for i, object := range objects {
		refs[i] = task.Object(object)
	}
	return refs
}

func duplicateReceipt(event sqlc.Event) Receipt {
	return Receipt{EventID: event.ID, TaskID: event.TaskID.String, Disposition: event.Disposition, Duplicate: true}
}
