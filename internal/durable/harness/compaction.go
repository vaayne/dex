package harness

import (
	"context"
	"fmt"
	"slices"

	"github.com/vaayne/dex/internal/ai"
	"github.com/vaayne/dex/internal/durable"
)

type CompactionInput struct {
	Reason       durable.CompactionReason `json:"reason"`
	Instructions *string                  `json:"instructions,omitempty"`
}
type CompactionResult struct {
	EntryID      *durable.EntryID      `json:"entryId,omitempty"`
	SubmissionID *durable.SubmissionID `json:"submissionId,omitempty"`
}

type compactionTask struct{}

func (compactionTask) Kind() string { return "pi.compaction" }
func (compactionTask) Version() int { return 1 }
func (compactionTask) Initial(durable.JSONValue) (durable.JSONValue, error) {
	return durable.JSONObject{"phase": "select"}, nil
}

func CreateCompaction(tx durable.Tx, id durable.ConversationID, input CompactionInput, owner *durable.TaskID) (durable.TaskID, error) {
	value, err := durable.ToJSONObject(input)
	if err != nil {
		return 0, err
	}
	options := durable.TaskOptions{ConversationID: &id, Background: owner == nil, Ownership: durable.TaskOwnership{Kind: durable.TaskOwnedByConversation}}
	if owner != nil {
		options.Ownership = durable.TaskOwnership{Kind: durable.TaskOwnedByTask, TaskID: *owner}
	}
	return tx.CreateTask(CompactionTask, value, options)
}

func (h *harness) compact(ctx context.Context, task durable.RawTask) error {
	input, err := durable.FromJSONValue[CompactionInput](task.Input)
	if err != nil {
		return err
	}
	agent, _, err := h.agent(ctx, task.ConversationID)
	if err != nil {
		return err
	}
	conversation := &conversation{h: h, id: task.ConversationID}
	view, err := conversation.Context(ctx, nil)
	if err != nil {
		return err
	}
	const defaultRecentTokens = 20_000
	keep := h.settings().Compaction.KeepRecentTokens
	if keep == 0 {
		keep = defaultRecentTokens
	}
	if agent.Compaction != nil && agent.Compaction.KeepRecentTokens != nil {
		keep = *agent.Compaction.KeepRecentTokens
	}
	cut, tokens := len(view.Entries), 0
	for i := range slices.Backward(view.Entries) {
		for _, message := range view.Contributions[i] {
			tokens += ai.EstimateMessageTokens(message)
		}
		for _, message := range view.Contributions[i] {
			if message.MessageRole() == "user" && view.Entries[i].Head == nil {
				cut = i
				break
			}
		}
		if cut < len(view.Entries) && tokens >= keep {
			break
		}
	}
	if cut == 0 || cut == len(view.Entries) {
		return h.settleTask(ctx, task.ID, durable.TaskOutcome[durable.JSONValue]{Status: durable.OutcomeCompleted, Result: new(durable.JSONValue(durable.JSONObject{}))})
	}
	firstKept := view.Entries[cut].ID
	request := CompactionRequest{Entries: view.Entries[:cut], FirstKept: firstKept, Instructions: input.Instructions}
	var summary string
	for _, hook := range hooksFor[*CompactionHooks](agent, task.Kind) {
		if hook.BeforeCompact == nil {
			continue
		}
		decision, err := hook.BeforeCompact(ctx, request, hookAPI{h, task})
		if err != nil {
			return err
		}
		if decision != nil && decision.Kind == CompactionSummary {
			summary = decision.Summary
			break
		}
	}
	if summary == "" {
		return fmt.Errorf("compaction produced no summary")
	}
	entry := durable.EntryDraft{Kind: durable.CompactionEntry.Kind, Head: &firstKept, Data: durable.JSONObject{"reason": input.Reason},
		Model: []ai.Message{ai.UserMessage{Content: ai.UserText("The conversation history before this point was compacted into the following summary:\n\n<summary>\n" + summary + "\n</summary>"), Timestamp: int64(now())}}, ByTaskID: &task.ID}
	_, err = h.commit(ctx, func(tx durable.Tx) (any, error) {
		current, err := tx.Task(task.ID)
		if err != nil {
			return nil, err
		}
		if current.AbortRequested {
			return nil, context.Canceled
		}
		result := CompactionResult{}
		if task.Owner != nil {
			record, err := tx.AppendEntry(task.ConversationID, entry)
			if err != nil {
				return nil, err
			}
			result.EntryID = &record.ID
		} else {
			id, err := conversation.Admit(tx, durable.SubmissionDraft{Type: durable.SubmissionTypeWrite,
				RequestID: new(fmt.Sprintf("compaction:%d", task.ID)), Entry: &entry})
			if err != nil {
				return nil, err
			}
			result.SubmissionID = &id
		}
		value, err := durable.ToJSONValue(result)
		if err != nil {
			return nil, err
		}
		return nil, finishTask(tx, current, durable.TaskOutcome[durable.JSONValue]{Status: durable.OutcomeCompleted, Result: &value})
	})
	return err
}
