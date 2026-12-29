package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	durableenv "github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/harness/output"
	"github.com/vaayne/dex/harness/tools"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/vault"
)

const runnerIDField = "runnerId"

const runnerToolGuide = "Use your file and shell tools here. For another Runner, use runner_read, runner_write, runner_edit, or runner_bash with runnerId from runner_list. Relative paths then start in that Runner's Bot workspace."
const cliDirectRunnerTools = " In Connected CLI, call these four Runner tools directly without tool_search."

func formatRunnerPrompt(name, id string) string {
	if id == "" {
		return "You work on the Bot's default Runner. " + runnerToolGuide
	}
	if name != "" && name != id {
		return "You work on Runner " + name + " (" + id + "). " + runnerToolGuide
	}
	return "You work on Runner " + id + ". " + runnerToolGuide
}

// runnerCodingTools exposes the existing coding tools with an explicit Runner target.
func runnerCodingTools(cli CLITools, envs *environments, base *durable.Extension) *Extension {
	byName := make(map[string]*durable.ToolRegistration, len(base.Tools))
	for _, tool := range base.Tools {
		byName[tool.Name] = tool
	}
	extension := &Extension{
		Name: "runner-coding-tools",
		Sections: []*durable.PromptSection{
			cli.ExposeSection(&durable.PromptSection{
				Key: "runner-tools",
				Render: func(ctx context.Context, input durable.PromptInput) (*string, error) {
					name, id := envs.currentRunner(ctx, int64(input.ConversationID))
					project, connected := CLIProjectForTool(ctx)
					if project.Remote {
						return new(fmt.Sprintf("Your workdir is on Runner %s at %q. Use runner_read, runner_write, runner_edit, and runner_bash for all file and shell work. Omit runnerId to start in the workdir."+
							cliDirectRunnerTools, id, project.Cwd)), nil
					}
					prompt := formatRunnerPrompt(name, id)
					if connected {
						prompt += cliDirectRunnerTools
					}
					return new(prompt), nil
				},
			}),
		},
	}
	for _, name := range []string{"read", "write", "edit", "bash"} {
		if tool := byName[name]; tool != nil {
			extension.Tools = append(extension.Tools, runnerTool(cli, envs, tool))
		}
	}
	return extension
}

func runnerTool(cli CLITools, envs *environments, base *durable.ToolRegistration) *durable.ToolRegistration {
	name := "runner_" + base.Name
	description := "Run " + base.Name + " in the current workdir, or on the Runner named by runnerId. " + base.Description
	schema := runnerToolSchema(base.Parameters)
	reg := &durable.ToolRegistration{
		Replay:                 base.Replay,
		ExecutionMode:          base.ExecutionMode,
		OutputLimits:           base.OutputLimits,
		StructuredOutputSchema: base.StructuredOutputSchema,
		PrepareArguments: func(raw any) (any, error) {
			args, err := durable.FromJSONValue[map[string]any](raw)
			if err != nil || args == nil {
				return raw, nil //nolint:nilerr // Schema validation reports malformed arguments.
			}
			runnerID, hasRunner := args[runnerIDField]
			prepared, err := prepareRunnerArgs(base, args)
			if err != nil {
				return nil, err
			}
			if hasRunner {
				prepared[runnerIDField] = runnerID
			}
			return prepared, nil
		},
		Execute: func(ctx context.Context, raw any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
			args, err := durable.FromJSONValue[map[string]any](raw)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			runnerID, args := splitRunnerArgs(args)
			if runnerID == "" {
				// The Session environment already has the workdir, as for the native tools.
				return base.Execute(ctx, args, api)
			}
			if envs.sourceID != nil {
				source, err := sourceContext(ctx, api, envs.botID)
				if err != nil {
					return durable.ToolExecutionResult{}, err
				}
				id, err := envs.sourceID(ctx, source)
				if err != nil {
					return durable.ToolExecutionResult{}, err
				}
				ctx = runner.WithSession(ctx, id)
			}
			target, err := envs.byID(ctx, runnerID)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			// Relative paths start in the Bot workspace of the target Runner.
			env, err := target.executionEnv(ctx, "")
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			ctx = context.WithValue(ctx, toolSessionEnvKey{}, target)
			return base.Execute(ctx, args, runnerEnvAPI{ToolExecutionAPI: api, env: env})
		},
	}
	reg.Name, reg.Description, reg.Parameters = name, description, schema
	// CLI calls need the same behavior without a Harness call, so they use a buffer API.
	cli.exposeRich(reg, ContextJSONTool{name: name, description: description, schema: schema}, base.Name == "read",
		func(ctx context.Context, source TaskContext, args map[string]any) (durable.ToolExecutionResult, error) {
			if envs.sourceID != nil {
				id, err := envs.sourceID(ctx, source)
				if err != nil {
					return durable.ToolExecutionResult{}, err
				}
				ctx = runner.WithSession(ctx, id)
			}
			return executeRunnerToolForCLI(ctx, args, envs, base)
		})
	return reg
}

// runnerEnvAPI changes only the environment of a tool call.
type runnerEnvAPI struct {
	durable.ToolExecutionAPI
	env durableenv.ExecutionEnv
}

func (a runnerEnvAPI) Env() durableenv.ExecutionEnv { return a.env }

// splitRunnerArgs returns an empty Runner ID when the call targets the workdir.
func splitRunnerArgs(args map[string]any) (string, map[string]any) {
	runnerID, _ := args[runnerIDField].(string)
	args = maps.Clone(args)
	delete(args, runnerIDField)
	return strings.TrimSpace(runnerID), args
}

// prepareRunnerArgs applies the argument repair of the base tool to a copy.
func prepareRunnerArgs(base *durable.ToolRegistration, args map[string]any) (map[string]any, error) {
	args = maps.Clone(args)
	if base.PrepareArguments == nil {
		return args, nil
	}
	prepared, err := base.PrepareArguments(args)
	if err != nil {
		return nil, err
	}
	return durable.FromJSONValue[map[string]any](prepared)
}

// executeRunnerToolForCLI runs the base tool outside a Harness call. The result keeps images and
// structured output. A bash call returns its output when the command ends.
func executeRunnerToolForCLI(ctx context.Context, args map[string]any, envs *environments, base *durable.ToolRegistration) (durable.ToolExecutionResult, error) {
	runnerID, args := splitRunnerArgs(args)
	args, err := prepareRunnerArgs(base, args)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	// Without runnerId, use the workdir that the grant pinned. Relative paths then start there.
	var cwd string
	if runnerID == "" {
		project, ok := CLIProjectForTool(ctx)
		if !ok || project.RunnerID == "" {
			return durable.ToolExecutionResult{}, errors.New("runnerId is required")
		}
		runnerID, cwd = project.RunnerID, project.Cwd
	}
	target, err := envs.byID(ctx, runnerID)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	targetEnv, err := target.executionEnv(ctx, cwd)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	api := newRunnerToolAPI(targetEnv, base)
	ctx = context.WithValue(ctx, toolSessionEnvKey{}, target)
	result, err := base.Execute(ctx, args, api)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	if len(result.Output) == 0 && result.HasStructuredOutput {
		if text, _ := api.RetainedOutput(); text != "" {
			result.Output = []ai.ToolResultMessageContent{ai.TextContent{Text: text}}
		}
	}
	result.Diagnostics = append(api.allDiagnostics(), result.Diagnostics...)
	return result, nil
}

func (e *environments) currentRunner(ctx context.Context, conversationID int64) (name, id string) {
	if project, ok := CLIProjectForTool(ctx); ok && project.RunnerID != "" {
		return e.describeRunner(ctx, project.RunnerID)
	}
	if e == nil {
		return "", ""
	}
	if e.selected != nil && conversationID > 0 {
		if sel, err := e.selected(ctx, Ref{BotID: e.botID, ID: conversationID}); err == nil && sel != "" {
			return e.describeRunner(ctx, sel)
		}
	}
	if p, ok := e.provider.(botRunnerResolver); ok {
		if res, err := p.ResolveForBot(ctx, e.botID, ""); err == nil && res.ID != "" {
			return res.Name, res.ID
		}
	}
	e.mu.Lock()
	own := e.own
	e.mu.Unlock()
	if own != nil && own.Kind() == runner.KindLocal {
		return runner.LocalID, runner.LocalID
	}
	return "", ""
}

func (e *environments) describeRunner(ctx context.Context, ref string) (name, id string) {
	if e != nil {
		if res, err := resolveProviderRunner(ctx, e.provider, ref); err == nil && res.ID != "" {
			return res.Name, res.ID
		}
	}
	ref = strings.TrimSpace(ref)
	if strings.EqualFold(ref, runner.LocalID) {
		return runner.LocalID, runner.LocalID
	}
	return "", ref
}

type runnerToolAPI struct {
	durable.ToolExecutionAPI
	env         durableenv.ExecutionEnv
	window      *durableenv.ShellOutputWindow
	mu          sync.Mutex
	output      *output.Buffer
	diagnostics []durable.ToolDiagnostic
}

func newRunnerToolAPI(env durableenv.ExecutionEnv, base *durable.ToolRegistration) *runnerToolAPI {
	limits := harness.ToolOutputLimits(base)
	api := &runnerToolAPI{
		env:    env,
		output: output.NewOutputBuffer(limits),
	}
	if limits.Retain == string(durable.RetainTail) {
		api.window = &durableenv.ShellOutputWindow{
			MaxBytes:       limits.MaxBytes,
			MaxLines:       limits.MaxLines,
			BytesPerSecond: output.ProgressBytesPerSecond,
		}
	}
	return api
}

func (a *runnerToolAPI) Env() durableenv.ExecutionEnv { return a.env }

// Agent has no model, so PiG applies its default image limits and returns the image.
func (a *runnerToolAPI) Agent(context.Context) (durable.Agent, error) {
	return durable.Agent{}, nil
}

func (a *runnerToolAPI) Output(chunk any, skipped ...durableenv.ShellOutputSkip) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var skip *output.Skip
	if len(skipped) > 0 {
		s := output.Skip(skipped[0])
		skip = &s
	}
	_, _ = a.output.Push(chunk, skip)
}

func (a *runnerToolAPI) OutputWindow() *durableenv.ShellOutputWindow { return a.window }

func (a *runnerToolAPI) RetainedOutput() (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	snapshot := a.output.Snapshot()
	return snapshot.Text, snapshot.DroppedBytes > 0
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
		"description": "Omit it to work in the current workdir. Otherwise local, a registered Runner ID, or a unique Runner name from runner_list; relative paths then start in the Bot workspace of that Runner.",
	}
	schema["properties"] = properties
	schema["additionalProperties"] = false
	return schema
}

// AccountRunnerTools exposes runner_read, runner_write, runner_edit, and runner_bash
// for both native API turns and Connected CLI turns in account mode.
func AccountRunnerTools(runtime string, cli CLITools, open func(context.Context, TaskContext, string, map[string]string, bool) (durableenv.ExecutionEnv, vault.Snapshot, func(), error)) *Extension {
	bash := tools.CreateBashTool(nil)
	bash.PrepareArguments = bashDefaultTimeout(600)
	if props, ok := bash.Parameters["properties"].(map[string]any); ok {
		props["env"] = CommandEnvSchema("Environment variables for this call only. Use vault:NAME for secrets.")
		props["vault"] = CommandVaultSchema()
	}
	readTool := tools.CreateReadTool(nil)
	writeTool := tools.CreateWriteTool()
	protectSkillTool(writeTool)
	editTool := tools.CreateEditTool()
	protectSkillTool(editTool)

	run := func(ctx context.Context, base *durable.ToolRegistration, call TaskContext, rawArgs map[string]any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
		runnerID, args := splitRunnerArgs(rawArgs)
		args, err := prepareRunnerArgs(base, args)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		var extra map[string]string
		var all bool
		if base.Name == "bash" {
			extra, err = durable.FromJSONValue[map[string]string](args["env"])
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			all, _ = args["vault"].(bool)
			delete(args, "env")
			delete(args, "vault")
		}
		execution, secrets, release, err := open(ctx, call, runnerID, extra, all)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		defer release()
		if api == nil || secrets.HasMask() {
			buf := newRunnerToolAPI(execution, base)
			result, execErr := base.Execute(ctx, args, buf)
			if len(result.Diagnostics) == 0 {
				result.Diagnostics = buf.allDiagnostics()
			}
			if secrets.HasMask() {
				for i, block := range result.Output {
					if part, ok := block.(ai.TextContent); ok {
						part.Text = secrets.Mask(part.Text)
						result.Output[i] = part
					}
				}
				for i := range result.Diagnostics {
					result.Diagnostics[i].Message = secrets.Mask(result.Diagnostics[i].Message)
				}
				if result.HasStructuredOutput {
					result.StructuredOutput = maskVaultJSON(result.StructuredOutput, secrets)
				}
			}
			return result, execErr
		}
		return base.Execute(ctx, args, hostToolAPI{ToolExecutionAPI: api, execution: execution})
	}

	extension := &Extension{
		Name: "runner-coding-tools",
		Sections: []*durable.PromptSection{
			cli.ExposeSection(&durable.PromptSection{
				Key: "runner-tools",
				Render: func(ctx context.Context, _ durable.PromptInput) (*string, error) {
					project, connected := CLIProjectForTool(ctx)
					if !connected {
						return new(formatRunnerPrompt("", "")), nil
					}
					id := project.RunnerID
					if project.Remote {
						return new(fmt.Sprintf("Your workdir is on Runner %s at %q. Use runner_read, runner_write, runner_edit, and runner_bash for all file and shell work. Omit runnerId to start in the workdir."+
							cliDirectRunnerTools, id, project.Cwd)), nil
					}
					return new(formatRunnerPrompt("", id) + cliDirectRunnerTools), nil
				},
			}),
		},
	}
	for _, base := range []*durable.ToolRegistration{readTool, writeTool, editTool, bash} {
		b := base
		name := "runner_" + b.Name
		description := "Run " + b.Name + " in the current workdir, or on the Runner named by runnerId. " + b.Description
		schema := runnerToolSchema(b.Parameters)
		reg := &durable.ToolRegistration{
			Name:                   name,
			Description:            description,
			Parameters:             schema,
			Replay:                 b.Replay,
			ExecutionMode:          b.ExecutionMode,
			OutputLimits:           b.OutputLimits,
			StructuredOutputSchema: b.StructuredOutputSchema,
			Execute: func(ctx context.Context, raw any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
				call, err := accountToolContext(ctx, api, runtime, false)
				if err != nil {
					return durable.ToolExecutionResult{}, err
				}
				args, err := durable.FromJSONValue[map[string]any](raw)
				if err != nil {
					return durable.ToolExecutionResult{}, err
				}
				return run(ctx, b, call, args, api)
			},
		}
		cli.exposeAccountDirect(reg, ContextJSONTool{name: name, description: description, schema: schema}, b.Name == "read",
			func(ctx context.Context, call TaskContext, args map[string]any) (durable.ToolExecutionResult, error) {
				return run(ctx, b, call, args, nil)
			})
		extension.Tools = append(extension.Tools, reg)
	}
	return extension
}
