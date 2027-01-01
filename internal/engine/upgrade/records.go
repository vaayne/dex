package upgrade

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/delta"
)

type translation struct {
	splitStore
	ids map[int64]string
}

// Walk only declared structural paths. Unknown fields in model messages,
// arguments, traces and tool responses must retain their exact numeric values.
func (m translation) rewrite(raw jsontext.Value, paths string) (jsontext.Value, error) {
	if len(paths) == 0 {
		return raw, nil
	}
	var obj map[string]jsontext.Value
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, errors.New("expected object")
	}
	for spec := range strings.FieldsSeq(paths) {
		path, kind, _ := strings.Cut(spec, ":")
		key, rest, nested := strings.Cut(path, ".")
		key, array := strings.CutSuffix(key, "[]")
		val, ok := obj[key]
		if !ok || val.Kind() == 'n' {
			continue
		}
		values := []jsontext.Value{val}
		if array {
			if err := json.Unmarshal(val, &values); err != nil {
				return nil, err
			}
		}
		for i, v := range values {
			if nested {
				updated, err := m.rewrite(v, rest+":"+kind)
				if err != nil {
					return nil, err
				}
				values[i] = updated
				continue
			}
			if key == "head" && string(v) == `"self"` {
				continue
			}
			id, err := strconv.ParseInt(string(v), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid %s", path)
			}
			if id == 0 {
				continue
			}
			shift := m.offset
			if kind == "seq" {
				shift = m.sequence
			} else if m.ids[id] != kind {
				return nil, fmt.Errorf("missing %s %d at %s", kind, id, path)
			}
			values[i] = strconv.AppendInt(nil, id+shift, 10)
		}
		if array {
			encoded, err := json.Marshal(values)
			if err != nil {
				return nil, err
			}
			obj[key] = encoded
		} else {
			obj[key] = values[0]
		}
	}
	return json.Marshal(obj)
}

var splitTables = []struct {
	table, kind, columns, paths string
	record                      func() any
}{
	{"conversations", "conversation", "id+?1,owner_conversation_id+?1,owner_task_id+?1", "parent.conversationId:conversation parent.at:entry owner.conversationId:conversation owner.taskId:task", func() any { return new(durable.ConversationRecord) }},
	{"entries", "entry", "id+?1,conversation_id+?1,head+?1,commit_seq+?2", "conversationId:conversation head:entry byTaskId:task edits[].target:entry", func() any { return new(durable.EntryRecord) }},
	{"tasks", "task", "id+?1,conversation_id+?1,kind,status,abort_requested,background", `conversationId:conversation owner:task state.on[]:task state.wake.ended[]:task
 input.assistant:entry input.parent:task state.checkpoint.assistant:entry state.checkpoint.cutoff:entry state.checkpoint.poll.cutoff:entry
 state.checkpoint.answer:entry state.checkpoint.tasks[]:task state.checkpoint.run.first:entry state.checkpoint.run.last:entry state.checkpoint.run.answer:entry
 state.checkpoint.round[]:task state.checkpoint.pending[].assistant:entry
 state.checkpoint.wake.ended[]:task state.checkpoint.firstKept:entry state.checkpoint.tail:entry
 state.outcome.result.entryId:entry state.outcome.result.submissionId:submission`, func() any { return new(durable.RawTask) }},
	{"submissions", "submission", "id+?1,conversation_id+?1,request_id,status", "conversationId:conversation entry:entry answer:entry notify.taskId:task", func() any { return new(durable.SubmissionRecord) }},
	{"documents", "document", "id+?1,kind,family,key_value,scope_kind,case when owner_id=0 then 0 else owner_id+?1 end,created_at+?2,retired_at+?2", "scope.conversationId:conversation scope.taskId:task createdAt:seq retiredAt:seq", func() any { return new(durable.DocumentRecord) }},
}

func (s splitStore) copyRecords(ctx context.Context, c *sql.DB) error {
	// PiG v1 had only model calls. A completing task retained its original
	// result through settlement. Fill absent tags on the private work copy
	// before checking dispatches and links, without replacing explicit values.
	if _, err := c.ExecContext(ctx, `update old.exec_tasks set record=case
 when status in ('completing','terminal') and json_type(record,'$.state.outcome.result')='object'
 then json_insert(record,'$.input.kind','model','$.state.outcome.result.kind','model')
 else json_insert(record,'$.input.kind','model') end
 where kind='pi.tool' and record->>'version'=1`); err != nil {
		return err
	}
	m := translation{s, map[int64]string{}}
	rows, err := c.QueryContext(ctx, "select id,record_type from old.exec_record_ids")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var kind string
		if err = rows.Scan(&id, &kind); err != nil {
			return err
		}
		m.ids[id] = kind
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = m.validate(ctx, c); err != nil {
		return err
	}
	tx, err := c.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, "insert into exec_record_ids select id+?, ?,record_type from old.exec_record_ids", s.offset, s.bot); err != nil {
		return err
	}
	total := 0
	for _, spec := range splitTables {
		table := "exec_" + spec.table
		q := "select id," + spec.columns + ",record from old." + table //nolint:gosec // Both SQL fragments come from splitTables.
		args := []any{s.offset}
		if strings.Contains(q, "?2") {
			args = append(args, s.sequence)
		}
		rs, e := tx.QueryContext(ctx, q, args...)
		if e != nil {
			return e
		}
		defer rs.Close()
		columns, e := rs.Columns()
		if e != nil {
			return e
		}
		// Read the original ID for validation and let SQLite shift the indexed
		// columns as before. Reuse the scan destinations for the entire table.
		var id int64
		var raw []byte
		recordIndex := len(columns) - 2
		values := make([]any, recordIndex+1)
		placeholders := strings.Repeat("?,", recordIndex) + "?"
		if spec.kind == "task" {
			// Reserve the original identity for derived business keys.
			placeholders = `?,?,?,?,?,?,case when ?3='pi.tool' then json_insert(?7,'$.memos."dex.legacyTaskId"',?8) else ?7 end`
			values = append(values, &id)
		}
		dest := make([]any, len(columns))
		dest[0] = &id
		for i := range recordIndex {
			dest[i+1] = &values[i]
		}
		dest[len(dest)-1] = &raw
		insert, e := tx.PrepareContext(ctx, "insert into "+table+" values("+placeholders+")") //nolint:gosec // Static table specifications and placeholders.
		if e != nil {
			return e
		}
		defer insert.Close()
		paths := "id:" + spec.kind + " " + spec.paths
		for rs.Next() {
			if e = rs.Scan(dest...); e != nil {
				return e
			}
			if m.ids[id] != spec.kind {
				return fmt.Errorf("wrong type for %s %d", table, id)
			}
			if spec.kind == "task" {
				raw, e = upgradeGeneration(ctx, tx, raw)
				if e != nil {
					return fmt.Errorf("task %d: %w", id, e)
				}
			}
			record, e := m.rewrite(raw, paths)
			if e != nil {
				return fmt.Errorf("%s %d: %w", table, id, e)
			}
			decoded := spec.record()
			if e = json.Unmarshal(record, decoded, json.RejectUnknownMembers(true)); e != nil {
				return fmt.Errorf("%s %d: %w", table, id, e)
			}
			switch v := decoded.(type) {
			case *durable.EntryRecord:
				record, e = translateEntry(record, v)
			case *durable.DocumentRecord:
				e = validateAddress(v)
			}
			if e != nil {
				return fmt.Errorf("%s %d: %w", table, id, e)
			}
			values[recordIndex] = string(record)
			if _, e = insert.ExecContext(ctx, values...); e != nil {
				return e
			}
			total++
		}
		if e = rs.Err(); e != nil {
			return e
		}
	}
	if total != len(m.ids) {
		return errors.New("incomplete record index")
	}
	if err = m.documents(ctx, tx); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "update durable_metadata set next_id=?,next_seq=?", s.nextID, s.nextSeq); err != nil {
		return err
	}
	return tx.Commit()
}

func (m translation) validate(ctx context.Context, c *sql.DB) error {
	for _, bad := range []string{
		`conversations c where c.record->>'id' is not c.id or c.record->>'$.parent.conversationId'>=c.id
 or (c.record->>'parent' is not null and (c.record->>'$.parent.conversationId' is null or c.record->>'$.parent.at' is null))`,
		`entries e where e.record->>'id' is not e.id or e.conversation_id<1 or (e.record->>'byTaskId' is not null and not exists(
 select 1 from old.exec_tasks t where t.id=e.record->>'byTaskId' and t.conversation_id=e.conversation_id))`,
		`entries e where e.record->>'kind' in ('dex.user','dex.task_result','dex.session_result','dex.wake','dex.task_wake')
 and not exists(select 1 from old.exec_submissions u where u.conversation_id=e.conversation_id
 and u.request_id=e.record->>'$.data.requestId' and u.record->>'entry'=e.id)`,
		`tasks g where g.kind='pi.generation' and g.record->>'$.state.outcome.result.entryId' is not null
 and not exists(select 1 from old.exec_entries a where a.id=g.record->>'$.state.outcome.result.entryId'
 and a.conversation_id=g.conversation_id and a.record->>'kind'='pi.assistant' and a.record->>'byTaskId'=g.id)`,
		`entries r where r.record->>'kind'='pi.tool-result' and not exists(
 select 1 from old.exec_tasks t where t.id=r.record->>'byTaskId' and t.kind='pi.tool'
 and t.record->>'$.input.kind'='model' and t.record->>'$.state.outcome.result.entryId'=r.id)`,
		`tasks t where t.record->>'id' is not t.id or t.conversation_id<1 or (t.kind='pi.tool' and (
 json_type(t.record,'$.memos."dex.legacyTaskId"') is not null or
 coalesce(json_type(t.record,'$.memos'),'object')<>'object' or
 case when t.record->>'$.input.kind'='nested' then t.record->>'version'=1 or json_type(t.record,'$.input.call') is not 'object'
 else not exists(
 select 1 from old.exec_entries e
 join old.exec_tasks g on g.id=t.record->>'owner' and g.kind='pi.generation' and g.conversation_id=t.conversation_id
 left join old.exec_entries r on r.id=t.record->>'$.state.outcome.result.entryId',
 json_each(e.record,'$.model') m,json_each(m.value,'$.content') b
 where e.id=t.record->>'$.input.assistant' and e.conversation_id=t.conversation_id
 and t.record->>'$.input.kind'='model' and (e.record->>'byTaskId'=g.id
 or (e.record->>'byTaskId' is null and t.record->>'$.state.outcome.result' is null))
 and (t.record->>'$.state.outcome.result' is null or (
 t.record->>'$.state.outcome.result.kind'='model' and r.conversation_id=t.conversation_id
 and r.record->>'kind'='pi.tool-result' and r.record->>'byTaskId'=t.id
 and json_array_length(r.record,'$.model')=1 and r.record->>'$.model[0].role'='toolResult'
 and r.record->>'$.model[0].toolCallId'=t.record->>'$.input.callId'
 and r.record->>'$.model[0].toolName'=b.value->>'name' and length(b.value->>'name')>0))
 and e.record->>'kind'='pi.assistant' and m.value->>'role'='assistant'
 and b.type='object' and b.value->>'type'='toolCall' and b.value->>'id'=t.record->>'$.input.callId'
 and json_type(t.record,'$.input.callId')='text' and length(t.record->>'$.input.callId')>0)
 end))`,
		`documents where record->>'id' is not id or (scope_kind='session')<>(owner_id=0)
 or (scope_kind='task' and record->>'$.scope.taskId' is not owner_id)
 or (scope_kind='conversation' and record->>'$.scope.conversationId' is not owner_id)`,
		`submissions a left join old.exec_entries e on e.id=a.record->>'entry' and e.conversation_id=a.conversation_id
 left join old.exec_entries r on r.id=a.record->>'answer' and r.conversation_id=a.conversation_id
 where a.record->>'id' is not a.id or a.conversation_id<1 or a.record->>'conversationId' is not a.conversation_id or a.record->>'requestId' is not a.request_id
 or a.record->>'status' is not a.status or (a.record->>'type' in ('input','continue','write')) is not true
 or (a.record->>'entry' is not null and e.id is null)
 or (a.status='done' and a.record->>'type'='input' and (r.id is null or e.id is null))
 or (e.record->>'kind' in ('dex.user','dex.task_result','dex.session_result','dex.wake','dex.task_wake') and e.record->>'$.data.requestId' is not a.request_id)
 or (a.status='done' and a.record->>'type'='input' and e.record->>'kind' not in ('pi.user','dex.user','dex.task_result','dex.session_result','dex.wake','dex.task_wake'))
 or (a.record->>'answer' is not null and r.record->>'kind' is not 'pi.assistant'
 and (a.status='done' and a.record->>'type'='input' and r.record->>'kind'='pi.tool-result') is not true)`,
		`submissions where request_id is not null group by conversation_id,request_id having count(*)>1`,
		`conversations where record->>'$.owner.conversationId' is not owner_conversation_id or record->>'$.owner.taskId' is not owner_task_id`,
		`entries where record->>'conversationId' is not conversation_id or record->>'head' is not head or
 (record->>'kind' in ('pi.user','pi.assistant','pi.system','pi.tool-result','pi.reset','pi.compaction','dex.user','dex.task_result','dex.session_result','dex.wake','dex.task_wake','dex.environment','dex.runner','dex.compaction','dex.withdrawn','dex.cli.steer','dex.reset')) is not true`,
		`tasks where (record->>'version' between 1 and case kind when 'pi.generation' then 3 when 'pi.tool' then 5 else 1 end) is not true or kind not in ('pi.generation','pi.tool','pi.compaction') or record->>'kind' is not kind or record->>'conversationId' is not conversation_id or record->>'$.state.status' is not status or record->>'abortRequested' is not abort_requested or record->>'background' is not background`,
		`documents d where record->>'kind' is not kind or record->>'$.scope.kind' is not scope_kind or
 coalesce(record->>'$.scope.conversationId',record->>'$.scope.taskId',0) is not owner_id or
 record->>'createdAt' is not created_at or record->>'retiredAt' is not retired_at or
 family is not (record->>'key' is not null) or coalesce(record->>'key','') is not key_value or
 ((retired_at is null or (scope_kind='conversation' and record->>'history' is not 'latest'))
 and not exists(select 1 from old.exec_document_revisions r where r.document_id=d.id))`,
	} {
		if err := requireSQL(ctx, c, "not exists(select 1 from old.exec_"+bad+")"); err != nil {
			return err
		}
	}
	return m.validateAnswers(ctx, c)
}

const livePaths = `run.taskId:task run.inputs[]:submission run.first:entry run.afterRun.tasks[]:task
run.afterRun.summary.first:entry run.afterRun.summary.last:entry run.afterRun.summary.answer:entry
run.yield.answer:entry run.yield.tasks[]:task tools[].taskId:task tools[].entry:entry
nestedTools[].taskId:task nestedTools[].parentTaskId:task compactions[].taskId:task
compactionFailure.taskId:task runFailure.taskId:task runFailure.inputs[]:submission runFailure.first:entry`

// A delta can replace an entire array or one field. Replay in the source
// namespace and checkpoint each ID-bearing revision at its original point.
func (m translation) documents(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `select r.document_id,r.seq,r.kind,r.version,r.content,d.kind,d.owner_id,
 d.kind='pi.inbox' and d.retired_at is null and not exists(
 select 1 from old.exec_document_revisions later where later.document_id=r.document_id and later.seq>r.seq)
 from old.exec_document_revisions r
 left join old.exec_documents d on d.id=r.document_id order by r.document_id,r.seq`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var prev int64
	var ver int
	var value any
	for rows.Next() {
		var id, seq, owner int64
		var activeInbox bool
		var kind, doc string
		var version int
		var raw []byte
		if err = rows.Scan(&id, &seq, &kind, &version, &raw, &doc, &owner, &activeInbox); err != nil {
			return err
		}
		if kind == "base" {
			value = nil
			if err = json.Unmarshal(raw, &value); err != nil {
				return err
			}
		} else {
			if id != prev || version != ver {
				return fmt.Errorf("document %d lacks base", id)
			}
			var ops []delta.Op
			if err = json.Unmarshal(raw, &ops); err != nil {
				return err
			}
			value, err = delta.ApplyOwned(value, ops)
			if err != nil {
				return err
			}
		}
		prev, ver = id, version
		object, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("invalid document %d", id)
		}
		if version < 1 || version > 1 && (doc != "pi.live" || version > 4) {
			return fmt.Errorf("unsupported %s version %d", doc, version)
		}
		var paths string
		var decoded any
		// Keep the replay value in the source namespace for subsequent patches.
		checkpoint := kind == "delta"
		switch doc {
		case "pi.live":
			paths = livePaths
			decoded = new(harness.LiveState)
		case "pi.provider":
			if checkpoint {
				return errors.New("unexpected provider delta")
			}
			if err = validateProvider(raw); err != nil {
				return err
			}
		case "dex.task_binding":
			if kind == "delta" {
				raw, err = json.Marshal(value)
				if err != nil {
					return err
				}
			}
			raw, err = m.binding(ctx, tx, owner, raw)
			if err != nil {
				return err
			}
			kind = "base"
		case "pi.inbox":
			if updated, changed := translateInbox(object); changed {
				object = updated
				checkpoint = true
			}
			paths = "items[].id:submission items[].entry.head:entry items[].entry.byTaskId:task items[].entry.edits[].target:entry"
			decoded = new(harness.InboxState)
		case "dex.compact.receipt":
			paths = "taskId:task conversationId:conversation"
			decoded = new(struct {
				TaskID         int64 `json:"taskId"`
				ConversationID int64 `json:"conversationId"`
			})
		case "pi.tool.nested-call":
			paths = "taskId:task result.taskId:task"
			// PiG through v0.7 only wrote nested calls. An explicit null is corrupt.
			if _, present := object["kind"]; !present {
				object = maps.Clone(object)
				object["kind"] = "nested"
				checkpoint = true
			}
			if err := validateNestedReceipt(ctx, tx, id, object); err != nil {
				return fmt.Errorf("nested document %d at sequence %d: %w", id, seq, err)
			}
		}
		if paths != "" {
			if checkpoint {
				raw, err = json.Marshal(object)
				if err != nil {
					return err
				}
			}
			if doc == "pi.inbox" {
				if err = validateInbox(ctx, tx, owner, raw, activeInbox); err != nil {
					return fmt.Errorf("inbox document %d at sequence %d: %w", id, seq, err)
				}
			}
			raw, err = m.rewrite(raw, paths)
			if err != nil {
				return err
			}
			if decoded != nil {
				if err = json.Unmarshal(raw, decoded); err != nil {
					return err
				}
			}
			kind = "base"
		}
		if _, err = tx.ExecContext(ctx, "insert into exec_document_revisions values(?,?,?,?,?)", id+m.offset, seq+m.sequence, kind, version, string(raw)); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Check each reconstructed revision in the source namespace. RecordedNestedTool
// looks up a child by its parent's document key, even before a result exists.
func validateNestedReceipt(ctx context.Context, tx *sql.Tx, id int64, receipt map[string]any) error {
	task, ok := receipt["taskId"].(float64)
	if !ok || task <= 0 {
		return errors.New("invalid receipt task")
	}
	result, completed := receipt["result"]
	switch receipt["kind"] {
	case "task":
		// CreateTaskErased shares the document family but accepts arbitrary
		// task inputs and ownership. The normal ID rewrite checks its target.
		if completed {
			return errors.New("unexpected tool result on a task receipt")
		}
		return nil
	case "nested":
		if completed {
			body, ok := result.(map[string]any)
			if !ok || body["taskId"] != task {
				return errors.New("mismatched result task")
			}
		}
	default:
		return errors.New("unknown receipt kind")
	}
	var matches bool
	err := tx.QueryRowContext(ctx, `select exists(
 select 1 from old.exec_documents d
 join old.exec_tasks p on p.id=d.owner_id and p.kind='pi.tool'
 join old.exec_tasks t on t.id=? and t.conversation_id=p.conversation_id
 where d.id=? and d.scope_kind='task' and d.family=1 and d.key_value<>''
 and t.kind='pi.tool' and t.id<>p.id and t.record->>'owner'=p.id
 and t.record->>'$.input.kind'='nested' and t.record->>'$.input.parent'=p.id
 and json_type(t.record,'$.input.key')='text' and t.record->>'$.input.key'=d.key_value)`, task, id).Scan(&matches)
	if err != nil {
		return err
	}
	if !matches {
		return fmt.Errorf("task %.0f does not match the parent tool, conversation or call key", task)
	}
	return nil
}
