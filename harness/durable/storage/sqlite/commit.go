package sqlite

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/vaayne/dex/harness/durable"
)

func refuse(format string, args ...any) error {
	return &durable.StorageRequestError{Message: fmt.Sprintf(format, args...)}
}

func (s *Storage) Commit(ctx context.Context, batches [][]durable.StorageWrite, receive func(int, durable.Seq)) (durable.CommitResult, error) {
	if s.readOnly {
		return durable.CommitResult{}, &durable.ReadOnlySessionError{}
	}
	s.mu.Lock()
	result, first, err := s.commit(ctx, batches)
	s.mu.Unlock()
	if receive != nil {
		for i := range result.Stored {
			receive(i, first+durable.Seq(i))
		}
	}
	return result, err
}

func (s *Storage) commit(ctx context.Context, batches [][]durable.StorageWrite) (durable.CommitResult, durable.Seq, error) {
	var result durable.CommitResult
	if s.closed {
		return result, 0, sql.ErrConnDone
	}
	if s.publish != nil && len(batches) > 1 {
		return result, 0, fmt.Errorf("publish one batch per transaction")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var first durable.Seq
	var persistedID int64
	if err := tx.QueryRowContext(ctx, "SELECT next_id, next_seq FROM durable_metadata WHERE singleton=1").Scan(&persistedID, &first); err != nil {
		return result, 0, err
	}
	nextID := persistedID
	result.Kind = durable.CommitStored
	for i, writes := range batches {
		if _, err := tx.ExecContext(ctx, "SAVEPOINT batch"); err != nil {
			return durable.CommitResult{}, 0, err
		}
		next, err := s.writeBatch(ctx, tx, first+durable.Seq(i), writes)
		if err != nil {
			if _, refused := errors.AsType[*durable.StorageRequestError](err); !refused {
				return durable.CommitResult{}, 0, err
			}
			if _, rollbackErr := tx.ExecContext(ctx, "ROLLBACK TO batch"); rollbackErr != nil {
				return durable.CommitResult{}, 0, errors.Join(err, rollbackErr)
			}
			result.Kind, result.Refused = durable.CommitRefused, err
			break
		}
		if _, err := tx.ExecContext(ctx, "RELEASE batch"); err != nil {
			return durable.CommitResult{}, 0, err
		}
		nextID = max(nextID, next)
		result.Stored++
	}
	if result.Stored > 0 {
		_, err = tx.ExecContext(ctx, "UPDATE durable_metadata SET next_id = ?, next_seq = ? WHERE singleton = 1",
			strconv.FormatInt(nextID, 10), first+durable.Seq(result.Stored))
		if err != nil {
			return durable.CommitResult{}, 0, err
		}
	}
	if s.publish != nil && result.Stored == 1 {
		if err := s.publish(first, batches[0]); err != nil {
			return durable.CommitResult{}, 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return durable.CommitResult{}, 0, err
	}

	return result, first, nil
}

func (s *Storage) claim(ctx context.Context, tx *sql.Tx, id int64, kind string, mutable bool) error {
	if id < 1 || id > durable.MaxID {
		return refuse("invalid %s ID: %d", kind, id)
	}
	var existing, bot string
	err := tx.QueryRowContext(ctx, "SELECT record_type,bot_id FROM "+s.recordTable()+" WHERE id = ?", id).Scan(&existing, &bot)
	switch {
	case err == nil:
		if mutable && existing == kind && bot == s.botID {
			return nil
		}
		return refuse("ID %d already belongs to %s", id, existing)
	case errors.Is(err, sql.ErrNoRows):
		owner := s.botID
		if s.physical != "" {
			owner = s.physical
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO exec_record_ids (id, record_type,bot_id) VALUES (?, ?,?)", id, kind, owner)
		if err == nil && owner != s.botID {
			_, err = tx.ExecContext(ctx, "INSERT INTO execution_scopes(record_id,runtime_key) VALUES (?,?)", id, s.botID)
		}
	}
	return err
}

type documentAction struct {
	create  *durable.DocumentCreate
	copy    *durable.DocumentCopySource
	content *durable.DocumentContent
}

func documentActions(writes []durable.StorageWrite) (map[durable.DocumentID]documentAction, error) {
	actions := make(map[durable.DocumentID]documentAction)
	for _, write := range writes {
		var id durable.DocumentID
		var action documentAction
		switch v := write.(type) {
		case durable.DocumentCreateWrite:
			id, action.create, action.content = v.Record.ID, &v.Record, &v.Content
		case durable.DocumentCopyWrite:
			id, action.create, action.copy = v.Record.ID, &v.Record, &v.Source
		case durable.DocumentChangeWrite:
			id, action.content = v.ID, &v.Content
		default:
			continue
		}
		if _, dup := actions[id]; dup {
			return nil, refuse("document %d has more than one content command", id)
		}
		actions[id] = action
	}
	return actions, nil
}

func (s *Storage) writeBatch(ctx context.Context, tx *sql.Tx, seq durable.Seq, writes []durable.StorageWrite) (int64, error) {
	actions, err := documentActions(writes)
	if err != nil {
		return 0, err
	}
	var nextID int64
	for _, write := range writes {
		var id int64
		var kind, statement string
		var record any
		var params []any
		var mutable bool
		switch v := write.(type) {
		case durable.ConversationWrite:
			id, kind, record = int64(v.Value.ID), "conversation", v.Value
			var conversation *durable.ConversationID
			var task *durable.TaskID
			if owner := v.Value.Owner; owner != nil {
				conversation, task = &owner.ConversationID, &owner.TaskID
			}
			params = []any{id, conversation, task}
			statement = "INSERT INTO exec_conversations (id, owner_conversation_id, owner_task_id, record) VALUES (?, ?, ?, ?)"
		case durable.EntryWrite:
			id, kind, record = int64(v.Value.ID), "entry", v.Value
			params = []any{id, v.Value.ConversationID, v.Value.Head, seq}
			statement = "INSERT INTO exec_entries (id, conversation_id, head, commit_seq, record) VALUES (?, ?, ?, ?, ?)"
		case durable.TaskWrite:
			id, kind, record, mutable = int64(v.Value.ID), "task", v.Value, true
			if err := durable.CheckIdentity("Task kind", v.Value.Kind); err != nil {
				return 0, refuse("%v", err)
			}
			params = []any{id, v.Value.ConversationID, v.Value.Kind, v.Value.State.Status, v.Value.AbortRequested, v.Value.Background}
			statement = "INSERT INTO exec_tasks (id, conversation_id, kind, status, abort_requested, background, record) VALUES (?, ?, ?, ?, ?, ?, ?)" +
				" ON CONFLICT(id) DO UPDATE SET conversation_id=excluded.conversation_id, kind=excluded.kind, status=excluded.status," +
				" abort_requested=excluded.abort_requested, background=excluded.background, record=excluded.record"
		case durable.SubmissionWrite:
			id, kind, record, mutable = int64(v.Value.ID), "submission", v.Value, true
			if v.Value.RequestID != nil {
				if err := durable.CheckIdentity("Request ID", *v.Value.RequestID); err != nil {
					return 0, refuse("%v", err)
				}
			}
			params = []any{id, v.Value.ConversationID, v.Value.RequestID, v.Value.Status}
			statement = "INSERT INTO exec_submissions (id, conversation_id, request_id, status, record) VALUES (?, ?, ?, ?, ?)" +
				" ON CONFLICT(id) DO UPDATE SET conversation_id=excluded.conversation_id, request_id=excluded.request_id, status=excluded.status, record=excluded.record"
		case durable.DocumentRetireWrite:
			record, err := s.documentRecord(ctx, tx, v.ID)
			if err != nil {
				return 0, err
			}
			if record == nil || record.RetiredAt != nil {
				return 0, refuse("document %d is not current", v.ID)
			}
			record.RetiredAt = &seq
			if err := writeJSON(ctx, tx, "UPDATE exec_documents SET retired_at=?1, record=?3 WHERE id=?2", []any{seq, v.ID}, record); err != nil {
				return 0, err
			}
			continue
		case durable.DocumentCreateWrite, durable.DocumentCopyWrite, durable.DocumentChangeWrite:
			continue
		default:
			return 0, refuse("unknown storage write %T", write)
		}
		if err := s.claim(ctx, tx, id, kind, mutable); err != nil {
			return 0, err
		}
		if err := writeJSON(ctx, tx, statement, params, record); err != nil {
			return 0, err
		}
		nextID = max(nextID, id+1)
	}
	for _, id := range slices.Sorted(maps.Keys(actions)) {
		action := actions[id]
		if action.copy != nil {
			if _, changed := actions[action.copy.ID]; changed {
				return 0, refuse("document %d copy source is changed in the copy batch", id)
			}
			source, err := s.readDocument(ctx, tx, action.copy.ID, action.copy.At)
			if err != nil {
				return 0, err
			}
			if source == nil || !compatibleCopy(source.Record, *action.create) {
				return 0, refuse("document %d copy source does not match", id)
			}
			action.content = &durable.DocumentContent{Kind: durable.ContentBase, Version: source.Version, Value: source.Value}
			actions[id] = action
		}
	}
	for _, id := range slices.Sorted(maps.Keys(actions)) {
		action := actions[id]
		if err := s.writeDocument(ctx, tx, seq, id, action); err != nil {
			return 0, err
		}
		if action.create != nil {
			nextID = max(nextID, int64(id)+1)
		}
	}
	return nextID, nil
}

func compatibleCopy(source, dest durable.DocumentRecord) bool {
	sourceFamily, sourceKey := addressKey(source.Key)
	destFamily, destKey := addressKey(dest.Key)
	return source.Scope.Kind == durable.ScopeConversation && dest.Scope.Kind == durable.ScopeConversation &&
		source.Kind == dest.Kind && sourceFamily == destFamily && sourceKey == destKey &&
		source.History == dest.History && source.Fork == dest.Fork
}

func writeJSON(ctx context.Context, tx *sql.Tx, query string, args []any, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, query, append(args, string(raw))...)
	return err
}

func (s *Storage) writeDocument(ctx context.Context, tx *sql.Tx, seq durable.Seq, id durable.DocumentID, action documentAction) error {
	var record *durable.DocumentRecord
	if action.create != nil {
		if err := s.claim(ctx, tx, int64(id), "document", false); err != nil {
			return err
		}
		record = new(*action.create)
		record.CreatedAt, record.RetiredAt = seq, nil
		if err := durable.CheckIdentity("Document kind", record.Kind); err != nil {
			return refuse("%v", err)
		}
		family, key := addressKey(record.Key)
		if family {
			if err := durable.CheckIdentity("Document key", key); err != nil {
				return refuse("%v", err)
			}
		}
		current, err := s.findDocument(ctx, tx, durable.DocumentAddress{Kind: record.Kind, Scope: record.Scope, Key: record.Key}, durable.CurrentDocumentPoint)
		if err != nil {
			return err
		}
		if current != nil {
			return refuse("document address already has a current incarnation")
		}
		if err := writeJSON(ctx, tx, "INSERT INTO exec_documents (id, kind, family, key_value, scope_kind, owner_id, created_at, retired_at, record) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
			[]any{id, record.Kind, family, key, record.Scope.Kind, scopeOwner(record.Scope), seq, nil}, record); err != nil {
			return err
		}
	} else {
		var err error
		record, err = s.documentRecord(ctx, tx, id)
		if err != nil {
			return err
		}
		if record == nil {
			return refuse("unknown document: %d", id)
		}
		if record.RetiredAt != nil {
			return refuse("document %d is retired", id)
		}
	}

	content := action.content
	if content == nil {
		return nil
	}
	if content.Kind == durable.ContentDelta {
		var version int
		err := tx.QueryRowContext(ctx, "SELECT version FROM exec_document_revisions WHERE document_id = ? ORDER BY seq DESC LIMIT 1", id).Scan(&version)
		if errors.Is(err, sql.ErrNoRows) {
			return refuse("document %d delta has no base", id)
		}
		if err != nil {
			return err
		}
		if version != content.Version {
			return refuse("document %d version transition requires a base", id)
		}
	}
	if currentOnly(*record) && content.Kind == durable.ContentBase {
		if _, err := tx.ExecContext(ctx, "DELETE FROM exec_document_revisions WHERE document_id = ?", id); err != nil {
			return err
		}
	}
	var payload any = content.Value
	if content.Kind == durable.ContentDelta {
		payload = content.Ops
	}
	return writeJSON(ctx, tx, "INSERT INTO exec_document_revisions (document_id, seq, kind, version, content) VALUES (?, ?, ?, ?, ?)",
		[]any{id, seq, content.Kind, content.Version}, payload)
}
