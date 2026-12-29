package engine

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
)

type ProviderSettings struct {
	DirectoryID  string
	LegacyRoute  string
	Connection   ProviderConnection
	SessionToken string
	ID           string                 `json:"id"`
	Name         string                 `json:"name"`
	API          string                 `json:"api"`
	BaseURL      string                 `json:"baseUrl"`
	APIKey       string                 `json:"apiKey"`
	Command      string                 `json:"command,omitempty"`
	Args         string                 `json:"args,omitempty"`
	RunnerID     string                 `json:"runnerId,omitempty"`
	Models       []string               `json:"models"`
	ModelConfigs map[string]ModelConfig `json:"modelConfigs,omitempty"`
}
type ProviderInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Source string `json:"source,omitempty"`
}

type ModelInfo struct {
	Provider        string                  `json:"provider"`
	ID              string                  `json:"id"`
	Name            string                  `json:"name"`
	Reasoning       bool                    `json:"reasoning"`
	Input           []ai.ModelInputModality `json:"input"`
	ThinkingLevels  []ai.ModelThinkingLevel `json:"thinkingLevels"`
	ContextWindow   int                     `json:"contextWindow,omitzero"`
	MaxOutputTokens int                     `json:"maxOutputTokens,omitzero"`
}
type Catalog struct {
	quotaQueue       []*quotaJob
	quotaBusy        map[string]bool
	Models           *ai.Models
	hostEnv          *toolEnv
	cliRunners       *runner.Runners
	accountRemoteCLI func(context.Context, string) (*outbound.Client, error)
	modelsDev        *modelsDevStore
	dexoarCfg        dexoar.Config
	dexoarSup        *dexoar.Supervisor
	onDiscoveryDone  func()
	builtins         map[string]ProviderSettings
	pendingCatalog   bool
	custom           map[string]*providerRegistration
	closed           bool
	work             sync.WaitGroup
	mu               sync.Mutex
}

// Server credentials must come from settings, never from the host process.
func noProviderEnv(string) (string, bool) { return "", false }

// NewCatalog constructs a standalone provider model catalog for settings and provider tools.
func NewCatalog(fake bool, fakeInputSuffixes ...string) *Catalog {
	return newCatalog(fake, fakeInputSuffixes...)
}

func newCatalog(fake bool, fakeInputSuffixes ...string) *Catalog {
	c := &Catalog{custom: map[string]*providerRegistration{}, Models: ai.CreateModels()}
	ai.RegisterProviders(c.Models, nil, nil, noProviderEnv, nil)
	if fake {
		c.Models.SetProvider(fakeProvider(fakeInputSuffixes...))
	}
	return c
}

// ErrModelsPending tells callers to retry after model discovery finishes.
var ErrModelsPending = errors.New("model discovery is pending")

type providerRegistration struct {
	generation string
	quota      quotaCache
	settings   ProviderSettings
	discovery  *Discovery
	cancel     context.CancelFunc
	oar        atomic.Pointer[oarCapabilities]
}

// Discovery is the completion of one configuration operation.
// Results belong to that operation, even if another operation replaces its providers.
type Discovery struct {
	done          chan struct{}
	failures      map[string]string
	runnerOffline bool
	err           error
}

// Done closes when this operation's discovery has finished.
func (d *Discovery) Done() <-chan struct{} { return d.done }

// Wait waits for this operation without holding a catalog or engine lock.
func (d *Discovery) Wait(ctx context.Context) (map[string]string, error) {
	if d == nil {
		return nil, nil
	}
	select {
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case <-d.done:
		return d.failures, d.err
	}
}

type startupDiscoveryKey struct{}

// ConfigureStartup registers providers and gives Machine probes time to connect.
func (c *Catalog) ConfigureStartup(ctx context.Context, providers []ProviderSettings) (*Discovery, error) {
	return c.ConfigureAsync(context.WithValue(ctx, startupDiscoveryKey{}, true), providers)
}

// ConfigureAsync registers credentials and static models before returning.
// New, changed, and failed dynamic providers need discovery. Other providers keep their catalogs.
func (c *Catalog) ConfigureAsync(ctx context.Context, providers []ProviderSettings) (*Discovery, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, p := range providers {
		if _, err := ai.ProviderStream(ai.API(p.API)); p.API != "" && !IsCLIAPI(p.API) && err != nil {
			return nil, fmt.Errorf("unsupported provider API")
		}
	}
	builtins := map[string]ProviderSettings{}
	desired := make(map[string]ProviderSettings, len(providers))
	for _, p := range providers {
		desired[p.ID] = p
		if p.API == "" {
			p.Models = slices.Clone(p.Models)
			builtins[p.ID] = p
		}
	}
	for id, current := range c.custom {
		if p, ok := desired[id]; !ok || p.API == "" {
			current.cancel()
			<-current.discovery.done
			c.Models.DeleteProvider(id)
			delete(c.custom, id)
		}
	}
	c.registerBuiltins(builtins)
	c.builtins = builtins
	if ctx.Value(startupDiscoveryKey{}) == true && c.modelsDev != nil && c.modelsDev.url != "" {
		snap := c.modelsDev.snap.Load()
		c.pendingCatalog = snap == nil || len(snap.byProvider) == 0
	}
	changes := map[string]*Discovery{}
	for _, p := range providers {
		if p.API == "" {
			continue
		}
		current := c.custom[p.ID]
		if current != nil && sameProviderSettings(current.settings, p) {
			select {
			case <-current.discovery.done:
				if current.discovery.err == nil && len(current.discovery.failures) == 0 {
					continue
				}
			default:
				continue
			}
		}
		if current != nil {
			current.cancel()
			// Discovery returns on cancellation before network callbacks finish.
			// Join its registration loop before a replacement can start a newer generation.
			<-current.discovery.done
		}
		// Keep our own copy because callers can reuse their settings slice or map.
		p.Models = slices.Clone(p.Models)
		p.ModelConfigs = cloneModelConfigs(p.ModelConfigs)
		discovery := c.registerProvider(ctx, p)
		if !p.staticModels() {
			changes[p.ID] = discovery
		}
	}
	operation := &Discovery{done: make(chan struct{}), failures: map[string]string{}}
	if len(changes) == 0 {
		close(operation.done)
		return operation, nil
	}
	c.work.Go(func() {
		defer close(operation.done)
		for id, discovery := range changes {
			<-discovery.done
			if msg := discovery.failures[id]; msg != "" {
				operation.failures[id] = msg
			}
			operation.err = errors.Join(operation.err, discovery.err)
		}
	})
	return operation, nil
}

// The caller holds c.mu. Rebuild from current settings so a sync cannot restore removed credentials.
func (c *Catalog) registerBuiltins(settings map[string]ProviderSettings) {
	ids := map[string][]string{}
	keys := map[string]string{}
	var providers map[string]map[string]modelSpec
	if c.modelsDev != nil {
		if snap := c.modelsDev.snap.Load(); snap != nil {
			providers = snap.byProvider
		}
	}
	for id := range c.builtins {
		ids[id] = nil
	}
	for id, p := range settings {
		keys[id] = p.APIKey
		ids[id] = p.Models
		if len(p.Models) == 0 && p.APIKey != "" {
			ids[id] = slices.Sorted(maps.Keys(providers[id]))
		}
	}
	ai.RegisterProviders(c.Models, ids, keys, noProviderEnv, func(m *ai.Model) {
		spec, ok := providers[m.ProviderID()][m.ID]
		if !ok {
			return
		}
		m.DisplayName = spec.Name
		m.Input = slices.Clone(spec.Input)
		m.Capabilities.ContextWindow = spec.ContextWindow
		m.Capabilities.MaxOutputTokens = spec.MaxOutputTokens
		m.Capabilities.SupportsImages = slices.Contains(m.Input, ai.ModelInputImage)
		if spec.ToolCall != nil {
			m.Capabilities.SupportsToolUse = *spec.ToolCall
		}
		m.ProviderMeta.Reasoning = spec.Reasoning
		switch {
		case !spec.Reasoning:
			m.Capabilities.MaxThinking = ""
			m.ThinkingLevelMap = nil
		case spec.MaxThinking != "":
			m.Capabilities.MaxThinking = spec.MaxThinking
			m.ThinkingLevelMap = maps.Clone(spec.ThinkingLevelMap)
		case m.Capabilities.MaxThinking == "":
			m.Capabilities.MaxThinking = ai.ThinkingLevelHigh
		}
	})
}

// registerProvider starts one discovery generation. The caller holds c.mu.
func (c *Catalog) registerProvider(ctx context.Context, p ProviderSettings) *Discovery {
	discovery := &Discovery{done: make(chan struct{}), failures: map[string]string{}}
	refreshCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	registration := &providerRegistration{settings: p, discovery: discovery, cancel: cancel}
	if IsCLIAPI(p.API) {
		registration.generation = uuid.NewV4().String()
	}
	c.custom[p.ID] = registration
	provider := c.configuredProvider(registration)
	c.Models.SetProvider(provider)
	if p.staticModels() {
		close(discovery.done)
		cancel()
		return discovery
	}

	c.work.Go(func() {
		defer cancel()
		defer func() {
			close(discovery.done)
			if c.onDiscoveryDone != nil {
				c.onDiscoveryDone()
			}
		}()
		// A canceled registration must not block its replacement on a slow runner.
		done := make(chan error, 1)
		c.work.Go(func() {
			models, err := c.fetchModels(refreshCtx, p, registration)
			if err == nil && refreshCtx.Err() == nil {
				provider.SetModels(models)
			}
			done <- err
		})
		select {
		case err := <-done:
			if err != nil {
				discovery.failures[p.ID] = err.Error()
				discovery.runnerOffline = errors.Is(err, outbound.ErrOffline) || errors.Is(err, outbound.ErrUnknown)
			}
		case <-refreshCtx.Done():
		}
		discovery.err = context.Cause(refreshCtx)
	})
	return discovery
}

func sameProviderSettings(a, b ProviderSettings) bool {
	return a.DirectoryID == b.DirectoryID && a.LegacyRoute == b.LegacyRoute && a.Connection == b.Connection && a.SessionToken == b.SessionToken && a.ID == b.ID && a.Name == b.Name && a.API == b.API && a.BaseURL == b.BaseURL && a.APIKey == b.APIKey && a.Command == b.Command && a.Args == b.Args && a.RunnerID == b.RunnerID && slices.Equal(a.Models, b.Models) && maps.EqualFunc(a.ModelConfigs, b.ModelConfigs, ModelConfig.equal)
}

// discoveryReady is a nonblocking gate for cold harness opens that can resume stored work.
func (c *Catalog) discoveryReady() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pendingCatalog {
		for _, r := range c.custom {
			if r.settings.DirectoryID != "" && len(r.settings.Models) == 0 {
				return ErrModelsPending
			}
		}
		for _, p := range c.builtins {
			if len(p.Models) == 0 {
				return ErrModelsPending
			}
		}
	}
	for _, current := range c.custom {
		select {
		case <-current.discovery.done:
		default:
			return ErrModelsPending
		}
	}
	return nil
}

// A saved key alone does not authorize a replacement model during migration.
func (c *Catalog) needsModelIDs(provider string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if current := c.custom[provider]; current != nil {
		p := current.settings
		return p.DirectoryID != "" && len(p.Models) == 0
	}
	p, ok := c.builtins[provider]
	return ok && len(p.Models) == 0
}

// ModelReady distinguishes a pending catalog from an invalid model selection.
func (c *Catalog) ModelReady(provider string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p, ok := c.builtins[provider]; ok && len(p.Models) == 0 && c.pendingCatalog {
		return ErrModelsPending
	}
	if current := c.custom[provider]; current != nil {
		if c.pendingCatalog && current.settings.DirectoryID != "" && len(current.settings.Models) == 0 {
			return ErrModelsPending
		}
		select {
		case <-current.discovery.done:
		default:
			return ErrModelsPending
		}
	}
	return nil
}

// AwaitingRunnerDiscovery distinguishes a missing catalog during a disconnect
// from a completed catalog that excludes the requested model.
func (c *Catalog) AwaitingRunnerDiscovery(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	reg := c.custom[id]
	if reg == nil || !reg.settings.remoteCLI() {
		return false
	}
	select {
	case <-reg.discovery.done:
		return reg.discovery.runnerOffline
	default:
		return true
	}
}

// WaitProvider waits for the current provider registration to finish discovery.
func (c *Catalog) WaitProvider(ctx context.Context, id string) error {
	c.mu.Lock()
	reg := c.custom[id]
	if reg == nil || c.closed {
		c.mu.Unlock()
		return ErrNoCLIProvider
	}
	discovery := reg.discovery
	select {
	case <-discovery.done:
		// Startup probes stop after the reconnect grace. The first turn on
		// the reconnected Runner starts one new probe for all waiting turns.
		if reg.settings.remoteCLI() && discovery.runnerOffline {
			discovery = c.registerProvider(ctx, reg.settings)
		}
	default:
	}
	c.mu.Unlock()
	_, err := discovery.Wait(ctx)
	if err == nil && discovery.runnerOffline {
		return outbound.ErrOffline
	}
	return err
}

// Failure returns the current provider's sanitized discovery error.
func (c *Catalog) Failure(provider string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if current := c.custom[provider]; current != nil {
		select {
		case <-current.discovery.done:
			return current.discovery.failures[provider]
		default:
		}
	}
	return ""
}

func (c *Catalog) cancelDiscovery() {
	c.mu.Lock()
	c.closed = true
	for _, current := range c.custom {
		current.cancel()
	}
	c.mu.Unlock()
}

// Close cancels discovery and joins outstanding provider requests.
func (c *Catalog) Close() error {
	c.cancelDiscovery()
	c.work.Wait()
	c.mu.Lock()
	sup := c.dexoarSup
	c.dexoarSup = nil
	c.mu.Unlock()
	if sup != nil {
		_ = sup.Close()
	}
	c.Models.Close()
	return nil
}
func (c *Catalog) Builtins(ctx context.Context) ([]ProviderInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []ProviderInfo{}
	for _, p := range c.Models.GetProviders() {
		if current := c.custom[p.ID]; p.Auth == nil || p.ID == "faux" || current != nil && current.settings.LegacyRoute == "" {
			continue
		}
		info := ProviderInfo{ID: p.ID, Name: p.Name}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if auth := p.Auth(); auth != nil {
			info.Source = auth.Source
		}
		out = append(out, info)
	}
	return out, nil
}

// ProviderAPIKey resolves the existing provider credential without exposing it in a settings view.
func (c *Catalog) ProviderAPIKey(ctx context.Context, id string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	p := c.Models.GetProvider(id)
	if p == nil {
		return "", fmt.Errorf("unknown provider %q", id)
	}
	if p.Auth != nil {
		if auth := p.Auth(); auth != nil {
			return auth.APIKey, nil
		}
	}
	return "", nil
}

func (c *Catalog) Available(ctx context.Context) ([]ModelInfo, error) {
	models, err := c.Models.GetAvailable(ctx)
	if err != nil {
		return nil, err
	}
	out := []ModelInfo{}
	for _, m := range models {
		out = append(out, ModelInfo{
			Provider: m.ProviderMeta.ProviderID, ID: m.ID, Name: m.DisplayName,
			Reasoning: m.ProviderMeta.Reasoning, Input: m.Input, ThinkingLevels: ai.GetSupportedThinkingLevels(m),
			ContextWindow: m.Capabilities.ContextWindow, MaxOutputTokens: m.Capabilities.MaxOutputTokens,
		})
	}
	return out, nil
}
func (c *Catalog) configuredProvider(r *providerRegistration) *ai.ModelsProvider {
	p := r.settings
	stream := ai.StreamProvider
	if IsCLIAPI(p.API) {
		stream = streamCLI
	}
	opts := ai.CreateProviderOptions{ID: p.ID, Name: p.Name, API: stream,
		BindRoute: !IsCLIAPI(p.API),
		// These values can change where or how credentials are sent.
		Route: strings.Join([]string{p.LegacyRoute, p.Connection.Region, p.Connection.AccessKeyID}, "\x00"),
		Auth: func() *ai.AuthResult {
			auth := &ai.AuthResult{APIKey: cmp.Or(p.APIKey, "none"), Source: "settings"}
			if p.API == string(ai.APIBedrockConverseStream) {
				auth.Env = map[string]string{"AWS_REGION": p.Connection.Region}
				if p.Connection.AccessKeyID != "" {
					auth.APIKey = ""
					auth.Env["AWS_ACCESS_KEY_ID"] = p.Connection.AccessKeyID
					auth.Env["AWS_SECRET_ACCESS_KEY"] = p.APIKey
					auth.Env["AWS_SESSION_TOKEN"] = p.SessionToken
				}
			}
			return auth
		},
	}
	ids := p.Models
	if len(ids) == 0 && p.DirectoryID != "" {
		ids = slices.Sorted(maps.Keys(c.directoryModels(p.DirectoryID)))
	}
	for _, id := range ids {
		if IsCLIAPI(p.API) {
			m := cliBaseModel(p, id)
			c.applyOARModelCapabilities(m, dexoar.ModelEntry{ID: id})
			opts.Models = append(opts.Models, m)
		} else {
			m, _ := c.resolveCustomModel(p, id, nil)
			opts.Models = append(opts.Models, m)
		}
	}
	return ai.CreateProvider(opts)
}

func (p ProviderSettings) remoteCLI() bool {
	return IsCLIAPI(p.API) && p.RunnerID != "" && p.RunnerID != runner.LocalID
}

func (p ProviderSettings) staticModels() bool {
	return len(p.Models) > 0 || p.DirectoryID != ""
}

// ListedModel is a model that a custom provider endpoint lists, with its auto-resolved capabilities.
type ListedModel struct {
	ID              string
	Name            string
	ContextWindow   int
	MaxOutputTokens int
	Reasoning       bool
	SupportsImages  bool
	Matched         bool
}

// ListProviderModels asks the endpoint of custom provider p for its models. It changes no catalog.
func (c *Catalog) ListProviderModels(ctx context.Context, p ProviderSettings) ([]ListedModel, error) {
	if IsCLIAPI(p.API) {
		models, err := c.fetchOARModels(ctx, p, nil)
		if err != nil {
			return nil, err
		}
		out := make([]ListedModel, len(models))
		for i, m := range models {
			out[i] = ListedModel{
				ID:              m.ID,
				Name:            m.DisplayName,
				ContextWindow:   m.Capabilities.ContextWindow,
				MaxOutputTokens: m.Capabilities.MaxOutputTokens,
				Reasoning:       m.ProviderMeta.Reasoning,
				SupportsImages:  m.Capabilities.SupportsImages,
			}
		}
		return out, nil
	}
	return c.listHTTPModels(ctx, http.DefaultClient, p)
}

// ListAccountProviderModels discovers models through the account HTTP client.
func ListAccountProviderModels(ctx context.Context, client *http.Client, p ProviderSettings) ([]ListedModel, error) {
	return (*Catalog)(nil).listHTTPModels(ctx, client, p)
}

func (c *Catalog) listHTTPModels(ctx context.Context, client *http.Client, p ProviderSettings) ([]ListedModel, error) {
	models, matched, err := c.fetchHTTPModels(ctx, client, p)
	if err != nil {
		return nil, err
	}
	out := make([]ListedModel, len(models))
	for i, m := range models {
		out[i] = ListedModel{
			ID:              m.ID,
			Name:            m.DisplayName,
			ContextWindow:   m.Capabilities.ContextWindow,
			MaxOutputTokens: m.Capabilities.MaxOutputTokens,
			Reasoning:       m.ProviderMeta.Reasoning,
			SupportsImages:  m.Capabilities.SupportsImages,
			Matched:         matched[i],
		}
	}
	return out, nil
}

func cliBaseModel(p ProviderSettings, id string) *ai.Model {
	return &ai.Model{
		ID:           id,
		DisplayName:  id,
		Input:        []ai.ModelInputModality{ai.ModelInputText},
		Capabilities: ai.ModelCapabilities{SupportsToolUse: true},
		ProviderMeta: ai.ProviderMetadata{ProviderID: p.ID, API: ai.API(p.API), BaseURL: p.BaseURL},
	}
}

// fetchModels reads the model list.
func (c *Catalog) fetchModels(ctx context.Context, p ProviderSettings, registration *providerRegistration) ([]*ai.Model, error) {
	if IsCLIAPI(p.API) {
		return c.fetchOARModels(ctx, p, registration)
	}
	models, _, err := c.fetchHTTPModels(ctx, http.DefaultClient, p)
	return models, err
}

func (c *Catalog) fetchHTTPModels(ctx context.Context, client *http.Client, p ProviderSettings) ([]*ai.Model, []bool, error) {
	// Bound each network request independently of the application lifetime.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if p.API == "azure-openai" || p.API == "bedrock-converse-stream" || p.LegacyRoute != "" {
		return nil, nil, fmt.Errorf("enter model IDs manually or use the directory for this connection")
	}
	suffix := "/models"
	if p.API == "anthropic-messages" && !strings.HasSuffix(strings.TrimRight(p.BaseURL, "/"), "/v1") {
		suffix = "/v1/models"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.BaseURL, "/")+suffix, nil)
	if err != nil {
		return nil, nil, &privateError{message: "invalid model discovery URL", cause: err}
	}
	if p.APIKey != "" {
		if p.API == "anthropic-messages" {
			req.Header.Set("x-api-key", p.APIKey)
			req.Header.Set("anthropic-version", "2023-06-01")
		} else {
			req.Header.Set("Authorization", "Bearer "+p.APIKey)
		}
	}
	clientCopy := *client
	clientCopy.Jar = nil
	clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := clientCopy.Do(req)
	if err != nil {
		return nil, nil, &privateError{message: "model discovery request failed", cause: err}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("model discovery HTTP %d", response.StatusCode)
	}
	var list struct {
		Data *[]struct {
			ID        *string `json:"id"`
			Name      string  `json:"display_name"`
			Window    *int    `json:"context_window"`
			Tokens    *int    `json:"max_output_tokens"`
			Reasoning *bool   `json:"reasoning"`
		} `json:"data"`
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return nil, nil, &privateError{message: "cannot read model discovery response", cause: err}
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, nil, &privateError{message: "invalid model discovery response", cause: err}
	}
	if list.Data == nil {
		return nil, nil, fmt.Errorf("model discovery response has no model list")
	}
	out := make([]*ai.Model, 0, len(*list.Data))
	matched := make([]bool, 0, len(*list.Data))
	for _, entry := range *list.Data {
		if entry.ID == nil {
			return nil, nil, fmt.Errorf("model discovery entry has no id")
		}
		var meta *upstreamModelMeta
		if entry.Name != "" || entry.Window != nil || entry.Tokens != nil || entry.Reasoning != nil {
			meta = &upstreamModelMeta{
				Name: entry.Name, ContextWindow: entry.Window, MaxOutputTokens: entry.Tokens, Reasoning: entry.Reasoning,
			}
		}
		m, ok := c.resolveCustomModel(p, *entry.ID, meta)
		out = append(out, m)
		matched = append(matched, ok)
	}
	return out, matched, nil
}

// Keep sensitive runtime details available to error matching, not error text.
type privateError struct {
	message string
	cause   error
}

func (e *privateError) Error() string { return e.message }
func (e *privateError) Unwrap() error { return e.cause }
