package codemode

import (
	"context"
	"encoding/json/v2"
	"errors"
	"strings"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

// HostGlobal is a journaled query. Use a nested tool for operations with side effects.
type HostGlobal struct {
	Name    string
	Spread  bool
	Execute func(context.Context, any, durable.ToolExecutionAPI) (any, error)
}

// ModelCall must check the caller's current permissions before using the requested model.
type ModelCall func(context.Context, ai.JSONObject, ai.JSONObject, durable.ToolExecutionAPI) (durable.ToolExecutionResult, error)

const modelPrefix = "__codemode_models."

func modelTool(name string, call ModelCall) *durable.ToolRegistration {
	return &durable.ToolRegistration{
		Name:                   modelPrefix + name,
		Description:            "Host model operation for Code Mode.",
		Callers:                []durable.ToolCaller{durable.CallerTools},
		Replay:                 durable.ReplayUnsafe,
		Parameters:             ai.JSONObject{"type": "object", "properties": ai.JSONObject{"model": ai.JSONObject{"type": "object"}, "context": ai.JSONObject{"type": "object"}}, "required": []string{"model", "context"}},
		StructuredOutputSchema: ai.JSONObject{"type": "object"},
		Execute: func(ctx context.Context, args any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
			input, err := durable.FromJSONValue[struct {
				Model   ai.JSONObject `json:"model"`
				Context ai.JSONObject `json:"context"`
			}](args)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			if input.Model == nil || input.Context == nil {
				return durable.ToolExecutionResult{}, errors.New("expected a model and context")
			}
			return call(ctx, input.Model, input.Context, api)
		},
	}
}

func (i *invocation) declareGlobals(agent durable.Agent) {
	for _, g := range i.options.Globals {
		i.start.Globals = append(i.start.Globals, Global{Name: g.Name, Spread: g.Spread})
	}
	for _, tool := range agent.Callable {
		if tool != nil && (tool.Name == modelPrefix+"classify" || tool.Name == modelPrefix+"generateImages") {
			i.start.Globals = append(i.start.Globals, Global{Name: strings.TrimPrefix(tool.Name, "__codemode_"), Spread: true})
		}
	}
}

func (i *invocation) invokeGlobal(ctx context.Context, call Call) (Outcome, error) {
	for _, global := range i.options.Globals {
		if global.Name != call.Name {
			continue
		}
		var input any
		if len(call.Args) > 0 {
			if err := json.Unmarshal(call.Args, &input); err != nil {
				return Outcome{}, err
			}
		}
		if global.Execute == nil {
			return Outcome{Message: new("host query unavailable")}, nil
		}
		value, err := global.Execute(ctx, input, i.api)
		if err != nil {
			return Outcome{Message: new(err.Error())}, nil //nolint:nilerr // Deliver a rejected host query to JavaScript.
		}
		data, err := json.Marshal(value)
		return Outcome{Value: data}, err
	}
	return i.discover(call)
}

func (i *invocation) modelCall(ctx context.Context, call Call) (Outcome, durable.NestedToolExecutionResult, error) {
	var args []ai.JSONObject
	if json.Unmarshal(call.Args, &args) != nil || len(args) != 2 || args[0] == nil || args[1] == nil {
		return Outcome{Message: new("expected a model and context")}, durable.NestedToolExecutionResult{}, nil
	}
	select {
	case i.modelSlots <- struct{}{}:
		defer func() { <-i.modelSlots }()
	case <-ctx.Done():
		return Outcome{}, durable.NestedToolExecutionResult{}, ctx.Err()
	}
	if call.Name == imageGlobal {
		return i.imageCall(ctx, call, args[0], args[1])
	}
	if call.Name == decisionGlobal {
		return i.decisionCall(ctx, call, args[0], args[1])
	}
	raw, err := json.Marshal(ai.JSONObject{"model": args[0], "context": args[1]})
	if err != nil {
		return Outcome{}, durable.NestedToolExecutionResult{}, err
	}
	call.Args = raw
	call.Name = "__codemode_" + call.Name
	return i.nested(ctx, call)
}
