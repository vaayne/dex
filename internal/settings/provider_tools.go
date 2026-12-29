package settings

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
)

// providerToolView excludes credentials and raw discovery errors. An upstream
// error can include request data, so only Settings exposes the diagnostic.
type providerToolView struct {
	DirectoryID     string                `json:"directoryId,omitempty"`
	APIMode         string                `json:"apiMode,omitempty"`
	Connection      ai.ProviderConnection `json:"connection,omitzero"`
	SessionTokenSet bool                  `json:"sessionTokenSet,omitempty"`
	GroupRuntime    string                `json:"groupRuntime,omitempty"`
	ID              string                `json:"id"`
	Name            string                `json:"name"`
	API             string                `json:"api"`
	BaseURL         string                `json:"baseUrl"`
	Command         string                `json:"command"`
	Args            string                `json:"args"`
	RunnerID        string                `json:"runnerId"`
	HasAPIKey       bool                  `json:"hasApiKey"`
	ModelCount      int                   `json:"modelCount"`
	*providerModelMatches
	ConfiguredModels []string                      `json:"configuredModels,omitempty"`
	ModelConfigs     map[string]engine.ModelConfig `json:"modelConfigs,omitempty"`
}

func toolProvider(p Provider) providerToolView {
	return providerToolView{
		ID: p.ID, Name: p.Name, API: p.API, BaseURL: p.BaseURL, DirectoryID: p.DirectoryID, APIMode: p.APIMode, Connection: p.Connection, SessionTokenSet: p.SessionTokenSet,
		Command: p.Command, Args: p.Args, RunnerID: p.RunnerID, GroupRuntime: p.groupRuntime,
		HasAPIKey: p.KeySet, ModelCount: p.ModelCount,
	}
}

type providerModelView struct {
	ID        string                  `json:"id"`
	Context   string                  `json:"context,omitempty"`
	MaxOut    string                  `json:"maxOut,omitempty"`
	Reasoning bool                    `json:"reasoning"`
	Image     bool                    `json:"image"`
	Thinking  []ai.ModelThinkingLevel `json:"thinking,omitempty"`
}

type providerModelMatches struct {
	Models        []providerModelView `json:"models"`
	MatchedModels int                 `json:"matchedModels"`
	Truncated     bool                `json:"truncated"`
}

const (
	defaultProviderModelLimit = 10
	maxProviderModelLimit     = 50
)

type providerModelFilter struct {
	Account   bool   `json:"account"`
	Query     string `json:"query"`
	Reasoning *bool  `json:"reasoning"`
	Image     *bool  `json:"image"`
	Limit     int    `json:"limit"`
}

func (f providerModelFilter) active() bool {
	return f.Query != "" || f.Reasoning != nil || f.Image != nil
}

func (f providerModelFilter) match(models []engine.ModelInfo) *providerModelMatches {
	limit := min(max(cmp.Or(f.Limit, defaultProviderModelLimit), 1), maxProviderModelLimit)
	out := &providerModelMatches{Models: make([]providerModelView, 0, min(len(models), limit))}
	query := strings.ToLower(f.Query)
	for _, m := range models {
		if query != "" && !strings.Contains(strings.ToLower(m.ID), query) && !strings.Contains(strings.ToLower(m.Name), query) {
			continue
		}
		image := slices.Contains(m.Input, ai.ModelInputImage)
		if f.Reasoning != nil && *f.Reasoning != m.Reasoning || f.Image != nil && *f.Image != image {
			continue
		}
		out.MatchedModels++
		if len(out.Models) < limit {
			out.Models = append(out.Models, providerModelView{
				ID: m.ID, Context: compactTokens(m.ContextWindow), MaxOut: compactTokens(m.MaxOutputTokens),
				Reasoning: m.Reasoning, Image: image, Thinking: m.ThinkingLevels,
			})
		}
	}
	out.Truncated = out.MatchedModels > len(out.Models)
	return out
}

func compactTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", float64(n)/1_000_000), "0"), ".") + "m"
	case n >= 1_000:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.1f", float64(n)/1_000), "0"), ".") + "k"
	case n != 0:
		return strconv.Itoa(n)
	default:
		return ""
	}
}

type providerToolPatch struct {
	DirectoryID  *string                        `json:"directoryId"`
	APIMode      *string                        `json:"apiMode"`
	Connection   map[string]string              `json:"connection"`
	SessionToken string                         `json:"sessionToken"`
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
	// Recompute only URLs derived from the saved fields. Keep custom endpoints.
	if a.BaseURL == nil && a.Connection != nil && p.BaseURL != "" {
		old := p.httpConfig()
		old.BaseURL = ""
		if derived, err := old.Endpoint(); err == nil && derived == p.BaseURL {
			p.BaseURL = ""
		}
	}
	if a.Name != nil {
		p.Name = *a.Name
	}
	if a.DirectoryID != nil && p.ID == "" {
		p.DirectoryID = *a.DirectoryID
	}
	if a.API != nil {
		p.API = *a.API
		if p.DirectoryID != "" {
			p.APIMode = ai.APIExplicit
		}
	}
	if a.APIMode != nil {
		p.APIMode = *a.APIMode
		if p.APIMode == ai.APIAuto && a.API == nil && p.DirectoryID != "" && p.API != "" {
			p.API = ""
		}
	}
	if a.Connection != nil {
		fields := p.Connection.ConnectionFields()
		for key, value := range a.Connection {
			if target := fields[key]; target != nil {
				*target = value
			}
		}
	}
	p.SessionToken = a.SessionToken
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
	providerModelFilter
}

// selectableProviders uses the same model projection as the Web picker.
func selectableProviders(settings Settings) []Provider {
	var raw []engine.ModelInfo
	for _, p := range settings.Providers {
		raw = append(raw, p.availableModels...)
	}
	models := modelChoices(settings.ProviderGroups, raw, "")
	byProvider := make(map[string][]engine.ModelInfo)
	for _, m := range models {
		byProvider[m.Provider] = append(byProvider[m.Provider], m.ModelInfo)
	}
	out := make([]Provider, 0, len(settings.Providers))
	for _, p := range settings.Providers {
		i := slices.IndexFunc(settings.ProviderGroups, func(g db.ProviderGroup) bool { return slices.Contains(g.Members, p.ID) })
		switch {
		case i < 0:
			out = append(out, p)
		case settings.ProviderGroups[i].Members[0] == p.ID:
			g := settings.ProviderGroups[i]
			out = append(out, Provider{
				ID: p.ID, Name: g.Runtime + " group", API: p.API, Args: g.Runtime,
				ModelCount: len(byProvider[p.ID]), availableModels: byProvider[p.ID], groupRuntime: g.Runtime,
			})
		}
	}
	return out
}

// ProviderTools exposes the shared provider settings to native and CLI sessions.
func (s *Service) ProviderTools(botID string, cli engine.CLITools, sessions *session.Service) *engine.Extension {
	return s.providerTools(botID, cli, sessions, s.Get)
}

// AccountProviderTools exposes the caller's account providers and OAR groups.
func (s *Service) AccountProviderTools(botID string, cli engine.CLITools, sessions *session.Service, load func(context.Context) (Settings, error)) *engine.Extension {
	return s.providerTools(botID, cli, sessions, load)
}

func (s *Service) providerTools(botID string, cli engine.CLITools, sessions *session.Service, load func(context.Context) (Settings, error)) *engine.Extension {
	id := map[string]any{"type": "string", "minLength": 1}
	str := map[string]any{"type": "string"}
	stringsSchema := map[string]any{"type": "array", "items": str}
	config := engine.ObjectSchema(nil, map[string]any{
		"contextWindow":   map[string]any{"type": "integer"},
		"maxOutputTokens": map[string]any{"type": "integer"},
		"reasoning":       map[string]any{"type": "boolean"},
		"input":           stringsSchema,
	})
	fields := map[string]any{}
	for field := range new(ai.ProviderConnection).ConnectionFields() {
		fields[field] = str
	}
	writeSchema := engine.ObjectSchema([]string{"id"}, map[string]any{
		"id": id, "name": str, "api": str, "baseUrl": str,
		"directoryId": str,
		"apiMode": map[string]any{
			"type": "string", "enum": []string{ai.APIAuto, ai.APIExplicit},
			"description": "Directory instances only. Set auto for per-model routing. Supplying api alone pins that protocol, even if it matches the default.",
		},
		"connection":   engine.ObjectSchema(nil, fields),
		"sessionToken": map[string]any{"type": "string", "description": "Write-only temporary session token."},
		"apiKey":       map[string]any{"type": "string", "description": "Write-only. An omitted key stays valid only for the same API and base URL. Use Settings to enter a secret outside the conversation."},
		"command":      str, "args": str, "runnerId": str, "models": stringsSchema,
		"modelConfigs": map[string]any{"type": "object", "additionalProperties": config},
	})
	write := func(name, description string, mode providerSaveMode) *durable.ToolRegistration {
		t := engine.NewContextJSONTool(name, description+" Call only in Main at the Owner's explicit request. This tool never returns apiKey.",
			writeSchema, true, func(ctx context.Context, c engine.TaskContext, a providerToolPatch) (providerToolView, error) {
				if err := sessions.ToolMainOwnerCaller(ctx, c); err != nil {
					return providerToolView{}, err
				}
				p, err := s.saveProvider(ctx, a.ID, mode, a.apply)
				return toolProvider(p), err
			})
		tool := cli.Expose(t.AccountNative(botID), t, false)
		tool.Replay = durable.ReplayUnsafe
		return tool
	}
	listProperties := map[string]any{
		"account":   map[string]any{"type": "boolean", "description": "Show individual accounts for provider management."},
		"query":     map[string]any{"type": "string", "description": "Case-insensitive substring of a model ID or name."},
		"reasoning": map[string]any{"type": "boolean", "description": "Filter by reasoning support."},
		"image":     map[string]any{"type": "boolean", "description": "Filter by image input support."},
		"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": maxProviderModelLimit, "default": defaultProviderModelLimit, "description": "Maximum models per provider."},
	}
	getProperties := maps.Clone(listProperties)
	getProperties["id"] = id
	listTool := engine.NewContextJSONTool("provider_list", "List selectable providers with one entry per OAR group. Set account=true to list individual accounts. Set query, reasoning, or image to find exact model IDs and capabilities across providers. Shows up to limit matches per provider (default 10, max 50). Results never contain apiKey.",
		engine.ObjectSchema(nil, listProperties), true, func(ctx context.Context, c engine.TaskContext, filter providerModelFilter) (providerList, error) {
			if err := sessions.ToolBotCaller(ctx, c, false); err != nil {
				return providerList{}, err
			}
			settings, err := load(ctx)
			if err != nil {
				return providerList{}, err
			}
			providers := settings.Providers
			if !filter.Account {
				providers = selectableProviders(settings)
			}
			out := providerList{Providers: make([]providerToolView, 0, len(providers))}
			for _, p := range providers {
				view := toolProvider(p)
				if filter.active() {
					view.providerModelMatches = filter.match(p.availableModels)
					if view.MatchedModels == 0 {
						continue
					}
				}
				out.Providers = append(out.Providers, view)
			}
			return out, nil
		})
	getTool := engine.NewContextJSONTool("provider_get", "Get selectable models by provider ID, including all models of its OAR group. Set account=true to inspect only the exact account. Filter by query, reasoning, or image. Shows up to limit matches (default 10, max 50) and manual model settings for individual accounts. Results never contain apiKey.",
		engine.ObjectSchema([]string{"id"}, getProperties), true, func(ctx context.Context, c engine.TaskContext, a providerRef) (providerToolView, error) {
			if err := sessions.ToolBotCaller(ctx, c, false); err != nil {
				return providerToolView{}, err
			}
			settings, err := load(ctx)
			if err != nil {
				return providerToolView{}, err
			}
			providers := settings.Providers
			if !a.Account {
				providers = selectableProviders(settings)
				for _, g := range settings.ProviderGroups {
					if slices.Contains(g.Members, a.ID) {
						a.ID = g.Members[0]
						break
					}
				}
			}
			for _, p := range providers {
				if p.ID == a.ID {
					view := toolProvider(p)
					view.providerModelMatches = a.match(p.availableModels)
					view.ConfiguredModels, view.ModelConfigs = p.Models, p.ModelConfigs
					return view, nil
				}
			}
			return providerToolView{}, fmt.Errorf("%w: provider %q not found", ErrInvalid, a.ID)
		})
	tools := []*durable.ToolRegistration{
		cli.Expose(listTool.AccountNative(botID), listTool, true),
		cli.Expose(getTool.AccountNative(botID), getTool, true),
		write("provider_create", "Add a provider with the same checks as Settings. An existing ID is an error. For a built-in provider, omit api.", providerCreate),
		write("provider_update", "Change an existing provider with the same checks as Settings. Omitted fields keep their saved values. Use provider_get to look up exact model IDs.", providerUpdate),
	}
	return &engine.Extension{Name: "providers", Tools: tools}
}
