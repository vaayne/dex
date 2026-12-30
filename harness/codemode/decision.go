package codemode

import (
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"sync"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

// DecisionClassifier adapts a trusted host policy to ToolOptions.Classify.
// The policy must check the current caller and both IDs on every new call.
// A nil policy leaves models.classify disabled.
func DecisionClassifier(allow func(context.Context, durable.ToolExecutionAPI, durable.ModelRef) bool) ModelCall {
	return BoundDecisionClassifier("", allow)
}

// BoundDecisionClassifier pins saved answers to the grant that produced them.
func BoundDecisionClassifier(revision string, allow func(context.Context, durable.ToolExecutionAPI, durable.ModelRef) bool) ModelCall {
	if allow == nil {
		return nil
	}
	return func(ctx context.Context, model, params ai.JSONObject, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
		provider, _ := model["provider"].(string)
		id, _ := model["id"].(string)
		ref := durable.ModelRef{Provider: provider, ModelID: id}
		if len(model) != 2 || provider == "" || id == "" || !allow(ctx, api, ref) {
			return durable.ToolExecutionResult{}, errors.New("decision model is not allowed")
		}
		// Only the host can supply a typed receipt. Never run inference on replay.
		if check, ok := params["check"].(decisionCheck); ok {
			if check.revision != revision {
				return durable.ToolExecutionResult{}, errDecisionDenied
			}
			return durable.ToolExecutionResult{HasStructuredOutput: true, StructuredOutput: true}, nil
		}
		out, err := Decide(ctx, decisionGlobal, ref, params, api)
		if err == nil {
			out.StructuredOutput = decisionReceipt{"decisionModel": model, "revision": revision, "result": out.StructuredOutput}
		}
		return out, err
	}
}

// Decide uses the same question and answer format for scripts and direct calls.
func Decide(ctx context.Context, step string, ref durable.ModelRef, params ai.JSONObject, api durable.DecisionAPI) (durable.ToolExecutionResult, error) {
	input, err := classifierInput(params)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	answers, err := api.Decide(ctx, step, ref, input)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	out := ai.JSONObject{}
	for name, a := range answers {
		answer := ai.JSONObject{}
		switch {
		case a.Refused:
			answer["refused"] = true
		case a.Probability != nil:
			answer["probability"] = *a.Probability
		case a.Score != nil:
			answer["score"] = *a.Score
		default:
			answer["choice"] = a.Choice
		}
		if a.Confidence != nil {
			answer["confidence"] = *a.Confidence
		}
		if len(a.Probabilities) > 0 {
			answer["probabilities"] = a.Probabilities
		}
		out[name] = answer
	}
	return durable.ToolExecutionResult{HasStructuredOutput: true, StructuredOutput: ai.JSONObject{"answers": out}}, nil
}
func classifierInput(params ai.JSONObject) (ai.DecisionInput, error) {
	var req struct {
		State  ai.JSONObject `json:"state"`
		Images []struct {
			Type     string `json:"type"`
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
		} `json:"images"`
		Questions map[string]struct {
			Type         string         `json:"type"`
			Instructions string         `json:"instructions"`
			Criteria     jsontext.Value `json:"criteria"`
		} `json:"questions"`
	}
	data, err := json.Marshal(params)
	if err != nil || json.Unmarshal(data, &req, json.RejectUnknownMembers(true)) != nil || req.State == nil || len(req.Questions) == 0 {
		return ai.DecisionInput{}, errors.New("expected state and named decision questions")
	}
	state, err := json.Marshal(req.State, json.Deterministic(true))
	if err != nil {
		return ai.DecisionInput{}, errors.New("invalid decision state")
	}
	input := ai.DecisionInput{Text: string(state), Questions: map[string]ai.DecisionQuestion{}}
	for _, image := range req.Images {
		if image.Type != "image" {
			return ai.DecisionInput{}, errors.New("expected inline image")
		}
		input.Images = append(input.Images, ai.ImageContent{Data: image.Data, MimeType: image.MimeType})
	}
	for name, q := range req.Questions {
		question := ai.DecisionQuestion{Instructions: q.Instructions}
		invalid := errors.New("invalid decision question or criteria")
		if q.Instructions == "" {
			return ai.DecisionInput{}, invalid
		}
		switch q.Type {
		case "choice":
			if json.Unmarshal(q.Criteria, &question.Choices) != nil || question.Choices == nil {
				return ai.DecisionInput{}, invalid
			}
		case "score":
			if json.Unmarshal(q.Criteria, &question.Levels) != nil || question.Levels == nil {
				return ai.DecisionInput{}, invalid
			}
		case "bool":
			var labels map[string]string
			if json.Unmarshal(q.Criteria, &labels) != nil || len(labels) != 2 || labels["true"] == "" || labels["false"] == "" {
				return ai.DecisionInput{}, invalid
			}
			question.Instructions = fmt.Sprintf("%s\n\nTrue means: %s\nFalse means: %s", q.Instructions, labels["true"], labels["false"])
		default:
			return ai.DecisionInput{}, invalid
		}
		input.Questions[name] = question
	}
	return input, nil
}

const decisionGlobal = "models.classify"

var errDecisionDenied = errors.New("decision model is not allowed")

type decisionReceipt ai.JSONObject
type decisionCheck struct{ revision string }

func (i *invocation) checkDecisionResults(ctx context.Context, replay bool) error {
	for _, entry := range i.journal.Entries {
		if entry.Detail != nil && entry.Detail.Name == decisionGlobal && entry.Outcome != nil {
			if _, err := i.decisionOutcome(ctx, *entry.Outcome, replay); err != nil {
				return err
			}
		}
	}
	return nil
}

func (i *invocation) decisionOutcome(ctx context.Context, out Outcome, replay bool) (Outcome, error) {
	if out.Message != nil {
		return out, nil
	}
	var receipt struct {
		Model    ai.JSONObject  `json:"decisionModel"`
		Revision string         `json:"revision"`
		Result   jsontext.Value `json:"result"`
		Custom   jsontext.Value `json:"custom"`
	}
	if json.Unmarshal(out.Value, &receipt) != nil || receipt.Model == nil {
		// A custom ModelCall can return arbitrary data. It cannot authorize replay.
		if !replay && len(receipt.Custom) != 0 {
			return Outcome{Value: receipt.Custom}, nil
		}
		if !replay {
			return out, nil
		}
		return Outcome{}, errDecisionDenied
	}
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	if i.options.Classify == nil {
		return Outcome{}, errDecisionDenied
	}
	checked, err := i.options.Classify(ctx, receipt.Model, ai.JSONObject{"check": decisionCheck{receipt.Revision}}, i.api)
	if ctx.Err() != nil {
		return Outcome{}, ctx.Err()
	}
	if err != nil || checked.StructuredOutput != true {
		return Outcome{}, errDecisionDenied
	}
	return Outcome{Value: receipt.Result}, nil
}

// A child task and its checkpoint retain only a digest. The owning invocation
// releases the evidence even if the child never starts.
type decisionRequests struct{ pending sync.Map }
type decisionRequest struct {
	parent        durable.TaskID
	callID        string
	model, params ai.JSONObject
}

func (r *decisionRequests) tool(call ModelCall) *durable.ToolRegistration {
	return modelTool("classify", func(ctx context.Context, model, _ ai.JSONObject, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
		key, _ := model["digest"].(string)
		value, _ := r.pending.Load(key)
		req, ok := value.(*decisionRequest)
		if !ok {
			return durable.ToolExecutionResult{}, errDecisionDenied
		}
		child, err := api.GetTask(ctx, api.TaskID())
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		if child == nil || child.Owner == nil || *child.Owner != req.parent || api.CallID() != req.callID || !r.pending.CompareAndDelete(key, req) {
			return durable.ToolExecutionResult{}, errDecisionDenied
		}
		out, err := call(ctx, req.model, req.params, api)
		if err == nil && out.HasStructuredOutput {
			// A custom classifier can use any keys, including those of a receipt.
			if receipt, ok := out.StructuredOutput.(decisionReceipt); ok {
				out.StructuredOutput = ai.JSONObject(receipt)
			} else {
				out.StructuredOutput = ai.JSONObject{"custom": out.StructuredOutput}
			}
		}
		return out, err
	})
}

func decisionDigest(call Call) []byte { return fmt.Appendf(nil, `"%x"`, sha256.Sum256(call.Args)) }
func (i *invocation) decisionCall(ctx context.Context, call Call, model, params ai.JSONObject) (Outcome, durable.NestedToolExecutionResult, error) {
	var empty durable.NestedToolExecutionResult
	r := i.options.decisions
	if r == nil {
		return Outcome{}, empty, errDecisionDenied
	}
	req := &decisionRequest{parent: i.api.TaskID(), callID: fmt.Sprintf("%s/c%d", i.api.CallID(), call.ID), model: model, params: params}
	key := fmt.Sprintf("%d/%d/%x", req.parent, call.ID, sha256.Sum256(call.Args))
	if _, loaded := r.pending.LoadOrStore(key, req); loaded {
		return Outcome{}, empty, errDecisionDenied
	}
	defer r.pending.CompareAndDelete(key, req)
	raw, err := json.Marshal(ai.JSONObject{"model": ai.JSONObject{"digest": key}, "context": ai.JSONObject{}})
	if err != nil {
		return Outcome{}, empty, err
	}
	call.Args = raw
	call.Name = "__codemode_" + decisionGlobal
	return i.nested(ctx, call)
}
