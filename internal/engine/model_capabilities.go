package engine

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vaayne/dex/harness/ai"
)

const (
	// DefaultCustomContextWindow is the fallback context window for unmatched custom HTTP models.
	DefaultCustomContextWindow = 272000
	// DefaultCustomMaxOutputTokens is the fallback max output token limit for unmatched custom HTTP models.
	DefaultCustomMaxOutputTokens = 65536
	// DefaultCustomReasoning is the fallback reasoning capability for unmatched custom HTTP models.
	DefaultCustomReasoning = true

	defaultModelsDevURL    = "https://models.dev/api.json"
	modelsDevCacheVersion  = 3
	modelsDevTTL           = 24 * time.Hour
	modelsDevMaxBytes      = 16 << 20
	modelsDevFetchTimeout  = 15 * time.Second
	maxTemplateSearchLimit = 30
)

// ModelConfig stores user-configured capability overrides for one custom HTTP model.
type ModelConfig struct {
	ContextWindow   int                     `json:"contextWindow"`
	MaxOutputTokens int                     `json:"maxOutputTokens"`
	Reasoning       bool                    `json:"reasoning"`
	Input           []ai.ModelInputModality `json:"input"`
}

func (c ModelConfig) equal(o ModelConfig) bool {
	return c.ContextWindow == o.ContextWindow && c.MaxOutputTokens == o.MaxOutputTokens && c.Reasoning == o.Reasoning && slices.Equal(c.Input, o.Input)
}

func cloneModelConfigs(src map[string]ModelConfig) map[string]ModelConfig {
	if len(src) == 0 {
		return nil
	}
	out := maps.Clone(src)
	for k, v := range out {
		v.Input = slices.Clone(v.Input)
		out[k] = v
	}
	return out
}

// ModelTemplate is a searchable model capability preset from models.dev.
type ModelTemplate struct {
	ID              string                  `json:"id"`
	Name            string                  `json:"name"`
	Source          string                  `json:"source"`
	ContextWindow   int                     `json:"contextWindow"`
	MaxOutputTokens int                     `json:"maxOutputTokens"`
	Reasoning       bool                    `json:"reasoning"`
	Input           []ai.ModelInputModality `json:"input"`
}

type upstreamModelMeta struct {
	Name            string
	ContextWindow   *int
	MaxOutputTokens *int
	Reasoning       *bool
}

type modelSpec struct {
	Provider         string                  `json:"provider,omitzero"`
	ModelID          string                  `json:"modelId,omitzero"`
	Rank             int                     `json:"rank,omitzero"`
	ToolCall         *bool                   `json:"toolCall,omitempty"`
	ID               string                  `json:"id"`
	Name             string                  `json:"name"`
	ContextWindow    int                     `json:"contextWindow"`
	MaxOutputTokens  int                     `json:"maxOutputTokens"`
	Reasoning        bool                    `json:"reasoning,omitzero"`
	Input            []ai.ModelInputModality `json:"input"`
	MaxThinking      ai.ThinkingLevel        `json:"maxThinking,omitzero"`
	ThinkingLevelMap ai.ThinkingLevelMap     `json:"thinkingLevelMap,omitempty"`
}

func normalizeInputModalities(raw []string) []ai.ModelInputModality {
	if slices.Contains(raw, ai.ModelInputImage) {
		return []ai.ModelInputModality{ai.ModelInputText, ai.ModelInputImage}
	}
	return []ai.ModelInputModality{ai.ModelInputText}
}

func vendorPriority(provider, owner string) int {
	p := strings.ToLower(provider)
	if owner != "" && p == strings.ToLower(owner) {
		return 4
	}
	switch p {
	case "openai", "anthropic", "google", "google-ai-studio", "deepseek", "mistral", "xai", "cohere",
		"alibaba", "dashscope", "zhipuai", "moonshotai", "minimax", "meta":
		return 3
	case "openrouter", "groq":
		return 2
	default:
		return 1
	}
}

type specIndex struct {
	entries []modelSpec
	byFull  map[string]int
	byBare  map[string]int // -1 means ambiguous bare ID
}

func buildSpecIndex(entries []modelSpec) *specIndex {
	idx := &specIndex{entries: entries, byFull: make(map[string]int, len(entries)), byBare: make(map[string]int, len(entries))}
	bareRank := make(map[string]int, len(entries))
	for i, e := range entries {
		if e.ID == "" || e.ContextWindow <= 0 {
			continue
		}
		key := strings.ToLower(e.ID)
		vendor, _, _ := strings.Cut(key, "/")
		rank := vendorPriority(vendor, "")
		idx.byFull[key] = i
		bare := key
		if _, after, ok := strings.CutLast(key, "/"); ok {
			bare = after
		}
		if bare == "" || hasUnknownTag(bare) {
			continue
		}
		prev, exists := idx.byBare[bare]
		switch {
		case !exists || rank > bareRank[bare]:
			idx.byBare[bare], bareRank[bare] = i, rank
		case rank == bareRank[bare] && prev >= 0:
			p := entries[prev]
			if p.ContextWindow != e.ContextWindow || p.MaxOutputTokens != e.MaxOutputTokens || p.Reasoning != e.Reasoning || !slices.Equal(p.Input, e.Input) {
				idx.byBare[bare] = -1
			}
		}
	}
	return idx
}

func (idx *specIndex) lookup(key string) (modelSpec, bool) {
	if idx == nil || key == "" {
		return modelSpec{}, false
	}
	if strings.Contains(key, "/") {
		if pos, ok := idx.byFull[key]; ok {
			return idx.entries[pos], true
		}
		return modelSpec{}, false
	}
	if pos, ok := idx.byBare[key]; ok && pos >= 0 {
		return idx.entries[pos], true
	}
	return modelSpec{}, false
}

type CatalogProvider struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	BaseURL string   `json:"baseUrl"`
	Package string   `json:"package"`
	Env     []string `json:"env,omitempty"`
	API     string   `json:"api,omitempty"`
}

type modelsDevCacheFile struct {
	Providers []CatalogProvider `json:"providers,omitempty"`
	Version   int               `json:"version"`
	ETag      string            `json:"etag,omitempty"`
	FetchedAt int64             `json:"fetchedAt"`
	Models    []modelSpec       `json:"models"`
}

type modelsDevSnapshot struct {
	providers  []CatalogProvider
	index      *specIndex
	models     []modelSpec
	byProvider map[string]map[string]modelSpec
	fetchedAt  time.Time
	etag       string
}

type modelsDevStore struct {
	cachePath string
	url       string
	client    *http.Client
	snap      atomic.Pointer[modelsDevSnapshot]
	syncMu    sync.Mutex
}

func newModelsDevStore(dataDir, overrideURL string, fakeModel bool) *modelsDevStore {
	s := &modelsDevStore{url: overrideURL}
	if dataDir != "" {
		s.cachePath = filepath.Join(dataDir, "cache", "models-dev.json")
	}
	if s.url == "" {
		if !fakeModel {
			s.url = defaultModelsDevURL
		}
		if file, ok := embeddedModelsDev(); ok {
			s.storeSnapshot(file)
		}
	}
	if s.url != "" {
		s.client = modelsDevClient()
	}
	s.loadDisk()
	return s
}

func (s *modelsDevStore) storeSnapshot(file modelsDevCacheFile) {
	// Keep the wire ID for built-ins. Only custom model templates share canonical IDs.
	snap := &modelsDevSnapshot{providers: file.Providers, models: file.Models, byProvider: make(map[string]map[string]modelSpec), fetchedAt: time.UnixMilli(file.FetchedAt), etag: file.ETag}
	templates := make(map[string]modelSpec)
	for _, m := range file.Models {
		if m.Provider != "" && m.ModelID != "" {
			if snap.byProvider[m.Provider] == nil {
				snap.byProvider[m.Provider] = make(map[string]modelSpec)
			}
			snap.byProvider[m.Provider][m.ModelID] = m
		}
		key := strings.ToLower(m.ID)
		if prev, ok := templates[key]; !ok || m.Rank > prev.Rank {
			templates[key] = m
		}
	}
	snap.index = buildSpecIndex(slices.Collect(maps.Values(templates)))
	s.snap.Store(snap)
}

func (s *modelsDevStore) loadDisk() {
	if s.cachePath == "" {
		return
	}
	raw, err := readCatalogFile(s.cachePath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("models.dev cache read failed", "err", err)
		}
		return
	}
	var file modelsDevCacheFile
	if err := json.Unmarshal(raw, &file); err != nil || !file.usable() {
		slog.Warn("models.dev cache ignored", "err", err)
		return
	}
	if prev := s.snap.Load(); prev != nil && (file.Version != modelsDevCacheVersion ||
		file.FetchedAt <= prev.fetchedAt.UnixMilli()) {
		return
	}
	// Version 1 lacks provider identity. Keep its templates offline and force a full refresh.
	if file.Version != modelsDevCacheVersion {
		file.ETag = ""
		file.FetchedAt = 0
	}
	s.storeSnapshot(file)
}

func (s *modelsDevStore) saveDisk(file modelsDevCacheFile) error {
	if s.cachePath == "" {
		return nil
	}
	dir := filepath.Dir(s.cachePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	encoded, err := json.Marshal(file)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "models-dev-*.tmp")
	if err != nil {
		return err
	}
	if _, err = tmp.Write(encoded); err == nil {
		err = tmp.Close()
	} else {
		_ = tmp.Close()
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	defer os.Remove(tmp.Name())
	return os.Rename(tmp.Name(), s.cachePath)
}

// A nil mapping excludes unsupported intermediate levels from the picker.
func (s *modelSpec) setEffort(values []string) {
	levels := ai.ThinkingLevelMap{}
	for _, level := range []ai.ModelThinkingLevel{ai.ThinkingMinimal, ai.ThinkingLow, ai.ThinkingMedium, ai.ThinkingHigh, ai.ThinkingXHigh, ai.ThinkingMax} {
		if slices.Contains(values, string(level)) {
			s.MaxThinking = ai.ThinkingLevel(level)
		} else {
			levels[level] = nil
		}
	}
	if s.MaxThinking != "" {
		if slices.Contains(values, "none") {
			levels[ai.ThinkingOff] = new("none")
		}
		s.ThinkingLevelMap = levels
	}
}

func parseModelsDevRaw(raw []byte) (modelsDevCacheFile, error) {
	var providers map[string]struct {
		Name    string   `json:"name"`
		BaseURL string   `json:"api"`
		Package string   `json:"npm"`
		Env     []string `json:"env"`
		Models  map[string]struct {
			ID               string `json:"id"`
			Name             string `json:"name"`
			Type             string `json:"type"`
			CanonicalModelID string `json:"canonical_model_id"`
			Reasoning        bool   `json:"reasoning"`
			ToolCall         *bool  `json:"tool_call"`
			ReasoningOptions []struct {
				Type   string   `json:"type"`
				Values []string `json:"values"`
			} `json:"reasoning_options"`
			Modalities struct {
				Input  []string `json:"input"`
				Output []string `json:"output"`
			} `json:"modalities"`
			Limit struct {
				Context int `json:"context"`
				Output  int `json:"output"`
			} `json:"limit"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &providers); err != nil {
		return modelsDevCacheFile{}, err
	}
	file := modelsDevCacheFile{Version: modelsDevCacheVersion}
	var out []modelSpec
	for pk, pv := range providers {
		if strings.TrimSpace(pk) == "" {
			continue
		}
		file.Providers = append(file.Providers, CatalogProvider{
			ID: pk, Name: cmp.Or(pv.Name, pk), BaseURL: pv.BaseURL, Package: pv.Package, Env: pv.Env,
		})
		for mk, mv := range pv.Models {
			if (len(mv.Modalities.Output) > 0 && !slices.Contains(mv.Modalities.Output, "text")) || (mv.Type != "" && mv.Type != "chat") || mv.Limit.Context <= 0 || mv.Limit.Context > 100_000_000 {
				continue
			}
			modelID := cmp.Or(strings.TrimSpace(mv.ID), strings.TrimSpace(mk))
			if modelID == "" {
				continue
			}
			key := strings.TrimSpace(mv.CanonicalModelID)
			owner := ""
			switch {
			case key != "":
				owner, _, _ = strings.Cut(key, "/")
			case strings.Contains(modelID, "/"):
				key = modelID
			default:
				key = pk + "/" + modelID
			}
			maxOut := mv.Limit.Output
			if maxOut <= 0 || maxOut > mv.Limit.Context {
				maxOut = min(DefaultCustomMaxOutputTokens, mv.Limit.Context)
			}
			rank := vendorPriority(pk, owner)
			if mv.Limit.Output > 0 {
				rank += 10
			}
			spec := modelSpec{Provider: pk, ModelID: modelID, Rank: rank, ToolCall: mv.ToolCall,
				ID: key, Name: cmp.Or(strings.TrimSpace(mv.Name), modelID), ContextWindow: mv.Limit.Context, MaxOutputTokens: maxOut,
				Reasoning: mv.Reasoning, Input: normalizeInputModalities(mv.Modalities.Input)}
			if mv.Reasoning {
				for _, opt := range mv.ReasoningOptions {
					if opt.Type == "effort" && len(opt.Values) > 0 {
						spec.setEffort(opt.Values)
						break
					}
				}
			}
			out = append(out, spec)
		}
	}
	slices.SortFunc(out, func(a, b modelSpec) int {
		return cmp.Or(cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.ModelID, b.ModelID))
	})
	file.Models = out
	slices.SortFunc(file.Providers, func(a, b CatalogProvider) int { return cmp.Compare(a.ID, b.ID) })
	return file, nil
}

// SyncIfStale fetches models.dev when the cache is absent or older than modelsDevTTL.
func (s *modelsDevStore) SyncIfStale(ctx context.Context) bool {
	if s == nil || s.url == "" || s.client == nil {
		return false
	}
	if snap := s.snap.Load(); snap != nil && time.Since(snap.fetchedAt) < modelsDevTTL {
		return false
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	prev := s.snap.Load()
	if prev != nil && time.Since(prev.fetchedAt) < modelsDevTTL {
		return false
	}
	reqCtx, cancel := context.WithTimeout(ctx, modelsDevFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, s.url, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Accept", "application/json")
	if prev != nil && len(prev.providers) > 0 && prev.etag != "" {
		req.Header.Set("If-None-Match", prev.etag)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("models.dev sync failed", "err", err)
		}
		return false
	}
	defer resp.Body.Close()

	now := time.Now().UnixMilli()
	if resp.StatusCode == http.StatusNotModified && prev != nil && len(prev.providers) > 0 {
		file := modelsDevCacheFile{Version: modelsDevCacheVersion, ETag: cmp.Or(resp.Header.Get("ETag"), prev.etag), FetchedAt: now, Models: prev.models, Providers: prev.providers}
		if err := s.saveDisk(file); err == nil {
			s.storeSnapshot(file)
		}
		return false
	}
	if resp.StatusCode != http.StatusOK {
		slog.Warn("models.dev sync unexpected status", "status", resp.StatusCode)
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, modelsDevMaxBytes+1))
	if err != nil || len(raw) > modelsDevMaxBytes {
		return false
	}
	file, err := parseModelsDevRaw(raw)
	file.ETag, file.FetchedAt = resp.Header.Get("ETag"), now
	if err != nil || !file.usable() {
		slog.Warn("models.dev parse failed", "err", err)
		return false
	}
	if err := s.saveDisk(file); err != nil {
		slog.Warn("models.dev cache write failed", "err", err)
		return false
	}
	s.storeSnapshot(file)
	return true
}

var (
	genericUnmatchedIDs = map[string]bool{"auto": true, "default": true, "fast": true, "smart": true, "chat": true}
	safeRoutingSuffixes = []string{":free", ":beta", ":extended", ":nitro", ":floor", ":online"}
	gatewayPrefixes     = []string{"models/", "openrouter/", "accounts/fireworks/models/"}
	dateSuffixPattern   = regexp.MustCompile(`(?:-\d{8}|-\d{4}-\d{2}-\d{2}|@\d{8})$`)
	dotVersionPattern   = regexp.MustCompile(`(\d)\.(\d)`)
	dashVersionPattern  = regexp.MustCompile(`(\d)-(\d)`)
)

func hasUnknownTag(s string) bool {
	colon := strings.LastIndexByte(s, ':')
	return colon >= 0 && !slices.Contains(safeRoutingSuffixes, s[colon:])
}

func (c *Catalog) lookupKnownModel(rawID string) (modelSpec, bool) {
	id := strings.ToLower(strings.TrimSpace(rawID))
	bare := id
	if _, after, ok := strings.CutLast(id, "/"); ok {
		bare = after
	}
	if id == "" || genericUnmatchedIDs[id] || hasUnknownTag(bare) {
		return modelSpec{}, false
	}
	cleaned := id
	for _, suffix := range safeRoutingSuffixes {
		if trimmed, ok := strings.CutSuffix(cleaned, suffix); ok && trimmed != "" {
			cleaned = trimmed
			break
		}
	}
	var candidates []string
	add := func(v string) {
		if v != "" && !genericUnmatchedIDs[v] && !slices.Contains(candidates, v) {
			candidates = append(candidates, v)
		}
	}
	add(id)
	add(cleaned)
	for _, prefix := range gatewayPrefixes {
		if stripped, ok := strings.CutPrefix(cleaned, prefix); ok {
			add(stripped)
		}
	}
	if _, after, ok := strings.CutLast(cleaned, "/"); ok {
		add(after)
	}
	for _, b := range slices.Clone(candidates) {
		add(dotVersionPattern.ReplaceAllString(b, "${1}-${2}"))
		add(dashVersionPattern.ReplaceAllString(b, "${1}.${2}"))
		if stripped := dateSuffixPattern.ReplaceAllString(b, ""); stripped != b {
			add(stripped)
			add(dotVersionPattern.ReplaceAllString(stripped, "${1}-${2}"))
			add(dashVersionPattern.ReplaceAllString(stripped, "${1}.${2}"))
		}
	}

	var mdIndex *specIndex
	if c != nil && c.modelsDev != nil {
		if snap := c.modelsDev.snap.Load(); snap != nil {
			mdIndex = snap.index
		}
	}
	for _, candidate := range candidates {
		if spec, ok := mdIndex.lookup(candidate); ok {
			return spec, true
		}
	}
	return modelSpec{}, false
}

// resolveCustomModel resolves a custom HTTP provider model via:
// 1) user ModelConfig override, 2) upstream /models > models.dev, 3) 272k/64k/text/reasoning=true defaults.
func (c *Catalog) resolveCustomModel(p ProviderSettings, id string, upstream *upstreamModelMeta) (*ai.Model, bool) {
	m := &ai.Model{
		ID: id, DisplayName: id, Input: []ai.ModelInputModality{ai.ModelInputText},
		Capabilities: ai.ModelCapabilities{
			ContextWindow: DefaultCustomContextWindow, MaxOutputTokens: DefaultCustomMaxOutputTokens,
			SupportsToolUse: true, MaxThinking: ai.ThinkingLevelHigh,
		},
		ProviderMeta: ai.ProviderMetadata{ProviderID: p.ID, API: ai.API(p.API), BaseURL: p.BaseURL, Reasoning: DefaultCustomReasoning},
	}

	setReasoning := func(on bool, maxLevel ai.ThinkingLevel, levelMap ai.ThinkingLevelMap) {
		m.ProviderMeta.Reasoning = on
		if on {
			m.Capabilities.MaxThinking = cmp.Or(maxLevel, m.Capabilities.MaxThinking, ai.ThinkingLevelHigh)
			if levelMap != nil {
				m.ThinkingLevelMap = maps.Clone(levelMap)
			}
		} else {
			m.Capabilities.MaxThinking, m.ThinkingLevelMap = "", nil
		}
	}
	matched := false
	if p.LegacyRoute != "" {
		m = ai.LegacyProviderModel(p.LegacyRoute, p.BaseURL, ai.API(p.API), id)
		m.ProviderMeta.ProviderID = p.ID
	}
	m.ProviderMeta.DirectoryID = cmp.Or(p.DirectoryID, m.ProviderMeta.DirectoryID)
	if p.DirectoryID == "cloudflare-ai-gateway" && p.LegacyRoute == "" && p.API == string(ai.APIOpenAICompletions) {
		m.ProviderMeta.AuthHeader = "cf-aig-authorization"
	}
	m.ProviderMeta.Deployment = p.Connection.Deployment
	m.ProviderMeta.APIVersion = p.Connection.APIVersion
	spec, known := c.directoryModels(p.DirectoryID)[id]
	if !known && p.DirectoryID == "" {
		spec, known = c.lookupKnownModel(id)
	}
	if known {
		matched = true
		m.DisplayName = cmp.Or(spec.Name, id)
		m.Capabilities.ContextWindow, m.Capabilities.MaxOutputTokens = spec.ContextWindow, spec.MaxOutputTokens
		m.Input = slices.Clone(spec.Input)
		if spec.ToolCall != nil {
			m.Capabilities.SupportsToolUse = *spec.ToolCall
		}
		setReasoning(spec.Reasoning, spec.MaxThinking, spec.ThinkingLevelMap)
	}
	if upstream != nil {
		if upstream.Name != "" {
			m.DisplayName = upstream.Name
		}
		if upstream.ContextWindow != nil && *upstream.ContextWindow > 0 {
			m.Capabilities.ContextWindow, matched = *upstream.ContextWindow, true
		}
		if upstream.MaxOutputTokens != nil && *upstream.MaxOutputTokens > 0 {
			m.Capabilities.MaxOutputTokens, matched = *upstream.MaxOutputTokens, true
		}
		if upstream.Reasoning != nil {
			setReasoning(*upstream.Reasoning, "", nil)
			matched = true
		}
	}
	if cfg, ok := p.ModelConfigs[id]; ok {
		m.Capabilities.ContextWindow, m.Capabilities.MaxOutputTokens = cfg.ContextWindow, cfg.MaxOutputTokens
		m.Input = normalizeInputModalities(cfg.Input)
		setReasoning(cfg.Reasoning, "", nil)
	}
	m.Capabilities.SupportsImages = slices.Contains(m.Input, ai.ModelInputImage)
	return m, matched
}

// SearchModelTemplates searches the local models.dev cache.
func (c *Catalog) SearchModelTemplates(query string, limit int) []ModelTemplate {
	if limit <= 0 || limit > maxTemplateSearchLimit {
		limit = maxTemplateSearchLimit
	}
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	type scored struct {
		tpl   ModelTemplate
		score int
	}
	var results []scored
	consider := func(s modelSpec) {
		key := strings.ToLower(s.ID)
		vendor, _, _ := strings.Cut(key, "/")
		score := vendorPriority(vendor, "") * 3
		bare := key
		if _, after, ok := strings.CutLast(key, "/"); ok {
			bare = after
		}
		name := strings.ToLower(s.Name)
		for _, term := range terms {
			switch {
			case key == term || bare == term:
				score += 100
			case strings.HasPrefix(bare, term) || strings.HasPrefix(key, term):
				score += 40
			case strings.HasPrefix(name, term):
				score += 30
			case strings.Contains(key, term):
				score += 20
			case strings.Contains(name, term):
				score += 10
			default:
				return
			}
		}
		results = append(results, scored{
			tpl: ModelTemplate{
				ID: s.ID, Name: cmp.Or(s.Name, s.ID), Source: "models.dev",
				ContextWindow: s.ContextWindow, MaxOutputTokens: s.MaxOutputTokens, Reasoning: s.Reasoning, Input: s.Input,
			},
			score: score,
		})
	}
	if c != nil && c.modelsDev != nil {
		if snap := c.modelsDev.snap.Load(); snap != nil {
			for _, s := range snap.index.entries {
				consider(s)
			}
		}
	}
	slices.SortFunc(results, func(a, b scored) int {
		if d := cmp.Compare(b.score, a.score); d != 0 {
			return d
		}
		return cmp.Compare(a.tpl.ID, b.tpl.ID)
	})
	if len(results) > limit {
		results = results[:limit]
	}
	out := make([]ModelTemplate, len(results))
	for i, r := range results {
		out[i] = r.tpl
	}
	return out
}

// SyncModelsDev updates the models.dev cache when absent or stale and refreshes configured models.
func (c *Catalog) SyncModelsDev(ctx context.Context) {
	if c.modelsDev == nil {
		return
	}
	updated := c.modelsDev.SyncIfStale(ctx)
	c.mu.Lock()
	changed := c.pendingCatalog
	c.pendingCatalog = false
	if updated && !c.closed {
		if len(c.builtins) > 0 {
			c.registerBuiltins(c.builtins)
			changed = true
		}
		for _, r := range c.custom {
			if r.settings.API != "" && r.settings.staticModels() {
				c.Models.SetProvider(c.configuredProvider(r)) //nolint:contextcheck // Static provider has no refresh callback.
				changed = true
			}
		}
	}
	onDone := c.onDiscoveryDone
	c.mu.Unlock()
	if changed && onDone != nil {
		onDone()
	}
}

// ValidateModelConfig checks a user-supplied custom model configuration.
func ValidateModelConfig(cfg ModelConfig) error {
	if cfg.ContextWindow < 1 || cfg.ContextWindow > 2147483647 || cfg.MaxOutputTokens < 1 || cfg.MaxOutputTokens > 2147483647 {
		return fmt.Errorf("context window and max output tokens must be between 1 and 2147483647")
	}
	if cfg.MaxOutputTokens > cfg.ContextWindow {
		return fmt.Errorf("max output tokens cannot exceed context window")
	}
	for _, mod := range cfg.Input {
		if mod != ai.ModelInputText && mod != ai.ModelInputImage {
			return fmt.Errorf("unsupported input modality %q", mod)
		}
	}
	return nil
}
