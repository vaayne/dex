package settings

import (
	"context"
	"fmt"

	"github.com/MichaelKinsy/PiG/durable"

	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/session"
)

// providerToolView excludes credentials and raw discovery errors. An upstream
// error can include request data, so only Settings exposes the diagnostic.
type providerToolView struct {
	ID                string                        `json:"id"`
	Name              string                        `json:"name"`
	API               string                        `json:"api"`
	BaseURL           string                        `json:"baseUrl"`
	Command           string                        `json:"command"`
	Args              string                        `json:"args"`
	RunnerID          string                        `json:"runnerId"`
	Models            []string                      `json:"models"`
	ModelConfigs      map[string]engine.ModelConfig `json:"modelConfigs"`
	AvailableModelIDs []string                      `json:"availableModelIds"`
	HasAPIKey         bool                          `json:"hasApiKey"`
}

func toolProvider(p Provider) providerToolView {
	return providerToolView{
		ID: p.ID, Name: p.Name, API: p.API, BaseURL: p.BaseURL,
		Command: p.Command, Args: p.Args, RunnerID: p.RunnerID,
		Models: p.Models, ModelConfigs: p.ModelConfigs,
		AvailableModelIDs: p.availableModelIDs, HasAPIKey: p.KeySet,
	}
}

type providerToolPatch struct {
	ID           string                         `json:"id"`
	Name         *string                        `json:"name"`
	API          *string                        `json:"api"`
	BaseURL      *string                        `json:"baseUrl"`
	APIKey       string                         `json:"apiKey"`
	Command      *string                        `json:"command"`
	Args         *string                        `json:"args"`
	RunnerID     *string                        `json:"runnerId"`
	Models       *[]string                      `json:"models"`
	ModelConfigs *map[string]engine.ModelConfig `json:"modelConfigs"`
}

func (a providerToolPatch) apply(p Provider) Provider {
	if a.Name != nil {
		p.Name = *a.Name
	}
	if a.API != nil {
		p.API = *a.API
	}
	if a.BaseURL != nil {
		p.BaseURL = *a.BaseURL
	}
	p.APIKey = a.APIKey
	if a.Command != nil {
		p.Command = *a.Command
	}
	if a.Args != nil {
		p.Args = *a.Args
	}
	if a.RunnerID != nil {
		p.RunnerID = *a.RunnerID
	}
	if a.Models != nil {
		p.Models = *a.Models
	}
	if a.ModelConfigs != nil {
		p.ModelConfigs = *a.ModelConfigs
	}
	return p
}

type providerList struct {
	Providers []providerToolView `json:"providers"`
}

type providerRef struct {
	ID string `json:"id"`
}

// ProviderTools exposes the shared provider settings to native and CLI sessions.
func (s *Service) ProviderTools(botID string, cli engine.CLITools, sessions *session.Service) *engine.Extension {
	id := map[string]any{"type": "string", "minLength": 1}
	str := map[string]any{"type": "string"}
	stringsSchema := map[string]any{"type": "array", "items": str}
	config := engine.ObjectSchema(nil, map[string]any{
		"contextWindow":   map[string]any{"type": "integer"},
		"maxOutputTokens": map[string]any{"type": "integer"},
		"reasoning":       map[string]any{"type": "boolean"},
		"input":           stringsSchema,
	})
	writeSchema := engine.ObjectSchema([]string{"id"}, map[string]any{
		"id": id, "name": str, "api": str, "baseUrl": str,
		"apiKey":  map[string]any{"type": "string", "description": "Write-only. Omit it to keep a saved key. Use Settings to enter a secret outside the conversation."},
		"command": str, "args": str, "runnerId": str, "models": stringsSchema,
		"modelConfigs": map[string]any{"type": "object", "additionalProperties": config},
	})
	write := func(name, description string, mode providerSaveMode) *durable.ToolRegistration {
		tool := engine.NewContextJSONTool(name, description+" Call only in Main at the Owner's explicit request. This tool never returns apiKey.",
			writeSchema, true, func(ctx context.Context, c engine.TaskContext, a providerToolPatch) (providerToolView, error) {
				if err := sessions.ToolMainOwnerCaller(ctx, c); err != nil {
					return providerToolView{}, err
				}
				p, err := s.saveProvider(ctx, a.ID, mode, a.apply)
				return toolProvider(p), err
			}).CLINative(botID, cli, false)
		tool.Replay = durable.ReplayUnsafe
		return tool
	}
	tools := []*durable.ToolRegistration{
		engine.NewContextJSONTool("provider_list", "List configured providers. Use availableModelIds for exact model IDs. The result never contains apiKey.",
			engine.ObjectSchema(nil, map[string]any{}), true, func(ctx context.Context, c engine.TaskContext, _ struct{}) (providerList, error) {
				if err := sessions.ToolBotCaller(ctx, c, false); err != nil {
					return providerList{}, err
				}
				settings, err := s.Get(ctx)
				if err != nil {
					return providerList{}, err
				}
				out := providerList{Providers: make([]providerToolView, len(settings.Providers))}
				for i, p := range settings.Providers {
					out.Providers[i] = toolProvider(p)
				}
				return out, nil
			}).CLINative(botID, cli, true),
		engine.NewContextJSONTool("provider_get", "Get a configured provider by ID, including exact available model IDs and model configuration. The result never contains apiKey.",
			engine.ObjectSchema([]string{"id"}, map[string]any{"id": id}), true, func(ctx context.Context, c engine.TaskContext, a providerRef) (providerToolView, error) {
				if err := sessions.ToolBotCaller(ctx, c, false); err != nil {
					return providerToolView{}, err
				}
				settings, err := s.Get(ctx)
				if err != nil {
					return providerToolView{}, err
				}
				for _, p := range settings.Providers {
					if p.ID == a.ID {
						return toolProvider(p), nil
					}
				}
				return providerToolView{}, fmt.Errorf("%w: provider %q not found", ErrInvalid, a.ID)
			}).CLINative(botID, cli, true),
		write("provider_create", "Add a provider with the same checks as Settings. An existing ID is an error. For a built-in provider, omit api.", providerCreate),
		write("provider_update", "Change an existing provider with the same checks as Settings. Omitted fields keep their saved values. Use provider_list to look up exact model IDs.", providerUpdate),
	}
	return &engine.Extension{Name: "providers", Tools: tools}
}
