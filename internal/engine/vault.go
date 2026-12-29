package engine

import (
	"context"
	"errors"
	"slices"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/internal/vault"
)

func (a *Bots) VaultList(ctx context.Context, botID string) ([]vault.Metadata, error) {
	if !botIDPattern.MatchString(botID) {
		return nil, ErrInvalidInput
	}
	snapshot, err := a.vault.Load(ctx, botID)
	return snapshot.All(), err
}

func (a *Bots) MaskVault(ctx context.Context, botID, text string) (string, error) {
	if text == "" {
		return "", nil
	}
	if !botIDPattern.MatchString(botID) {
		return "", ErrInvalidInput
	}
	var snapshot vault.Snapshot
	var err error
	if a.config.AccountVaultSnapshot != nil {
		snapshot, err = a.config.AccountVaultSnapshot(ctx, botID)
	} else {
		snapshot, err = a.vault.Load(ctx, botID)
	}
	if err != nil {
		return "", err
	}
	return snapshot.Mask(text), nil
}

func (a *Bots) VaultEdit(ctx context.Context, botID, scope, name string, value *string) error {
	if !botIDPattern.MatchString(botID) {
		return ErrInvalidInput
	}
	err := a.vault.Edit(ctx, botID, scope, name, value)
	if errors.Is(err, vault.ErrInvalid) {
		return errors.Join(ErrInvalidInput, err)
	}
	if err == nil {
		a.markExtensionChange(botID, scope, "vault write")
	}
	return err
}

func vaultMaskExtension(secrets vault.Snapshot) *durable.Extension {
	return &durable.Extension{
		Name:  "vault-mask",
		Hooks: vaultMaskHooks(secrets),
	}
}

func vaultExtension(botID string, secrets vault.Snapshot, cliTools CLITools) *durable.Extension {
	return &durable.Extension{
		Name: "vault",
		Tools: []*durable.ToolRegistration{
			NewContextJSONTool("secret_list", "List the available vault secrets by name, level, and last change. Values are not returned. Use vault:NAME to refer to a secret.",
				ObjectSchema([]string{}, map[string]any{}), true, func(context.Context, TaskContext, struct{}) ([]vault.Metadata, error) {
					return secrets.List(), nil
				}).CLINative(botID, cliTools, true),
		},
		Hooks: vaultMaskHooks(secrets),
	}
}

func vaultMaskHooks(secrets vault.Snapshot) []durable.HookRegistration {
	return []durable.HookRegistration{harness.Hook(harness.ToolTask, &harness.ToolHooks{
		AfterTool: func(_ context.Context, call harness.ToolHookCall, result durable.ToolExecutionResult, _ harness.HookAPI) (*durable.ToolExecutionResult, error) {
			if call.Parent != nil || !secrets.HasMask() {
				return nil, nil
			}
			var output []ai.ToolResultMessageContent
			for i, block := range result.Output {
				text, ok := block.(ai.TextContent)
				if !ok {
					continue
				}
				masked := secrets.Mask(text.Text)
				if masked == text.Text {
					continue
				}
				if output == nil {
					output = slices.Clone(result.Output)
				}
				text.Text = masked
				output[i] = text
			}
			if output != nil {
				result.Output = output
			}
			result.Diagnostics = slices.Clone(result.Diagnostics)
			for i := range result.Diagnostics {
				result.Diagnostics[i].Message = secrets.Mask(result.Diagnostics[i].Message)
			}
			if result.HasDetails {
				result.Details = maskVaultJSON(result.Details, secrets)
			}
			return &result, nil
		},
	})}
}

func maskVaultJSON(value any, secrets vault.Snapshot) any {
	switch value := value.(type) {
	case string:
		return secrets.Mask(value)
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, item := range value {
			out[secrets.Mask(key)] = maskVaultJSON(item, secrets)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = maskVaultJSON(item, secrets)
		}
		return out
	default:
		return value
	}
}
