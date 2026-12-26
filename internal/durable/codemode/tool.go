// Package codemode runs replay-safe JavaScript as a Durable tool.
package codemode

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/vaayne/dex/internal/ai"
	cm "github.com/vaayne/dex/internal/codemode"
	"github.com/vaayne/dex/internal/durable"
)

const ToolName = "codemode"

// Global is a script host function whose result is journaled before delivery.
type Global struct {
	Name    string
	Spread  bool
	Execute func(context.Context, json.RawMessage, durable.ToolExecutionAPI) (json.RawMessage, error)
}

type ToolOptions struct {
	Sandbox      *cm.Sandbox
	InlineBudget *int
	Models       *bool
	Globals      []Global
}

type ToolInput struct {
	Code string `json:"code"`
}

func CreateTool(options ToolOptions) *durable.ToolRegistration {
	return &durable.ToolRegistration{
		Name:                ToolName,
		Description:         "Run JavaScript in a sandbox. Pass the body of an async function. Use await tools.<name>(args) to call tools and await api(...) to discover them. Use return, text(), console.log(), or image() for output. Use store(key, value) and load(key) for conversation state. An optional first line // @options: {\"max_output_tokens\":10000,\"timeout_ms\":60000} sets limits.",
		Parameters:          ai.JSONObject{"type": "object", "properties": map[string]any{"code": map[string]any{"type": "string", "description": "Raw JavaScript source."}}, "required": []string{"code"}},
		ConstrainedSampling: map[string]any{"type": "grammar", "variants": map[string]string{"openai_lark": cm.CodemodeSourceGrammar}},
		Replay:              durable.ReplaySafe,
		Callers:             []durable.ToolCaller{durable.CallerModel},
		OutputLimits:        &durable.ToolOutputLimits{MaxBytes: new(4 << 20), MaxLines: new(100_000)},
		Execute: func(ctx context.Context, args any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
			input, err := durable.FromJSONValue[ToolInput](args)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			if options.Sandbox == nil {
				return durable.ToolExecutionResult{}, errors.New("code mode needs a sandbox")
			}
			return (&invocation{api: api, options: options}).execute(ctx, input)
		},
	}
}

func CreateExtension(options ToolOptions) *durable.Extension {
	return &durable.Extension{
		Name:  ToolName,
		Tools: []*durable.ToolRegistration{CreateTool(options)},
		Sections: []*durable.PromptSection{{
			Key: ToolName,
			Render: func(_ context.Context, input durable.PromptInput) (*string, error) {
				budget := 3000
				if options.InlineBudget != nil {
					budget = *options.InlineBudget
				}
				if budget <= 0 {
					return nil, nil
				}
				section := catalogOf(input.Agent).section(budget)
				if section == "" {
					return nil, nil
				}
				return &section, nil
			},
		}},
	}
}
