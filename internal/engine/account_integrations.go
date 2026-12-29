package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/tools"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/vault"
)

// CheckAccountSkillDirs rejects symlinked scope roots before a scan or mutation.
func (a *Bots) CheckAccountSkillDirs(runtime string) error {
	if a.config.ChatClient == nil {
		return ErrInvalidInput
	}
	dirs := []string{filepath.Join(".agents", "skills")}
	if runtime != "" {
		if !botIDPattern.MatchString(runtime) {
			return ErrInvalidInput
		}
		dirs = append(dirs, filepath.Join("agents", runtime, ".agents", "skills"))
	}
	root := canonicalExtensionPath(a.config.DataDir)
	for _, rel := range dirs {
		want := filepath.Join(root, rel)
		if canonicalExtensionPath(want) != want {
			return fmt.Errorf("%w: account Skill directories must stay in the account workspace", ErrInvalidInput)
		}
	}
	return nil
}

func (a *Bots) accountIntegrationTools(runtime string, cli CLITools) *Extension {
	check := func(ctx context.Context, call TaskContext) error {
		if call.AccountGrant == "" || a.config.ChatClient(ctx, runtime, call.AccountModel, call.AccountGrant) == nil {
			return errChatGrant
		}
		return nil
	}
	wrapSkill := func(base *durable.ToolRegistration, name, description string) *durable.ToolRegistration {
		wrapped := a.files(runtime, nil).wrapSkillFileTool(builtinSkills, base, name, description)
		execute := wrapped.Execute
		runSkill := func(ctx context.Context, source TaskContext, args any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
			if err := check(ctx, source); err != nil {
				return durable.ToolExecutionResult{}, err
			}
			var input struct {
				Path string `json:"path"`
			}
			input, err := durable.FromJSONValue[struct {
				Path string `json:"path"`
			}](args)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			scope, rel, _ := strings.Cut(input.Path, "/")
			if scope == "builtin" && name != "skill_read" {
				return durable.ToolExecutionResult{}, errors.New("built-in skills are read-only")
			}
			if scope != "agent" && scope != "dex" && (name != "skill_read" || scope != "builtin") {
				return durable.ToolExecutionResult{}, ErrInvalidInput
			}
			if err := a.CheckAccountSkillDirs(runtime); err != nil {
				return durable.ToolExecutionResult{}, err
			}
			if name != "skill_read" {
				if err := a.files(runtime, nil).openSkills(ctx); err != nil {
					return durable.ToolExecutionResult{}, err
				}
			}
			if name == "skill_write" {
				root := filepath.Join(a.config.DataDir, ".agents", "skills")
				if scope == "agent" {
					root = filepath.Join(a.config.DataDir, "agents", runtime, ".agents", "skills")
				}
				if err := os.MkdirAll(root, 0o700); err != nil {
					return durable.ToolExecutionResult{}, err
				}
			}
			result, err := execute(ctx, args, api)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			if err := check(ctx, source); err != nil {
				return durable.ToolExecutionResult{}, err
			}
			if name != "skill_read" {
				a.MarkStale(runtime, "account "+name)
				if !isToolError(result) && rel != "" {
					if syncErr := a.withToolWorkspace(ctx, source, func(h runner.Handle, _ string) error {
						if h.Kind() == runner.KindLocal {
							return nil
						}
						remoteFiles := a.files(runtime, h)
						if err := remoteFiles.syncRemoteSkills(ctx, nil); err != nil {
							return fmt.Errorf("skill changed on the control host, but sync failed: %w", err)
						}
						p := remoteFiles.skillSessionPath("", scope, rel)
						result = skillText(p)
						result.StructuredOutput, result.HasStructuredOutput = map[string]any{"path": p}, true
						return nil
					}); syncErr != nil {
						return durable.ToolExecutionResult{}, syncErr
					}
				}
			}
			return result, nil
		}
		wrapped.Execute = BindTool(runtime, func(ctx context.Context, args any, call ToolCall) (durable.ToolExecutionResult, error) {
			source, err := accountToolContext(ctx, call.api, runtime, false)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			return runSkill(ctx, source, args, call.api)
		})
		if cli.tools != nil {
			cli.tools[wrapped] = cliMCPTool{
				tool:     ContextJSONTool{name: name, description: description, schema: wrapped.Parameters},
				readOnly: name == "skill_read",
				rich: func(ctx context.Context, call TaskContext, args map[string]any) (durable.ToolExecutionResult, error) {
					return runSkill(ctx, call, args, nil)
				},
			}
		}
		return wrapped
	}
	writeBase := tools.CreateWriteTool()
	writeBase.Parameters = maps.Clone(writeBase.Parameters)
	if properties, ok := writeBase.Parameters["properties"].(map[string]any); ok {
		props := maps.Clone(properties)
		props["mode"] = map[string]any{"type": "string", "pattern": "^0?[0-7]{3}$", "description": "Optional octal mode, for example 0755 for an executable script."}
		writeBase.Parameters["properties"] = props
	}
	read := wrapSkill(tools.CreateReadTool(nil), "skill_read",
		"Read a Skill file from your account using <dex|agent>/<directory>/<file>.")
	write := wrapSkill(writeBase, "skill_write",
		"Write a Skill file in your account using <dex|agent>/<directory>/<file>.")
	edit := wrapSkill(tools.CreateEditTool(), "skill_edit",
		"Edit a Skill file in your account with exact oldText replacements.")
	remove := wrapSkill(nil, "skill_delete",
		"Delete <dex|agent>/<directory>/<file> or a whole Skill at <dex|agent>/<directory>.")
	listTool := NewContextJSONTool("skill_list", "List your personal and Bot Skills. Use skill_read to read a Skill.",
		ObjectSchema(nil, map[string]any{}), true,
		func(ctx context.Context, call TaskContext, _ struct{}) (map[string]any, error) {
			if err := check(ctx, call); err != nil {
				return nil, err
			}
			var remoteSkills []SkillInfo
			var remoteWarnings []string
			var usedRemote bool
			if err := a.withToolWorkspace(ctx, call, func(h runner.Handle, _ string) error {
				if h.Kind() == runner.KindLocal {
					return nil
				}
				remoteFiles := a.files(runtime, h)
				if err := remoteFiles.syncRemoteSkills(ctx, nil); err != nil {
					return fmt.Errorf("sync skills before listing on the Session Runner: %w", err)
				}
				remoteSkills, remoteWarnings = remoteFiles.managedSkills()
				usedRemote = true
				return nil
			}); err != nil {
				return nil, err
			}
			if usedRemote {
				if err := check(ctx, call); err != nil {
					return nil, err
				}
				return map[string]any{"skills": append(builtinSkills.list(), remoteSkills...), "warnings": remoteWarnings}, nil
			}
			info, err := a.Extensions(ctx, runtime)
			if err != nil {
				return nil, err
			}
			if err := check(ctx, call); err != nil {
				return nil, err
			}
			return map[string]any{"skills": append(builtinSkills.list(), info.Skills...), "warnings": info.Errors}, nil
		})
	list := cli.Expose(listTool.AccountNative(runtime), listTool, true)
	tools := []*durable.ToolRegistration{list, read, write, edit, remove}
	if a.config.AccountVaultMetadata != nil {
		secretTool := NewContextJSONTool("secret_list", "List the names of the secrets in your Bot workspace Vault. It does not return their values.",
			ObjectSchema(nil, map[string]any{}), true,
			func(ctx context.Context, call TaskContext, _ struct{}) ([]vault.Metadata, error) {
				if err := check(ctx, call); err != nil {
					return nil, err
				}
				list, err := a.config.AccountVaultMetadata(ctx, runtime)
				if err != nil {
					return nil, err
				}
				return list, check(ctx, call)
			})
		tools = append(tools, cli.Expose(secretTool.AccountNative(runtime), secretTool, true))
	}
	return &Extension{Name: "account-integrations", Tools: tools}
}
