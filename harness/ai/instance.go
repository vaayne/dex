package ai

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Provider builds a static registration. Discovery and refresh scheduling
// remain under the caller's control.
func (c *Catalog) Provider(p ProviderConfig) *ModelsProvider {
	opts := CreateProviderOptions{ID: p.ID, Name: p.Name, API: StreamProvider, BindRoute: true,
		Route: strings.Join([]string{p.DirectoryID, p.LegacyRoute, p.APIMode, p.Connection.Region, p.Connection.AccessKeyID}, "\x00"),
		Auth:  p.auth,
	}
	ids := p.Models
	if len(ids) == 0 && p.DirectoryID != "" && c != nil {
		if snap := c.snap.Load(); snap != nil {
			ids = slices.Sorted(maps.Keys(snap.byProvider[p.DirectoryID]))
		}
	}
	for _, id := range ids {
		m, _ := c.instanceModel(p, id, nil)
		opts.Models = append(opts.Models, m)
	}
	return CreateProvider(opts)
}

func (c *Catalog) instanceModel(p ProviderConfig, id string, upstream *UpstreamModel) (*Model, bool) {
	opts := ModelOptions{ProviderID: p.ID, DirectoryID: p.DirectoryID, LegacyRoute: p.LegacyRoute,
		APIMode: p.APIMode, API: p.API, BaseURL: p.BaseURL, Deployment: p.Connection.Deployment, APIVersion: p.Connection.APIVersion, Upstream: upstream}
	if cfg, ok := p.ModelConfigs[id]; ok {
		opts.Override = &cfg
	}
	return c.ResolveModel(id, opts)
}

// Discover returns endpoint models and whether the corresponding capabilities were matched.
func (c *Catalog) Discover(ctx context.Context, p ProviderConfig) ([]*Model, []bool, error) {
	return c.DiscoverWithClient(ctx, http.DefaultClient, p)
}

// DiscoverWithClient lists endpoint models using the supplied HTTP client.
func (c *Catalog) DiscoverWithClient(ctx context.Context, baseClient *http.Client, p ProviderConfig) ([]*Model, []bool, error) {
	// Bound each network request independently of the application lifetime.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if !Protocols()[string(p.API)].Discovery || p.LegacyRoute != "" || p.DirectoryID != "" {
		return nil, nil, fmt.Errorf("enter model IDs manually or use the directory for this connection")
	}
	if err := ValidateBaseURL(p.BaseURL); err != nil {
		return nil, nil, err
	}
	suffix := "/models"
	if p.API == APIAnthropicMessages && !strings.HasSuffix(strings.TrimRight(p.BaseURL, "/"), "/v1") {
		suffix = "/v1/models"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.BaseURL, "/")+suffix, nil)
	if err != nil {
		return nil, nil, &discoveryError{message: "invalid model discovery URL", cause: err}
	}
	if p.APIKey != "" {
		if p.API == APIAnthropicMessages {
			req.Header.Set("x-api-key", p.APIKey)
			req.Header.Set("anthropic-version", "2023-06-01")
		} else {
			req.Header.Set("Authorization", "Bearer "+p.APIKey)
		}
	}
	if baseClient == nil {
		baseClient = http.DefaultClient
	}
	client := *baseClient
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(req)
	if err != nil {
		return nil, nil, &discoveryError{message: "model discovery request failed", cause: err}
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
	data, err := io.ReadAll(io.LimitReader(response.Body, (8<<20)+1))
	if err != nil {
		return nil, nil, &discoveryError{message: "cannot read model discovery response", cause: err}
	}
	if len(data) > 8<<20 {
		return nil, nil, fmt.Errorf("model discovery response is too large")
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, nil, &discoveryError{message: "invalid model discovery response", cause: err}
	}
	if list.Data == nil {
		return nil, nil, fmt.Errorf("model discovery response has no model list")
	}
	out := make([]*Model, 0, len(*list.Data))
	matched := make([]bool, 0, len(*list.Data))
	for _, entry := range *list.Data {
		if entry.ID == nil {
			return nil, nil, fmt.Errorf("model discovery entry has no id")
		}
		var meta *UpstreamModel
		if entry.Name != "" || entry.Window != nil || entry.Tokens != nil || entry.Reasoning != nil {
			meta = &UpstreamModel{
				Name: entry.Name, ContextWindow: entry.Window, MaxOutputTokens: entry.Tokens, Reasoning: entry.Reasoning,
			}
		}
		m, ok := c.instanceModel(p, *entry.ID, meta)
		out = append(out, m)
		matched = append(matched, ok)
	}
	return out, matched, nil
}

// Keep sensitive runtime details available to error matching, not error text.
type discoveryError struct {
	message string
	cause   error
}

func (e *discoveryError) Error() string { return e.message }
func (e *discoveryError) Unwrap() error { return e.cause }

// RegisterBuiltins fills missing model lists for configured built-in accounts.
func (c *Catalog) RegisterBuiltins(models *Models, ids map[string][]string, keys map[string]string, lookup func(string) (string, bool)) {
	var providers map[string]map[string]CatalogModel
	if c != nil {
		if snap := c.snap.Load(); snap != nil {
			providers = snap.byProvider
		}
	}
	ids = maps.Clone(ids)
	if ids == nil {
		ids = make(map[string][]string, len(keys))
	}
	for id, key := range keys {
		if len(ids[id]) == 0 && key != "" {
			ids[id] = slices.Sorted(maps.Keys(providers[id]))
		}
	}
	registerProviders(models, ids, keys, lookup, providers, nil)
}
