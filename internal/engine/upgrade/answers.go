package upgrade

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

// A missing admission receipt can hide a settled native input. Only replay
// settlement checks for answers that business recovery still needs. Include
// the whole generation: even settled siblings can determine the reply route.
func (m translation) validateAnswers(ctx context.Context, c *sql.DB) error {
	rows, err := c.QueryContext(ctx, `
 with pending as materialized (
 select distinct s.conversation_id,r.id answer,coalesce(t.record->>'$.input.assistant',r.id) assistant,
 coalesce(t.record->>'owner',r.record->>'byTaskId',0) generation,
 r.record->>'byTaskId' is not null and not exists(
   select 1 from old.exec_tasks g where g.id=coalesce(t.record->>'owner',r.record->>'byTaskId')
   and g.conversation_id=s.conversation_id and g.id<coalesce(t.record->>'$.input.assistant',r.id)
   and g.kind='pi.generation' and g.status='terminal' and g.record->>'$.state.outcome.status'='completed') invalid_generation,
 (r.id in (select record->>'$.input.assistant' from old.exec_tasks
           where kind='pi.tool' and record->>'$.input.kind'='model')) is true dispatched
 from submissions u join sessions x on x.id=u.session_id
 join old.exec_submissions s on s.conversation_id=x.execution_id-? and s.request_id=u.id
 join old.exec_entries r on r.id=s.record->>'answer'
 left join old.exec_tasks t on r.record->>'kind'='pi.tool-result' and t.id=r.record->>'byTaskId'
 where x.bot_id=? and u.status='pending' and s.status='done' and s.record->>'type'='input')
 select e.conversation_id,e.commit_seq,e.id,
 case when e.record->>'kind'='pi.assistant' and (e.record->>'byTaskId' in (select generation from pending)
 or e.id in (select answer from pending)) then coalesce(e.record->>'byTaskId',0) else -1 end,0,0,0,0
 from old.exec_entries e where e.conversation_id in (select conversation_id from pending)
 and e.record->>'kind' in ('pi.assistant','pi.reset','dex.reset')
 union all
 select e.conversation_id,e.commit_seq,e.id,coalesce(p.generation,-1),coalesce(p.assistant,0),
 s.record->>'answer',coalesce(p.dispatched,0),coalesce(p.invalid_generation,0)
 from old.exec_submissions s join old.exec_entries e on e.id=s.record->>'entry'
 left join pending p on p.answer=s.record->>'answer'
 where s.conversation_id in (select conversation_id from pending) and s.status='done' and s.record->>'type'='input'
 order by 1,3 desc`, m.offset, m.bot)
	if err != nil {
		return err
	}
	defer rows.Close()
	var conversation, generation, last, lastSeq, shared int64
	var next, limit int64
	seen := map[int64]bool{}
	tools := map[int64]int64{}
	for rows.Next() {
		var conv, seq, id, gen, assistant, answer int64
		var dispatched, invalidGeneration bool
		if err = rows.Scan(&conv, &seq, &id, &gen, &assistant, &answer, &dispatched, &invalidGeneration); err != nil {
			return err
		}
		if conv != conversation {
			conversation, generation, next = conv, -1, math.MaxInt64
		}
		// Recovery scans by entry ID. A tool answer must precede the next
		// reset, input or assistant after its dispatch.
		boundary := next
		next = id
		if answer == 0 {
			if gen != generation || gen == 0 {
				if gen > 0 && seen[gen] {
					return fmt.Errorf("interleaved generation %d", gen)
				}
				seen[gen] = true
				generation, last, lastSeq, limit, shared = gen, id, seq, boundary, 0
			}
			continue
		}
		// Unrelated assistants and resets delimit the run without replaying it.
		if generation == -1 && gen == -1 {
			continue
		}
		if invalidGeneration || gen != generation || assistant != last || seq > lastSeq || answer >= limit {
			return fmt.Errorf("answer %d outside generation for input %d", answer, id)
		}
		// Settlement assigns one answer to every input, including later additions.
		if shared != 0 && shared != answer {
			return fmt.Errorf("conflicting answers for generation %d", gen)
		}
		shared = answer
		if assistant != answer {
			tools[assistant] = answer
		} else if dispatched {
			return fmt.Errorf("assistant %d dispatched tools and cannot be the answer", assistant)
		}
	}
	if err = rows.Err(); err != nil || len(tools) == 0 {
		return err
	}
	return validateToolAnswers(ctx, c, tools)
}

// Only the last assistant can terminate a generation. Read all its model
// tasks in allocator order once, even when several inputs share the answer.
func validateToolAnswers(ctx context.Context, c *sql.DB, answers map[int64]int64) error {
	raw, err := json.Marshal(slices.Collect(maps.Keys(answers)))
	if err != nil {
		return err
	}
	rows, err := c.QueryContext(ctx, `
 select a.id,a.record,t.id,t.record->>'$.input.callId',r.id,r.record->>'$.model[0].toolName',
 json_type(t.record,'$.state.outcome.result.control.terminate') is 'true',
 t.status='terminal' and t.record->>'$.state.outcome.status'='completed'
 from old.exec_tasks t join old.exec_entries a on a.id=t.record->>'$.input.assistant'
 left join old.exec_entries r on r.id=t.record->>'$.state.outcome.result.entryId'
 where t.kind='pi.tool' and t.record->>'$.input.assistant' in (select value from json_each(?))
 order by a.id,t.id`, string(raw))
	if err != nil {
		return err
	}
	defer rows.Close()
	var current int64
	var calls []ai.ToolCall
	var firstResult, previous int64
	var serial, terminated bool
	for rows.Next() {
		var assistant, task, result int64
		var name, call string
		var terminate, valid bool
		if err = rows.Scan(&assistant, &raw, &task, &call, &result, &name, &terminate, &valid); err != nil {
			return err
		}
		if assistant != current {
			current = assistant
			firstResult, previous = math.MaxInt64, 0
			serial, terminated = true, false
			calls, err = assistantCalls(raw)
			if err != nil {
				return err
			}
		}
		if !valid || task <= assistant || result <= task || len(calls) == 0 || calls[0].ID != call || calls[0].Name != name {
			return fmt.Errorf("invalid tool answer chain at task %d", task)
		}
		calls = calls[1:]
		// A sequential task starts after its predecessor's result. In a
		// parallel round even the last task precedes the first result.
		serial = serial && task > previous && !terminated
		previous = result
		firstResult = min(firstResult, result)
		terminated = terminated || terminate
		if answers[current] == 0 {
			return fmt.Errorf("tool after terminal answer at task %d", task)
		}
		if result == answers[current] {
			parallel := task < firstResult && len(calls) == 0
			if !terminated || !serial && !parallel {
				return fmt.Errorf("invalid termination at task %d", task)
			}
			delete(answers, current)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if len(answers) != 0 {
		return errors.New("missing terminal tool answer")
	}
	return nil
}

func assistantCalls(raw []byte) ([]ai.ToolCall, error) {
	var entry durable.EntryRecord
	if err := json.Unmarshal(raw, &entry); err != nil {
		return nil, err
	}
	var calls []ai.ToolCall
	seen := map[string]bool{}
	for _, msg := range entry.Model {
		if a, ok := msg.(ai.AssistantMessage); ok {
			for _, block := range a.Content {
				if call, ok := block.(ai.ToolCall); ok {
					if call.ID == "" || call.Name == "" || seen[call.ID] {
						return nil, errors.New("invalid assistant tool call")
					}
					seen[call.ID] = true
					calls = append(calls, call)
				}
			}
		}
	}
	return calls, nil
}
