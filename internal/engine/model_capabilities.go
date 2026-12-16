package engine

import (
	"cmp"
	"compress/gzip"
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
	DefaultCustomMaxOutputTokens = 32768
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

func (c ModelConfig) equal(other ModelConfig) bool {
	return c.ContextWindow == other.ContextWindow &&
		c.MaxOutputTokens == other.MaxOutputTokens &&
		c.Reasoning == other.Reasoning &&
		slices.Equal(c.Input, other.Input)
}

func cloneModelConfigs(src map[string]ModelConfig) map[string]ModelConfig {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]ModelConfig, len(src))
	for k, v := range src {
		v.Input = slices.Clone(v.Input)
		out[k] = v
	}
	return out
}

func sameModelConfigs(a, b map[string]ModelConfig) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || !va.equal(vb) {
			return false
		}
	}
	return true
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

type resolvedModelSpec struct {
	Name             string
	ContextWindow    int
	MaxOutputTokens  int
	Reasoning        bool
	Input            []ai.ModelInputModality
	MaxThinking      ai.ThinkingLevel
	ThinkingLevelMap ai.ThinkingLevelMap
}

// --- Built-in PiG catalog index ---

type builtinIndex struct {
	byFull    map[string]*ai.GeneratedModel
	byBare    map[string]*ai.GeneratedModel
	ambiguous map[string]bool
	templates []ModelTemplate
}

var firstPartyProviders = map[string]int{
	"openai":     3,
	"anthropic":  3,
	"google":     3,
	"deepseek":   3,
	"mistral":    3,
	"xai":        3,
	"cohere":     3,
	"groq":       2,
	"openrouter": 2,
}

func providerPriority(provider, owner string) int {
	p := strings.ToLower(provider)
	if owner != "" && p == strings.ToLower(owner) {
		return 4
	}
	if rank, ok := firstPartyProviders[p]; ok {
		return rank
	}
	switch p {
	case "google-ai-studio", "alibaba", "dashscope", "zhipuai", "moonshotai", "minimax", "meta":
		return 3
	default:
		return 1
	}
}

func normalizeInputModalities(raw []string) []ai.ModelInputModality {
	out := []ai.ModelInputModality{ai.ModelInputText}
	if slices.Contains(raw, ai.ModelInputImage) {
		out = append(out, ai.ModelInputImage)
	}
	return out
}

func generatedSpec(g *ai.GeneratedModel) resolvedModelSpec {
	caps := g.ToCapabilities()
	input := normalizeInputModalities(g.Capabilities)
	spec := resolvedModelSpec{
		Name:             g.DisplayName,
		ContextWindow:    cmp.Or(caps.ContextWindow, DefaultCustomContextWindow),
		MaxOutputTokens:  cmp.Or(caps.MaxOutputTokens, DefaultCustomMaxOutputTokens),
		Reasoning:        g.Reasoning || caps.MaxThinking != "",
		Input:            input,
		MaxThinking:      caps.MaxThinking,
		ThinkingLevelMap: maps.Clone(g.ThinkingLevelMap),
	}
	if spec.Reasoning && spec.MaxThinking == "" {
		spec.MaxThinking = ai.ThinkingLevelHigh
	}
	return spec
}

var getBuiltinIndex = sync.OnceValue(func() *builtinIndex {
	idx := &builtinIndex{
		byFull:    make(map[string]*ai.GeneratedModel, len(ai.GeneratedModels)),
		byBare:    make(map[string]*ai.GeneratedModel, len(ai.GeneratedModels)),
		ambiguous: make(map[string]bool),
	}
	bareRank := make(map[string]int, len(ai.GeneratedModels))
	seenTemplate := make(map[string]int, len(ai.GeneratedModels))
	tplRank := make(map[string]int, len(ai.GeneratedModels))
	for i := range ai.GeneratedModels {
		g := &ai.GeneratedModels[i]
		if g.ID == "" || g.ContextWindow <= 0 {
			continue
		}
		fullKey := strings.ToLower(g.Provider + "/" + g.ID)
		idx.byFull[fullKey] = g
		// If the ID itself already has a vendor/model form (e.g. OpenRouter), index it directly too.
		if strings.Contains(g.ID, "/") {
			idKey := strings.ToLower(g.ID)
			if existing, ok := idx.byFull[idKey]; !ok || providerPriority(g.Provider, "") > providerPriority(existing.Provider, "") {
				idx.byFull[idKey] = g
			}
		}
		bare := g.ID
		if _, after, ok := strings.CutLast(bare, "/"); ok {
			bare = after
		}
		bareKey := strings.ToLower(bare)
		if !hasUnknownTag(bareKey) {
			rank := providerPriority(g.Provider, "")
			if prev, exists := idx.byBare[bareKey]; !exists {
				idx.byBare[bareKey] = g
				bareRank[bareKey] = rank
			} else if rank > bareRank[bareKey] {
				idx.byBare[bareKey] = g
				bareRank[bareKey] = rank
				delete(idx.ambiguous, bareKey)
			} else if rank == bareRank[bareKey] && !sameBuiltinCaps(prev, g) {
				idx.ambiguous[bareKey] = true
			}
		}

		// Deduplicate templates by vendor/model or provider/model for search.
		tplID := g.Provider + "/" + g.ID
		if strings.Contains(g.ID, "/") {
			tplID = g.ID
		}
		tplKey := strings.ToLower(tplID)
		spec := generatedSpec(g)
		tpl := ModelTemplate{
			ID:              tplID,
			Name:            cmp.Or(g.DisplayName, g.ID),
			Source:          "builtin",
			ContextWindow:   spec.ContextWindow,
			MaxOutputTokens: spec.MaxOutputTokens,
			Reasoning:       spec.Reasoning,
			Input:           spec.Input,
		}
		rank := providerPriority(g.Provider, "")
		if pos, ok := seenTemplate[tplKey]; ok {
			if rank > tplRank[tplKey] {
				idx.templates[pos] = tpl
				tplRank[tplKey] = rank
			}
		} else {
			seenTemplate[tplKey] = len(idx.templates)
			tplRank[tplKey] = rank
			idx.templates = append(idx.templates, tpl)
		}
	}
	return idx
})

func sameBuiltinCaps(a, b *ai.GeneratedModel) bool {
	return a.ContextWindow == b.ContextWindow &&
		a.MaxOutputTokens == b.MaxOutputTokens &&
		a.Reasoning == b.Reasoning &&
		slices.Contains(a.Capabilities, ai.ModelInputImage) == slices.Contains(b.Capabilities, ai.ModelInputImage)
}

// --- models.dev disk cache and index ---

type modelsDevEntry struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Provider        string   `json:"provider"`
	Aliases         []string `json:"aliases,omitempty"`
	ContextWindow   int      `json:"contextWindow"`
	MaxOutputTokens int      `json:"maxOutputTokens"`
	Reasoning       bool     `json:"reasoning,omitzero"`
	EffortLevels    []string `json:"effortLevels,omitempty"`
	Input           []string `json:"input"`
}

type modelsDevCacheFile struct {
	Version   int              `json:"version"`
	ETag      string           `json:"etag,omitempty"`
	FetchedAt int64            `json:"fetchedAt"`
	Models    []modelsDevEntry `json:"models"`
}

type modelsDevIndex struct {
	entries   []modelsDevEntry
	byFull    map[string]int
	byBare    map[string]int // -1 means ambiguous
	fetchedAt time.Time
	etag      string
}

func (e modelsDevEntry) toSpec() resolvedModelSpec {
	maxOut := e.MaxOutputTokens
	if maxOut <= 0 {
		maxOut = min(DefaultCustomMaxOutputTokens, e.ContextWindow)
	}
	spec := resolvedModelSpec{
		Name:            cmp.Or(e.Name, e.ID),
		ContextWindow:   e.ContextWindow,
		MaxOutputTokens: maxOut,
		Reasoning:       e.Reasoning,
		Input:           normalizeInputModalities(e.Input),
	}
	if spec.Reasoning {
		spec.MaxThinking, spec.ThinkingLevelMap = thinkingFromEfforts(e.EffortLevels)
	}
	return spec
}

func thinkingFromEfforts(efforts []string) (ai.ThinkingLevel, ai.ThinkingLevelMap) {
	if len(efforts) == 0 {
		return ai.ThinkingLevelHigh, nil
	}
	supported := make(map[ai.ModelThinkingLevel]bool, len(efforts))
	for _, raw := range efforts {
		switch strings.ToLower(raw) {
		case "none", "off":
			supported[ai.ThinkingOff] = true
		case "minimal":
			supported[ai.ThinkingMinimal] = true
		case "low":
			supported[ai.ThinkingLow] = true
		case "medium":
			supported[ai.ThinkingMedium] = true
		case "high":
			supported[ai.ThinkingHigh] = true
		case "xhigh":
			supported[ai.ThinkingXHigh] = true
		case "max":
			supported[ai.ThinkingMax] = true
		}
	}
	if len(supported) == 0 {
		return ai.ThinkingLevelHigh, nil
	}
	allLevels := []ai.ModelThinkingLevel{
		ai.ThinkingOff, ai.ThinkingMinimal, ai.ThinkingLow, ai.ThinkingMedium,
		ai.ThinkingHigh, ai.ThinkingXHigh, ai.ThinkingMax,
	}
	levelMap := make(ai.ThinkingLevelMap, len(allLevels))
	var maxLevel ai.ThinkingLevel
	for _, level := range allLevels {
		if level == ai.ThinkingOff {
			levelMap[level] = nil
			continue
		}
		if supported[level] {
			levelMap[level] = new(string(level))
			maxLevel = ai.ThinkingLevel(level)
		} else {
			levelMap[level] = nil
		}
	}
	if maxLevel == "" {
		return ai.ThinkingLevelHigh, nil
	}
	return maxLevel, levelMap
}

func sameModelsDevCaps(a, b modelsDevEntry) bool {
	return a.ContextWindow == b.ContextWindow &&
		a.MaxOutputTokens == b.MaxOutputTokens &&
		a.Reasoning == b.Reasoning &&
		slices.Contains(a.Input, ai.ModelInputImage) == slices.Contains(b.Input, ai.ModelInputImage)
}

func buildModelsDevIndex(file modelsDevCacheFile) *modelsDevIndex {
	idx := &modelsDevIndex{
		entries:   file.Models,
		byFull:    make(map[string]int, len(file.Models)*2),
		byBare:    make(map[string]int, len(file.Models)*2),
		fetchedAt: time.UnixMilli(file.FetchedAt),
		etag:      file.ETag,
	}
	bareExactCanonical := make(map[string]bool, len(file.Models))
	addBare := func(bareKey string, entryIdx int, exactCanonical bool) {
		if bareKey == "" || hasUnknownTag(bareKey) {
			return
		}
		prev, exists := idx.byBare[bareKey]
		if !exists {
			idx.byBare[bareKey] = entryIdx
			bareExactCanonical[bareKey] = exactCanonical
			return
		}
		if prev == entryIdx {
			if exactCanonical {
				bareExactCanonical[bareKey] = true
			}
			return
		}
		if exactCanonical && !bareExactCanonical[bareKey] {
			idx.byBare[bareKey] = entryIdx
			bareExactCanonical[bareKey] = true
			return
		}
		if !exactCanonical && bareExactCanonical[bareKey] {
			return
		}
		if prev >= 0 && !sameModelsDevCaps(idx.entries[prev], idx.entries[entryIdx]) {
			idx.byBare[bareKey] = -1
		}
	}
	for i, e := range file.Models {
		if e.ID == "" || e.ContextWindow <= 0 {
			continue
		}
		idLower := strings.ToLower(e.ID)
		idx.byFull[idLower] = i
		if !strings.Contains(idLower, "/") && e.Provider != "" {
			idx.byFull[strings.ToLower(e.Provider)+"/"+idLower] = i
		}
		canonicalBare := idLower
		if _, after, ok := strings.CutLast(idLower, "/"); ok {
			canonicalBare = after
		}
		addBare(canonicalBare, i, true)
		for _, alias := range e.Aliases {
			al := strings.ToLower(alias)
			if strings.Contains(al, "/") {
				if _, exists := idx.byFull[al]; !exists {
					idx.byFull[al] = i
				}
				if _, after, ok := strings.CutLast(al, "/"); ok {
					addBare(after, i, false)
				}
			} else {
				addBare(al, i, false)
			}
		}
	}
	return idx
}

type rawModelsDevProvider struct {
	Models map[string]rawModelsDevModel `json:"models"`
}

type rawModelsDevModel struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Type             string `json:"type"`
	CanonicalModelID string `json:"canonical_model_id"`
	Reasoning        bool   `json:"reasoning"`
	ReasoningOptions []struct {
		Type   string   `json:"type"`
		Values []string `json:"values"`
	} `json:"reasoning_options"`
	Modalities struct {
		Input []string `json:"input"`
	} `json:"modalities"`
	Limit struct {
		Context int `json:"context"`
		Output  int `json:"output"`
	} `json:"limit"`
}

func parseModelsDevRaw(raw []byte) ([]modelsDevEntry, error) {
	var providers map[string]rawModelsDevProvider
	if err := json.Unmarshal(raw, &providers); err != nil {
		return nil, err
	}
	type candidate struct {
		entry   modelsDevEntry
		rank    int
		aliases map[string]struct{}
	}
	byKey := make(map[string]*candidate, 1024)
	for pk, pv := range providers {
		for mk, mv := range pv.Models {
			if mv.Type != "" && mv.Type != "chat" {
				continue
			}
			ctxWin := mv.Limit.Context
			if ctxWin <= 0 || ctxWin > 100_000_000 {
				continue
			}
			maxOut := mv.Limit.Output
			if maxOut < 0 || maxOut > ctxWin {
				maxOut = 0
			}
			modelID := cmp.Or(strings.TrimSpace(mv.ID), strings.TrimSpace(mk))
			if modelID == "" {
				continue
			}
			canonical := strings.TrimSpace(mv.CanonicalModelID)
			key := canonical
			owner := ""
			if canonical != "" {
				if before, _, ok := strings.Cut(canonical, "/"); ok {
					owner = before
				}
			} else {
				if strings.Contains(modelID, "/") {
					key = modelID
				} else {
					key = pk + "/" + modelID
				}
			}
			var efforts []string
			for _, opt := range mv.ReasoningOptions {
				if opt.Type == "effort" && len(opt.Values) > 0 {
					efforts = slices.Clone(opt.Values)
					break
				}
			}
			entry := modelsDevEntry{
				ID:              key,
				Name:            cmp.Or(strings.TrimSpace(mv.Name), modelID),
				Provider:        pk,
				ContextWindow:   ctxWin,
				MaxOutputTokens: maxOut,
				Reasoning:       mv.Reasoning,
				EffortLevels:    efforts,
				Input:           normalizeInputModalities(mv.Modalities.Input),
			}
			rank := providerPriority(pk, owner)
			if maxOut > 0 {
				rank += 10
			}
			existing, ok := byKey[strings.ToLower(key)]
			if !ok {
				existing = &candidate{entry: entry, rank: rank, aliases: map[string]struct{}{}}
				byKey[strings.ToLower(key)] = existing
			} else if rank > existing.rank {
				existing.entry = entry
				existing.rank = rank
			}
			if !strings.EqualFold(modelID, key) {
				existing.aliases[modelID] = struct{}{}
			}
		}
	}
	entries := make([]modelsDevEntry, 0, len(byKey))
	for _, c := range byKey {
		if len(c.aliases) > 0 {
			aliases := slices.Sorted(maps.Keys(c.aliases))
			c.entry.Aliases = aliases
		}
		entries = append(entries, c.entry)
	}
	slices.SortFunc(entries, func(a, b modelsDevEntry) int { return cmp.Compare(a.ID, b.ID) })
	return entries, nil
}

type modelsDevStore struct {
	cachePath string
	url       string
	client    *http.Client
	index     atomic.Pointer[modelsDevIndex]
	syncMu    sync.Mutex
}

func newModelsDevStore(dataDir, overrideURL string, fakeModel bool) *modelsDevStore {
	var cachePath string
	if dataDir != "" {
		cachePath = filepath.Join(dataDir, "cache", "models-dev.json")
	}
	url := overrideURL
	var client *http.Client
	if url != "" {
		client = &http.Client{
			Timeout:       modelsDevFetchTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	} else if !fakeModel {
		url = defaultModelsDevURL
		dialer := &net.Dialer{Timeout: 10 * time.Second}
		var transport *http.Transport
		if base, ok := http.DefaultTransport.(*http.Transport); ok {
			transport = base.Clone()
		} else {
			transport = &http.Transport{}
		}
		transport.DialContext = publichttp.DialContext(dialer)
		client = &http.Client{
			Timeout:       modelsDevFetchTimeout,
			Transport:     transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	s := &modelsDevStore{cachePath: cachePath, url: url, client: client}
	s.loadDisk()
	return s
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
	s.index.Store(buildModelsDevIndex(file))
}

func (s *modelsDevStore) saveDisk(file modelsDevCacheFile) error {
	if s.cachePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.cachePath), 0o700); err != nil {
		return err
	}
	encoded, err := json.Marshal(file)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.cachePath), "models-dev-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, s.cachePath)
}

// SyncIfStale fetches models.dev when the cache is absent or older than modelsDevTTL.
// It returns true when the in-memory index changed.
func (s *modelsDevStore) SyncIfStale(ctx context.Context) bool {
	if s == nil || s.url == "" || s.client == nil {
		return false
	}
	if idx := s.index.Load(); idx != nil && time.Since(idx.fetchedAt) < modelsDevTTL {
		return false
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	prev := s.index.Load()
	if prev != nil && time.Since(prev.fetchedAt) < modelsDevTTL {
		return false
	}

	reqCtx, cancel := context.WithTimeout(ctx, modelsDevFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, s.url, nil)
	if err != nil {
		slog.Warn("models.dev sync request failed", "err", err)
		return false
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "gzip")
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

	now := time.Now()
	if resp.StatusCode == http.StatusNotModified && prev != nil {
		file := modelsDevCacheFile{
			Version:   modelsDevCacheVersion,
			ETag:      cmp.Or(resp.Header.Get("ETag"), prev.etag),
			FetchedAt: now.UnixMilli(),
			Models:    prev.entries,
		}
		if err := s.saveDisk(file); err != nil {
			slog.Warn("models.dev cache touch failed", "err", err)
		}
		s.index.Store(buildModelsDevIndex(file))
		return false
	}
	if resp.StatusCode != http.StatusOK {
		slog.Warn("models.dev sync unexpected status", "status", resp.StatusCode)
		return false
	}
	var reader io.Reader = resp.Body
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		gz, err := gzip.NewReader(resp.Body)
		if err != nil {
			slog.Warn("models.dev gzip decode failed", "err", err)
			return false
		}
		defer gz.Close()
		reader = gz
	}
	raw, err := io.ReadAll(io.LimitReader(reader, modelsDevMaxBytes+1))
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("models.dev read failed", "err", err)
		}
		return false
	}
	if len(raw) > modelsDevMaxBytes {
		slog.Warn("models.dev payload exceeded size limit")
		return false
	}
	entries, err := parseModelsDevRaw(raw)
	if err != nil || len(entries) == 0 {
		slog.Warn("models.dev parse failed", "err", err)
		return false
	}
	file := modelsDevCacheFile{
		Version:   modelsDevCacheVersion,
		ETag:      resp.Header.Get("ETag"),
		FetchedAt: now.UnixMilli(),
		Models:    entries,
	}
	if err := s.saveDisk(file); err != nil {
		slog.Warn("models.dev cache write failed", "err", err)
	}
	s.index.Store(buildModelsDevIndex(file))
	return true
}

// --- Conservative model matching ---

var (
	genericUnmatchedIDs = map[string]bool{
		"auto": true, "default": true, "fast": true, "smart": true, "chat": true,
	}
	safeRoutingSuffixes = []string{":free", ":beta", ":extended", ":nitro", ":floor", ":online"}
	gatewayPrefixes     = []string{"models/", "openrouter/", "accounts/fireworks/models/"}
	dateSuffixPattern   = regexp.MustCompile(`(?:-\d{8}|-\d{4}-\d{2}-\d{2}|@\d{8})$`)
	dotVersionPattern   = regexp.MustCompile(`(\d)\.(\d)`)
	dashVersionPattern  = regexp.MustCompile(`(\d)-(\d)`)
)

func hasUnknownTag(s string) bool {
	colon := strings.LastIndexByte(s, ':')
	if colon < 0 {
		return false
	}
	suffix := s[colon:]
	return !slices.Contains(safeRoutingSuffixes, suffix)
}

func stripSafeRoutingSuffix(s string) string {
	for _, suffix := range safeRoutingSuffixes {
		if trimmed, ok := strings.CutSuffix(s, suffix); ok && trimmed != "" {
			return trimmed
		}
	}
	return s
}

func (c *Catalog) lookupExact(key string) (resolvedModelSpec, bool) {
	if key == "" {
		return resolvedModelSpec{}, false
	}
	builtin := getBuiltinIndex()
	if strings.Contains(key, "/") {
		if g, ok := builtin.byFull[key]; ok {
			return generatedSpec(g), true
		}
		if c.modelsDev != nil {
			if idx := c.modelsDev.index.Load(); idx != nil {
				if pos, ok := idx.byFull[key]; ok && pos >= 0 {
					return idx.entries[pos].toSpec(), true
				}
			}
		}
		return resolvedModelSpec{}, false
	}
	if g, ok := builtin.byBare[key]; ok && !builtin.ambiguous[key] {
		return generatedSpec(g), true
	}
	if c.modelsDev != nil {
		if idx := c.modelsDev.index.Load(); idx != nil {
			if pos, ok := idx.byBare[key]; ok && pos >= 0 {
				return idx.entries[pos].toSpec(), true
			}
		}
	}
	return resolvedModelSpec{}, false
}

func (c *Catalog) lookupKnownModel(rawID string) (resolvedModelSpec, bool) {
	id := strings.ToLower(strings.TrimSpace(rawID))
	if id == "" || genericUnmatchedIDs[id] {
		return resolvedModelSpec{}, false
	}
	// Do not guess on unknown :tag variants (e.g. Ollama quantization tags or :thinking).
	bare := id
	if _, after, ok := strings.CutLast(id, "/"); ok {
		bare = after
	}
	if hasUnknownTag(bare) {
		return resolvedModelSpec{}, false
	}

	candidates := make([]string, 0, 8)
	addCandidate := func(v string) {
		if v != "" && !genericUnmatchedIDs[v] && !slices.Contains(candidates, v) {
			candidates = append(candidates, v)
		}
	}
	addVariants := func(base string) {
		addCandidate(base)
		if swapped := dotVersionPattern.ReplaceAllString(base, "${1}-${2}"); swapped != base {
			addCandidate(swapped)
		}
		if swapped := dashVersionPattern.ReplaceAllString(base, "${1}.${2}"); swapped != base {
			addCandidate(swapped)
		}
		if stripped := dateSuffixPattern.ReplaceAllString(base, ""); stripped != base && stripped != "" {
			addCandidate(stripped)
			if swapped := dotVersionPattern.ReplaceAllString(stripped, "${1}-${2}"); swapped != stripped {
				addCandidate(swapped)
			}
			if swapped := dashVersionPattern.ReplaceAllString(stripped, "${1}.${2}"); swapped != stripped {
				addCandidate(swapped)
			}
		}
	}

	cleaned := stripSafeRoutingSuffix(id)
	addCandidate(id)
	if cleaned != id {
		addCandidate(cleaned)
	}
	for _, prefix := range gatewayPrefixes {
		if stripped, ok := strings.CutPrefix(cleaned, prefix); ok && stripped != "" {
			addCandidate(stripped)
		}
	}
	// Try bare ID from vendor/model only after full IDs.
	if _, after, ok := strings.CutLast(cleaned, "/"); ok && after != "" {
		addCandidate(after)
	}
	// Expand conservative version/date variants after exact keys.
	baseList := slices.Clone(candidates)
	for _, b := range baseList {
		addVariants(b)
	}

	for _, candidate := range candidates {
		if spec, ok := c.lookupExact(candidate); ok {
			return spec, true
		}
	}
	return resolvedModelSpec{}, false
}

// resolveCustomModel builds a runtime *ai.Model for a custom HTTP provider model using:
// 1) user ModelConfig override
// 2) auto-completion (upstream /models explicit fields > PiG built-in > models.dev cache)
// 3) fallback defaults (272k / 32k / ["text"] / reasoning=true / toolUse=true).
func (c *Catalog) resolveCustomModel(p ProviderSettings, id string, upstream *upstreamModelMeta) (*ai.Model, bool) {
	m := &ai.Model{
		ID:          id,
		DisplayName: id,
		Input:       []ai.ModelInputModality{ai.ModelInputText},
		Capabilities: ai.ModelCapabilities{
			ContextWindow:   DefaultCustomContextWindow,
			MaxOutputTokens: DefaultCustomMaxOutputTokens,
			SupportsToolUse: true,
			MaxThinking:     ai.ThinkingLevelHigh,
		},
		ProviderMeta: ai.ProviderMetadata{
			ProviderID: p.ID,
			API:        ai.API(p.API),
			BaseURL:    p.BaseURL,
			Reasoning:  DefaultCustomReasoning,
		},
	}
	if p.API == "openai-responses" {
		m.ProviderMeta.Compat = &ai.ModelCompat{SupportsStrictMode: new(true)}
	}

	matched := false
	if spec, ok := c.lookupKnownModel(id); ok {
		matched = true
		if spec.Name != "" {
			m.DisplayName = spec.Name
		}
		m.Capabilities.ContextWindow = spec.ContextWindow
		m.Capabilities.MaxOutputTokens = spec.MaxOutputTokens
		m.Input = slices.Clone(spec.Input)
		m.ProviderMeta.Reasoning = spec.Reasoning
		if spec.Reasoning {
			m.Capabilities.MaxThinking = cmp.Or(spec.MaxThinking, ai.ThinkingLevelHigh)
			m.ThinkingLevelMap = maps.Clone(spec.ThinkingLevelMap)
		} else {
			m.Capabilities.MaxThinking = ""
			m.ThinkingLevelMap = nil
		}
	}

	if upstream != nil {
		if upstream.Name != "" {
			m.DisplayName = upstream.Name
		}
		if upstream.ContextWindow != nil && *upstream.ContextWindow > 0 {
			m.Capabilities.ContextWindow = *upstream.ContextWindow
			matched = true
		}
		if upstream.MaxOutputTokens != nil && *upstream.MaxOutputTokens > 0 {
			m.Capabilities.MaxOutputTokens = *upstream.MaxOutputTokens
			matched = true
		}
		if upstream.Reasoning != nil {
			m.ProviderMeta.Reasoning = *upstream.Reasoning
			if *upstream.Reasoning {
				if m.Capabilities.MaxThinking == "" {
					m.Capabilities.MaxThinking = ai.ThinkingLevelHigh
				}
			} else {
				m.Capabilities.MaxThinking = ""
				m.ThinkingLevelMap = nil
			}
			matched = true
		}
	}

	if cfg, ok := p.ModelConfigs[id]; ok {
		if cfg.ContextWindow > 0 {
			m.Capabilities.ContextWindow = cfg.ContextWindow
		}
		if cfg.MaxOutputTokens > 0 {
			m.Capabilities.MaxOutputTokens = cfg.MaxOutputTokens
		}
		m.Input = normalizeInputModalities(cfg.Input)
		m.ProviderMeta.Reasoning = cfg.Reasoning
		if cfg.Reasoning {
			if m.Capabilities.MaxThinking == "" {
				m.Capabilities.MaxThinking = ai.ThinkingLevelHigh
			}
		} else {
			m.Capabilities.MaxThinking = ""
			m.ThinkingLevelMap = nil
		}
	}

	// Keep PiG's two image-capability fields strictly synchronized.
	m.Capabilities.SupportsImages = slices.Contains(m.Input, ai.ModelInputImage)
	return m, matched
}

// SearchModelTemplates searches PiG's built-in catalog and the local models.dev cache.
func (c *Catalog) SearchModelTemplates(query string, limit int) []ModelTemplate {
	if limit <= 0 || limit > maxTemplateSearchLimit {
		limit = maxTemplateSearchLimit
	}
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(query)))

	builtin := getBuiltinIndex()
	seen := make(map[string]struct{}, len(builtin.templates))
	type scored struct {
		tpl   ModelTemplate
		score int
	}
	var results []scored
	consider := func(tpl ModelTemplate) {
		key := strings.ToLower(tpl.ID)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		vendor, _, _ := strings.Cut(key, "/")
		if len(terms) == 0 {
			results = append(results, scored{tpl: tpl, score: providerPriority(vendor, "")})
			return
		}
		idLower := key
		nameLower := strings.ToLower(tpl.Name)
		bareLower := idLower
		if _, after, ok := strings.CutLast(idLower, "/"); ok {
			bareLower = after
		}
		score := providerPriority(vendor, "") * 3
		for _, term := range terms {
			switch {
			case idLower == term || bareLower == term:
				score += 100
			case strings.HasPrefix(bareLower, term) || strings.HasPrefix(idLower, term):
				score += 40
			case strings.HasPrefix(nameLower, term):
				score += 30
			case strings.Contains(idLower, term):
				score += 20
			case strings.Contains(nameLower, term):
				score += 10
			default:
				return
			}
		}
		results = append(results, scored{tpl: tpl, score: score})
	}

	for _, tpl := range builtin.templates {
		consider(tpl)
	}
	if c.modelsDev != nil {
		if idx := c.modelsDev.index.Load(); idx != nil {
			for _, e := range idx.entries {
				spec := e.toSpec()
				consider(ModelTemplate{
					ID:              e.ID,
					Name:            cmp.Or(e.Name, e.ID),
					Source:          "models.dev",
					ContextWindow:   spec.ContextWindow,
					MaxOutputTokens: spec.MaxOutputTokens,
					Reasoning:       spec.Reasoning,
					Input:           spec.Input,
				})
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

// SyncModelsDev updates the models.dev cache when absent or stale and refreshes custom HTTP models if updated.
func (c *Catalog) SyncModelsDev(ctx context.Context) {
	if c.modelsDev == nil {
		return
	}
	if !c.modelsDev.SyncIfStale(ctx) {
		return
	}
	c.reapplyCustomHTTPModels()
}

func (c *Catalog) reapplyCustomHTTPModels() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	changed := false
	for _, r := range c.custom {
		if r.settings.API == "" || r.settings.API == "acp" {
			continue
		}
		if r.settings.staticModels() {
			c.Models.SetProvider(c.configuredProvider(r)) //nolint:contextcheck // Static provider has no refresh callback.
			changed = true
			continue
		}
		if entries := r.httpEntries.Load(); entries != nil && len(*entries) > 0 {
			c.Models.SetProvider(c.resolvedDynamicProvider(r, *entries)) //nolint:contextcheck // Re-applies already-fetched entries.
			changed = true
		}
	}
	onDone := c.onDiscoveryDone
	c.mu.Unlock()
	if changed && onDone != nil {
		onDone()
	}
}

func (c *Catalog) resolvedDynamicProvider(r *providerRegistration, entries []listedHTTPEntry) *ai.ModelsProvider {
	p := r.settings
	opts := c.providerBaseOptions(p)
	for _, entry := range entries {
		m, _ := c.resolveCustomModel(p, entry.id, entry.meta)
		opts.Models = append(opts.Models, m)
	}
	opts.FetchModels = func(refresh ai.RefreshModelsContext) ([]ai.AnyModel, error) {
		models, err := c.fetchModels(refresh.Signal, p, r)
		out := make([]ai.AnyModel, len(models))
		for i, m := range models {
			out[i] = m
		}
		return out, err
	}
	provider := ai.CreateProvider(opts)
	if refresh := provider.RefreshModels; refresh != nil {
		provider.RefreshModels = func(ctx ai.RefreshModelsContext) error {
			ctx.Stored = nil
			return refresh(ctx)
		}
	}
	return provider
}

// ValidateModelConfig checks a user-supplied custom model configuration.
func ValidateModelConfig(cfg ModelConfig) error {
	if cfg.ContextWindow < 1 || cfg.ContextWindow > 2147483647 {
		return fmt.Errorf("context window must be between 1 and 2147483647")
	}
	if cfg.MaxOutputTokens < 1 || cfg.MaxOutputTokens > 2147483647 {
		return fmt.Errorf("max output tokens must be between 1 and 2147483647")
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
