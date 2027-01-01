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

// Successful settlement replaces pi.live with an empty base. Read the timeline
// backwards so every input sees both its next assistant and the final assistant
// of that generation, including inputs admitted between model calls.
func validateAnswers(ctx context.Context, c *sql.DB) error {
	rows, err := c.QueryContext(ctx, `
 select e.conversation_id,e.commit_seq,e.id,coalesce(e.record->>'byTaskId',0),0,0,0
 from old.exec_entries e where e.record->>'kind'='pi.assistant'
 union all
 select e.conversation_id,e.commit_seq,e.id,coalesce(a.record->>'byTaskId',0),coalesce(a.id,0),r.id,
 (r.id in (select record->>'$.input.assistant' from old.exec_tasks
           where kind='pi.tool' and record->>'$.input.kind'='model')) is true
 from old.exec_submissions s join old.exec_entries e on e.id=s.record->>'entry'
 join old.exec_entries r on r.id=s.record->>'answer'
 left join old.exec_tasks t on r.record->>'kind'='pi.tool-result' and t.id=r.record->>'byTaskId'
 left join old.exec_entries a on a.id=case when r.record->>'kind'='pi.assistant' then r.id else t.record->>'$.input.assistant' end
 and a.conversation_id=e.conversation_id and a.record->>'kind'='pi.assistant'
 where s.status='done' and s.record->>'type'='input'
 order by 1,2 desc,3 desc`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var conversation, generation, last, shared int64
	seen := map[int64]bool{}
	tools := map[int64]int64{}
	for rows.Next() {
		var conv, seq, id, gen, assistant, answer int64
		var dispatched bool
		if err = rows.Scan(&conv, &seq, &id, &gen, &assistant, &answer, &dispatched); err != nil {
			return err
		}
		if conv != conversation {
			conversation, generation, last = conv, 0, 0
		}
		if answer == 0 {
			if gen != generation {
				if gen != 0 && seen[gen] {
					return fmt.Errorf("interleaved generation %d", gen)
				}
				seen[gen] = true
				generation, last, shared = gen, id, 0
			}
			continue
		}
		if assistant == 0 || gen != generation || gen != 0 && assistant != last {
			return fmt.Errorf("answer %d outside generation for input %d", answer, id)
		}
		if gen == 0 {
			if assistant != answer {
				return fmt.Errorf("invalid tool answer %d", answer)
			}
			continue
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
 g.id<a.id and g.kind='pi.generation' and g.status='terminal' and g.record->>'$.state.outcome.status'='completed'
 and g.conversation_id=a.conversation_id and t.conversation_id=a.conversation_id
 and t.record->>'owner'=g.id and t.record->>'$.input.kind'='model'
 and t.status='terminal' and t.record->>'$.state.outcome.status'='completed'
 and t.record->>'$.state.outcome.result.kind'='model'
 and r.conversation_id=a.conversation_id and r.record->>'kind'='pi.tool-result'
 and json_array_length(r.record,'$.model')=1 and r.record->>'byTaskId'=t.id and r.record->>'$.model[0].role'='toolResult'
 and r.record->>'$.model[0].toolCallId'=t.record->>'$.input.callId'
 from old.exec_tasks t join old.exec_entries a on a.id=t.record->>'$.input.assistant'
 left join old.exec_tasks g on g.id=a.record->>'byTaskId'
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
