package sqlite

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/delta"
)

func scopeOwner(scope durable.DocumentRecordScope) int64 {
	switch scope.Kind {
	case durable.ScopeConversation:
		return int64(scope.ConversationID)
	case durable.ScopeTask:
		return int64(scope.TaskID)
	case durable.ScopeSession:
		return 0
	default:
		return 0
	}
}

func addressKey(key *string) (bool, string) {
	if key == nil {
		return false, ""
	}
	return true, *key
}

func currentOnly(record durable.DocumentRecord) bool {
	return record.Scope.Kind != durable.ScopeConversation || record.History == durable.HistoryLatest
}

func (s *Storage) findDocument(ctx context.Context, db querier, a durable.DocumentAddress, at durable.DocumentPoint) (*durable.DocumentRecord, error) {
	family, key := addressKey(a.Key)
	query := scan{}
	query.add("kind = ? AND scope_kind = ? AND owner_id = ? AND family = ? AND key_value = ?", a.Kind, a.Scope.Kind, scopeOwner(a.Scope), family, key)
	filterLifetime(&query, at)
	return readRecord[durable.DocumentRecord](db.QueryRowContext(ctx,
		"SELECT record FROM exec_documents JOIN "+s.recordTable()+" USING(id) WHERE bot_id=? AND "+query.where[0]+" AND "+query.where[1]+" ORDER BY created_at DESC LIMIT 1", append([]any{s.botID}, query.args...)...))
}

func filterLifetime(query *scan, at durable.DocumentPoint) {
	if at.Current {
		query.add("retired_at IS NULL")
	} else {
		query.add("created_at <= ? AND (retired_at IS NULL OR retired_at > ?)", at.Seq, at.Seq)
	}
}

func (s *Storage) FindDocument(ctx context.Context, a durable.DocumentAddress, at durable.DocumentPoint) (*durable.DocumentRecord, error) {
	return s.findDocument(ctx, s.readDB, a, at)
}

func (s *Storage) ScanDocuments(ctx context.Context, q durable.DocumentQuery, limit int, cursor durable.Cursor) (durable.Page[durable.DocumentRecord, durable.Cursor], error) {
	var query scan
	query.filter("bot_id", s.botID)
	query.add("scope_kind = ? AND owner_id = ?", q.Scope.Kind, scopeOwner(q.Scope))
	if q.Kind != nil {
		query.filter("kind", q.Kind)
	}
	filterLifetime(&query, q.At)
	return scanRecords[durable.DocumentRecord](ctx, s.readDB, "SELECT id, record FROM exec_documents JOIN "+s.recordTable()+" USING(id)", "id", query, limit, cursor, new(durable.ScanAscending), durable.ScanAscending)
}

func (s *Storage) Document(ctx context.Context, id durable.DocumentID, at durable.DocumentPoint) (*durable.StoredDocument, error) {
	tx, err := s.readDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	return s.readDocument(ctx, tx, id, at)
}

func (s *Storage) documentRecord(ctx context.Context, db querier, id durable.DocumentID) (*durable.DocumentRecord, error) {
	return readRecord[durable.DocumentRecord](db.QueryRowContext(ctx, "SELECT record FROM exec_documents JOIN "+s.recordTable()+" USING(id) WHERE id = ? AND bot_id=?", id, s.botID))
}

func (s *Storage) readDocument(ctx context.Context, db querier, id durable.DocumentID, at durable.DocumentPoint) (*durable.StoredDocument, error) {
	record, err := s.documentRecord(ctx, db, id)
	if err != nil || record == nil {
		return nil, err
	}
	if !at.Current && currentOnly(*record) {
		return nil, refuse("document %d does not retain historical content", id)
	}
	if at.Current && record.RetiredAt != nil ||
		!at.Current && (record.CreatedAt > at.Seq || record.RetiredAt != nil && *record.RetiredAt <= at.Seq) {
		return nil, nil
	}
	upper := at.Seq
	if at.Current {
		upper = durable.MaxID
	}
	stored := durable.StoredDocument{Record: *record}
	var seq durable.Seq
	var raw []byte
	err = db.QueryRowContext(ctx, "SELECT seq, version, content FROM exec_document_revisions WHERE document_id = ? AND kind = 'base' AND seq <= ? ORDER BY seq DESC LIMIT 1", id, upper).
		Scan(&seq, &stored.Version, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("document %d is missing a required base", id)
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &stored.Value); err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, "SELECT kind, version, content FROM exec_document_revisions WHERE document_id = ? AND seq > ? AND seq <= ? ORDER BY seq", id, seq, upper)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind durable.DocumentContentKind
		var version int
		if err := rows.Scan(&kind, &version, &raw); err != nil {
			return nil, err
		}
		if kind != durable.ContentDelta || version != stored.Version {
			return nil, fmt.Errorf("document %d changes version without a base", id)
		}
		var ops []durable.Op
		if err := json.Unmarshal(raw, &ops); err != nil {
			return nil, err
		}
		value, err := delta.ApplyOwned(stored.Value, ops)
		if err != nil {
			return nil, err
		}
		stored.Value, _ = value.(durable.JSONObject)
		if stored.Value == nil {
			return nil, fmt.Errorf("document %d delta produced a non-object", id)
		}
		stored.DeltasSinceBase++
	}
	return &stored, rows.Err()
}
