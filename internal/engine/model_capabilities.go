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
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/recally-io/dex/internal/publichttp"
)

const (
	// DefaultCustomContextWindow is the fallback context window for unmatched custom HTTP models.
	DefaultCustomContextWindow = 272000
	// DefaultCustomMaxOutputTokens is the fallback max output token limit for unmatched custom HTTP models.
	DefaultCustomMaxOutputTokens = 65536
	// DefaultCustomReasoning is the fallback reasoning capability for unmatched custom HTTP models.
	DefaultCustomReasoning = true

	defaultModelsDevURL    = "https://models.dev/api.json"
	modelsDevCacheVersion  = 1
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

// ModelTemplate is a searchable model capability preset from PiG's built-in catalog or models.dev.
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
	ID               string                  `json:"id"`
	Name             string                  `json:"name"`
	ContextWindow    int                     `json:"contextWindow"`
	MaxOutputTokens  int                     `json:"maxOutputTokens"`
	Reasoning        bool                    `json:"reasoning,omitzero"`
	Input            []ai.ModelInputModality `json:"input"`
	MaxThinking      ai.ThinkingLevel        `json:"-"`
	ThinkingLevelMap ai.ThinkingLevelMap     `json:"-"`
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

var getBuiltinIndex = sync.OnceValue(func() *specIndex {
	entries := make([]modelSpec, 0, len(ai.GeneratedModels))
	ranks := make([]int, 0, len(ai.GeneratedModels))
	seen := make(map[string]int, len(ai.GeneratedModels))
	for i := range ai.GeneratedModels {
		g := &ai.GeneratedModels[i]
		if g.ID == "" || g.ContextWindow <= 0 {
			continue
		}
		caps := g.ToCapabilities()
		tplID := g.Provider + "/" + g.ID
		if strings.Contains(g.ID, "/") {
			tplID = g.ID
		}
		spec := modelSpec{
			ID: tplID, Name: cmp.Or(g.DisplayName, g.ID),
			ContextWindow:    cmp.Or(caps.ContextWindow, DefaultCustomContextWindow),
			MaxOutputTokens:  cmp.Or(caps.MaxOutputTokens, DefaultCustomMaxOutputTokens),
			Reasoning:        g.Reasoning || caps.MaxThinking != "",
			Input:            normalizeInputModalities(g.Capabilities),
			MaxThinking:      caps.MaxThinking,
			ThinkingLevelMap: maps.Clone(g.ThinkingLevelMap),
		}
		if spec.Reasoning && spec.MaxThinking == "" {
			spec.MaxThinking = ai.ThinkingLevelHigh
		}
		rank, key := vendorPriority(g.Provider, ""), strings.ToLower(tplID)
		if pos, ok := seen[key]; ok {
			if rank > ranks[pos] {
				entries[pos], ranks[pos] = spec, rank
			}
		} else {
			seen[key] = len(entries)
			entries, ranks = append(entries, spec), append(ranks, rank)
		}
	}
	return buildSpecIndex(entries)
})

type modelsDevCacheFile struct {
	Version   int         `json:"version"`
	ETag      string      `json:"etag,omitempty"`
	FetchedAt int64       `json:"fetchedAt"`
	Models    []modelSpec `json:"models"`
}

type modelsDevSnapshot struct {
	index     *specIndex
	fetchedAt time.Time
	etag      string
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
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if s.url != "" {
		s.client = &http.Client{Timeout: modelsDevFetchTimeout, CheckRedirect: noRedirect}
	} else if !fakeModel {
		s.url = defaultModelsDevURL
		transport := &http.Transport{}
		if base, ok := http.DefaultTransport.(*http.Transport); ok {
			transport = base.Clone()
		}
		transport.DialContext = publichttp.DialContext(&net.Dialer{Timeout: 10 * time.Second})
		s.client = &http.Client{Timeout: modelsDevFetchTimeout, Transport: transport, CheckRedirect: noRedirect}
	}
	s.loadDisk()
	return s
}

func (s *modelsDevStore) storeSnapshot(file modelsDevCacheFile) {
	s.snap.Store(&modelsDevSnapshot{index: buildSpecIndex(file.Models), fetchedAt: time.UnixMilli(file.FetchedAt), etag: file.ETag})
}

func (s *modelsDevStore) loadDisk() {
	if s.cachePath == "" {
		return
	}
	raw, err := os.ReadFile(s.cachePath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("models.dev cache read failed", "err", err)
		}
		return
	}
	var file modelsDevCacheFile
	if err := json.Unmarshal(raw, &file); err != nil || file.Version != modelsDevCacheVersion || len(file.Models) == 0 {
		slog.Warn("models.dev cache ignored", "err", err)
		return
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
	return os.Rename(tmp.Name(), s.cachePath)
}

func parseModelsDevRaw(raw []byte) ([]modelSpec, error) {
	var providers map[string]struct {
		Models map[string]struct {
			ID               string `json:"id"`
			Name             string `json:"name"`
			Type             string `json:"type"`
			CanonicalModelID string `json:"canonical_model_id"`
			Reasoning        bool   `json:"reasoning"`
			Modalities       struct {
				Input []string `json:"input"`
			} `json:"modalities"`
			Limit struct {
				Context int `json:"context"`
				Output  int `json:"output"`
			} `json:"limit"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &providers); err != nil {
		return nil, err
	}
	type ranked struct {
		spec modelSpec
		rank int
	}
	byKey := make(map[string]ranked, 1024)
	for pk, pv := range providers {
		for mk, mv := range pv.Models {
			if (mv.Type != "" && mv.Type != "chat") || mv.Limit.Context <= 0 || mv.Limit.Context > 100_000_000 {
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
			lowerKey := strings.ToLower(key)
			if prev, ok := byKey[lowerKey]; !ok || rank > prev.rank {
				byKey[lowerKey] = ranked{
					spec: modelSpec{
						ID: key, Name: cmp.Or(strings.TrimSpace(mv.Name), modelID),
						ContextWindow: mv.Limit.Context, MaxOutputTokens: maxOut,
						Reasoning: mv.Reasoning, Input: normalizeInputModalities(mv.Modalities.Input),
					},
					rank: rank,
				}
			}
		}
	}
	out := make([]modelSpec, 0, len(byKey))
	for _, r := range byKey {
		out = append(out, r.spec)
	}
	slices.SortFunc(out, func(a, b modelSpec) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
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
	if prev != nil && prev.etag != "" {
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
	if resp.StatusCode == http.StatusNotModified && prev != nil {
		file := modelsDevCacheFile{Version: modelsDevCacheVersion, ETag: cmp.Or(resp.Header.Get("ETag"), prev.etag), FetchedAt: now, Models: prev.index.entries}
		_ = s.saveDisk(file)
		s.storeSnapshot(file)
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
	entries, err := parseModelsDevRaw(raw)
	if err != nil || len(entries) == 0 {
		slog.Warn("models.dev parse failed", "err", err)
		return false
	}
	file := modelsDevCacheFile{Version: modelsDevCacheVersion, ETag: resp.Header.Get("ETag"), FetchedAt: now, Models: entries}
	if err := s.saveDisk(file); err != nil {
		slog.Warn("models.dev cache write failed", "err", err)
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
	builtin := getBuiltinIndex()
	var mdIndex *specIndex
	if c.modelsDev != nil {
		if snap := c.modelsDev.snap.Load(); snap != nil {
			mdIndex = snap.index
		}
	}
	for _, candidate := range candidates {
		if spec, ok := builtin.lookup(candidate); ok {
			return spec, true
		}
		if spec, ok := mdIndex.lookup(candidate); ok {
			return spec, true
		}
	}
	return modelSpec{}, false
}

// resolveCustomModel resolves a custom HTTP provider model via:
// 1) user ModelConfig override, 2) upstream /models > PiG built-in > models.dev, 3) 272k/32k/text/reasoning=true defaults.
func (c *Catalog) resolveCustomModel(p ProviderSettings, id string, upstream *upstreamModelMeta) (*ai.Model, bool) {
	m := &ai.Model{
		ID: id, DisplayName: id, Input: []ai.ModelInputModality{ai.ModelInputText},
		Capabilities: ai.ModelCapabilities{
			ContextWindow: DefaultCustomContextWindow, MaxOutputTokens: DefaultCustomMaxOutputTokens,
			SupportsToolUse: true, MaxThinking: ai.ThinkingLevelHigh,
		},
		ProviderMeta: ai.ProviderMetadata{ProviderID: p.ID, API: ai.API(p.API), BaseURL: p.BaseURL, Reasoning: DefaultCustomReasoning},
	}
	if p.API == "openai-responses" {
		m.ProviderMeta.Compat = &ai.ModelCompat{SupportsStrictMode: new(true)}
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
	if spec, ok := c.lookupKnownModel(id); ok {
		matched = true
		m.DisplayName = cmp.Or(spec.Name, id)
		m.Capabilities.ContextWindow, m.Capabilities.MaxOutputTokens = spec.ContextWindow, spec.MaxOutputTokens
		m.Input = slices.Clone(spec.Input)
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

// SearchModelTemplates searches PiG's built-in catalog and the local models.dev cache.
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
	seen := make(map[string]struct{}, len(getBuiltinIndex().entries))
	consider := func(s modelSpec, source string) {
		key := strings.ToLower(s.ID)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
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
				ID: s.ID, Name: cmp.Or(s.Name, s.ID), Source: source,
				ContextWindow: s.ContextWindow, MaxOutputTokens: s.MaxOutputTokens, Reasoning: s.Reasoning, Input: s.Input,
			},
			score: score,
		})
	}
	for _, s := range getBuiltinIndex().entries {
		consider(s, "builtin")
	}
	if c.modelsDev != nil {
		if snap := c.modelsDev.snap.Load(); snap != nil {
			for _, s := range snap.index.entries {
				consider(s, "models.dev")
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

// SyncModelsDev updates the models.dev cache when absent or stale and refreshes static custom HTTP models if updated.
func (c *Catalog) SyncModelsDev(ctx context.Context) {
	if c.modelsDev == nil || !c.modelsDev.SyncIfStale(ctx) {
		return
	}
	c.mu.Lock()
	changed := false
	if !c.closed {
		for _, r := range c.custom {
			if r.settings.API != "" && !IsCLIAPI(r.settings.API) && r.settings.staticModels() {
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
