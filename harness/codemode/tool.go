// Package codemode runs replay-safe JavaScript as a Durable tool.
package codemode

import (
	"context"
	"errors"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

const ToolName = "codemode"

type ToolOptions struct {
	Sandbox                  *Sandbox
	Globals                  []HostGlobal
	Classify, GenerateImages ModelCall
	decisions                *decisionRequests
}

type ToolInput struct {
	Code string `json:"code"`
}

func CreateTool(options ToolOptions) *durable.ToolRegistration {
	return &durable.ToolRegistration{
		Name:         ToolName,
		Description:  "Run JavaScript in a sandbox. Pass the body of an async function. Use await tools.<name>(args) to call tools and await api(...) to discover them. Use return, text(), console.log(), or image() for output. Use store(key, value) and load(key) for conversation state. An optional first line // @options: {\"max_output_tokens\":10000,\"timeout_ms\":60000} sets limits.",
		Parameters:   ai.JSONObject{"type": "object", "properties": map[string]any{"code": map[string]any{"type": "string", "description": "Raw JavaScript source."}}, "required": []string{"code"}},
		Replay:       durable.ReplaySafe,
		Callers:      []durable.ToolCaller{durable.CallerModel},
		OutputLimits: &durable.ToolOutputLimits{MaxBytes: new(4 << 20), MaxLines: new(100_000)},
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
	if options.Classify != nil {
		options.decisions = new(decisionRequests)
	}
	ext := &durable.Extension{
		Name:  ToolName,
		Tools: []*durable.ToolRegistration{CreateTool(options)},
	}
	if options.Classify != nil {
		ext.Tools = append(ext.Tools, options.decisions.tool(options.Classify))
	}
	if options.GenerateImages != nil {
		ext.Tools = append(ext.Tools, modelTool("generateImages", options.GenerateImages))
	}
	return ext
}
