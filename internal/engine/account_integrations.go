package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/tools"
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

func (a *Bots) accountIntegrationTools(runtime string) *Extension {
	check := func(ctx context.Context, call TaskContext) error {
		if call.AccountGrant == "" || a.config.ChatClient(ctx, runtime, call.AccountModel, call.AccountGrant) == nil {
			return errChatGrant
		}
		return nil
	}
	read := a.files(runtime, nil).wrapSkillFileTool(builtinSkillStore{}, tools.CreateReadTool(nil), "skill_read",
		"Read a Skill file from your account using <dex|agent>/<directory>/<file>.")
	execute := read.Execute
	read.Execute = BindTool(runtime, func(ctx context.Context, args any, call ToolCall) (durable.ToolExecutionResult, error) {
		source, err := accountToolContext(ctx, call.api, runtime, false)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		if err := check(ctx, source); err != nil {
			return durable.ToolExecutionResult{}, err
		}
		input, err := durable.FromJSONValue[tools.ReadToolInput](args)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		scope, _, _ := strings.Cut(input.Path, "/")
		if scope != "agent" && scope != "dex" {
			return durable.ToolExecutionResult{}, ErrInvalidInput
		}
		if err := a.CheckAccountSkillDirs(runtime); err != nil {
			return durable.ToolExecutionResult{}, err
		}
		result, err := execute(ctx, args, call.api)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		if err := check(ctx, source); err != nil {
			return durable.ToolExecutionResult{}, err
		}
		return result, nil
	})
	list := NewContextJSONTool("skill_list", "List your personal and Bot Skills. Use skill_read to read a Skill.",
		ObjectSchema(nil, map[string]any{}), true,
		func(ctx context.Context, call TaskContext, _ struct{}) ([]SkillInfo, error) {
			if err := check(ctx, call); err != nil {
				return nil, err
			}
			info, err := a.Extensions(ctx, runtime)
			if err != nil {
				return nil, err
			}
			return info.Skills, check(ctx, call)
		}).AccountNative(runtime)
	tools := []*durable.ToolRegistration{list, read}
	if a.config.AccountVaultMetadata != nil {
		tool := NewContextJSONTool("secret_list", "List the names of the secrets in your Bot workspace Vault. It does not return their values.",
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
			}).AccountNative(runtime)
		tools = append(tools, tool)
	}
	return &Extension{Name: "account-integrations", Tools: tools}
}
