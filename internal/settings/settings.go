// Package settings owns global providers, model checks, credentials, and Quiet Hours.
package settings

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/notify"
	"github.com/recally-io/dex/internal/runner"
	"github.com/recally-io/dex/internal/session"
	"github.com/recally-io/dex/internal/speech"
)

// ErrInvalid wraps the errors of a change that the service refuses.
var ErrInvalid = errors.New("invalid settings")

// APIs are the APIs a custom provider can use, with their names for the UI.
var APIs = map[string]string{
	"openai-completions": "OpenAI Session Completions",
	"openai-responses":   "OpenAI Responses",
	"anthropic-messages": "Anthropic Messages",
	"acp":                "Local CLI (ACP)",
	"oar":                "OAR CLI",
}

// A custom provider ID becomes a pi-ai provider ID and the first part of a model reference.
var customID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// Settings is the complete view for the web UI. It never holds a secret.
type Settings struct {
	// Providers are the providers that the user added, in the order of addition.
	Providers []Provider `json:"providers"`
	// Builtins are all pi-ai built-in providers that take an API key, for the UI to add one.
	Builtins []engine.ProviderInfo `json:"builtins"`
	// APIs are the APIs of custom providers: ID → name.
	APIs map[string]string `json:"apis"`
	// LocalCLIs are the known ACP CLIs and their status on this host.
	LocalCLIs     []engine.DetectedCLI `json:"localClis"`
	QuietHours    notify.QuietHours    `json:"quietHours"`
	ContextWindow *int                 `json:"contextWindow,omitzero"`
}

// thinkingLevels are pi-ai's ModelThinkingLevel values. pi-ai sends the nearest level that the
// model supports, so any level is valid for any model.
var thinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

// Provider is a provider that the user added. API is empty for a pi-ai built-in provider. The API
// key is write-only: requests send it, responses report only whether one is saved.
type Provider struct {
	ID           string                        `json:"id"`
	Name         string                        `json:"name"`
	API          string                        `json:"api"`
	BaseURL      string                        `json:"baseUrl"`
	APIKey       string                        `json:"apiKey,omitempty"`
	Command      string                        `json:"command,omitempty"`
	Args         string                        `json:"args,omitempty"`
	AutoApprove  bool                          `json:"autoApprove,omitzero"`
	RunnerID     string                        `json:"runnerId,omitempty"`
	KeySet       bool                          `json:"keySet"`
	Models       []string                      `json:"models"`
	ModelConfigs map[string]engine.ModelConfig `json:"modelConfigs,omitempty"`
	// ModelCount is the number of models that the runtime has for the provider.
	ModelCount int `json:"modelCount"`
	// Error is why the runtime could not list the provider's models, or empty.
	Error       string              `json:"error,omitempty"`
	ACPModes    []engine.ACPMode    `json:"acpModes,omitempty"`
	ACPCommands []engine.ACPCommand `json:"acpCommands,omitempty"`
	ACPCanSteer bool                `json:"acpCanSteer,omitzero"`
}

// Service reads and changes settings.
type Service struct {
	Changes *change.Broker // Set before use.

	q       *sqlc.Queries
	catalog *engine.Catalog
	bots    *engine.Bots
	envs    *runner.Manager
	// Serializes provider save and apply. Bot and channel changes have their own lock.
	mu sync.Mutex
}

// New returns the global settings service.
func New(q *sqlc.Queries, catalog *engine.Catalog, bots *engine.Bots, envs *runner.Manager) *Service {
	return &Service{q: q, catalog: catalog, bots: bots, envs: envs}
}

// Get returns all settings. It asks the runtime which providers exist.
func (s *Service) Get(ctx context.Context) (Settings, error) {
	rows, err := s.q.ListProviders(ctx)
	if err != nil {
		return Settings{}, err
	}
	builtins, err := s.catalog.Builtins(ctx)
	if err != nil {
		return Settings{}, err
	}
	models, err := s.Models(ctx)
	if err != nil {
		return Settings{}, err
	}
	providers := make([]Provider, len(rows))
	for i, r := range rows {
		providers[i] = s.provider(r, models)
		// pi-ai owns the names of built-in providers.
		if j := slices.IndexFunc(builtins, func(b engine.ProviderInfo) bool { return b.ID == r.ID }); r.Api == "" && j >= 0 {
			providers[i].Name = builtins[j].Name
		}
	}
	quietHours, err := notify.ReadQuietHours(ctx, s.q)
	if err != nil {
		return Settings{}, err
	}
	window, err := s.q.GetContextWindow(ctx)
	if err != nil {
		return Settings{}, err
	}
	var contextWindow *int
	if window.Valid {
		contextWindow = new(int(window.Int64))
	}
	return Settings{
		ContextWindow: contextWindow,
		QuietHours:    quietHours,
		Providers:     providers,
		Builtins:      builtins,
		APIs:          APIs,
		LocalCLIs:     s.catalog.DetectLocalCLIs(ctx),
	}, nil
}

// SetContextWindow saves the default API model cap. Nil removes the cap.
func (s *Service) SetContextWindow(ctx context.Context, window *int) error {
	if window == nil {
		return s.q.SetContextWindow(ctx, sql.NullInt64{})
	}
	return s.q.SetContextWindow(ctx, sql.NullInt64{Int64: int64(*window), Valid: true})
}

// SetQuietHours saves the daily Quiet Hours window for new notifications.
func (s *Service) SetQuietHours(ctx context.Context, cfg notify.QuietHours) error {
	if err := notify.ValidateQuietHours(cfg); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return s.q.SetQuietHours(ctx, sqlc.SetQuietHoursParams{
		QuietHoursStart: cfg.Start, QuietHoursEnd: cfg.End, QuietHoursTimezone: cfg.Timezone,
	})
}

// provider returns the view of a saved provider, with its model count and its last error.
func (s *Service) provider(r sqlc.Provider, models []engine.ModelInfo) Provider {
	msg := s.catalog.Failure(r.ID)
	count := 0
	for _, m := range models {
		if m.Provider == r.ID {
			count++
		}
	}
	return Provider{
		ID: r.ID, Name: r.Name, API: r.Api, BaseURL: r.BaseUrl, KeySet: r.ApiKey != "", Models: splitModels(r.Models),
		ModelConfigs: parseModelConfigs(r.ModelConfigs),
		Command:      r.Command, Args: r.Args, AutoApprove: r.AutoApprove != 0, RunnerID: r.RunnerID,
		ModelCount: count, Error: msg,
		ACPModes: s.catalog.ACPModes(r.ID), ACPCommands: s.catalog.ACPCommands(r.ID), ACPCanSteer: s.catalog.ACPCanSteer(r.ID),
	}
}

// Models returns the configured native model catalog.
func (s *Service) Models(ctx context.Context) ([]engine.ModelInfo, error) {
	return s.catalog.Available(ctx)
}

// SearchModelTemplates searches built-in and cached models.dev model capability presets.
func (s *Service) SearchModelTemplates(query string, limit int) []engine.ModelTemplate {
	return s.catalog.SearchModelTemplates(query, limit)
}

// CheckModel reports pending discovery separately from an invalid selection.
func (s *Service) CheckModel(ctx context.Context, provider, modelID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkModel(ctx, provider, modelID)
}

func (s *Service) checkModel(ctx context.Context, provider, modelID string) error {
	if err := s.catalog.ModelReady(provider); err != nil {
		return err
	}
	models, err := s.Models(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(models, func(m engine.ModelInfo) bool { return m.Provider == provider && m.ID == modelID }) {
		return fmt.Errorf("%w: no model %s/%s with credentials", ErrInvalid, provider, modelID)
	}
	return nil
}

// CheckSession checks session overrides and task settings before the caller saves them.
func (s *Service) CheckSession(ctx context.Context, c session.Settings) error {
	if c.ThinkingLevel != "" && !slices.Contains(thinkingLevels, c.ThinkingLevel) {
		return fmt.Errorf("%w: unknown thinking level %q", ErrInvalid, c.ThinkingLevel)
	}
	if (c.Provider == "") != (c.ModelID == "") {
		return fmt.Errorf("%w: give both the provider and the model ID, or neither", ErrInvalid)
	}
	if c.ModelID == "" {
		return nil
	}
	return s.CheckModel(ctx, c.Provider, c.ModelID)
}

// SetProvider adds provider p or changes it, gives all providers to the runtime, and returns the
// saved provider. An empty APIKey keeps the saved key for HTTP providers. When the runtime cannot list the models of
// p, p stays saved and the returned provider has the reason in Error.
func (s *Service) SetProvider(ctx context.Context, p Provider) (Provider, error) {
	s.mu.Lock()
	locked := true
	defer func() {
		if locked {
			s.mu.Unlock()
		}
	}()
	builtins, err := s.catalog.Builtins(ctx)
	if err != nil {
		return Provider{}, err
	}
	i := slices.IndexFunc(builtins, func(b engine.ProviderInfo) bool { return b.ID == p.ID })
	if !engine.IsCLIAPI(p.API) {
		p.Command, p.RunnerID, p.Args, p.AutoApprove = "", "", "", false
	}
	if p.API == "" {
		if i < 0 {
			return Provider{}, fmt.Errorf("%w: unknown built-in provider %q", ErrInvalid, p.ID)
		}
		p.Name, p.BaseURL, p.Models = builtins[i].Name, "", nil
	} else {
		if _, ok := APIs[p.API]; !ok {
			return Provider{}, fmt.Errorf("%w: unknown API %q", ErrInvalid, p.API)
		}
		if !customID.MatchString(p.ID) {
			return Provider{}, fmt.Errorf("%w: the ID must be 1 to 40 lowercase letters, digits, or hyphens", ErrInvalid)
		}
		if i >= 0 {
			return Provider{}, fmt.Errorf("%w: %q is a built-in provider; choose another ID", ErrInvalid, p.ID)
		}
		if engine.IsCLIAPI(p.API) {
			if err := s.checkCLI(ctx, &p); err != nil {
				return Provider{}, err
			}
			p.BaseURL, p.APIKey = "", ""
		} else if err := checkBaseURL(p.BaseURL); err != nil {
			return Provider{}, err
		}
		p.Name = cmp.Or(p.Name, p.ID)
	}

	saved, err := s.q.GetProvider(ctx, p.ID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		saved.CreatedAt = time.Now().UnixMilli()
	case err != nil:
		return Provider{}, err
	}
	if engine.IsCLIAPI(saved.Api) && (saved.Api != p.API || cmp.Or(saved.RunnerID, runner.LocalID) != cmp.Or(p.RunnerID, runner.LocalID)) {
		return Provider{}, fmt.Errorf("%w: add a new CLI provider to use a different API or Runner", ErrConflict)
	}
	if saved.Api == "oar" && saved.Args != p.Args {
		return Provider{}, fmt.Errorf("%w: add a new OAR provider to use a different runtime", ErrConflict)
	}
	if !engine.IsCLIAPI(p.API) {
		p.APIKey = cmp.Or(p.APIKey, saved.ApiKey)
	}
	if p.API == "" && p.APIKey == "" {
		return Provider{}, fmt.Errorf("%w: enter an API key", ErrInvalid)
	}
	modelsList := cleanModels(p.Models)
	cleanedConfigs, err := cleanModelConfigs(p.API, modelsList, p.ModelConfigs)
	if err != nil {
		return Provider{}, err
	}
	encodedConfigs, err := marshalModelConfigs(cleanedConfigs)
	if err != nil {
		return Provider{}, err
	}
	row := sqlc.UpsertProviderParams{
		ID: p.ID, Name: p.Name, Api: p.API, BaseUrl: p.BaseURL, ApiKey: p.APIKey,
		Models: strings.Join(modelsList, ","), CreatedAt: saved.CreatedAt, Command: p.Command, RunnerID: p.RunnerID, Args: p.Args,
		ModelConfigs: encodedConfigs,
	}
	if p.AutoApprove {
		row.AutoApprove = 1
	}
	if err := s.q.UpsertProvider(ctx, row); err != nil {
		return Provider{}, err
	}
	discovery, err := s.registerProviders(ctx, false)
	if err != nil {
		return Provider{}, fmt.Errorf("saved, but the runtime did not apply it: %w", err)
	}
	locked = false
	s.mu.Unlock()
	failures, err := discovery.Wait(ctx)
	if err != nil {
		return Provider{}, err
	}
	models, err := s.Models(ctx)
	if err != nil {
		return Provider{}, err
	}
	result := s.provider(sqlc.Provider(row), models)
	if failure, ok := failures[p.ID]; ok {
		result.Error = failure
	}
	return result, nil
}

// ListProviderModels lists the models of a custom provider and saves nothing.
// For HTTP providers, an empty APIKey uses the saved key. A failed listing wraps
// ErrInvalid, because the user can fix it in the input.
func (s *Service) ListProviderModels(ctx context.Context, p Provider) ([]engine.ListedModel, error) {
	if _, ok := APIs[p.API]; !ok {
		return nil, fmt.Errorf("%w: unknown API %q", ErrInvalid, p.API)
	}
	if engine.IsCLIAPI(p.API) {
		if err := s.checkCLI(ctx, &p); err != nil {
			return nil, err
		}
	} else if err := checkBaseURL(p.BaseURL); err != nil {
		return nil, err
	}
	if !engine.IsCLIAPI(p.API) && p.APIKey == "" && p.ID != "" {
		saved, err := s.q.GetProvider(ctx, p.ID)
		switch {
		// A built-in key must not go to a custom URL.
		case err == nil && saved.Api != "":
			p.APIKey = saved.ApiKey
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return nil, err
		}
	}
	models, err := s.catalog.ListProviderModels(ctx, engine.ProviderSettings{ID: p.ID, Name: p.Name, API: p.API, BaseURL: p.BaseURL, APIKey: p.APIKey, Command: p.Command, Args: p.Args, RunnerID: p.RunnerID})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return models, nil
}

// ProviderQuota reads the account quota of the saved CLI provider id.
func (s *Service) ProviderQuota(ctx context.Context, id string) (engine.ACPQuota, error) {
	quota, err := s.catalog.ACPQuota(ctx, id)
	return quota, acpError(ctx, err)
}

// ProviderUpdate checks npm for a newer version of the CLI of ACP provider id.
func (s *Service) ProviderUpdate(ctx context.Context, id string) (engine.ACPUpdate, error) {
	update, err := s.catalog.ACPUpdateStatus(ctx, id)
	return update, acpError(ctx, err)
}

// UpdateProvider installs the latest npm version of the CLI of ACP provider id.
// Then it lists the models again, because a new CLI version can add models.
func (s *Service) UpdateProvider(ctx context.Context, id string) (engine.ACPUpdate, error) {
	if err := s.catalog.UpdateACP(ctx, id); err != nil {
		return engine.ACPUpdate{}, acpError(ctx, err)
	}
	s.mu.Lock()
	discovery, err := s.registerProviders(ctx, false)
	s.mu.Unlock()
	if err != nil {
		return engine.ACPUpdate{}, fmt.Errorf("updated, but the runtime did not reload the providers: %w", err)
	}
	if _, err := discovery.Wait(ctx); err != nil {
		return engine.ACPUpdate{}, err
	}
	return s.ProviderUpdate(ctx, id)
}

// acpError reports a CLI failure as a refused request (400). A missing provider stays 404.
func acpError(ctx context.Context, err error) error {
	if err != nil && !errors.Is(err, engine.ErrNoAcpProvider) && ctx.Err() == nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return err
}

// DeleteProvider removes provider id.
func (s *Service) DeleteProvider(ctx context.Context, id string) error {
	s.mu.Lock()
	if err := s.q.DeleteProvider(ctx, id); err != nil {
		s.mu.Unlock()
		return err
	}
	discovery, err := s.registerProviders(ctx, false)
	s.mu.Unlock()
	if err != nil {
		return fmt.Errorf("saved, but the runtime did not apply it: %w", err)
	}
	_, err = discovery.Wait(ctx)
	return err
}

// RegisterStartupProviders applies saved providers without waiting for discovery.
func (s *Service) RegisterStartupProviders(ctx context.Context) (*engine.Discovery, error) {
	return s.registerProviders(ctx, true)
}

func (s *Service) registerProviders(ctx context.Context, startup bool) (*engine.Discovery, error) {
	rows, err := s.q.ListProviders(ctx)
	if err != nil {
		return nil, err
	}
	providers := make([]engine.ProviderSettings, len(rows))
	for i, r := range rows {
		providers[i] = engine.ProviderSettings{
			ID: r.ID, Name: r.Name, API: r.Api, BaseURL: r.BaseUrl, APIKey: r.ApiKey,
			Command: r.Command, Args: r.Args, RunnerID: r.RunnerID,
			Models: splitModels(r.Models), ModelConfigs: parseModelConfigs(r.ModelConfigs),
		}
	}
	configure := s.catalog.ConfigureAsync
	if startup {
		configure = s.catalog.ConfigureStartup
	}
	discovery, err := configure(ctx, providers)
	if err == nil {
		s.Changes.Publish(change.TopicBoard)
	}
	return discovery, err
}

// SpeechEndpoint reuses a saved provider, but never assumes its model supports audio.
func (s *Service) SpeechEndpoint(ctx context.Context, id string) (speech.Endpoint, error) {
	row, err := s.q.GetProvider(ctx, id)
	if err != nil {
		return speech.Endpoint{}, errors.New("speech provider is not configured")
	}
	if row.BaseUrl == "" || row.Api == "anthropic-messages" || engine.IsCLIAPI(row.Api) {
		return speech.Endpoint{}, errors.New("speech needs an explicit OpenAI-compatible provider base URL")
	}
	key, err := s.catalog.ProviderAPIKey(ctx, id)
	if err != nil {
		return speech.Endpoint{}, errors.New("speech provider credentials are unavailable")
	}
	if strings.HasPrefix(key, "op://") {
		if s.bots == nil {
			return speech.Endpoint{}, errors.New("speech provider credential references are unavailable")
		}
		key, err = s.bots.ResolveProviderAPIKey(ctx, key)
		if err != nil {
			return speech.Endpoint{}, errors.New("speech provider credentials are unavailable")
		}
	}
	return speech.Endpoint{URL: row.BaseUrl, APIKey: key}, nil
}

func (s *Service) checkCLI(ctx context.Context, p *Provider) error {
	res, err := runner.ResolveRunner(ctx, s.q, p.RunnerID)
	if err != nil {
		if errors.Is(err, runner.ErrNotFound) || errors.Is(err, runner.ErrAmbiguous) {
			return fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		return err
	}
	if res.ID == "" || res.Kind == runner.KindLocal {
		p.RunnerID = ""
	} else {
		if res.Kind != runner.KindRunner {
			return fmt.Errorf("%w: CLI providers are not supported on this Runner", ErrInvalid)
		}
		p.RunnerID = res.ID
	}
	if p.API == "oar" {
		p.Command = cmp.Or(strings.TrimSpace(p.Command), "oar")
		p.AutoApprove = false
		if p.Args == "" || strings.HasPrefix(p.Args, "-") || strings.ContainsFunc(p.Args, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
			return fmt.Errorf("%w: enter one OAR runtime name without spaces or a leading dash", ErrInvalid)
		}
		return checkCommand(p)
	}
	p.Args = strings.TrimSpace(p.Args)
	if strings.ContainsRune(p.Args, '\x00') {
		return fmt.Errorf("%w: CLI arguments cannot contain a null character", ErrInvalid)
	}
	return checkCommand(p)
}

func checkCommand(p *Provider) error {
	p.Command = strings.TrimSpace(p.Command)
	if p.Command == "" {
		if p.ID != "agy" {
			return fmt.Errorf("%w: enter a CLI command", ErrInvalid)
		}
		p.Command = p.ID
	}
	if strings.ContainsFunc(p.Command, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) ||
		strings.ContainsRune(p.Command, filepath.Separator) && !filepath.IsAbs(p.Command) {
		return fmt.Errorf("%w: enter a CLI command name or an absolute executable path without spaces or arguments", ErrInvalid)
	}
	return nil
}

// checkBaseURL accepts an absolute http or https URL without user info, so the API key is the
// only credential and the URL can appear in logs.
func checkBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return fmt.Errorf("%w: the base URL must be an http or https URL without a user name, for example http://127.0.0.1:3425/v1", ErrInvalid)
	}
	return nil
}

func cleanModels(models []string) []string {
	var out []string
	for _, m := range models {
		if m = strings.TrimSpace(m); m != "" && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

func splitModels(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(s, ",")
}

func parseModelConfigs(raw string) map[string]engine.ModelConfig {
	if raw == "" {
		return nil
	}
	var out map[string]engine.ModelConfig
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		slog.Warn("ignore invalid provider model_configs", "err", err)
		return nil
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func marshalModelConfigs(configs map[string]engine.ModelConfig) (string, error) {
	if len(configs) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(configs)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func cleanModelConfigs(api string, enabled []string, configs map[string]engine.ModelConfig) (map[string]engine.ModelConfig, error) {
	if api == "" || engine.IsCLIAPI(api) || len(configs) == 0 {
		return nil, nil
	}
	out := make(map[string]engine.ModelConfig, len(configs))
	for rawID, cfg := range configs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			return nil, fmt.Errorf("%w: model config ID cannot be empty", ErrInvalid)
		}
		if len(enabled) > 0 && !slices.Contains(enabled, id) {
			continue
		}
		if err := engine.ValidateModelConfig(cfg); err != nil {
			return nil, fmt.Errorf("%w: model %q: %w", ErrInvalid, id, err)
		}
		input := []ai.ModelInputModality{ai.ModelInputText}
		if slices.Contains(cfg.Input, ai.ModelInputImage) {
			input = append(input, ai.ModelInputImage)
		}
		cfg.Input = input
		out[id] = cfg
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}
