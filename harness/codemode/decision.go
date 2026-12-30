package codemode

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

// DecisionClassifier adapts a trusted host policy to ToolOptions.Classify.
// The policy must check the current caller and both IDs on every new call.
// A nil policy leaves models.classify disabled.
func DecisionClassifier(allow func(context.Context, durable.ToolExecutionAPI, durable.ModelRef) bool) ModelCall {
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
		input, err := classifierInput(params)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		answers, err := api.Decide(ctx, "models.classify", ref, input)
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
			if a.Probabilities != nil {
				answer["probabilities"] = a.Probabilities
			}
			out[name] = answer
		}
		return durable.ToolExecutionResult{HasStructuredOutput: true, StructuredOutput: ai.JSONObject{"answers": out}}, nil
	}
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
