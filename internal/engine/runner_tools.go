package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	durableenv "github.com/MichaelKinsy/PiG/durable/env"
	"github.com/recally-io/dex/internal/runner"
)

const runnerIDField = "runnerId"

const runnerToolGuide = "Default file and shell tools run on this Runner. To read, edit, or run commands on another Runner, call runner_list to confirm its runnerId, then use runner_read, runner_write, runner_edit, or runner_bash (relative paths resolve from that Runner's bot workspace)."

// runnerCodingTools exposes the existing coding tools with an explicit Runner target.
func runnerCodingTools(botID string, acp AcpTools, envs *environments, base *durable.Extension) *Extension {
	byName := make(map[string]*durable.ToolRegistration, len(base.Tools))
	for _, tool := range base.Tools {
		byName[tool.Name] = tool
	}
	extension := &Extension{
		Name: "runner-coding-tools",
		Sections: []*durable.PromptSection{
			acp.ExposeSection(&durable.PromptSection{
				Key: "runner-tools",
				Tag: new(false),
				Render: func(ctx context.Context, input durable.PromptInput) (*string, error) {
					if id := envs.currentRunnerID(ctx, int64(input.ConversationId)); id != "" {
						return new(fmt.Sprintf("Current runner: %s. %s", id, runnerToolGuide)), nil
					}
					return new("This session uses the bot's default Runner (call runner_list to check its runnerId). " + runnerToolGuide), nil
				},
			}),
		},
	}
	for _, name := range []string{"read", "write", "edit", "bash"} {
		if tool := byName[name]; tool != nil {
			extension.Tools = append(extension.Tools, runnerTool(botID, acp, envs, tool))
		}
	}
	return extension
}

func runnerTool(botID string, acp AcpTools, envs *environments, base *durable.ToolRegistration) *durable.ToolRegistration {
	name := "runner_" + base.Name
	description := "Run " + base.Name + " on the selected Runner. " + base.Description
	schema := runnerToolSchema(base.Parameters)
	return newContextTextTool(name, description, schema, true, func(ctx context.Context, _ TaskContext, args map[string]any) (string, error) {
		return executeRunnerTool(ctx, args, envs, base)
	}).AcpNative(botID, acp, base.Name == "read")
}

func executeRunnerTool(ctx context.Context, args map[string]any, envs *environments, base *durable.ToolRegistration) (string, error) {
	runnerID, ok := args[runnerIDField].(string)
	if !ok || runnerID == "" {
		return "", errors.New("runnerId is required")
	}
	args = maps.Clone(args)
	delete(args, runnerIDField)
	if base.PrepareArguments != nil {
		prepared, err := base.PrepareArguments(args)
		if err != nil {
			return "", err
		}
		args, err = durable.FromJsonValue[map[string]any](prepared)
		if err != nil {
			return "", err
		}
	}
	target, err := envs.byID(ctx, runnerID)
	if err != nil {
		return "", err
	}
	targetEnv, err := target.executionEnv(ctx, "")
	if err != nil {
		return "", err
	}
	api := &runnerToolAPI{env: acpTextEnv{targetEnv}}
	ctx = context.WithValue(ctx, toolSessionEnvKey{}, target)
	result, err := base.Execute(ctx, args, api)
	if err != nil {
		return "", err
	}
	apiDiagnostics := api.allDiagnostics()
	parts := make([]string, 0, len(result.Output)+len(apiDiagnostics)+len(result.Diagnostics)+1)
	for _, content := range result.Output {
		text, ok := content.(ai.TextContent)
		if !ok {
			return "", errors.New("runner tools require a text result")
		}
		parts = append(parts, text.Text)
	}
	if len(result.Output) == 0 && result.HasStructuredOutput {
		if text, _ := api.RetainedOutput(); text != "" {
			parts = append(parts, text)
		}
	}
	for _, note := range apiDiagnostics {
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
}

func (e *environments) currentRunnerID(ctx context.Context, conversationID int64) string {
	if project, ok := AcpProjectForTool(ctx); ok && project.RunnerID != "" {
		return project.RunnerID
	}
	if e == nil {
		return ""
	}
	if e.selected != nil && conversationID > 0 {
		if id, err := e.selected(ctx, Ref{BotID: e.botID, ID: conversationID}); err == nil && id != "" {
			return id
		}
	}
	e.mu.Lock()
	own := e.own
	e.mu.Unlock()
	if own != nil && own.Kind() == runner.KindLocal {
		return runner.LocalID
	}
	return ""
}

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

type runnerToolAPI struct {
	durable.ToolExecutionApi
	env         durableenv.ExecutionEnv
	mu          sync.Mutex
	output      strings.Builder
	diagnostics []durable.ToolDiagnostic
}

func (a *runnerToolAPI) Env() durableenv.ExecutionEnv { return a.env }

func (a *runnerToolAPI) Agent(context.Context) (durable.Agent, error) {
	return durable.Agent{}, errors.New("runner tools cannot read images; use a UTF-8 text file")
}

func (a *runnerToolAPI) Output(chunk any, _ ...durableenv.ShellOutputSkip) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch typed := chunk.(type) {
	case string:
		a.output.WriteString(typed)
	case []byte:
		a.output.Write(typed)
	}
}

func (a *runnerToolAPI) OutputWindow() *durableenv.ShellOutputWindow { return nil }

func (a *runnerToolAPI) RetainedOutput() (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.output.String(), false
}

func (a *runnerToolAPI) Diagnostic(d durable.ToolDiagnostic) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.diagnostics = append(a.diagnostics, d)
}

func (a *runnerToolAPI) allDiagnostics() []durable.ToolDiagnostic {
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
