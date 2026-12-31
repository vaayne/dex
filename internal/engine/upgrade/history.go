package upgrade

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"maps"
	"slices"
	"strings"
	"uuid"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

// Before the split into result and wake entries, the request and metadata
// distinguished these inputs. Never project a system prompt as user text.
func historicalInput(kind string, data map[string]any) string {
	if kind == "dex.environment" {
		return "dex.runner"
	}
	if kind != "dex.task_result" && (kind != "dex.withdrawn" || data["kind"] != "task_result") {
		return kind
	}
	request, _ := data["requestId"].(string)
	id := strings.ToLower(request)
	switch {
	case data["kind"] == "task_wake":
		return "dex.task_wake"
	case strings.HasPrefix(id, "background:"), strings.HasPrefix(id, "monitor:"), data["origin"] == "monitor":
		return "dex.wake"
	default:
		return "dex.session_result"
	}
}

// Keep the original model message. The transcript reads a separate display
// envelope. Old report and alert bodies are private, even for report: keys.
func translateEntry(raw jsontext.Value, entry *durable.EntryRecord) (jsontext.Value, error) {
	data, _ := entry.Data.(durable.JSONObject)
	kind := historicalInput(entry.Kind, data)
	if kind == entry.Kind && kind != "dex.session_result" {
		return raw, nil
	}
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	if entry.Kind != "dex.withdrawn" {
		fields["kind"], _ = json.Marshal(kind)
	}
	var meta map[string]jsontext.Value
	if err := json.Unmarshal(fields["data"], &meta); err != nil {
		return nil, err
	}
	if entry.Kind == "dex.withdrawn" {
		meta["kind"], _ = json.Marshal(strings.TrimPrefix(kind, "dex."))
	}
	if kind == "dex.session_result" {
		content, _ := data["content"].(string)
		if content == "" && len(entry.Model) > 0 {
			msg, _ := entry.Model[0].(ai.UserMessage)
			text, _ := msg.Content.(ai.UserText)
			content = string(text)
		}
		if display, ok := legacyDisplay(content); ok {
			meta["content"], _ = json.Marshal(display)
		} else if entry.Kind == kind {
			return raw, nil
		}
	}
	if entry.Kind == "dex.withdrawn" || kind == "dex.session_result" {
		encoded, err := json.Marshal(meta)
		if err != nil {
			return nil, err
		}
		fields["data"] = encoded
	}
	return json.Marshal(fields)
}

func legacyDisplay(content string) (string, bool) {
	var body struct {
		Result *struct {
			Title   string `json:"title"`
			Status  string `json:"status"`
			Outcome string `json:"outcome"`
			Reason  string `json:"reason"`
		} `json:"task-result"`
	}
	if json.Unmarshal([]byte(content), &body) != nil || body.Result == nil {
		return "", false
	}
	r := body.Result
	display, err := json.Marshal(map[string]any{"session-result": map[string]string{"title": r.Title, "outcome": cmp.Or(r.Outcome, r.Status), "reason": r.Reason}})
	return string(display), err == nil
}

// Check the address even for documents whose last revision was collected.
func validateAddress(d *durable.DocumentRecord) error {
	scope := durable.ScopeConversation
	keyed := false
	switch d.Kind {
	case "pi.live", "pi.inbox", "pi.usage", "pi.provider", "dex.task_binding":
		if d.History != durable.HistoryLatest || d.Fork != durable.ForkInitial {
			return errors.New("invalid latest document policy")
		}
	case "pi.agent", "pi.codemode.store":
		if d.History != durable.HistoryRewindable || d.Fork != durable.ForkAsOf {
			return errors.New("invalid rewindable document policy")
		}
	case "pi.tool.nested-call":
		scope, keyed = durable.ScopeTask, true
	case "pi.codemode.run", "pi.codemode.journal":
		scope = durable.ScopeTask
	case "dex.compact.receipt":
		scope, keyed = durable.ScopeSession, true
	default:
		return errors.New("unknown document kind")
	}
	if d.Scope.Kind != scope || keyed != (d.Key != nil) || keyed && *d.Key == "" ||
		(scope == durable.ScopeConversation) != (d.Scope.ConversationID > 0) || (scope == durable.ScopeTask) != (d.Scope.TaskID > 0) ||
		scope != durable.ScopeConversation && (d.History != "" || d.Fork != "") {
		return errors.New("invalid document address")
	}
	return nil
}

func validateProvider(raw []byte) error {
	var state struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &state, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	id, err := uuid.Parse(state.SessionID)
	if err != nil || id[6]>>4 != 7 || id[8]>>6 != 2 {
		return errors.New("invalid provider session ID")
	}
	return nil
}

// v0.10 keyed binding inputs by business request. Only the submission ID
// moves. Resolve it in the source Bot before applying the offset.
func (m translation) binding(ctx context.Context, tx *sql.Tx, owner int64, raw []byte) ([]byte, error) {
	type input struct {
		ID   int64  `json:"id"`
		Kind string `json:"kind"`
	}
	var b struct {
		Root   *string          `json:"root"`
		Inputs map[string]input `json:"inputs"`
		Sealed *bool            `json:"sealed"`
	}
	if err := json.Unmarshal(raw, &b, json.RejectUnknownMembers(true)); err != nil {
		return nil, err
	}
	if b.Root == nil || b.Sealed == nil || b.Inputs == nil || (*b.Root == "" && (*b.Sealed || len(b.Inputs) > 0)) || (*b.Root != "" && b.Inputs[*b.Root].ID == 0) {
		return nil, errors.New("invalid task binding")
	}
	for key, v := range b.Inputs {
		if key == "" || (v.Kind != "dex.user" && v.Kind != "dex.task_result") {
			return nil, errors.New("invalid bound input")
		}
		var matches bool
		err := tx.QueryRowContext(ctx, `select exists(select 1 from old.exec_submissions s
 left join old.exec_entries e on e.id=s.record->>'entry'
 where s.id=? and s.conversation_id=? and s.request_id=? and s.record->>'type'='input'
 and (s.record->>'entry' is null or e.record->>'kind'=?))`, v.ID, owner, key, v.Kind).Scan(&matches)
		if err != nil {
			return nil, err
		}
		if !matches {
			return nil, errors.New("task binding submission mismatch")
		}
		v.ID += m.offset
		b.Inputs[key] = v
	}
	return json.Marshal(b)
}

// Historical inbox revisions may reference submissions that have since settled.
// Check their stable identity. Plain PiG inputs and writes can lack a key.
func validateInbox(ctx context.Context, tx *sql.Tx, owner int64, raw []byte, active bool) error {
	var valid bool
	err := tx.QueryRowContext(ctx, `select json_type(?1,'$.items') is 'array'
 and count(distinct s.id)=json_array_length(?1,'$.items')
 from json_each(?1,'$.items') i join old.exec_submissions s on s.id=i.value->>'id'
 where json_type(i.value,'$.id')='integer' and s.conversation_id=?2
 and (not ?3 or (s.status='queued' and s.record->>'entry' is null and s.record->>'answer' is null
 and s.record->>'reason' is null and s.record->>'detail' is null))
 and s.record->>'type'=case i.value->>'mode' when 'write' then 'write'
 when 'followUp' then 'input' when 'steer' then 'input' end
 and (json_type(i.value,'$.entry.data.requestId') is null or
 (json_type(i.value,'$.entry.data.requestId')='text' and i.value->>'$.entry.data.requestId'=s.request_id))`, string(raw), owner, active).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return errors.New("invalid inbox submission")
	}
	return nil
}

func translateInbox(source map[string]any) (map[string]any, bool) {
	items, _ := source["items"].([]any)
	var out []any
	for i, v := range items {
		q, _ := v.(map[string]any)
		entry, _ := q["entry"].(map[string]any)
		if entry["kind"] != "dex.task_result" && entry["kind"] != "dex.session_result" {
			continue
		}
		if out == nil {
			out = slices.Clone(items)
		}
		data, _ := entry["data"].(map[string]any)
		entry = maps.Clone(entry)
		kind, _ := entry["kind"].(string)
		entry["kind"] = historicalInput(kind, data)
		if entry["kind"] == "dex.session_result" {
			content, _ := data["content"].(string)
			if display, ok := legacyDisplay(content); ok {
				data = maps.Clone(data)
				data["content"] = display
				entry["data"] = data
			}
		}
		item := maps.Clone(q)
		item["entry"] = entry
		out[i] = item
	}
	if out == nil {
		return source, false
	}
	result := maps.Clone(source)
	result["items"] = out
	return result, true
}

// PiG stored a shared assistant and call IDs for a sequential round.
// The current scheduler expects a round and a full reference per pending call.
func upgradeGeneration(ctx context.Context, tx *sql.Tx, raw []byte) ([]byte, error) {
	var task struct {
		ID           int64  `json:"id"`
		Kind         string `json:"kind"`
		Conversation int64  `json:"conversationId"`
		State        struct {
			Checkpoint map[string]jsontext.Value `json:"checkpoint"`
		} `json:"state"`
	}
	if err := json.Unmarshal(raw, &task); err != nil {
		return nil, err
	}
	cp := task.State.Checkpoint
	if task.Kind != "pi.generation" || cp == nil {
		return raw, nil
	}
	changed := false
	if cp["compacted"].Kind() == '0' {
		var id int64
		if err := json.Unmarshal(cp["compacted"], &id); err != nil {
			return nil, err
		}
		var ok bool
		if err := tx.QueryRowContext(ctx, "select exists(select 1 from old.exec_tasks where id=? and conversation_id=? and kind='pi.compaction')", id, task.Conversation).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New("invalid compaction checkpoint")
		}
		cp["compacted"] = jsontext.Value("true")
		changed = true
	}
	var phase string
	if v := cp["phase"]; v != nil {
		if err := json.Unmarshal(v, &phase); err != nil {
			return nil, err
		}
	}
	if phase == "tools" || cp["tools"] != nil {
		if phase == "tools" && cp["tools"] != nil && cp["pending"] == nil {
			return nil, errors.New("invalid pending calls")
		}
		legacy, err := validateRound(ctx, tx, task.ID, task.Conversation, cp)
		if err != nil {
			return nil, err
		}
		changed = changed || legacy
	}
	if !changed {
		return raw, nil
	}
	encoded, err := json.Marshal(cp)
	if err != nil {
		return nil, err
	}
	var result []byte
	err = tx.QueryRowContext(ctx, "select json_set(?, '$.state.checkpoint', json(?))", string(raw), string(encoded)).Scan(&result)
	return result, err
}

// PiG kept all tasks started by this assistant in tools. The current scheduler
// can replace round with only the next task. In both formats, earlier calls
// still exist in storage and must never appear in pending again.
func validateRound(ctx context.Context, tx *sql.Tx, generation, conversation int64, cp map[string]jsontext.Value) (bool, error) {
	tools, legacy := cp["tools"]
	if !legacy {
		tools = cp["round"]
	}
	var round []int64
	if json.Unmarshal(tools, &round) != nil || len(round) == 0 || legacy && cp["round"] != nil {
		return false, errors.New("invalid generation tools")
	}
	var assistant int64
	var raw []byte
	err := tx.QueryRowContext(ctx, `select e.id,e.record from old.exec_tasks t
 join old.exec_entries e on e.id=t.record->>'$.input.assistant'
 where t.id=? and e.conversation_id=? and e.record->>'kind'='pi.assistant'`, round[0], conversation).Scan(&assistant, &raw)
	if err != nil {
		return false, err
	}
	if legacy || cp["assistant"] != nil {
		var declared int64
		if json.Unmarshal(cp["assistant"], &declared) != nil || declared != assistant {
			return false, errors.New("invalid generation assistant")
		}
	}
	var entry durable.EntryRecord
	if err = json.Unmarshal(raw, &entry); err != nil {
		return false, err
	}
	calls := map[string]string{}
	for _, msg := range entry.Model {
		if a, ok := msg.(ai.AssistantMessage); ok {
			for _, block := range a.Content {
				if call, ok := block.(ai.ToolCall); ok {
					if call.ID == "" || call.Name == "" || calls[call.ID] != "" {
						return false, errors.New("invalid assistant tool call")
					}
					calls[call.ID] = call.Name
				}
			}
		}
	}
	rows, err := tx.QueryContext(ctx, `select id,record->>'$.input.callId' from old.exec_tasks
 where conversation_id=? and kind='pi.tool' and record->>'owner'=? and record->>'$.input.assistant'=?`, conversation, generation, assistant)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	started := map[int64]bool{}
	for rows.Next() {
		var id int64
		var call string
		if err = rows.Scan(&id, &call); err != nil {
			return false, err
		}
		if calls[call] == "" {
			return false, errors.New("invalid generation tools")
		}
		started[id] = true
		delete(calls, call)
	}
	if err = rows.Err(); err != nil {
		return false, err
	}
	for _, id := range round {
		if !started[id] {
			return false, errors.New("invalid generation tools")
		}
		delete(started, id)
	}
	if legacy && len(started) > 0 {
		return false, errors.New("invalid generation tools")
	}
	type pendingCall struct {
		Assistant int64  `json:"assistant"`
		CallID    string `json:"callId"`
		Name      string `json:"name"`
	}
	var pending []pendingCall
	if legacy {
		var ids []string
		if cp["pending"] != nil {
			if json.Unmarshal(cp["pending"], &ids) != nil || ids == nil {
				return false, errors.New("invalid pending calls")
			}
		}
		for _, id := range ids {
			pending = append(pending, pendingCall{assistant, id, calls[id]})
		}
	} else if v := cp["pending"]; v != nil {
		if err = json.Unmarshal(v, &pending); err != nil {
			return false, err
		}
	}
	for _, call := range pending {
		if call.Assistant != assistant || call.Name == "" || calls[call.CallID] != call.Name {
			return false, errors.New("invalid pending call")
		}
		delete(calls, call.CallID)
	}
	if len(calls) != 0 {
		return false, errors.New("invalid pending calls")
	}
	if legacy {
		encoded, err := json.Marshal(pending)
		if err != nil {
			return false, err
		}
		cp["pending"] = encoded
		cp["round"] = tools
		delete(cp, "tools")
	}
	return legacy, nil
}
