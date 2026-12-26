package tools

import (
	"context"
	"errors"
	"fmt"

	"github.com/vaayne/dex/internal/durable"
	"github.com/vaayne/dex/internal/durable/env"
)

type BashExecution struct {
	Command    string
	Cwd        string
	Timeout    *float64
	Env        map[string]string
	InheritEnv *bool
}
type BashToolOptions struct {
	Prepare func(context.Context, *BashExecution, durable.ToolExecutionAPI) error
}
type bashInput struct {
	Command string   `json:"command"`
	Timeout *float64 `json:"timeout,omitempty"`
}

func CreateBashTool(options *BashToolOptions) *durable.ToolRegistration {
	tool := register("bash", "Run a command in the current environment and return its output.", map[string]any{
		"command": textProperty("Shell command."),
		"timeout": map[string]any{"type": []string{"number", "null"}, "exclusiveMinimum": 0, "description": "Timeout in seconds."},
	}, []string{"command"}, durable.ReplayUnsafe, func(ctx context.Context, raw any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
		input, err := durable.FromJSONValue[bashInput](raw)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		execution, err := environment(api)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		request := BashExecution{Command: input.Command, Timeout: input.Timeout}
		if options != nil && options.Prepare != nil {
			if err := options.Prepare(ctx, &request, api); err != nil {
				return durable.ToolExecutionResult{}, err
			}
		}
		done, err := execution.Exec(ctx, request.Command, &env.ShellExecOptions{
			Cwd: request.Cwd, Env: request.Env, InheritEnv: request.InheritEnv, Timeout: request.Timeout, Window: api.OutputWindow(),
			Spill: &env.ShellSpillOptions{AfterBytes: 50 * 1024, AfterLines: 2000},
			OnOutput: func(_ context.Context, text string, info env.ShellOutputInfo) {
				if info.Skipped != nil {
					api.Output(text, *info.Skipped)
					return
				}
				api.Output(text)
			},
		})
		text, truncated := api.RetainedOutput()
		if truncated && done.SpillPath != "" {
			text += "\nFull output: " + done.SpillPath
		}
		result := textResult(text)
		if err != nil {
			result.IsError = new(true)
			msg := err.Error()
			if execErr, ok := errors.AsType[*env.ExecutionError](err); ok && execErr.Code == env.ExecutionErrorTimeout {
				if request.Timeout != nil {
					msg = fmt.Sprintf("Command timed out after %g seconds.", *request.Timeout)
				} else {
					msg = "Command timed out."
				}
			}
			result.Diagnostics = []durable.ToolDiagnostic{{Severity: durable.DiagnosticError, Message: msg}}
		} else {
			result.HasStructuredOutput = true
			result.StructuredOutput = map[string]any{
				"output":    text,
				"truncated": truncated,
				"exitCode":  done.ExitCode,
			}
			if done.ExitCode != 0 {
				result.IsError = new(true)
				result.Diagnostics = []durable.ToolDiagnostic{{Severity: durable.DiagnosticError, Message: fmt.Sprintf("Command exited with code %d.", done.ExitCode)}}
			}
		}
		return result, nil
	})
	tool.OutputLimits = &durable.ToolOutputLimits{Retain: durable.RetainTail}
	return tool
}
