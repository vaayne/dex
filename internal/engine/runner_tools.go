package engine

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	durableenv "github.com/MichaelKinsy/PiG/durable/env"
)

const runnerIDField = "runnerId"

// runnerCodingTools exposes the existing coding tools with an explicit Runner target.
func runnerCodingTools(acp AcpTools, envs *environments, base *durable.Extension) *Extension {
	byName := make(map[string]*durable.ToolRegistration, len(base.Tools))
	for _, tool := range base.Tools {
		byName[tool.Name] = tool
	}
	extension := &Extension{Name: "runner-coding-tools"}
	for _, name := range []string{"read", "write", "edit", "bash"} {
		if tool := byName[name]; tool != nil {
			extension.Tools = append(extension.Tools, runnerTool(acp, envs, tool))
		}
	}
	return extension
}

func runnerTool(acp AcpTools, envs *environments, base *durable.ToolRegistration) *durable.ToolRegistration {
	name := "runner_" + base.Name
	description := "Run " + base.Name + " on the selected Runner. " + base.Description
	schema := runnerToolSchema(base.Parameters)
	native := &durable.ToolRegistration{
		Name:                   name,
		Description:            description,
		Parameters:             schema,
		Replay:                 base.Replay,
		ExecutionMode:          base.ExecutionMode,
		OutputLimits:           base.OutputLimits,
		StructuredOutputSchema: base.StructuredOutputSchema,
		Callers:                base.Callers,
	}
	native.Execute = func(ctx context.Context, raw any, api durable.ToolExecutionApi) (durable.ToolExecutionResult, error) {
		return executeRunnerTool(ctx, raw, api, envs, base)
	}
	if base.PrepareArguments != nil {
		native.PrepareArguments = func(raw any) (any, error) {
			args, err := durable.FromJsonValue[map[string]any](raw)
			if err != nil {
				return nil, err
			}
			runnerID, ok := args[runnerIDField].(string)
			if !ok || runnerID == "" {
				return nil, errors.New("runnerId is required")
			}
			args = maps.Clone(args)
			delete(args, runnerIDField)
			prepared, err := base.PrepareArguments(args)
			if err != nil {
				return nil, err
			}
			result, err := durable.FromJsonValue[map[string]any](prepared)
			if err != nil {
				return nil, err
			}
			result[runnerIDField] = runnerID
			return result, nil
		}
	}
	return acp.Expose(native, runnerContextTool(name, description, schema, envs, base), base.Name == "read")
}

func runnerContextTool(name, description string, schema map[string]any, envs *environments, base *durable.ToolRegistration) ContextJSONTool {
	return newContextTextTool(name, description, schema, true, func(ctx context.Context, _ TaskContext, args map[string]any) (string, error) {
		acpAPI := &runnerACPAPI{}
		result, err := executeRunnerTool(ctx, args, acpAPI, envs, base)
		if err != nil {
			return "", err
		}
		parts := make([]string, 0, len(result.Output)+len(acpAPI.diagnostics)+len(result.Diagnostics)+1)
		for _, content := range result.Output {
			text, ok := content.(ai.TextContent)
			if !ok {
				return "", errors.New("runner tools require a text result")
			}
			parts = append(parts, text.Text)
		}
		if len(result.Output) == 0 && result.HasStructuredOutput {
			if text, _ := acpAPI.RetainedOutput(); text != "" {
				parts = append(parts, text)
			}
		}
		for _, note := range acpAPI.allDiagnostics() {
			parts = append(parts, note.Message)
		}
		for _, note := range result.Diagnostics {
			parts = append(parts, note.Message)
		}
		text := strings.Join(parts, "\n")
		if isToolError(result) {
			return "", errors.New(text)
		}
		return text, nil
	})
}

func executeRunnerTool(ctx context.Context, raw any, api durable.ToolExecutionApi, envs *environments, base *durable.ToolRegistration) (durable.ToolExecutionResult, error) {
	args, err := durable.FromJsonValue[map[string]any](raw)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	runnerID, ok := args[runnerIDField].(string)
	if !ok || runnerID == "" {
		return durable.ToolExecutionResult{}, errors.New("runnerId is required")
	}
	args = maps.Clone(args)
	delete(args, runnerIDField)
	acpAPI, isACP := api.(*runnerACPAPI)
	if isACP && base.PrepareArguments != nil {
		prepared, err := base.PrepareArguments(args)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		args, err = durable.FromJsonValue[map[string]any](prepared)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
	}
	target, err := envs.byID(ctx, runnerID)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	targetEnv, err := target.executionEnv(ctx, "")
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	ctx = context.WithValue(ctx, toolSessionEnvKey{}, target)
	if isACP {
		acpAPI.env = acpTextEnv{targetEnv}
		return base.Execute(ctx, args, acpAPI)
	}
	return base.Execute(ctx, args, runnerToolAPI{ToolExecutionApi: api, env: targetEnv})
}

type runnerToolAPI struct {
	durable.ToolExecutionApi
	env durableenv.ExecutionEnv
}

func (a runnerToolAPI) Env() durableenv.ExecutionEnv { return a.env }

type acpTextEnv struct {
	durableenv.ExecutionEnv
}

func (e acpTextEnv) OpenBinaryReader(ctx context.Context, path string, opts *durableenv.OpenBinaryReaderOptions) (durableenv.BinaryReader, error) {
	reader, err := e.ExecutionEnv.OpenBinaryReader(ctx, path, opts)
	if err != nil {
		return nil, err
	}
	if err := checkAcpTextPrefix(ctx, reader); err != nil {
		_ = reader.Close(context.WithoutCancel(ctx))
		return nil, err
	}
	return reader, nil
}

type runnerACPAPI struct {
	durable.ToolExecutionApi
	env         durableenv.ExecutionEnv
	mu          sync.Mutex
	output      strings.Builder
	diagnostics []durable.ToolDiagnostic
}

func (a *runnerACPAPI) Env() durableenv.ExecutionEnv { return a.env }

func (a *runnerACPAPI) Agent(context.Context) (durable.Agent, error) {
	return durable.Agent{}, errors.New("ACP file tools cannot read images; use a UTF-8 text file")
}

func (a *runnerACPAPI) Output(chunk any, _ ...durableenv.ShellOutputSkip) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch typed := chunk.(type) {
	case string:
		a.output.WriteString(typed)
	case []byte:
		a.output.Write(typed)
	}
}

func (a *runnerACPAPI) OutputWindow() *durableenv.ShellOutputWindow { return nil }

func (a *runnerACPAPI) RetainedOutput() (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.output.String(), false
}

func (a *runnerACPAPI) Diagnostic(d durable.ToolDiagnostic) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.diagnostics = append(a.diagnostics, d)
}

func (a *runnerACPAPI) allDiagnostics() []durable.ToolDiagnostic {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.diagnostics)
}

func runnerToolSchema(base map[string]any) map[string]any {
	schema := maps.Clone(base)
	properties, _ := schema["properties"].(map[string]any)
	properties = maps.Clone(properties)
	properties[runnerIDField] = map[string]any{
		"type":        "string",
		"minLength":   1,
		"description": "local or a registered Runner ID from runner_list.",
	}
	schema["properties"] = properties
	required, _ := schema["required"].([]any)
	schema["required"] = append(slices.Clone(required), runnerIDField)
	schema["additionalProperties"] = false
	return schema
}
