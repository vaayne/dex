package ai

import "strings"

// Resolve URL detection, catalog defaults and explicit model overrides in that order.
// A user-chosen instance name never identifies a catalog.
func (m *Model) completionThinkingCompat() CompletionsCompat {
	c := m.Capabilities.Completions
	p, base := m.completionCompatProvider(), m.ProviderMeta.BaseURL
	has := func(part string) bool { return strings.Contains(base, part) }
	zai := p == "zai" || p == "zai-coding-cn" || has("api.z.ai") || has("open.bigmodel.cn")
	together := p == "together" || has("api.together.ai") || has("api.together.xyz")
	ant := p == "ant-ling" || has("api.ant-ling.com")
	format := "openai"
	switch {
	case ant || p == "deepseek" || strings.Contains(strings.ToLower(base), "deepseek.com"):
		format = "deepseek"
	case zai:
		format = "zai"
	case together:
		format = "together"
	case p == "openrouter" || has("openrouter.ai"):
		format = "openrouter"
	}
	effort := !zai && !together && !ant && p != "xai" && !has("api.x.ai") && !has("api.moonshot.") && !has("gateway.ai.cloudflare.com") && !has("integrate.api.nvidia.com")
	switch p {
	case "openrouter":
		format = "openrouter"
	case "deepseek", "ant-ling":
		format = "deepseek"
	case "together":
		format, effort = "together", false
	case "zai", "zai-coding-cn":
		format, effort = "zai", true
	case "nvidia":
		effort = false
	case "github-copilot":
		effort = true
	case "xiaomi", "xiaomi-token-plan-ams", "xiaomi-token-plan-cn", "xiaomi-token-plan-sgp":
		format, effort = "deepseek", false
	case "moonshotai", "moonshotai-cn":
		format, effort = "deepseek", false
		if kimiK3.MatchString(m.ID) {
			format, effort = "openai", true
		}
	case "kimi-coding":
		if codingEffort(m.ID) {
			format, effort = "openai", true
		} else if m.ID == "kimi-for-coding-highspeed" {
			format, effort = "deepseek", false
		}
	case "fireworks":
		if strings.Contains(m.ID, "kimi-k3") {
			format = "openai"
		}
	case "opencode-go":
		if strings.Contains(m.ID, "deepseek-v4") {
			format = "deepseek"
		}
	case "cloudflare-workers-ai", "cloudflare-ai-gateway":
		if p == "cloudflare-ai-gateway" {
			effort = false
		}
		if strings.Contains(m.ID, "deepseek-v4") {
			format = "deepseek"
		}
	case "baseten":
		format, effort = "openai", true
		if m.ID == "nvidia/NVIDIA-Nemotron-3.5-Super-VL-120B-A12B" || m.ID == "zai-org/GLM-5.2" {
			format, effort = "baseten", m.ID == "zai-org/GLM-5.2"
			if c.ChatTemplateArgs == nil {
				c.ChatTemplateArgs = JSONObject{"enable_thinking": JSONObject{"$var": "thinking.enabled"}}
			}
		}
	case "qwen-token-plan", "qwen-token-plan-cn", "qwen-token-plan-individual", "qwen-token-plan-individual-cn":
		format, effort = "qwen", true
		// Only toggle-only models with a verified budget range accept a cap.
		switch m.ID {
		case "kimi-k2.6", "kimi-k2.7-code":
			effort = false
		case "qwen3.6-flash", "qwen3.6-plus", "qwen3.7-max", "qwen3.7-plus":
			effort = false
			if c.ThinkingTokenBudgetField == "" && !c.SupportsThinkingTokenBudget {
				c.ThinkingTokenBudgetField = "thinking_budget"
			}
		}
	}
	if c.ThinkingFormat == "" {
		c.ThinkingFormat = format
	}
	if c.SupportsReasoningEffort == nil {
		c.SupportsReasoningEffort = &effort
	}
	return c
}

func completionBudget(level ModelThinkingLevel, overrides map[ThinkingLevel]int, ceiling int) int {
	if ceiling <= 1024 || level == ThinkingOff {
		return 0
	}
	if level == ThinkingXHigh || level == ThinkingMax {
		level = ThinkingHigh
	}
	budget, ok := overrides[ThinkingLevel(level)]
	if !ok {
		budget = map[ModelThinkingLevel]int{ThinkingMinimal: 1024, ThinkingLow: 2048, ThinkingMedium: 8192, ThinkingHigh: 16384}[level]
	}
	// The reasoning phase and the final answer share the output ceiling.
	return min(budget, ceiling-1024)
}

func (m *Model) applyCompletionThinking(body JSONObject, o StreamOptions, ceiling int) {
	c := m.completionThinkingCompat()
	level := ModelThinkingLevel(o.Thinking)
	if level == "" {
		level = ThinkingOff
	} else if !o.nativeCompletions {
		level = clampReasoningLevel(m, o.Thinking)
	}
	on := level != ThinkingOff
	mapped, defined := m.ThinkingLevelMap[level]
	effort := string(level)
	if !on {
		effort = "none"
	}
	if mapped != nil {
		effort = *mapped
	}
	// Some formats distinguish an explicit null mapping from a missing one.
	emit := on || mapped != nil
	suppressed := defined && mapped == nil
	if ceiling <= 0 {
		ceiling = m.Capabilities.MaxOutputTokens
	}
	budget := completionBudget(level, o.ThinkingBudgets, ceiling)
	if budget > 0 {
		switch field := c.ThinkingTokenBudgetField; field {
		case "thinking_budget", "thinking_token_budget", "thinking_budget_tokens":
			body[field] = budget
		case "":
			if c.SupportsThinkingTokenBudget {
				body["thinking_token_budget"] = budget
			}
		}
	}
	switch c.ThinkingFormat {
	case "zai", "deepseek", "ant-ling":
		if on {
			thinking := JSONObject{"type": "enabled"}
			if c.ThinkingFormat == "zai" {
				thinking["clear_thinking"] = false
			}
			body["thinking"] = thinking
		} else if c.ThinkingFormat == "zai" || !suppressed {
			body["thinking"] = JSONObject{"type": "disabled"}
		}
		emit = on && (c.ThinkingFormat != "zai" || !suppressed)
	case "qwen":
		body["enable_thinking"] = on
		emit = on
	case "qwen-chat-template":
		body["chat_template_kwargs"] = JSONObject{"enable_thinking": on, "preserve_thinking": true}
		return
	case "chat-template", "baseten":
		key, values := "chat_template_kwargs", c.ChatTemplateKwargs
		if c.ThinkingFormat == "baseten" {
			key, values = "chat_template_args", c.ChatTemplateArgs
		}
		resolved := JSONObject{}
		for k, v := range values {
			variable, ok := v.(JSONObject)
			if !ok {
				resolved[k] = v
				continue
			}
			if !on && variable["omitWhenOff"] == true {
				continue
			}
			switch variable["$var"] {
			case "thinking.enabled":
				resolved[k] = on
			case "thinking.budget":
				if budget > 0 {
					resolved[k] = budget
				}
			case "thinking.effort":
				if emit && !suppressed {
					resolved[k] = effort
				}
			}
		}
		if len(resolved) > 0 {
			body[key] = resolved
		}
		emit = c.ThinkingFormat == "baseten" && emit && !suppressed
	case "openrouter", "string-thinking":
		if on || !suppressed {
			if c.ThinkingFormat == "openrouter" {
				body["reasoning"] = JSONObject{"effort": effort}
			} else {
				body["thinking"] = effort
			}
		}
		return
	case "together":
		body["reasoning"] = JSONObject{"enabled": on}
		emit = on
	}
	if emit && *c.SupportsReasoningEffort {
		body["reasoning_effort"] = effort
	}
}

// Apply pinned catalog exceptions to the resolved model before user overrides.
// OpenRouter's mandatory flag is independent of its list of effort levels.
func (m *Model) applyCompletionLevels(missingDirectoryModel bool) {
	// A configure callback may enable reasoning later. Prepare the mappings
	// without enabling the capability or overriding the callback.
	p := m.ProviderMeta.DirectoryID
	switch p {
	case "moonshotai", "moonshotai-cn":
		if m.ID == "kimi-k2.7-code" || m.ID == "kimi-k2.7-code-highspeed" {
			m.ThinkingLevelMap = ThinkingLevelMap{ThinkingOff: nil}
		}
	case "openrouter":
		// Pi also protects Mercury 2 variants absent from the catalog.
		// Instant mode (effort "none") disables tool calling.
		floor := openRouterThinkingFloor(m.ID)
		mandatory := floor != "" || strings.HasPrefix(m.ID, "inception/mercury-2")
		if mandatory || m.ID == "z-ai/glm-5.2" {
			if m.ThinkingLevelMap == nil {
				m.ThinkingLevelMap = ThinkingLevelMap{}
			}
			if m.ID == "z-ai/glm-5.2" {
				m.ThinkingLevelMap[ThinkingXHigh] = new("xhigh")
			}
			if mandatory {
				m.ThinkingLevelMap[ThinkingOff] = nil
			}
		}
		// A present directory row owns the supported levels, even with no map.
		if !missingDirectoryModel || floor == "" {
			return
		}
		for _, level := range []ModelThinkingLevel{ThinkingMinimal, ThinkingLow, ThinkingMedium} {
			if level == floor {
				break
			}
			if _, defined := m.ThinkingLevelMap[level]; !defined {
				m.ThinkingLevelMap[level] = nil
			}
		}
	case "deepseek", "cloudflare-ai-gateway", "cloudflare-workers-ai", "opencode-go":
		flash := p == "deepseek" && m.ID == "deepseek-flash"
		if !flash && !strings.Contains(m.ID, "deepseek-v4") {
			return
		}
		levels := ThinkingLevelMap{ThinkingMinimal: nil, ThinkingLow: nil, ThinkingMedium: nil, ThinkingHigh: new("high"), ThinkingXHigh: nil, ThinkingMax: new("max")}
		if flash || p == "opencode-go" && m.ID == "deepseek-v4.1-flash" {
			levels[ThinkingLow] = new("low")
		}
		if p == "opencode-go" && m.ID == "deepseek-v4.1-flash" {
			levels[ThinkingOff] = nil
		}
		m.ThinkingLevelMap = levels
		if m.ProviderMeta.Reasoning {
			m.Capabilities.MaxThinking = ThinkingLevelMax
		}
	}
}
