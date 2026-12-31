package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/codemode"
	"github.com/vaayne/dex/harness/durable"
)

type cliDecision struct {
	h  harness.Harness
	id durable.ConversationID
}

func (c cliDecision) Decide(ctx context.Context, _ string, model durable.ModelRef, in ai.DecisionInput) (map[string]ai.DecisionAnswer, error) {
	return c.h.DecideForConversation(ctx, c.id, model, in)
}

func (a *Bots) decisionTools(ctx context.Context, botID string, cli CLITools, lookup func(context.Context, string, string) (string, string, string, error), provider func(context.Context, string, string, string) (ai.ProviderConfig, error)) (*Extension, codemode.ModelCall, []ai.ProviderConfig) {
	if botID == "" || lookup == nil || provider == nil {
		return nil, nil, nil
	}
	id, model, revision, err := lookup(ctx, botID, "decision")
	if err != nil || id == "" || model == "" || revision == "" {
		return nil, nil, nil
	}
	p, err := provider(ctx, botID, "decision", revision)
	if err != nil || p.ID != id || !slices.Contains(p.Models, model) || p.ValidateCredentials() != nil {
		return nil, nil, nil
	}
	ref := durable.ModelRef{Provider: id, ModelID: model}
	current := func(ctx context.Context) bool {
		if ctx.Err() != nil {
			return false
		}
		i, m, v, err := lookup(ctx, botID, "decision")
		return err == nil && i == id && m == model && v == revision
	}
	classify := codemode.BoundDecisionClassifier(revision, func(ctx context.Context, _ durable.ToolExecutionAPI, want durable.ModelRef) bool {
		return want == ref && current(ctx)
	})
	question := ObjectSchema([]string{"type", "instructions", "criteria"}, ai.JSONObject{
		"type":         ai.JSONObject{"type": "string", "enum": []string{"bool", "choice", "score"}},
		"instructions": ai.JSONObject{"type": "string"},
		"criteria": ai.JSONObject{"anyOf": []any{
			ai.JSONObject{"type": "object", "additionalProperties": ai.JSONObject{"type": "string"}},
			ai.JSONObject{"type": "array", "items": ai.JSONObject{"type": "string"}},
		}},
	})
	image := ObjectSchema([]string{"type", "data", "mimeType"}, ai.JSONObject{
		"type":     ai.JSONObject{"type": "string", "const": "image"},
		"data":     ai.JSONObject{"type": "string"},
		"mimeType": ai.JSONObject{"type": "string", "enum": []string{"image/png", "image/jpeg"}},
	})
	tool := &durable.ToolRegistration{
		Name:        "decide",
		Binding:     fmt.Sprintf("%q/%q/%q/%q", botID, id, model, revision),
		Description: "Ask named questions about state. This can incur a charge. Answers grant no authority. Check refused before use. For bool use true and false labels. For choice map names to descriptions. For score list levels from low to high.",
		Replay:      durable.ReplayUnsafe,
		Callers:     []durable.ToolCaller{durable.CallerModel},
		Parameters: ObjectSchema([]string{"state", "questions"}, ai.JSONObject{
			"state":     ai.JSONObject{"type": "object"},
			"questions": ai.JSONObject{"type": "object", "additionalProperties": question},
			"images":    ai.JSONObject{"type": "array", "items": image},
		}),
		StructuredOutputSchema: ai.JSONObject{"type": "object"},
	}
	tool.Available = current
	denied := errors.New("decision model is not allowed")
	invoke := func(ctx context.Context, args any, api durable.DecisionAPI) (durable.ToolExecutionResult, error) {
		var empty durable.ToolExecutionResult
		params, ok := args.(map[string]any)
		if !ok || !current(ctx) {
			return empty, denied
		}
		out, err := codemode.Decide(ctx, "decide", ref, params, api)
		if err != nil {
			return empty, err
		}
		if !current(ctx) {
			return empty, denied
		}
		data, err := json.Marshal(out.StructuredOutput)
		if err != nil {
			return empty, err
		}
		out.Output = []ai.ToolResultMessageContent{ai.TextContent{Text: string(data)}}
		return out, nil
	}
	tool.Execute = func(ctx context.Context, args any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
		return invoke(ctx, args, api)
	}
	if cli.tools != nil {
		cli.tools[tool] = cliMCPTool{tool: ContextJSONTool{description: tool.Description, schema: tool.Parameters}, rich: func(ctx context.Context, source TaskContext, args map[string]any) (durable.ToolExecutionResult, error) {
			resource, err := a.toolResources(ctx, source)
			if err != nil {
				return durable.ToolExecutionResult{}, denied
			}
			if source.BotID != botID || source.ConversationID <= 0 || resource == nil || resource.cli.tools.tools[tool].rich == nil {
				return durable.ToolExecutionResult{}, denied
			}
			if err := a.checkProfile(ctx, Ref{BotID: source.BotID, ID: source.ConversationID}); err != nil {
				return durable.ToolExecutionResult{}, denied
			}
			return invoke(ctx, args, cliDecision{resource.harness, durable.ConversationID(source.ConversationID)})
		}}
	}
	return &Extension{Name: "decision", Wraps: []durable.Wrap{durable.ToolWrap{Tool: "__codemode_models.classify", Wrap: func(t *durable.ToolRegistration) *durable.ToolRegistration {
		wrapped := *t
		wrapped.Available = current
		return &wrapped
	}}}, Tools: []*durable.ToolRegistration{tool}}, classify, []ai.ProviderConfig{p}
}
