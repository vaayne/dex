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
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/notify"
	"github.com/vaayne/dex/internal/preview"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/speech"
)

// ErrInvalid wraps the errors of a change that the service refuses.
var ErrInvalid = errors.New("invalid settings")

// APIs are the APIs a custom provider can use, with their names for the UI.
var APIs = func() map[string]string {
	names := map[string]string{"oar": "OAR CLI"}
	for id, protocol := range ai.Protocols() {
		names[id] = protocol.Name
	}
	return names
}()

// A custom provider ID becomes a pi-ai provider ID and the first part of a model reference.
var customID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// Settings is the complete view for the web UI. It never holds a secret.
type Settings struct {
	Protocols map[string]ai.ProviderProtocol `json:"protocols"`
	Directory []engine.CatalogProvider       `json:"directory"`
	// Providers are the providers that the user added, in the order of addition.
	Providers      []Provider         `json:"providers"`
	ProviderGroups []db.ProviderGroup `json:"providerGroups"`
	// Builtins are all pi-ai built-in providers that take an API key, for the UI to add one.
	Builtins []engine.ProviderInfo `json:"builtins"`
	// APIs are the APIs of custom providers: ID → name.
	APIs          map[string]string `json:"apis"`
	QuietHours    notify.QuietHours `json:"quietHours"`
	ContextWindow *int              `json:"contextWindow,omitzero"`
}

// thinkingLevels are pi-ai's ModelThinkingLevel values. pi-ai sends the nearest level that the
// model supports, so any level is valid for any model.
var thinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

// Provider is a provider that the user added. API is empty for a pi-ai built-in provider. The API
// key is write-only: requests send it, responses report only whether one is saved.
type Provider struct {
	APIMode         string                        `json:"apiMode,omitempty"`
	SetupAPI        string                        `json:"setupApi,omitempty"`
	DirectoryID     string                        `json:"directoryId,omitempty"`
	Connection      engine.ProviderConnection     `json:"connection,omitzero"`
	LegacyRoute     string                        `json:"-"`
	SessionToken    string                        `json:"-"`
	SessionTokenSet bool                          `json:"sessionTokenSet,omitempty"`
	Generation      string                        `json:"generation,omitempty"`
	ID              string                        `json:"id"`
	Name            string                        `json:"name"`
	API             string                        `json:"api"`
	BaseURL         string                        `json:"baseUrl"`
	APIKey          string                        `json:"-"`
	Command         string                        `json:"command,omitempty"`
	Args            string                        `json:"args,omitempty"`
	RunnerID        string                        `json:"runnerId,omitempty"`
	CLICapabilities *engine.CLICapabilities       `json:"cliCapabilities,omitempty"`
	KeySet          bool                          `json:"keySet"`
	Models          []string                      `json:"models"`
	ModelConfigs    map[string]engine.ModelConfig `json:"modelConfigs,omitempty"`
	// ModelCount is the number of models that the runtime has for the provider.
	ModelCount int `json:"modelCount"`
	// Error is why the runtime could not list the provider's models, or empty.
	Error           string `json:"error,omitempty"`
	availableModels []engine.ModelInfo
	groupRuntime    string
}

// Service reads and changes settings.
type Service struct {
	Previews *preview.Service
	Changes  *change.Broker // Set before use.

	db      *sql.DB
	q       *sqlc.Queries
	catalog *engine.Catalog
	bots    *engine.Bots
	envs    *runner.Manager
	// Serializes provider save and apply. Bot and channel changes have their own lock.
	mu sync.Mutex
}

// New returns the global settings service.
func New(conn *sql.DB, catalog *engine.Catalog, bots *engine.Bots, envs *runner.Manager) *Service {
	return &Service{db: conn, q: sqlc.New(conn), catalog: catalog, bots: bots, envs: envs}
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
		// The harness owns the names of built-in providers.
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
	groups, err := db.ReadProviderGroups(ctx, s.q)
	if err != nil {
		return Settings{}, err
	}
	return Settings{
		ProviderGroups: groups,
		ContextWindow:  contextWindow,
		QuietHours:     quietHours,
		Providers:      providers,
		Builtins:       builtins,
		Directory:      s.catalog.Directory(),
		APIs:           APIs, Protocols: ai.Protocols(),
	}, nil
}

// AccountSettings returns the account's own providers and OAR provider groups
// backed by the caller's available model snapshot.
func (s *Service) AccountSettings(ctx context.Context, user string, models []engine.ModelInfo) (Settings, error) {
	rows, err := s.q.ListProviders(ctx)
	if err != nil {
		return Settings{}, err
	}
	providers := make([]Provider, 0, len(rows))
	for _, r := range rows {
		if r.OwnerID != user || (r.ID == "faux" && r.BaseUrl == engine.FauxProviderURL) {
			continue
		}
		providers = append(providers, s.provider(r, models))
	}
	groups, err := ReadAccountProviderGroups(ctx, s.q, user)
	if err != nil {
		return Settings{}, err
	}
	return Settings{
		ProviderGroups: groups,
		Providers:      providers,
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
	var available []engine.ModelInfo
	for _, m := range models {
		if m.Provider == r.ID {
			available = append(available, m)
		}
	}
	if (r.Api == "" || r.DirectoryID != "") && r.Models == "" && len(available) == 0 {
		msg = "No models are available from models.dev. Enter model IDs manually or retry after sync."
	}
	connection := decodeConnection(r.Connection)
	setup := (ai.ProviderConfig{LegacyRoute: r.LegacyRoute, BaseURL: r.BaseUrl}).SetupAPI()
	if setup != "" {
		msg = "Edit this connection to enter its endpoint settings and API key."
	}
	p := Provider{
		Generation:  s.catalog.QuotaGeneration(r.ID),
		DirectoryID: r.DirectoryID, Connection: connection.ProviderConnection, APIMode: connection.APIMode, SetupAPI: string(setup), LegacyRoute: r.LegacyRoute, SessionTokenSet: r.SessionToken != "",
		ID: r.ID, Name: r.Name, API: r.Api, BaseURL: r.BaseUrl, KeySet: r.ApiKey != "", Models: splitModels(r.Models),
		ModelConfigs: parseModelConfigs(r.ModelConfigs),
		Command:      r.Command, Args: r.Args, RunnerID: r.RunnerID,
		ModelCount: len(available), Error: msg, availableModels: available,
	}
	if caps, ok := s.catalog.CachedOARCapabilities(r.ID); ok {
		p.CLICapabilities = &caps
	}
	return p
}

// Directory returns the embedded/synced provider directory.
func (s *Service) Directory() []engine.CatalogProvider {
	if s != nil && s.catalog != nil {
		return s.catalog.Directory()
	}
	return ai.NewCatalog(ai.CatalogOptions{Offline: true}).Directory()
}

// ListDirectoryModels returns the catalog defaults for one directory provider and API.
func (s *Service) ListDirectoryModels(id, api string) []engine.ListedModel {
	if s != nil && s.catalog != nil {
		return s.catalog.ListDirectoryModels(id, api)
	}
	return (&engine.Catalog{}).ListDirectoryModels(id, api)
}

// Models returns the configured native model catalog.
func (s *Service) Models(ctx context.Context) ([]engine.ModelInfo, error) {
	return s.catalog.Available(ctx)
}

// SearchModelTemplates searches cached models.dev model capability presets.
func (s *Service) SearchModelTemplates(query string, limit int) []engine.ModelTemplate {
	return s.catalog.SearchModelTemplates(query, limit)
}

// Catalog returns the shared model capability catalog.
func (s *Service) Catalog() *engine.Catalog {
	if s == nil {
		return nil
	}
	return s.catalog
}

// CheckModel reports pending discovery separately from an invalid selection.
func (s *Service) CheckModel(ctx context.Context, provider, modelID string) error {
	_, err := s.ResolveModel(ctx, provider, modelID, "")
	return err
}

func (s *Service) ResolveSession(ctx context.Context, c session.Settings) (session.Settings, error) {
	if c.ThinkingLevel != "" && !slices.Contains(thinkingLevels, c.ThinkingLevel) {
		return c, fmt.Errorf("%w: unknown thinking level %q", ErrInvalid, c.ThinkingLevel)
	}
	if (c.Provider == "") != (c.ModelID == "") {
		return c, fmt.Errorf("%w: give both the provider and the model ID, or neither", ErrInvalid)
	}
	if c.ModelID == "" {
		return c, nil
	}
	var err error
	c.Provider, err = s.ResolveModel(ctx, c.Provider, c.ModelID, c.ThinkingLevel)
	return c, err
}

// SetProvider adds provider p or changes it, gives all providers to the runtime, and returns the
// saved provider. An empty APIKey keeps the saved key only for the same endpoint. When the runtime cannot list the models of
// p, p stays saved and the returned provider has the reason in Error.
func (s *Service) SetProvider(ctx context.Context, p Provider) (Provider, error) {
	return s.saveProvider(ctx, p.ID, providerUpsert, func(Provider) Provider { return p })
}

type providerSaveMode int

const (
	providerUpsert providerSaveMode = iota
	providerCreate
	providerUpdate
)

func (s *Service) saveProvider(ctx context.Context, id string, mode providerSaveMode, apply func(Provider) Provider) (Provider, error) {
	s.mu.Lock()
	locked := true
	defer func() {
		if locked {
			s.mu.Unlock()
		}
	}()
	saved, err := s.q.GetProvider(ctx, id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if mode == providerUpdate {
			return Provider{}, fmt.Errorf("%w: provider %q not found", ErrInvalid, id)
		}
		saved.CreatedAt = time.Now().UnixMilli()
	case err != nil:
		return Provider{}, err
	case mode == providerCreate:
		return Provider{}, fmt.Errorf("%w: provider %q already exists", ErrInvalid, id)
	}
	var prior Provider
	if mode == providerUpdate {
		prior = s.provider(saved, nil)
	}
	p := apply(prior)
	p.LegacyRoute = ""
	p.ID = id
	p.APIKey = strings.TrimSpace(p.APIKey)
	p.BaseURL = strings.TrimSpace(p.BaseURL)
	previous := decodeConnection(saved.Connection)
	if err := s.selectProtocol(&p, saved, previous); err != nil {
		return Provider{}, err
	}
	legacyBase, legacyAPI, builtin := ai.LegacyProvider(p.ID)
	if p.API == "" {
		if !builtin || saved.ID != "" && saved.LegacyRoute == "" && saved.Api != "" {
			return Provider{}, fmt.Errorf("%w: unknown built-in provider %q", ErrInvalid, p.ID)
		}
		p.API, p.BaseURL, p.DirectoryID, p.LegacyRoute = string(legacyAPI), legacyBase, p.ID, p.ID
		if saved.LegacyRoute != "" {
			p.API, p.BaseURL, p.DirectoryID, p.LegacyRoute = saved.Api, saved.BaseUrl, saved.DirectoryID, saved.LegacyRoute
			p.Connection = previous.ProviderConnection
		}
	} else if saved.LegacyRoute != "" && p.APIMode == previous.APIMode && p.API == saved.Api && p.BaseURL == saved.BaseUrl && p.Connection == previous.ProviderConnection {
		p.LegacyRoute = saved.LegacyRoute
	}
	if p.APIKey == "" && saved.ApiKey != "" && p.LegacyRoute != saved.LegacyRoute {
		return Provider{}, fmt.Errorf("%w: enter a new API key for the changed connection", ErrInvalid)
	}
	if _, ok := APIs[p.API]; !ok {
		return Provider{}, fmt.Errorf("%w: unknown API %q", ErrInvalid, p.API)
	}
	if !customID.MatchString(p.ID) {
		return Provider{}, fmt.Errorf("%w: the ID must be 1 to 40 lowercase letters, digits, or hyphens", ErrInvalid)
	}
	if saved.ID == "" && builtin && p.LegacyRoute == "" {
		return Provider{}, fmt.Errorf("%w: %q is a built-in provider; choose another ID", ErrInvalid, p.ID)
	}
	if engine.IsCLIAPI(p.API) {
		if err := s.checkCLI(ctx, &p); err != nil {
			return Provider{}, err
		}
		p.BaseURL, p.APIKey, p.DirectoryID, p.SessionToken = "", "", "", ""
		p.Connection = engine.ProviderConnection{}
	} else {
		p.Command, p.RunnerID, p.Args = "", "", ""
		if p.LegacyRoute == "" {
			p.BaseURL, err = p.httpConfig().Endpoint()
			if err != nil {
				return Provider{}, fmt.Errorf("%w: %w", ErrInvalid, err)
			}
		}
	}
	if p.Name == "" && p.LegacyRoute != "" && saved.Name == "" {
		if info := s.catalog.Models.GetProvider(p.ID); info != nil {
			p.Name = info.Name
		}
	}
	p.Name = cmp.Or(p.Name, saved.Name, p.ID)

	if engine.IsCLIAPI(saved.Api) && (saved.Api != p.API || cmp.Or(saved.RunnerID, runner.LocalID) != cmp.Or(p.RunnerID, runner.LocalID)) {
		return Provider{}, fmt.Errorf("%w: add a new CLI provider to use a different API or Runner", ErrConflict)
	}
	if saved.Api == "oar" && saved.Args != p.Args {
		return Provider{}, fmt.Errorf("%w: add a new OAR provider to use a different runtime", ErrConflict)
	}
	sameTarget := p.API == saved.Api && p.BaseURL == saved.BaseUrl &&
		p.Connection == previous.ProviderConnection && p.LegacyRoute == saved.LegacyRoute
	if !engine.IsCLIAPI(p.API) {
		if sameTarget {
			if p.APIKey == "" {
				p.APIKey = saved.ApiKey
				p.SessionToken = cmp.Or(p.SessionToken, saved.SessionToken)
			}
		} else if saved.ApiKey != "" && p.APIKey == "" {
			return Provider{}, fmt.Errorf("%w: enter a new API key for the changed connection", ErrInvalid)
		}
		if err := p.httpConfig().ValidateCredentials(); err != nil {
			return Provider{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
	}
	connection, err := EncodeConnection(p.Connection, p.APIMode)
	if err != nil {
		return Provider{}, err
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
		ModelConfigs: encodedConfigs, DirectoryID: p.DirectoryID, LegacyRoute: p.LegacyRoute,
		Connection: connection, SessionToken: p.SessionToken,
	}
	row.BuiltinID = p.LegacyRoute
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
	stored, err := s.q.GetProvider(ctx, row.ID)
	if err != nil {
		return Provider{}, err
	}
	result := s.provider(stored, models)
	if failure, ok := failures[p.ID]; ok {
		result.Error = failure
	}
	return result, nil
}

// ListProviderModels lists the models of a custom provider and saves nothing.
// For HTTP providers, an empty APIKey uses the saved key only for the same endpoint. A failed listing wraps
// ErrInvalid, because the user can fix it in the input.
func (s *Service) ListProviderModels(ctx context.Context, p Provider) ([]engine.ListedModel, error) {
	if p.DirectoryID != "" {
		return s.catalog.ListDirectoryModels(p.DirectoryID, p.API), nil
	}
	if _, ok := APIs[p.API]; !ok {
		return nil, fmt.Errorf("%w: unknown API %q", ErrInvalid, p.API)
	}
	if engine.IsCLIAPI(p.API) {
		if err := s.checkCLI(ctx, &p); err != nil {
			return nil, err
		}
	} else if err := ai.ValidateBaseURL(p.BaseURL); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if !engine.IsCLIAPI(p.API) && p.APIKey == "" && p.ID != "" {
		saved, err := s.q.GetProvider(ctx, p.ID)
		switch {
		case err == nil && saved.LegacyRoute == "" && saved.DirectoryID == "" && p.API == saved.Api && p.BaseURL == saved.BaseUrl:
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
func (s *Service) ProviderQuota(ctx context.Context, id, generation, mode string) (engine.CLIQuota, error) {
	quota, err := s.catalog.ReadQuota(ctx, id, generation, mode)
	return quota, cliError(ctx, err)
}

// cliError reports a CLI failure as a refused request (400). A missing provider stays 404.
func cliError(ctx context.Context, err error) error {
	if err != nil && !errors.Is(err, engine.ErrNoCLIProvider) && ctx.Err() == nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return err
}

// DeleteProvider removes provider id.
func (s *Service) DeleteProvider(ctx context.Context, id string) error {
	s.mu.Lock()
	if err := s.deleteProvider(ctx, id); err != nil {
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
		connection := decodeConnection(r.Connection)
		providers[i] = engine.ProviderSettings{APIMode: connection.APIMode,
			ID: r.ID, Name: r.Name, API: r.Api, BaseURL: r.BaseUrl, APIKey: r.ApiKey,
			Command: r.Command, Args: r.Args, RunnerID: r.RunnerID,
			Models: splitModels(r.Models), ModelConfigs: parseModelConfigs(r.ModelConfigs),
			DirectoryID: r.DirectoryID, LegacyRoute: r.LegacyRoute, Connection: connection.ProviderConnection, SessionToken: r.SessionToken,
		}
	}
	if s.catalog == nil {
		if s.Changes != nil {
			s.Changes.Publish(change.TopicBoard, change.TopicSettings)
		}
		return nil, nil
	}
	configure := s.catalog.ConfigureAsync
	if startup {
		configure = s.catalog.ConfigureStartup
	}
	discovery, err := configure(ctx, providers)
	if err == nil {
		s.Changes.Publish(change.TopicBoard, change.TopicSettings)
	}
	return discovery, err
}

// SpeechEndpoint reuses a saved provider, but never assumes its model supports audio.
func (s *Service) SpeechEndpoint(ctx context.Context, id string) (speech.Endpoint, error) {
	row, err := s.q.GetProvider(ctx, id)
	if err != nil {
		return speech.Endpoint{}, errors.New("speech provider is not configured")
	}
	if !(ai.ProviderConfig{BaseURL: row.BaseUrl, LegacyRoute: row.LegacyRoute, DirectoryID: row.DirectoryID, API: ai.API(row.Api)}).SupportsSpeech() {
		return speech.Endpoint{}, errors.New("speech needs an explicit OpenAI-compatible provider base URL")
	}
	key := row.ApiKey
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
		if err := s.envs.Runners().CheckCLIHost(ctx, res.ID); err != nil {
			return err
		}
		p.RunnerID = res.ID
	}
	p.Command = "dex-oar"
	if p.Args == "" || strings.HasPrefix(p.Args, "-") || strings.ContainsFunc(p.Args, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("%w: enter one OAR runtime name without spaces or a leading dash", ErrInvalid)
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

func ParseModelConfigs(raw string) map[string]engine.ModelConfig {
	return parseModelConfigs(raw)
}

func MarshalModelConfigs(configs map[string]engine.ModelConfig) (string, error) {
	return marshalModelConfigs(configs)
}

func CleanModelConfigs(api string, enabled []string, configs map[string]engine.ModelConfig) (map[string]engine.ModelConfig, error) {
	return cleanModelConfigs(api, enabled, configs)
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
