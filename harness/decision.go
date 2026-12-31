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
	result, err := h.decideWith(ctx, h.decisions, model, input)
	if err != nil {
		return nil, err
	}
	return result.Answers, nil
}

func (h *harness) decideWith(ctx context.Context, decisions map[string]ai.ProviderConfig, model durable.ModelRef, input ai.DecisionInput) (*ai.DecisionResult, error) {
	p, ok := decisions[model.Provider]
	if !ok {
		return nil, errors.New("decision provider instance is not configured")
	}
	result, err := p.DecideWithUsage(ctx, model.ModelID, input)
	if err != nil {
		return result, decisionError{err}
	}
	return result, nil
}

// Task failures and reports store Error(). Provider errors can include URLs,
// evidence or JSON paths. Keep the cause available for errors.Is and errors.As.
type decisionError struct{ cause error }

func (e decisionError) Unwrap() error { return e.cause }

func (e decisionError) Error() string {
	if failure, ok := errors.AsType[*ai.DecisionHTTPError](e.cause); ok {
		return failure.Error()
	}
	if errors.Is(e.cause, context.Canceled) {
		return context.Canceled.Error()
	}
	if errors.Is(e.cause, context.DeadlineExceeded) {
		return context.DeadlineExceeded.Error()
	}
	switch message := e.cause.Error(); message {
	case "unsupported decision provider", "unsupported decision route or model":
		return message
	}
	return "decision request failed"
}

func (a hookAPI) Decide(ctx context.Context, step string, model durable.ModelRef, input ai.DecisionInput) (map[string]ai.DecisionAnswer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if step == "" {
		return nil, errors.New("decision step is required")
	}
	// An abort callback runs with the harness context, which can still be live.
	task, err := a.GetTask(ctx, a.TaskID())
	if err != nil {
		return nil, err
	}
	if task == nil || task.AbortRequested || task.State.Status != durable.TaskRunning {
		return nil, context.Canceled
	}
	// Only nil choices and levels mean a probability. Empty collections are invalid.
	data, err := json.Marshal([]any{step, model, input}, json.Deterministic(true), json.FormatNilMapAsNull(true), json.FormatNilSliceAsNull(true))
	if err != nil {
		return nil, decisionError{err}
	}
	key := fmt.Sprintf("decision:v1:%x", sha256.Sum256(data))
	saved, ok := task.Memos[key]
	var failure error
	if !ok {
		deps, depErr := a.dependencies(ctx, a.ConversationID())
		if depErr != nil {
			return nil, depErr
		}
		result, callErr := a.decideWith(ctx, deps.Decisions, model, input)
		if callErr != nil && (result == nil || result.Usage == nil) {
			return nil, callErr
		}
		// An empty string marks a billed failure. Never store provider error text.
		var encoded []byte
		if callErr == nil {
			encoded, err = json.Marshal(result.Answers, json.FormatNilMapAsNull(true))
			if err != nil {
				return nil, decisionError{err}
			}
		} else {
			failure = callErr
		}
		// A concurrent caller may have committed first. Return the winner.
		saved, err = a.memoCandidate(ctx, key, string(encoded), func(tx durable.Tx) error {
			if result.Usage == nil {
				return nil
			}
			return RecordUsage(tx, a.ConversationID(), UsageModels, model.Provider+"/"+model.ModelID, *result.Usage)
		})
		if err != nil {
			return nil, err
		}
	}
	var answers map[string]ai.DecisionAnswer
	encoded, _ := saved.(string)
	if encoded == "" {
		if failure != nil {
			return nil, failure
		}
		return nil, errors.New("decision request failed")
	}
	if err := json.Unmarshal([]byte(encoded), &answers); err != nil {
		return nil, decisionError{err}
	}
	return answers, nil
}

// DecideForConversation accounts for one explicit CLI call outside task replay.
func (h *harness) DecideForConversation(ctx context.Context, id durable.ConversationID, ref durable.ModelRef, in ai.DecisionInput) (map[string]ai.DecisionAnswer, error) {
	conv, err := h.Conversation(ctx, id)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		return nil, errors.New("decision conversation unavailable")
	}
	deps, err := h.dependencies(ctx, id)
	if err != nil {
		return nil, err
	}
	result, callErr := h.decideWith(ctx, deps.Decisions, ref, in)
	if result != nil && result.Usage != nil {
		_, err = conv.Commit(context.WithoutCancel(ctx), func(tx durable.Tx) (any, error) {
			return nil, RecordUsage(tx, id, UsageModels, ref.Provider+"/"+ref.ModelID, *result.Usage)
		})
		if err != nil {
			return nil, decisionError{err}
		}
	}
	if callErr != nil {
		return nil, callErr
	}
	return result.Answers, nil
}
