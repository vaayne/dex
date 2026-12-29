package ai

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

func overrideBool(value *bool, fallback bool) bool {
	if value != nil {
		return *value
	}
	return fallback
}

func (m *Model) needsReasoningContent() bool {
	p := m.ProviderMeta.DirectoryID
	required := p == "deepseek" || strings.Contains(strings.ToLower(m.ProviderMeta.BaseURL), "deepseek.com") ||
		strings.Contains(m.ID, "deepseek-v4") && !strings.HasPrefix(p, "qwen-token-plan") ||
		p == "openrouter" && strings.HasPrefix(m.ID, "moonshotai/kimi-k2.6") ||
		p == "fireworks" && strings.Contains(m.ID, "kimi-k3") ||
		p == "kimi-coding" && codingEffort(m.ID) ||
		p == "xiaomi" || strings.HasPrefix(p, "xiaomi-token-plan-") ||
		(p == "moonshotai" || p == "moonshotai-cn") && kimiK3.MatchString(m.ID)
	return overrideBool(m.Capabilities.Completions.RequiresReasoningContentOnAssistantMessages, required)
}

// Kimi Coding models with effort levels in the pinned catalog.
func codingEffort(id string) bool {
	switch id {
	case "k3", "k3-256k", "k3.1-pro", "k3.1-pro-highspeed", "k3.2-flash", "kimi-for-coding":
		return true
	}
	return false
}

func (m *Model) completionUpdates() (bool, bool) {
	var text, additions bool
	switch m.ProviderMeta.DirectoryID {
	case "moonshotai", "moonshotai-cn":
		text = m.ID == "kimi-k2.6" || m.ID == "kimi-k2.7-code" || m.ID == "kimi-k2.7-code-highspeed"
		fallthrough
	case "opencode", "opencode-go":
		additions = kimiK3.MatchString(m.ID)
	case "kimi-coding":
		text = true
		additions = codingEffort(m.ID)
	case "fireworks":
		additions = strings.Contains(m.ID, "kimi-k3")
	case "azure":
		text = true
	case "openrouter":
		switch m.ID {
		case "openai/gpt-5.4", "openai/gpt-5.4-mini", "openai/gpt-5.4-pro", "openai/gpt-5.5",
			"openai/gpt-5.6-sol", "openai/gpt-5.6-terra", "openai/gpt-5.6-luna",
			"openai/gpt-6-astra", "openai/gpt-6-sol", "openai/gpt-6-luna", "openai/gpt-6.1-sol", "openai/gpt-6.1-terra", "openai/gpt-6.2-astra", "openai/gpt-6.2-sol", "openai/gpt-6.3-astra":
			text = true
		}
	case "deepseek":
		text = m.ID == "deepseek-flash"
	}
	c := m.Capabilities.Completions
	return overrideBool(c.SupportsMidConvoSystemMessages, text || additions), overrideBool(c.SupportsMidConvoToolAdditions, additions)
}

// Additions can stay in place only after the last removal or redeclaration.
// K3 remembers a name even if an earlier update removed it.
func foldedPrefix(messages []Message) int {
	seen := map[string]bool{}
	end := 0
	for i, v := range messages {
		s, ok := v.(SystemMessage)
		if !ok {
			continue
		}
		if i == 0 || len(s.ToolsRemoved) > 0 {
			end = i + 1
		}
		for _, t := range s.ToolsAdded {
			if seen[t.Name] {
				end = i + 1
			}
			seen[t.Name] = true
		}
	}
	return end
}

func (m *Model) completionTools(tools []ToolSchema) ([]JSONObject, error) {
	supported := m.supportsStrictCompletionsTools()
	out := make([]JSONObject, 0, len(tools))
	for _, tool := range tools {
		schema, strict, err := toolSchema(tool, supported)
		if err != nil {
			return nil, err
		}
		fn := JSONObject{"name": tool.Name, "parameters": schema}
		if tool.Description != "" {
			fn["description"] = tool.Description
		}
		if supported {
			fn["strict"] = strict
		}
		out = append(out, JSONObject{"type": "function", "function": fn})
	}
	return out, nil
}

func completionUpdate(s SystemMessage) string {
	var parts []string
	if s.Content != "" {
		parts = append(parts, s.Content)
	}
	for _, section := range s.Sections {
		if section.Value == nil {
			parts = append(parts, fmt.Sprintf("Removed system prompt section \"%s\".", section.Name))
		} else {
			parts = append(parts, fmt.Sprintf("Updated system prompt section \"%s\":\n\n%s", section.Name, *section.Value))
		}
	}
	return strings.Join(parts, "\n\n")
}

// Pi's shortHash uses JavaScript UTF-16 code units and wraps both accumulators
// at 32 bits. Hash the original compound ID so item suffixes stay distinct.
func completionIDHash(units []uint16) string {
	h1, h2 := uint32(0xdeadbeef), uint32(0x41c6ce57)
	for _, u := range units {
		h1 = (h1 ^ uint32(u)) * 2654435761
		h2 = (h2 ^ uint32(u)) * 1597334677
	}
	h1 = (h1^(h1>>16))*2246822507 ^ (h2^(h2>>13))*3266489909
	h2 = (h2^(h2>>16))*2246822507 ^ (h1^(h1>>13))*3266489909
	hash := strconv.FormatUint(uint64(h2), 36) + strconv.FormatUint(uint64(h1), 36)
	return hash[:min(8, len(hash))]
}

func (m *Model) importedCallID(id string) string {
	const limit = 40
	call, item, compound := strings.Cut(id, "|")
	if !compound {
		if len(id) > limit && m.ProviderMeta.DirectoryID == "openai" {
			units := utf16.Encode([]rune(id))
			if len(units) > limit {
				return string(utf16.Decode(units[:limit]))
			}
		}
		return id
	}
	clean := func(s string) string {
		var b strings.Builder
		for _, u := range utf16.Encode([]rune(s)) {
			if u >= 'a' && u <= 'z' || u >= 'A' && u <= 'Z' || u >= '0' && u <= '9' || u == '-' || u == '_' {
				b.WriteByte(byte(u))
			} else {
				b.WriteByte('_')
			}
		}
		return b.String()
	}
	call = clean(call)
	combined := call
	if item != "" {
		combined += "_" + clean(item)
	}
	if len(combined) <= limit {
		return combined
	}
	hash := completionIDHash(utf16.Encode([]rune(id)))
	return call[:min(len(call), limit-len(hash)-1)] + "_" + hash
}

// Call order determines synthetic results. Real results keep their arrival order.
type completionTurn struct {
	order      []string
	pending    map[string]ToolCall // transcript ID to wire call
	held       []JSONObject
	heldSystem bool // Folded declarations can leave held empty.
}

func (turn *completionTurn) assistant(m *Model, a AssistantMessage) (JSONObject, error) {
	msg := JSONObject{"role": "assistant", "content": nil}
	same := a.fromModel(m)
	var r completionReasoning
	var thoughts, visible []string
	var calls []JSONObject
	for _, b := range a.Content {
		switch b := b.(type) {
		case TextContent:
			if strings.TrimSpace(b.Text) != "" {
				visible = append(visible, b.Text)
			}
		case ThinkingContent:
			if !same {
				continue
			}
			if b.Redacted {
				return nil, fmt.Errorf("cannot replay redacted thinking")
			}
			nonempty := strings.TrimSpace(b.Thinking) != ""
			r.read(b.ThinkingSignature, nonempty && len(thoughts) == 0)
			if nonempty {
				thoughts = append(thoughts, b.Thinking)
			}
		case ToolCall:
			if same {
				r.readLegacy(b.ThoughtSignature)
			}
			original := b.ID
			if !same {
				b.ID = m.importedCallID(b.ID)
			}
			if turn.pending == nil {
				turn.pending = make(map[string]ToolCall)
			}
			turn.order = append(turn.order, original)
			turn.pending[original] = b
			args, err := json.Marshal(b.Arguments, json.Deterministic(true))
			if err != nil {
				return nil, err
			}
			calls = append(calls, JSONObject{"id": b.ID, "type": "function", "function": JSONObject{"name": b.Name, "arguments": string(args)}})
		}
	}
	if len(visible) > 0 {
		msg["content"] = strings.Join(visible, "")
	}
	if len(calls) > 0 {
		if msg["content"] == nil && m.Capabilities.Completions.RequiresAssistantAfterToolResult {
			msg["content"] = ""
		}
		if msg["content"] == nil && m.ProviderMeta.DirectoryID == "cloudflare-workers-ai" {
			switch m.ID {
			case "@cf/ibm-granite/granite-4.0-h-micro", "@cf/meta/llama-3.3-70b-instruct-fp8-fast", "@cf/openai/gpt-oss-120b", "@cf/openai/gpt-oss-20b":
				msg["content"] = ""
			}
		}
		msg["tool_calls"] = calls
	}
	r.replay(m, msg, thoughts, visible)
	if msg["content"] == nil && len(calls) == 0 {
		return nil, nil
	}
	return msg, nil
}

// Replace each run of images without changing the saved transcript.
func (m *Model) completionInput(blocks UserContentBlocks, placeholder string) UserContentBlocks {
	if m.Capabilities.SupportsImages {
		return blocks
	}
	out := make(UserContentBlocks, 0, len(blocks))
	previous := false
	for _, block := range blocks {
		switch b := block.(type) {
		case TextContent:
			out = append(out, b)
			previous = b.Text == placeholder
		case ImageContent:
			if !previous {
				out = append(out, TextContent{Text: placeholder})
			}
			previous = true
		}
	}
	return out
}

func completionBlocks(blocks UserContentBlocks) []JSONObject {
	parts := make([]JSONObject, 0, len(blocks))
	for _, b := range blocks {
		switch b := b.(type) {
		case TextContent:
			if b.Text == "" {
				continue
			}
			parts = append(parts, JSONObject{"type": "text", "text": b.Text})
		case ImageContent:
			parts = append(parts, JSONObject{"type": "image_url", "image_url": JSONObject{"url": "data:" + b.MimeType + ";base64," + b.Data}})
		}
	}
	return parts
}

func completionTranscript(m *Model, t TranscriptContext) ([]JSONObject, []JSONObject, error) {
	mid, add := m.completionUpdates()
	end := len(t.messages)
	if mid && add {
		end = foldedPrefix(t.messages)
	}
	messages := make([]JSONObject, 0, len(t.messages))
	var tools []JSONObject
	role := "system"
	if m.ProviderMeta.Reasoning && (m.ProviderMeta.DirectoryID == "openai" || strings.Contains(m.ProviderMeta.BaseURL, "api.openai.com")) {
		role = "developer"
	}
	var turn completionTurn
	compat := m.Capabilities.Completions
	var images UserContentBlocks
	afterTool := false
	user := func(content any) {
		if compat.RequiresAssistantAfterToolResult && afterTool {
			messages = append(messages, JSONObject{"role": "assistant", "content": "I have processed the tool results."})
		}
		// Pi bridges before filtering. A skipped block list leaves the last role unchanged.
		if parts, ok := content.([]JSONObject); ok && len(parts) == 0 {
			return
		}
		afterTool = false
		messages = append(messages, JSONObject{"role": "user", "content": content})
	}
	result := func(id, name, text string) {
		afterTool = true
		msg := JSONObject{"role": "tool", "tool_call_id": id, "content": text}
		if compat.RequiresToolResultName && name != "" {
			msg["name"] = name
		}
		messages = append(messages, msg)
	}
	// Tool results must stay adjacent. Attach their images before held system updates.
	flushImages := func() {
		if len(images) > 0 {
			user(completionBlocks(images))
			images = nil
		}
	}
	closeTurn := func() {
		for _, id := range turn.order {
			if wire, ok := turn.pending[id]; ok {
				result(wire.ID, wire.Name, "No result provided")
			}
		}
		flushImages()
		if turn.heldSystem {
			afterTool = false
		}
		messages = append(messages, turn.held...)
		turn = completionTurn{}
	}
	// Resolve declarations at their original transcript positions. Only their
	// wire messages move behind the complete set of tool results.
	system := func(msg JSONObject) {
		if len(turn.order) > 0 {
			turn.held = append(turn.held, msg)
		} else {
			messages = append(messages, msg)
		}
	}
	instruction := func(text string) {
		if text != "" {
			system(JSONObject{"role": role, "content": text})
		}
	}
	if head := GetCurrentSystemMessage(t.messages[:end]); head != nil {
		var err error
		tools, err = m.completionTools(head.ToolsAdded)
		if err != nil {
			return nil, nil, err
		}
		if !mid {
			instruction(GetSystemMessageText(*head))
		}
	}
	for i, v := range t.messages {
		switch v := v.(type) {
		case SystemMessage:
			if !mid {
				continue
			}
			// Track the transformed role even when this update emits no rows.
			// A held update follows all results, including synthesized ones.
			if len(turn.order) > 0 {
				turn.heldSystem = true
			} else {
				flushImages()
				afterTool = false
			}
			if i >= end && len(v.ToolsAdded) > 0 {
				extra, err := m.completionTools(v.ToolsAdded)
				if err != nil {
					return nil, nil, err
				}
				system(JSONObject{"role": "system", "tools": extra})
			}
			if i == 0 {
				instruction(GetSystemMessageText(v))
			} else {
				instruction(completionUpdate(v))
			}
		case UserMessage:
			closeTurn()
			var content any
			switch value := v.Content.(type) {
			case UserText:
				content = string(value)
			case UserContentBlocks:
				content = completionBlocks(m.completionInput(value, "(image omitted: model does not support images)"))
			}
			user(content)
		case AssistantMessage:
			closeTurn()
			if v.StopReason == StopReasonError || v.StopReason == StopReasonAborted {
				continue
			}
			msg, err := turn.assistant(m, v)
			if err != nil {
				return nil, nil, err
			}
			if msg != nil {
				afterTool = false
				messages = append(messages, msg)
			}
		case ToolResultMessage:
			if call, ok := turn.pending[v.ToolCallID]; ok {
				delete(turn.pending, v.ToolCallID)
				v.ToolCallID = call.ID
			}
			blocks := m.completionInput(v.Content, "(tool image omitted: model does not support images)")
			hasImage := false
			for _, block := range blocks {
				if image, ok := block.(ImageContent); ok {
					if len(images) == 0 {
						images = append(images, TextContent{Text: "Attached image(s) from tool result:"})
					}
					images = append(images, image)
					hasImage = true
				}
			}
			text := ContentText(blocks)
			if strings.TrimSpace(text) == "" {
				text = "(no tool output)"
				if hasImage {
					text = "(see attached image)"
				}
			}
			result(v.ToolCallID, v.ToolName, text)
		}
	}
	closeTurn()
	return messages, tools, nil
}

func applyCompletionCache(m *Model, o StreamOptions, body JSONObject, messages, tools []JSONObject, endpoint string) {
	c := m.Capabilities.Completions
	p := m.ProviderMeta.DirectoryID
	retention := o.CacheRetention
	if retention == "" && o.Env["PI_CACHE_RETENTION"] == "long" {
		retention = "long"
	}
	long := true
	for _, host := range []string{"api.together.ai", "api.together.xyz", "api.cloudflare.com", "gateway.ai.cloudflare.com", "integrate.api.nvidia.com", "api.ant-ling.com"} {
		if strings.Contains(m.ProviderMeta.BaseURL, host) {
			long = false
			break
		}
	}
	switch p {
	case "together", "cloudflare-workers-ai", "cloudflare-ai-gateway", "nvidia", "ant-ling", "baseten", "fireworks", "azure":
		long = false
	case "opencode":
		long = long && m.ID != "deepseek-v4.1-flash" && m.ID != "deepseek-v4-pro" && m.ID != "minimax-m2.7"
	}
	long = overrideBool(c.SupportsLongCacheRetention, long)
	if retention != "none" {
		if key := completionCacheKey(m, endpoint, o.SessionID, retention == "long" && long); key != "" {
			body["prompt_cache_key"] = key
		}
	}
	mark := JSONObject{"type": "ephemeral"}
	if retention == "long" && long {
		body["prompt_cache_retention"] = "24h"
		mark["ttl"] = "1h"
	}
	format := c.CacheControlFormat
	if format == "" && p == "openrouter" && strings.HasPrefix(strings.TrimPrefix(m.ID, "~"), "anthropic/") {
		format = "anthropic"
	}
	if format != "anthropic" || retention == "none" {
		return
	}
	if len(tools) > 0 {
		tools[len(tools)-1]["cache_control"] = mark
	}
	annotate := func(msg JSONObject) bool {
		switch content := msg["content"].(type) {
		case string:
			if content != "" {
				msg["content"] = []JSONObject{{"type": "text", "text": content, "cache_control": mark}}
				return true
			}
		case []JSONObject:
			for _, part := range slices.Backward(content) {
				if part["type"] == "text" {
					part["cache_control"] = mark
					return true
				}
			}
		}
		return false
	}
	for _, msg := range messages {
		if msg["role"] == "system" || msg["role"] == "developer" {
			annotate(msg)
			break
		}
	}
	for _, msg := range slices.Backward(messages) {
		switch msg["role"] {
		case "assistant", "user", "tool":
			if annotate(msg) {
				return
			}
		}
	}
}
