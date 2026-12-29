package ai

import (
	"encoding/json/v2"
	"math"
	"slices"
	"unicode/utf16"
)

func simpleOutputLimit(m *Model, t TranscriptContext, o StreamOptions) int {
	tokens := o.MaxTokens
	if tokens == 0 && !o.MaxTokensSet {
		tokens = m.Capabilities.MaxOutputTokens
	}
	window := m.Capabilities.ContextWindow
	if window <= 0 {
		return max(1, tokens)
	}
	if tokens <= 0 {
		return tokens
	}
	var input int
	if m.ProviderMeta.API == APIGoogleGenerativeAI {
		estimate := EstimateContextTokens(t.messages)
		input = estimate.UsageTokens + estimate.EstimatedTokens
	} else {
		input = completionInputTokens(t.messages)
	}
	room := window - input - max(4096, int(math.Ceil(float64(input)*0.15)))
	if room < 32768 {
		room = min(32768, window-input-4096)
	}
	return min(tokens, max(1, room))
}

func clampReasoningLevel(m *Model, requested ThinkingLevel) ModelThinkingLevel {
	levels := GetSupportedThinkingLevels(m)
	all := []ModelThinkingLevel{ThinkingOff, ThinkingMinimal, ThinkingLow, ThinkingMedium, ThinkingHigh, ThinkingXHigh, ThinkingMax}
	index := max(0, slices.Index(all, ModelThinkingLevel(requested)))
	level := ThinkingOff
	for _, candidate := range levels {
		level = candidate
		if slices.Index(all, candidate) >= index {
			break
		}
	}
	return level
}

// Pi estimates one token per 3.5 UTF-16 code units per message, with separate estimates for
// system text and each list of tool changes. The host estimator uses a
// different rounding rule and cannot be used to set this wire limit.
func completionInputTokens(messages []Message) int {
	chars := func(text string) int {
		n := 0
		for _, r := range text {
			n += utf16.RuneLen(r)
		}
		return n
	}
	tokens := func(n int) int { return (2*n + 6) / 7 }
	jsonChars := func(v any) int {
		raw, err := json.Marshal(v)
		if err != nil {
			return len("[unserializable]")
		}
		return chars(string(raw))
	}
	blocks := func(content []UserContentBlock) int {
		n := 0
		for _, part := range content {
			switch b := part.(type) {
			case TextContent:
				n += chars(b.Text)
			case ImageContent:
				n += 4800
			}
		}
		return tokens(n)
	}
	total := 0
	var latest int64
	for _, msg := range messages {
		switch m := msg.(type) {
		case SystemMessage:
			latest = max(latest, m.Timestamp)
			total += tokens(chars(GetSystemMessageText(m)))
			if len(m.ToolsAdded) > 0 {
				total += tokens(jsonChars(m.ToolsAdded))
			}
			if len(m.ToolsRemoved) > 0 {
				total += tokens(jsonChars(m.ToolsRemoved))
			}
		case UserMessage:
			latest = max(latest, m.Timestamp)
			switch c := m.Content.(type) {
			case UserText:
				total += tokens(chars(string(c)))
			case UserContentBlocks:
				total += blocks(c)
			}
		case ToolResultMessage:
			latest = max(latest, m.Timestamp)
			total += blocks(m.Content)
		case AssistantMessage:
			// A newer prefix invalidates the old answer's usage after compaction.
			if used := CalculateContextTokens(m.Usage); m.Timestamp >= latest && used > 0 && m.StopReason != StopReasonError && m.StopReason != StopReasonAborted {
				total = used
			} else {
				n := 0
				for _, part := range m.Content {
					switch b := part.(type) {
					case TextContent:
						n += chars(b.Text)
					case ThinkingContent:
						n += chars(b.Thinking)
					case ToolCall:
						n += chars(b.Name) + jsonChars(b.Arguments)
					}
				}
				total += tokens(n)
			}
			latest = max(latest, m.Timestamp)
		}
	}
	return total
}
