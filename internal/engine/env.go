package engine

import (
	"cmp"
	"context"
	"maps"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/harness/tools"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/vault"
)

// bashDefaultTimeout leaves validation and process cancellation to the native bash tool.
func bashDefaultTimeout(timeoutSeconds float64) func(any) (any, error) {
	return func(raw any) (any, error) {
		input, err := durable.FromJSONValue[map[string]any](raw)
		if err != nil {
			return nil, err
		}
		if input == nil {
			return raw, nil
		}
		if input["timeout"] == nil {
			input["timeout"] = timeoutSeconds
		}
		return input, nil
	}
}

type bashEnvKey struct{}

// toolSessionEnvKey lets an explicitly targeted runner tool reuse the same
// bash environment preparation as the session-bound coding tools.
type toolSessionEnvKey struct{}

type hostToolAPI struct {
	durable.ToolExecutionAPI
	execution env.ExecutionEnv
}

func (a hostToolAPI) Env() env.ExecutionEnv { return a.execution }

// AccountBash requires the originating turn's authorization before opening the host.
func AccountBash(runtime string, authorize func(context.Context, TaskContext, map[string]string, bool) (env.ExecutionEnv, vault.Snapshot, func(), error)) *Extension {
	tool := tools.CreateBashTool(nil)
	tool.PrepareArguments = bashDefaultTimeout(600)
	properties, _ := tool.Parameters["properties"].(map[string]any)
	properties["env"] = CommandEnvSchema("Environment variables for this call only. Use vault:NAME for secrets.")
	properties["vault"] = CommandVaultSchema()
	execute := tool.Execute
	tool.Execute = func(ctx context.Context, args any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
		call, err := accountToolContext(ctx, api, runtime, false)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		input, err := durable.FromJSONValue[map[string]any](args)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		extra, err := durable.FromJSONValue[map[string]string](input["env"])
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		all, _ := input["vault"].(bool)
		input = maps.Clone(input)
		delete(input, "env")
		delete(input, "vault")
		execution, secrets, release, err := authorize(ctx, call, extra, all)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		defer release()
		if !secrets.HasMask() {
			return execute(ctx, input, hostToolAPI{ToolExecutionAPI: api, execution: execution})
		}
		// Keep raw command output out of the durable progress stream. For direct CLI
		// calls (api == nil), mask here; native/codemode calls mask at the outer tool
		// boundary in vaultMaskHooks so codemode scripts can inspect values before redaction.
		result, err := execute(ctx, input, newRunnerToolAPI(execution, tool))
		if api == nil {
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
		return result, err
	}
	wrapFile := func(fileTool *durable.ToolRegistration) *durable.ToolRegistration {
		if fileTool.Name == "write" || fileTool.Name == "edit" {
			protectSkillTool(fileTool)
		}
		run := fileTool.Execute
		fileTool.Execute = func(ctx context.Context, args any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
			call, err := accountToolContext(ctx, api, runtime, false)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			execution, _, release, err := authorize(ctx, call, nil, false)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			defer release()
			return run(ctx, args, hostToolAPI{ToolExecutionAPI: api, execution: execution})
		}
		return fileTool
	}
	return &Extension{Name: "account-host-command", Tools: []*durable.ToolRegistration{
		tool,
		wrapFile(tools.CreateReadTool(nil)),
		wrapFile(tools.CreateWriteTool()),
		wrapFile(tools.CreateEditTool()),
	}}
}

func CommandVaultSchema() map[string]any {
	return map[string]any{"type": "boolean", "description": "Give the command, its child processes, and the Runner every effective vault secret. Explicit env takes priority. Default: false."}
}

// codingTools has the command and file tools. session returns the environment of the calling
// session; the Harness Env hook resolves the same environment for the file tools.
func codingTools(session func(context.Context, durable.ConversationID) (sessionEnv, error), bashTimeout time.Duration, secrets vault.Snapshot) *durable.Extension {
	timeoutSeconds := cmp.Or(bashTimeout, 600*time.Second).Seconds()
	extension := tools.CreateCodingTools(nil)
	for i, tool := range extension.Tools {
		if tool.Name == "write" || tool.Name == "edit" {
			protectSkillTool(tool)
		}
		if tool.Name == "bash" {
			bash := tools.CreateBashTool(&tools.BashToolOptions{Prepare: func(ctx context.Context, execution *tools.BashExecution, api durable.ToolExecutionAPI) error {
				s, ok := ctx.Value(toolSessionEnvKey{}).(sessionEnv)
				if !ok {
					var err error
					s, err = session(ctx, api.ConversationID())
					if err != nil {
						return err
					}
				}
				execution.InheritEnv = new(s.Inherit)
				execution.Env = make(map[string]string, len(s.Vars)+1)
				maps.Copy(execution.Env, s.Vars)
				execution.Env["DEX_SKILL_CACHE"] = runner.JoinTargetPath(s.Handle.Workspace(), ".dex", "cache", "skills")
				extra, _ := ctx.Value(bashEnvKey{}).(map[string]string)
				maps.Copy(execution.Env, extra)
				return nil
			}})
			bash.Description += " The default timeout is 600 seconds. Set timeout for longer foreground work, or start a process with monitor_create for long work."
			if properties, ok := bash.Parameters["properties"].(map[string]any); ok {
				if timeout, ok := properties["timeout"].(map[string]any); ok {
					timeout["description"] = "Timeout in seconds. The default is 600 seconds."
				}
				properties["env"] = CommandEnvSchema("Environment variables for this call only. Use vault:NAME for secrets.")
				properties["vault"] = CommandVaultSchema()
			}
			bash.PrepareArguments = bashDefaultTimeout(timeoutSeconds)
			execute := bash.Execute
			bash.Execute = func(ctx context.Context, args any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
				// Keep the saved arguments intact. Send resolved values through the execution context only.
				input, err := durable.FromJSONValue[map[string]any](args)
				if err != nil {
					return durable.ToolExecutionResult{}, err
				}
				rawEnv, hasEnv := input["env"]
				rawVault, hasVault := input["vault"]
				if hasEnv || hasVault {
					extra, err := durable.FromJSONValue[map[string]string](rawEnv)
					if err != nil {
						return durable.ToolExecutionResult{}, err
					}
					all, _ := rawVault.(bool)
					resolved, err := secrets.CommandEnv(extra, all)
					if err != nil {
						return durable.ToolExecutionResult{}, err
					}
					input = maps.Clone(input)
					delete(input, "env")
					delete(input, "vault")
					if len(resolved) > 0 {
						ctx = context.WithValue(ctx, bashEnvKey{}, resolved)
					}
				}
				return execute(ctx, input, api)
			}
			extension.Tools[i] = bash
		}
	}
	return extension
}
