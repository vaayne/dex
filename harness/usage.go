package harness

import (
	"context"
	"fmt"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

type UsageState struct {
	Models map[string]ai.Usage `json:"models"`
	Tools  map[string]ai.Usage `json:"tools"`
}

func NewUsageState() UsageState {
	return UsageState{Models: map[string]ai.Usage{}, Tools: map[string]ai.Usage{}}
}

var UsageDoc = durable.DefineDoc(durable.DocDefinition[UsageState]{
	Kind: "pi.usage", Version: 1, Initial: NewUsageState,
	History: durable.HistoryLatest, Fork: durable.ForkInitial,
	CheckpointWhen: func(durable.JSONObject, []durable.Op, durable.CheckpointInfo) bool { return true },
})

type UsageBucket string

const (
	UsageModels UsageBucket = "models"
	UsageTools  UsageBucket = "tools"
)

func addUsage(a, b ai.Usage) ai.Usage {
	a.Input += b.Input
	a.Output += b.Output
	a.CacheRead += b.CacheRead
	a.CacheWrite += b.CacheWrite
	a.CacheWrite1h += b.CacheWrite1h
	a.TotalTokens += b.TotalTokens
	if b.Reasoning != nil {
		value := *b.Reasoning
		if a.Reasoning != nil {
			value += *a.Reasoning
		}
		a.Reasoning = new(value)
	}
	a.ImageOutput += b.ImageOutput
	a.Cost.Input += b.Cost.Input
	a.Cost.Output += b.Cost.Output
	a.Cost.CacheRead += b.Cost.CacheRead
	a.Cost.CacheWrite += b.Cost.CacheWrite
	a.Cost.Total += b.Cost.Total
	return a
}

// RecordUsage updates the same transaction as the model entry or tool receipt.
func RecordUsage(tx durable.Tx, id durable.ConversationID, bucket UsageBucket, key string, usage ai.Usage) error {
	doc, err := durable.TxDoc(tx, UsageDoc, id)
	if err != nil {
		return err
	}
	totals, ok := doc.Get(string(bucket)).(durable.JSONObject)
	if !ok {
		return fmt.Errorf("unknown usage bucket %q", bucket)
	}
	if prev, exists := totals[key]; exists {
		old, err := durable.FromJSONValue[ai.Usage](prev)
		if err != nil {
			return err
		}
		usage = addUsage(old, usage)
	}
	totals[key] = usage
	return setObject(doc, string(bucket), totals)
}

func (c *conversation) Usage(ctx context.Context) (UsageState, error) {
	state, err := durable.Snapshot(ctx, c.h, UsageDoc, c.id)
	if err != nil || state == nil {
		return NewUsageState(), err
	}
	return *state, nil
}

func (h *harness) Usage(ctx context.Context) (UsageState, error) {
	sum := NewUsageState()
	err := h.session.ReadView(ctx, func(reader durable.DocumentReader) error {
		convs, err := scanAll(func(cur durable.Cursor) (durable.Page[durable.ConversationRecord, durable.Cursor], error) {
			return h.store.ScanConversations(ctx, durable.ConversationQuery{}, 128, cur)
		})
		if err != nil {
			return err
		}
		for _, c := range convs {
			state, err := durable.Snapshot(ctx, reader, UsageDoc, c.ID)
			if err != nil {
				return err
			}
			if state == nil {
				continue
			}
			for k, u := range state.Models {
				sum.Models[k] = addUsage(sum.Models[k], u)
			}
			for k, u := range state.Tools {
				sum.Tools[k] = addUsage(sum.Tools[k], u)
			}
		}
		return nil
	})
	return sum, err
}
