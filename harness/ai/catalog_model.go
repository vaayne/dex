package ai

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

func directoryProtocol(p CatalogProvider) CatalogProvider {
	p.Fields = directoryFields(p.ID)
	switch p.Package {
	case "@ai-sdk/openai-compatible", "@ai-sdk/cerebras":
		p.API = "openai-completions"
	case "@ai-sdk/openai", "@ai-sdk/xai":
		p.API = "openai-responses"
		if p.BaseURL == "" && p.ID == "openai" {
			p.BaseURL = "https://api.openai.com/v1"
		}
	case "@ai-sdk/google":
		p.API = string(APIGoogleGenerativeAI)
	case "@ai-sdk/anthropic":
		p.API = "anthropic-messages"
		if p.BaseURL == "" && p.ID == "anthropic" {
			p.BaseURL = "https://api.anthropic.com/v1"
		}
	case "@openrouter/ai-sdk-provider":
		p.API = "openai-completions"
	case "@ai-sdk/azure":
		p.API = "azure-openai"
	case "ai-gateway-provider":
		if p.ID == "cloudflare-ai-gateway" {
			p.API = "openai-completions"
		}
	case "@ai-sdk/amazon-bedrock":
		p.API = "bedrock-converse-stream"
	case "@ai-sdk/groq":
		p.API = "openai-completions"
		if p.BaseURL == "" {
			p.BaseURL = "https://api.groq.com/openai/v1"
		}
	}
	if p.BaseURL == "" && p.API != "azure-openai" && p.API != "bedrock-converse-stream" && p.ID != "cloudflare-ai-gateway" {
		if base, api, ok := LegacyProvider(p.ID); ok && p.API != "" && p.API == string(api) {
			p.BaseURL = base
		} else {
			p.API = ""
		}
	}
	return p
}

func cloneLevels(levels ThinkingLevelMap) ThinkingLevelMap {
	out := maps.Clone(levels)
	for key, v := range out {
		if v != nil {
			out[key] = new(*v)
		}
	}
	return out
}

func (m CatalogModel) clone() CatalogModel {
	m.Input = slices.Clone(m.Input)
	m.ThinkingLevelMap = cloneLevels(m.ThinkingLevelMap)
	if m.ToolCall != nil {
		m.ToolCall = new(*m.ToolCall)
	}
	return m
}

// Models returns a detached copy keyed by wire model ID.
func (c *Catalog) Models(provider string) map[string]CatalogModel {
	if c == nil {
		return nil
	}
	snap := c.snap.Load()
	if snap == nil {
		return nil
	}
	return cloneCatalogModels(snap.byProvider[provider])
}

// ModelsByProvider returns a consistent snapshot for multi-provider registration.
func (c *Catalog) ModelsByProvider() map[string]map[string]CatalogModel {
	if c == nil {
		return nil
	}
	snap := c.snap.Load()
	if snap == nil {
		return nil
	}
	out := make(map[string]map[string]CatalogModel, len(snap.byProvider))
	for id, models := range snap.byProvider {
		out[id] = cloneCatalogModels(models)
	}
	return out
}

func cloneCatalogModels(src map[string]CatalogModel) map[string]CatalogModel {
	models := maps.Clone(src)
	for id, m := range models {
		if m.Operation != "" {
			delete(models, id)
			continue
		}
		models[id] = m.clone()
	}
	return models
}

// Model selects a supported directory entry with its default protocol and endpoint.
func (c *Catalog) Model(provider, id string) (*Model, bool) {
	if c == nil {
		return nil, false
	}
	snap := c.snap.Load()
	if snap == nil {
		return nil, false
	}
	spec, ok := snap.byProvider[provider][id]
	if !ok {
		return nil, false
	}
	for _, entry := range snap.providers {
		if entry.ID == provider {
			p := directoryProtocol(entry)
			if p.API == "" {
				return nil, false
			}
			return resolveModel(id, ModelOptions{ProviderID: provider, DirectoryID: provider, APIMode: APIAuto, API: API(p.API), BaseURL: p.BaseURL}, spec, true)
		}
	}
	return nil, false
}

// LookupKnownModel finds an unbound template by canonical ID or unambiguous alias.
func (c *Catalog) LookupKnownModel(id string) (CatalogModel, bool) {
	spec, ok := c.snapshot().lookupKnownModel(id)
	return spec.clone(), ok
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
	_, tag, found := strings.CutLast(s, ":")
	return found && !slices.Contains(safeRoutingSuffixes, ":"+tag)
}

func (snap *modelsDevSnapshot) lookupKnownModel(rawID string) (CatalogModel, bool) {
	if snap == nil {
		return CatalogModel{}, false
	}
	id := strings.ToLower(strings.TrimSpace(rawID))
	bare := id
	if _, after, ok := strings.CutLast(id, "/"); ok {
		bare = after
	}
	if id == "" || genericUnmatchedIDs[id] || hasUnknownTag(bare) {
		return CatalogModel{}, false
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

	for _, candidate := range candidates {
		if spec, ok := snap.index.lookup(candidate); ok {
			return spec, true
		}
	}
	return CatalogModel{}, false
}

// ModelOptions binds a configured instance to a directory without replacing its saved endpoint.
type ModelOptions struct {
	APIMode                              string
	ProviderID, DirectoryID, LegacyRoute string
	BaseURL, Deployment, APIVersion      string
	API                                  API
	Upstream                             *UpstreamModel
	Override                             *ModelConfig
}

// ResolveModel applies explicit capabilities over discovery, catalog metadata and defaults.
// A dedicated operation has no chat model and returns nil, false.
// The bool reports whether discovery or the catalog supplied capabilities.
func (c *Catalog) ResolveModel(id string, p ModelOptions) (*Model, bool) {
	return c.snapshot().resolve(id, p)
}

func (snap *modelsDevSnapshot) resolve(id string, p ModelOptions) (*Model, bool) {
	var spec CatalogModel
	var known bool
	if p.DirectoryID == "" {
		spec, known = snap.lookupKnownModel(id)
	} else if snap != nil {
		spec, known = snap.byProvider[p.DirectoryID][id]
		// Chat visibility depends on the directory declarations. Only the saved
		// operation authorizes a generation or edit request.
		if known && spec.Operation == "" && p.Override != nil {
			_, output := p.Override.Operation.Modalities()
			if output == "image" && slices.ContainsFunc(snap.models, func(m CatalogModel) bool {
				_, declaredOutput := m.Operation.Modalities()
				return m.Provider == p.DirectoryID && m.ModelID == id && declaredOutput == "image"
			}) {
				p.Override = nil
			}
		}
	}
	return resolveModel(id, p, spec, known)
}

func (m *Model) setReasoning(on bool, maxLevel ThinkingLevel, levelMap ThinkingLevelMap) {
	m.ProviderMeta.Reasoning = on
	if on {
		m.Capabilities.MaxThinking = cmp.Or(maxLevel, m.Capabilities.MaxThinking, ThinkingLevelHigh)
		if levelMap != nil {
			m.ThinkingLevelMap = cloneLevels(levelMap)
		}
		if m.ProviderMeta.API == APIGoogleGenerativeAI {
			if len(m.ThinkingLevelMap) > 0 {
				// Gemini models with named levels require at least the lowest supported level.
				if _, ok := m.ThinkingLevelMap[ThinkingOff]; !ok {
					m.ThinkingLevelMap[ThinkingOff] = nil
				}
			} else if strings.HasPrefix(m.ID, "gemma-4-") {
				m.ThinkingLevelMap = ThinkingLevelMap{ThinkingOff: nil, ThinkingLow: nil, ThinkingMedium: nil}
			}
		}
	} else {
		m.Capabilities.MaxThinking, m.ThinkingLevelMap = "", nil
	}
}

func (m CatalogModel) apply(model *Model) {
	model.DisplayName = cmp.Or(m.Name, model.ID)
	model.Capabilities.ContextWindow, model.Capabilities.MaxOutputTokens = m.ContextWindow, m.MaxOutputTokens
	model.Input = slices.Clone(m.Input)
	if m.ToolCall != nil {
		model.Capabilities.SupportsToolUse = *m.ToolCall
	}
	model.setReasoning(m.Reasoning, m.MaxThinking, m.ThinkingLevelMap)
	if model.ProviderMeta.API == APIGoogleGenerativeAI {
		// Keep catalog evidence separate from caller overrides and custom level mappings.
		model.Capabilities.Google.catalogLevels = m.ThinkingLevelMap != nil
	}
	model.Capabilities.SupportsImages = slices.Contains(model.Input, ModelInputImage)
}

var kimiK3 = regexp.MustCompile(`^kimi-k3(?:\.\d+)?(?:-|$)`)

// The general zai directory shares model IDs with the built-in Coding Plan.
// A missing row must not force reasoning on a different endpoint.
func (m *Model) useZaiPlanDefaults() bool {
	if !m.isZaiCodingPlan() {
		return false
	}
	if m.ProviderMeta.DirectoryID != "zai" {
		return true
	}
	base, _, ok := LegacyProvider("zai")
	return ok && m.ProviderMeta.BaseURL == base
}

// Pi corrects these provider defaults independently of the catalog snapshot.
// Apply them before discovery and caller overrides, never to unbound templates.
func (m *Model) applyCompletionDefaults(known, bound bool) {
	if m.ProviderMeta.API != APIOpenAICompletions {
		return
	}
	// Only supply the pinned plan defaults when no catalog row owns the capabilities.
	if !known && m.useZaiPlanDefaults() {
		m.setReasoning(true, ThinkingLevelMax, ThinkingLevelMap{ThinkingOff: nil, ThinkingMinimal: nil, ThinkingLow: new("low"), ThinkingMedium: nil, ThinkingHigh: new("high"), ThinkingXHigh: nil, ThinkingMax: new("max")})
		m.Capabilities.MaxOutputTokens = 131072
	}
	m.applyCompletionLevels(bound && !known)
	switch m.ProviderMeta.DirectoryID {
	case "deepseek":
		if m.ID == "deepseek-flash" || m.ID == "deepseek-v4-pro" {
			m.Capabilities.MaxOutputTokens = 384000
		}
	case "openrouter":
		switch {
		case m.ID == "moonshotai/kimi-k2.5":
			m.Capabilities.MaxOutputTokens = 4096
		case m.ID == "~moonshotai/kimi-latest" || strings.HasPrefix(m.ID, "moonshotai/") && kimiK3.MatchString(strings.TrimPrefix(m.ID, "moonshotai/")):
			m.Capabilities.MaxOutputTokens = 131072
		}
	}
}

func resolveModel(id string, p ModelOptions, spec CatalogModel, known bool) (*Model, bool) {
	if spec.Operation != "" || (p.Override != nil && p.Override.Operation != "") {
		return nil, false
	}
	if p.APIMode == APIAuto && p.LegacyRoute == "" {
		p.API, p.BaseURL = automaticRoute(p.DirectoryID, id, p.API, p.BaseURL)
	}
	upstream := p.Upstream
	m := &Model{
		ID: id, DisplayName: id, Input: []ModelInputModality{ModelInputText},
		Capabilities: ModelCapabilities{
			ContextWindow: DefaultCustomContextWindow, MaxOutputTokens: DefaultCustomMaxOutputTokens,
			SupportsToolUse: true, MaxThinking: ThinkingLevelHigh,
		},
		ProviderMeta: ProviderMetadata{ProviderID: p.ProviderID, API: p.API, BaseURL: p.BaseURL, Reasoning: DefaultCustomReasoning},
	}

	matched := false
	if p.LegacyRoute != "" {
		m = (builtinProvider{ID: p.LegacyRoute, Base: p.BaseURL, API: p.API}).baseModel(id)
		m.ProviderMeta.ProviderID = p.ProviderID
	}
	m.ProviderMeta.DirectoryID = cmp.Or(p.DirectoryID, m.ProviderMeta.DirectoryID)
	if p.DirectoryID == "cloudflare-ai-gateway" && p.LegacyRoute == "" && (p.API == APIOpenAICompletions || p.APIMode == APIAuto) {
		m.ProviderMeta.AuthHeader = "cf-aig-authorization"
	}
	m.ProviderMeta.Deployment = p.Deployment
	m.ProviderMeta.APIVersion = p.APIVersion
	if known {
		matched = true
		spec.apply(m)
	}
	m.applyCompletionDefaults(known, p.DirectoryID != "")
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
			m.setReasoning(*upstream.Reasoning, "", nil)
			matched = true
		}
	}
	if cfg := p.Override; cfg != nil {
		m.Capabilities.ContextWindow, m.Capabilities.MaxOutputTokens = cfg.ContextWindow, cfg.MaxOutputTokens
		m.Input = normalizeInputModalities(cfg.Input)
		m.setReasoning(cfg.Reasoning, "", nil)
	}
	m.Capabilities.SupportsImages = slices.Contains(m.Input, ModelInputImage)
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
	consider := func(s CatalogModel) {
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
	if c != nil {
		if snap := c.snap.Load(); snap != nil {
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
		out[i].Input = slices.Clone(r.tpl.Input)
	}
	return out
}

// ValidateModelConfig checks a user-supplied custom model configuration.
func ValidateModelConfig(cfg ModelConfig) error {
	if cfg.Operation != "" {
		if input, _ := cfg.Operation.Modalities(); input == "" {
			return fmt.Errorf("unsupported model operation")
		}
		if cfg.ContextWindow != 0 || cfg.MaxOutputTokens != 0 || cfg.Reasoning || len(cfg.Input) != 0 {
			return fmt.Errorf("dedicated operations cannot override chat capabilities")
		}
		return nil
	}
	if cfg.ContextWindow < 1 || cfg.ContextWindow > 2147483647 || cfg.MaxOutputTokens < 1 || cfg.MaxOutputTokens > 2147483647 {
		return fmt.Errorf("context window and max output tokens must be between 1 and 2147483647")
	}
	if cfg.MaxOutputTokens > cfg.ContextWindow {
		return fmt.Errorf("max output tokens cannot exceed context window")
	}
	for _, mod := range cfg.Input {
		if mod != ModelInputText && mod != ModelInputImage {
			return fmt.Errorf("unsupported input modality %q", mod)
		}
	}
	return nil
}

var copilotClaude = regexp.MustCompile("^claude-(haiku|sonnet|opus|fable)-[45]([.-]|$)")

// Custom endpoints retain the saved address. Only service-owned paths can vary
// by model, and a directory refresh cannot change the credential destination.
func automaticRoute(directory, id string, api API, base string) (API, string) {
	switch directory {
	case "openrouter":
		// Pi catalog/sources/openrouter.ts includes aliases and excludes batch models.
		if strings.HasPrefix(strings.TrimPrefix(id, "~"), "anthropic/") && !strings.HasSuffix(id, ":batch") {
			return APIAnthropicMessages, base
		}
		return APIOpenAICompletions, base
	case "fireworks-ai", "fireworks":
		if strings.Contains(id, "glm-") || strings.Contains(id, "kimi-k3") {
			return APIOpenAICompletions, base
		}
		return APIAnthropicMessages, base
	case "github-copilot":
		if copilotClaude.MatchString(id) {
			return APIAnthropicMessages, base
		}
		for _, prefix := range []string{"gpt-", "grok-", "oswe", "mai-"} {
			if strings.HasPrefix(id, prefix) {
				return APIOpenAIResponses, base
			}
		}
		return APIOpenAICompletions, base
	case "opencode", "opencode-go", "cloudflare-ai-gateway":
		root, defaultAPI, _ := LegacyProvider(directory)
		native := id
		if directory == "cloudflare-ai-gateway" {
			upstream, name, _ := strings.Cut(id, "/")
			if upstream == "openai" || upstream == "anthropic" {
				native = name
			}
		}
		model := (builtinProvider{ID: directory, Base: root, API: defaultAPI}).baseModel(native)
		route := model.ProviderMeta.API
		if (directory == "opencode" || directory == "opencode-go") && strings.TrimRight(base, "/") == strings.TrimSuffix(root, "/anthropic")+"/openai/v1" {
			base = model.ProviderMeta.BaseURL
			if route == APIAnthropicMessages {
				base += "/v1"
			}
		}
		if directory == "cloudflare-ai-gateway" && strings.HasPrefix(base, "https://gateway.ai.cloudflare.com/v1/") && strings.HasSuffix(base, "/compat") {
			switch route {
			case APIAnthropicMessages:
				base = strings.TrimSuffix(base, "/compat") + "/anthropic/v1"
			case APIOpenAIResponses:
				base = strings.TrimSuffix(base, "/compat") + "/openai"
			case APIOpenAICompletions, APIAzureOpenAI, APIBedrockConverseStream, APIGoogleGenerativeAI:
				// Keep the configured path.
			}
		}
		return route, base
	}
	return api, base
}
