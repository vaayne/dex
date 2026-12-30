package ai

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultCustomContextWindow is the fallback context window for unmatched custom HTTP models.
	DefaultCustomContextWindow = 272000
	// DefaultCustomMaxOutputTokens is the fallback max output token limit for unmatched custom HTTP models.
	DefaultCustomMaxOutputTokens = 65536
	// DefaultCustomReasoning is the fallback reasoning capability for unmatched custom HTTP models.
	DefaultCustomReasoning = true

	DefaultModelsDevURL    = "https://models.dev/api.json"
	modelsDevCacheVersion  = 6
	modelsDevTTL           = 24 * time.Hour
	modelsDevMaxBytes      = 16 << 20
	modelsDevFetchTimeout  = 15 * time.Second
	maxTemplateSearchLimit = 30
)

// ModelConfig stores user-configured capability overrides for one custom HTTP model.
type ModelConfig struct {
	Operation       Operation            `json:"operation,omitempty"`
	ContextWindow   int                  `json:"contextWindow"`
	MaxOutputTokens int                  `json:"maxOutputTokens"`
	Reasoning       bool                 `json:"reasoning"`
	Input           []ModelInputModality `json:"input"`
}

// ModelTemplate is a searchable model capability preset from models.dev.
type ModelTemplate struct {
	ID              string               `json:"id"`
	Name            string               `json:"name"`
	Source          string               `json:"source"`
	ContextWindow   int                  `json:"contextWindow"`
	MaxOutputTokens int                  `json:"maxOutputTokens"`
	Reasoning       bool                 `json:"reasoning"`
	Input           []ModelInputModality `json:"input"`
}

// UpstreamModel contains optional metadata from provider discovery.
type UpstreamModel struct {
	Name            string
	ContextWindow   *int
	MaxOutputTokens *int
	Reasoning       *bool
}

// CatalogModel describes a wire model ID and its canonical template ID.
type CatalogModel struct {
	Operation Operation `json:"operation,omitempty"`
	// Directory declarations describe the upstream chat model. They do not enable audio endpoints.
	AudioInput       bool                 `json:"audioInput,omitzero"`
	AudioOutput      bool                 `json:"audioOutput,omitzero"`
	Provider         string               `json:"provider,omitzero"`
	ModelID          string               `json:"modelId,omitzero"`
	Rank             int                  `json:"rank,omitzero"`
	ToolCall         *bool                `json:"toolCall,omitempty"`
	ID               string               `json:"id"`
	Name             string               `json:"name"`
	ContextWindow    int                  `json:"contextWindow"`
	MaxOutputTokens  int                  `json:"maxOutputTokens"`
	Reasoning        bool                 `json:"reasoning,omitzero"`
	Input            []ModelInputModality `json:"input"`
	MaxThinking      ThinkingLevel        `json:"maxThinking,omitzero"`
	ThinkingLevelMap ThinkingLevelMap     `json:"thinkingLevelMap,omitempty"`
}

func normalizeInputModalities(raw []string) []ModelInputModality {
	if slices.Contains(raw, ModelInputImage) {
		return []ModelInputModality{ModelInputText, ModelInputImage}
	}
	return []ModelInputModality{ModelInputText}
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
	entries []CatalogModel
	byFull  map[string]int
	byBare  map[string]int // -1 means ambiguous bare ID
}

func buildSpecIndex(entries []CatalogModel) *specIndex {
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

func (idx *specIndex) lookup(key string) (CatalogModel, bool) {
	if idx == nil || key == "" {
		return CatalogModel{}, false
	}
	if strings.Contains(key, "/") {
		if pos, ok := idx.byFull[key]; ok {
			return idx.entries[pos], true
		}
		return CatalogModel{}, false
	}
	if pos, ok := idx.byBare[key]; ok && pos >= 0 {
		return idx.entries[pos], true
	}
	return CatalogModel{}, false
}

type CatalogProvider struct {
	Fields  []ConnectionField `json:"fields,omitempty"`
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	BaseURL string            `json:"baseUrl"`
	Package string            `json:"package"`
	Env     []string          `json:"env,omitempty"`
	API     string            `json:"api,omitempty"`
}

type modelsDevCacheFile struct {
	Providers []CatalogProvider `json:"providers,omitempty"`
	Version   int               `json:"version"`
	ETag      string            `json:"etag,omitempty"`
	FetchedAt int64             `json:"fetchedAt"`
	Models    []CatalogModel    `json:"models"`
}

type modelsDevSnapshot struct {
	completeDeclarations bool
	providers            []CatalogProvider
	index                *specIndex
	models               []CatalogModel
	byProvider           map[string]map[string]CatalogModel
	fetchedAt            time.Time
	etag                 string
}

// Catalog serves local models.dev snapshots. Only SyncIfStale can fetch updates.
type Catalog struct {
	cachePath string
	url       string
	client    *http.Client
	snap      atomic.Pointer[modelsDevSnapshot]
	syncMu    sync.Mutex
}

type CatalogOptions struct {
	// CachePath is optional. Use a separate file for each source.
	CachePath string
	// SourceURL replaces models.dev and disables the bundled directory.
	SourceURL string
	// Offline disables refresh even when the cache is stale.
	Offline bool
}

// NewCatalog loads local data without making a network request.
func NewCatalog(o CatalogOptions) *Catalog {
	s := &Catalog{cachePath: o.CachePath, url: cmp.Or(o.SourceURL, DefaultModelsDevURL)}
	if o.SourceURL == "" {
		if file, ok := embeddedModelsDev(); ok {
			s.storeSnapshot(file)
		}
	}
	if !o.Offline {
		s.client = modelsDevClient()
	}
	s.loadDisk()
	return s
}

func (s *Catalog) snapshot() *modelsDevSnapshot {
	if s == nil {
		return nil
	}
	return s.snap.Load()
}

// MediaModelDeclarations returns exact wire IDs from one directory snapshot.
// An empty operation reserves a chat or unsupported ID. A nil map means the
// directory cannot establish absence, so callers must not add presets.
func (s *Catalog) MediaModelDeclarations(provider string) map[string]Operation {
	snap := s.snapshot()
	if snap == nil || !snap.completeDeclarations {
		return nil
	}
	out := make(map[string]Operation)
	for _, m := range snap.models {
		if m.Provider != provider || m.ModelID == "" {
			continue
		}
		if input, _ := m.Operation.Modalities(); input != "" {
			out[m.ModelID] = m.Operation
		} else if _, exists := out[m.ModelID]; !exists {
			out[m.ModelID] = ""
		}
	}
	return out
}

func (s *Catalog) storeSnapshot(file modelsDevCacheFile) {
	// Keep the wire ID for built-ins. Only custom model templates share canonical IDs.
	snap := &modelsDevSnapshot{completeDeclarations: file.Version == modelsDevCacheVersion, providers: file.Providers, models: file.Models, byProvider: make(map[string]map[string]CatalogModel), fetchedAt: time.UnixMilli(file.FetchedAt), etag: file.ETag}
	templates := make(map[string]CatalogModel)
	for _, m := range file.Models {
		// Keep dedicated wire IDs so an explicit selection cannot fall back to custom chat.
		if m.Provider != "" && m.ModelID != "" {
			if snap.byProvider[m.Provider] == nil {
				snap.byProvider[m.Provider] = make(map[string]CatalogModel)
			}
			// A wire ID can have both a chat declaration and a dedicated operation.
			// Keep chat for resolution. Operation queries read the full snapshot.
			entries := snap.byProvider[m.Provider]
			if prev, exists := entries[m.ModelID]; !exists || prev.Operation != "" {
				entries[m.ModelID] = m
			}
		}
		if m.Operation != "" {
			continue
		}
		key := strings.ToLower(m.ID)
		if prev, ok := templates[key]; !ok || m.Rank > prev.Rank {
			templates[key] = m
		}
	}
	snap.index = buildSpecIndex(slices.Collect(maps.Values(templates)))
	s.snap.Store(snap)
}

func (s *Catalog) loadDisk() {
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
	if prev := s.snap.Load(); prev != nil && (file.Version < 5 ||
		file.FetchedAt <= prev.fetchedAt.UnixMilli()) {
		return
	}
	// Legacy snapshots omit declarations. Keep offline templates but force a full refresh.
	if file.Version != modelsDevCacheVersion {
		file.ETag = ""
		file.FetchedAt = 0
	}
	s.storeSnapshot(file)
}

func (s *Catalog) saveDisk(file modelsDevCacheFile) error {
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
func (s *CatalogModel) setEffort(values []string) {
	levels := ThinkingLevelMap{}
	for _, level := range []ModelThinkingLevel{ThinkingMinimal, ThinkingLow, ThinkingMedium, ThinkingHigh, ThinkingXHigh, ThinkingMax} {
		if slices.Contains(values, string(level)) {
			s.MaxThinking = ThinkingLevel(level)
		} else {
			levels[level] = nil
		}
	}
	if s.MaxThinking != "" {
		if slices.Contains(values, "none") {
			levels[ThinkingOff] = new("none")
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
	var out []CatalogModel
	for pk, pv := range providers {
		if strings.TrimSpace(pk) == "" {
			continue
		}
		file.Providers = append(file.Providers, CatalogProvider{
			ID: pk, Name: cmp.Or(pv.Name, pk), BaseURL: pv.BaseURL, Package: pv.Package, Env: pv.Env,
		})
		for mk, mv := range pv.Models {
			modelID := cmp.Or(strings.TrimSpace(mv.ID), strings.TrimSpace(mk))
			if modelID == "" {
				continue
			}
			// Reserve unsupported IDs so they cannot become custom chat models or presets.
			op := Operation("unsupported")
			switch mv.Type {
			case "image":
				if slices.Contains(mv.Modalities.Input, "text") && hasPNG(mv.Modalities.Output) {
					op = ImageGeneration
					if hasPNG(mv.Modalities.Input) {
						op = ImageGenerationAndEdit
					}
				}
			case string(Transcription), string(SpeechSynthesis):
				input, output := Operation(mv.Type).Modalities()
				if slices.Contains(mv.Modalities.Input, input) && slices.Contains(mv.Modalities.Output, output) {
					op = Operation(mv.Type)
				}
			case "", "chat":
				audioOnly := slices.Contains(mv.Modalities.Input, "audio") && !slices.Contains(mv.Modalities.Input, "text")
				if !audioOnly && (len(mv.Modalities.Output) == 0 || slices.Contains(mv.Modalities.Output, "text")) && mv.Limit.Context > 0 && mv.Limit.Context <= 100_000_000 {
					op = ""
				}
			}
			if op != "" {
				out = append(out, CatalogModel{Provider: pk, ModelID: modelID, Operation: op, ID: cmp.Or(mv.CanonicalModelID, pk+"/"+modelID), Name: cmp.Or(mv.Name, modelID)})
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
			spec := CatalogModel{Provider: pk, ModelID: modelID, Rank: rank, ToolCall: mv.ToolCall,
				ID: key, Name: cmp.Or(strings.TrimSpace(mv.Name), modelID), ContextWindow: mv.Limit.Context, MaxOutputTokens: maxOut,
				AudioInput: slices.Contains(mv.Modalities.Input, "audio"), AudioOutput: slices.Contains(mv.Modalities.Output, "audio"),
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
	slices.SortFunc(out, func(a, b CatalogModel) int {
		return cmp.Or(cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.ModelID, b.ModelID))
	})
	file.Models = out
	slices.SortFunc(file.Providers, func(a, b CatalogProvider) int { return cmp.Compare(a.ID, b.ID) })
	return file, nil
}

// SyncIfStale fetches models.dev when the cache is absent or older than modelsDevTTL.
func (s *Catalog) SyncIfStale(ctx context.Context) bool {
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
	if resp.StatusCode == http.StatusNotModified && prev != nil && req.Header.Get("If-None-Match") != "" {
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
