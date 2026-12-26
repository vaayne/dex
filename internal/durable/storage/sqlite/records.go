package sqlite

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/vaayne/dex/internal/durable"
)

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readRecord[T any](row *sql.Row) (*T, error) {
	var raw []byte
	if err := row.Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	var record T
	return &record, json.Unmarshal(raw, &record)
}

func (s *Storage) Conversation(ctx context.Context, id durable.ConversationID) (*durable.ConversationRecord, error) {
	return readRecord[durable.ConversationRecord](s.db.QueryRowContext(ctx, "SELECT record FROM "+s.table("conversations")+" WHERE id = ?", id))
}

func (s *Storage) Task(ctx context.Context, id durable.TaskID) (*durable.RawTask, error) {
	return readRecord[durable.RawTask](s.db.QueryRowContext(ctx, "SELECT record FROM "+s.table("tasks")+" WHERE id = ?", id))
}

func (s *Storage) Submission(ctx context.Context, id durable.SubmissionID) (*durable.SubmissionRecord, error) {
	return readRecord[durable.SubmissionRecord](s.db.QueryRowContext(ctx, "SELECT record FROM "+s.table("submissions")+" WHERE id = ?", id))
}

func (s *Storage) SubmissionByRequest(ctx context.Context, conversation durable.ConversationID, request string) (*durable.SubmissionRecord, error) {
	if err := durable.CheckIdentity("Request ID", request); err != nil {
		return nil, err
	}
	return readRecord[durable.SubmissionRecord](s.db.QueryRowContext(ctx,
		"SELECT record FROM "+s.table("submissions")+" WHERE conversation_id = ? AND request_id = ? ORDER BY id LIMIT 1", conversation, request))
}

func (s *Storage) Entry(ctx context.Context, id durable.EntryID) (*durable.EntryAt, error) {
	return readEntry(s.db.QueryRowContext(ctx, "SELECT record, commit_seq FROM "+s.table("entries")+" WHERE id = ?", id))
}

func readEntry(row *sql.Row) (*durable.EntryAt, error) {
	var raw []byte
	var record durable.EntryAt
	if err := row.Scan(&raw, &record.CommitSeq); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &record, json.Unmarshal(raw, &record.Entry)
}

// Each ancestor contributes entries only through the earliest fork point on the path.
func (s *Storage) lineage() string {
	return fmt.Sprintf(`WITH RECURSIVE visible(conversation_id, max_entry) AS (
		SELECT id, ? FROM %[1]s WHERE id = ?
		UNION
		SELECT json_extract(c.record, '$.parent.conversationId'),
			min(v.max_entry, json_extract(c.record, '$.parent.at'))
		FROM visible v JOIN %[1]s c ON c.id = v.conversation_id
		WHERE json_type(c.record, '$.parent') = 'object'
	) `, s.table("conversations"))
}

func (s *Storage) readLineage(ctx context.Context, id durable.ConversationID) (*sql.Tx, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	record, err := readRecord[durable.ConversationRecord](tx.QueryRowContext(ctx,
		"SELECT record FROM "+s.table("conversations")+" WHERE id = ?", id))
	if err == nil && record == nil {
		err = &durable.StorageRequestError{Message: fmt.Sprintf("unknown conversation: %d", id)}
	}
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	return tx, nil
}

func (s *Storage) VisibleEntry(ctx context.Context, conversation durable.ConversationID, id durable.EntryID) (*durable.EntryAt, error) {
	tx, err := s.readLineage(ctx, conversation)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	return readEntry(tx.QueryRowContext(ctx, s.lineage()+"SELECT e.record, e.commit_seq FROM "+s.table("entries")+
		" e JOIN visible v ON e.conversation_id = v.conversation_id AND e.id <= v.max_entry WHERE e.id = ?", durable.MaxID, conversation, id))
}

func (s *Storage) FindLatestHeadMarker(ctx context.Context, conversation durable.ConversationID, upper *durable.EntryID) (*durable.EntryRecord, error) {
	tx, err := s.readLineage(ctx, conversation)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	maxID := durable.EntryID(durable.MaxID)
	if upper != nil {
		maxID = *upper
	}
	return readRecord[durable.EntryRecord](tx.QueryRowContext(ctx, s.lineage()+"SELECT e.record FROM "+s.table("entries")+
		" e JOIN visible v ON e.conversation_id = v.conversation_id AND e.id <= v.max_entry WHERE e.head IS NOT NULL ORDER BY e.id DESC LIMIT 1", maxID, conversation))
}

type scan struct {
	where []string
	args  []any
}

func (s *scan) add(clause string, args ...any) {
	s.where = append(s.where, clause)
	s.args = append(s.args, args...)
}

func (s *scan) filter(column string, option any) {
	// database/sql accepts pointer arguments and dereferences non-nil values.
	s.add(column+" = ?", option)
}

func cursorID(value any) (int64, bool) {
	switch n := value.(type) {
	case float64:
		v := int64(n)
		return v, float64(v) == n && v >= -durable.MaxID && v <= durable.MaxID
	case int64:
		return n, n >= -durable.MaxID && n <= durable.MaxID
	case int:
		return cursorID(int64(n))
	default:
		return 0, false
	}
}

func scanRecords[T any](ctx context.Context, db querier, from, idColumn string, query scan, limit int, cursor durable.Cursor,
	requested *durable.ScanOrder, order durable.ScanOrder) (durable.Page[T, durable.Cursor], error) {
	var page durable.Page[T, durable.Cursor]
	if limit < 1 || int64(limit) >= durable.MaxID {
		return page, &durable.StorageRequestError{Message: "invalid storage scan limit"}
	}
	valid := func(o durable.ScanOrder) bool { return o == durable.ScanAscending || o == durable.ScanDescending }
	if requested != nil && !valid(*requested) {
		return page, &durable.StorageRequestError{Message: "invalid storage scan order"}
	}
	if cursor != nil {
		after, ok := cursorID(cursor["after"])
		if !ok {
			return page, &durable.StorageRequestError{Message: "invalid storage cursor"}
		}
		if raw, present := cursor["order"]; present {
			switch raw := raw.(type) {
			case string:
				order = durable.ScanOrder(raw)
			case durable.ScanOrder:
				order = raw
			default:
				return page, &durable.StorageRequestError{Message: "invalid storage cursor order"}
			}
			if !valid(order) {
				return page, &durable.StorageRequestError{Message: "invalid storage cursor order"}
			}
		}
		if requested != nil && *requested != order {
			return page, &durable.StorageRequestError{Message: "storage cursor order differs from query order"}
		}
		op := " > ?"
		if order == durable.ScanDescending {
			op = " < ?"
		}
		query.add(idColumn+op, after)
	} else if requested != nil {
		order = *requested
	}
	direction := "ASC"
	if order == durable.ScanDescending {
		direction = "DESC"
	}
	if len(query.where) != 0 {
		from += " WHERE " + strings.Join(query.where, " AND ")
	}
	rows, err := db.QueryContext(ctx, from+" ORDER BY "+idColumn+" "+direction+" LIMIT ?", append(query.args, limit+1)...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	page.Items = []T{}
	var lastID int64
	for rows.Next() {
		if len(page.Items) == limit {
			page.Next = new(durable.Cursor{"after": float64(lastID), "order": string(order)})
			break
		}
		var raw []byte
		if err := rows.Scan(&lastID, &raw); err != nil {
			return page, err
		}
		var record T
		if err := json.Unmarshal(raw, &record); err != nil {
			return page, err
		}
		page.Items = append(page.Items, record)
	}
	return page, rows.Err()
}

func (s *Storage) ScanConversations(ctx context.Context, q durable.ConversationQuery, limit int, cursor durable.Cursor) (durable.Page[durable.ConversationRecord, durable.Cursor], error) {
	var query scan
	if q.OwnerConversationID != nil {
		query.filter("owner_conversation_id", q.OwnerConversationID)
	}
	if q.OwnerTaskID != nil {
		query.filter("owner_task_id", q.OwnerTaskID)
	}
	return scanRecords[durable.ConversationRecord](ctx, s.db, "SELECT id, record FROM "+s.table("conversations"), "id", query, limit, cursor, q.Order, durable.ScanAscending)
}

func (s *Storage) ScanTasks(ctx context.Context, q durable.TaskQuery, limit int, cursor durable.Cursor) (durable.Page[durable.RawTask, durable.Cursor], error) {
	var query scan
	if q.ConversationID != nil {
		query.filter("conversation_id", q.ConversationID)
	}
	if q.Kind != nil {
		query.filter("kind", q.Kind)
	}
	if q.Status != nil {
		query.filter("status", q.Status)
	}
	if q.AbortRequested != nil {
		query.filter("abort_requested", q.AbortRequested)
	}
	if q.Background != nil {
		query.filter("background", q.Background)
	}
	return scanRecords[durable.RawTask](ctx, s.db, "SELECT id, record FROM "+s.table("tasks"), "id", query, limit, cursor, q.Order, durable.ScanAscending)
}

func (s *Storage) ScanSubmissions(ctx context.Context, q durable.SubmissionQuery, limit int, cursor durable.Cursor) (durable.Page[durable.SubmissionRecord, durable.Cursor], error) {
	var query scan
	if q.ConversationID != nil {
		query.filter("conversation_id", q.ConversationID)
	}
	if q.Status != nil {
		query.filter("status", q.Status)
	}
	return scanRecords[durable.SubmissionRecord](ctx, s.db, "SELECT id, record FROM "+s.table("submissions"), "id", query, limit, cursor, q.Order, durable.ScanAscending)
}

func (s *Storage) ScanEntries(ctx context.Context, q durable.EntryQuery, limit int, cursor durable.Cursor) (durable.Page[durable.EntryRecord, durable.Cursor], error) {
	tx, err := s.readLineage(ctx, q.ConversationID)
	if err != nil {
		return durable.Page[durable.EntryRecord, durable.Cursor]{}, err
	}
	defer func() { _ = tx.Rollback() }()
	upper := durable.EntryID(durable.MaxID)
	if q.MaxEntryID != nil {
		upper = *q.MaxEntryID
	}
	query := scan{args: []any{upper, q.ConversationID}}
	if q.MinEntryID != nil {
		query.add("e.id >= ?", *q.MinEntryID)
	}
	from := s.lineage() + "SELECT e.id, e.record FROM " + s.table("entries") +
		" e JOIN visible v ON e.conversation_id = v.conversation_id AND e.id <= v.max_entry"
	return scanRecords[durable.EntryRecord](ctx, tx, from, "e.id", query, limit, cursor, q.Order, durable.ScanDescending)
}
