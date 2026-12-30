package harness

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

func (h *harness) Decide(ctx context.Context, model durable.ModelRef, input ai.DecisionInput) (map[string]ai.DecisionAnswer, error) {
	p, ok := h.decisions[model.Provider]
	if !ok {
		return nil, errors.New("decision provider instance is not configured")
	}
	return p.Decide(ctx, model.ModelID, input)
}

func (a hookAPI) Decide(ctx context.Context, step string, model durable.ModelRef, input ai.DecisionInput) (map[string]ai.DecisionAnswer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if step == "" {
		return nil, errors.New("decision step is required")
	}
	// Hash the evidence and question definitions. Map iteration order must not change the key.
	data, err := json.Marshal([]any{step, model, input}, json.Deterministic(true))
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf("decision:v1:%x", sha256.Sum256(data))
	saved, ok, err := a.Memo(ctx, key)
	if err != nil {
		return nil, err
	}
	if !ok {
		answers, err := a.harness.Decide(ctx, model, input)
		if err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(answers)
		if err != nil {
			return nil, err
		}
		// A concurrent caller may have committed first. Return the winner.
		saved, err = a.MemoCandidate(ctx, key, string(encoded))
		if err != nil {
			return nil, err
		}
	}
	var answers map[string]ai.DecisionAnswer
	encoded, _ := saved.(string)
	if err := json.Unmarshal([]byte(encoded), &answers); err != nil {
		return nil, err
	}
	return answers, nil
}
