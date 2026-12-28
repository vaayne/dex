package ai

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"unicode/utf16"
)

type TranscriptContext struct{ messages []Message }

func NormalizeContext(c Context) TranscriptContext {
	messages := slices.Clone(c.Messages)
	if c.SystemPrompt != "" || len(c.Tools) > 0 {
		if len(messages) > 0 {
			if system, ok := messages[0].(SystemMessage); ok {
				if c.SystemPrompt != "" {
					system.Content = c.SystemPrompt
				}
				system.ToolsAdded = append(slices.Clone(system.ToolsAdded), c.Tools...)
				messages[0] = system
				return TranscriptContext{messages}
			}
		}
		messages = slices.Insert(messages, 0, Message(SystemMessage{Content: c.SystemPrompt, ToolsAdded: slices.Clone(c.Tools)}))
	}
	return TranscriptContext{messages}
}
func (t TranscriptContext) Len() int            { return len(t.messages) }
func (t TranscriptContext) At(i int) Message    { return t.messages[i] }
func (t TranscriptContext) Messages() []Message { return slices.Clone(t.messages) }

func GetCurrentSystemMessage(messages []Message) *SystemMessage {
	var merged *SystemMessage
	var instructions []string
	var sections OrderedSections
	var tools []ToolSchema
	for _, m := range messages {
		s, ok := m.(SystemMessage)
		if !ok {
			continue
		}
		merged = &s
		if s.Content != "" {
			instructions = append(instructions, s.Content)
		}
		for _, section := range s.Sections {
			if i := slices.IndexFunc(sections, func(cur Section) bool { return cur.Name == section.Name }); i < 0 {
				sections = append(sections, section)
			} else {
				sections[i] = section
			}
		}
		for _, removed := range s.ToolsRemoved {
			tools = slices.DeleteFunc(tools, func(tool ToolSchema) bool { return removed.Name == tool.Name })
		}
		for _, tool := range s.ToolsAdded {
			if i := slices.IndexFunc(tools, func(cur ToolSchema) bool { return cur.Name == tool.Name }); i < 0 {
				tools = append(tools, tool)
			} else {
				tools[i] = tool
			}
		}
	}
	if merged != nil {
		merged.Content = strings.Join(instructions, "\n\n")
		merged.Sections = sections
		merged.ToolsAdded = tools
		merged.ToolsRemoved = nil
	}
	return merged
}

func GetSystemMessageText(message SystemMessage) string {
	var parts []string
	if message.Content != "" {
		parts = append(parts, message.Content)
	}
	for _, section := range message.Sections {
		if section.Value != nil {
			parts = append(parts, *section.Value)
		}
	}
	return strings.Join(parts, "\n\n")
}

func decodeAs[T any](raw []byte) (v T, err error) {
	err = json.Unmarshal(raw, &v)
	return v, err
}

func DecodeMessage(raw []byte) (Message, error) {
	var tag struct {
		Role string `json:"role"`
	}
	if err := json.Unmarshal(raw, &tag); err != nil {
		return nil, err
	}
	switch tag.Role {
	case "system":
		return decodeAs[SystemMessage](raw)
	case "user":
		return decodeAs[UserMessage](raw)
	case "assistant":
		return decodeAs[AssistantMessage](raw)
	case "toolResult":
		return decodeAs[ToolResultMessage](raw)
	default:
		return nil, fmt.Errorf("unknown message role %q", tag.Role)
	}
}

func DecodeContent(raw []byte) (ContentBlock, error) {
	var tag struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &tag); err != nil {
		return nil, err
	}
	switch tag.Type {
	case "text":
		return decodeAs[TextContent](raw)
	case "image":
		return decodeAs[ImageContent](raw)
	case "thinking":
		return decodeAs[ThinkingContent](raw)
	case "toolCall":
		return decodeAs[ToolCall](raw)
	default:
		return nil, fmt.Errorf("unknown content type %q", tag.Type)
	}
}

func decodeBlocks[B ContentBlock](raw []byte) ([]B, error) {
	var values []jsontext.Value
	if err := json.Unmarshal(raw, &values); err != nil || values == nil {
		return nil, err
	}
	blocks := make([]B, 0, len(values))
	for _, value := range values {
		block, err := DecodeContent(value)
		if err != nil {
			return nil, err
		}
		typed, ok := block.(B)
		if !ok {
			return nil, fmt.Errorf("unexpected content type %q", block.ContentType())
		}
		blocks = append(blocks, typed)
	}
	return blocks, nil
}

func (m *UserMessage) UnmarshalJSON(raw []byte) error {
	var w struct {
		Content   jsontext.Value `json:"content"`
		Timestamp int64          `json:"timestamp"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return err
	}
	content, err := DecodeUserContent(w.Content)
	if err != nil {
		return err
	}
	*m = UserMessage{Content: content, Timestamp: w.Timestamp}
	return nil
}

func DecodeUserContent(raw jsontext.Value) (UserContent, error) {
	if kind := raw.Kind(); kind == 0 || kind == 'n' {
		return nil, nil
	} else if kind == '"' {
		var text UserText
		err := json.Unmarshal(raw, &text)
		return text, err
	}
	blocks, err := decodeBlocks[UserContentBlock](raw)
	return UserContentBlocks(blocks), err
}

func (m *SystemMessage) UnmarshalJSON(raw []byte) error {
	type plain SystemMessage
	var w struct {
		Content jsontext.Value `json:"content"`
		plain   `json:",inline"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return err
	}
	*m = SystemMessage(w.plain)
	if kind := w.Content.Kind(); kind == 0 || kind == 'n' {
		return nil
	} else if kind == '"' {
		return json.Unmarshal(w.Content, &m.Content)
	}
	blocks, err := decodeBlocks[TextContent](w.Content)
	m.Content = ContentText(blocks)
	return err
}

func (m *AssistantMessage) UnmarshalJSON(raw []byte) error {
	type plain AssistantMessage
	var w struct {
		Content jsontext.Value `json:"content"`
		plain   `json:",inline"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return err
	}
	*m = AssistantMessage(w.plain)
	var err error
	m.Content, err = decodeBlocks[AssistantContentBlock](w.Content)
	return err
}

func (m *ToolResultMessage) UnmarshalJSON(raw []byte) error {
	type plain ToolResultMessage
	var w struct {
		Content jsontext.Value `json:"content"`
		plain   `json:",inline"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return err
	}
	*m = ToolResultMessage(w.plain)
	var err error
	m.Content, err = decodeBlocks[ToolResultMessageContent](w.Content)
	return err
}

func EstimateTextTokens(text string) int {
	length := 0
	for _, r := range text {
		length += utf16.RuneLen(r)
	}
	return (length + 3) / 4
}

func CalculateContextTokens(usage Usage) int {
	if usage.TotalTokens > 0 {
		return usage.TotalTokens
	}
	return usage.Input + usage.Output + usage.CacheRead + usage.CacheWrite
}

type ContextTokenEstimate struct {
	LastUsageIndex  int
	UsageTokens     int
	EstimatedTokens int
}

func EstimateContextTokens(messages []Message) ContextTokenEstimate {
	estimate := ContextTokenEstimate{LastUsageIndex: -1}
	for i, m := range slices.Backward(messages) {
		if a, ok := m.(AssistantMessage); ok && a.StopReason != StopReasonError && a.StopReason != StopReasonAborted {
			if tokens := CalculateContextTokens(a.Usage); tokens > 0 {
				estimate.LastUsageIndex, estimate.UsageTokens = i, tokens
				break
			}
		}
		estimate.EstimatedTokens += EstimateMessageTokens(m)
	}
	return estimate
}

func EstimateMessageTokens(message Message) int {
	count := 0
	add := func(block ContentBlock) {
		switch b := block.(type) {
		case TextContent:
			count += EstimateTextTokens(b.Text)
		case ThinkingContent:
			count += EstimateTextTokens(b.Thinking)
		case ImageContent:
			count += 1200
		case ToolCall:
			raw, _ := json.Marshal(b.Arguments)
			count += EstimateTextTokens(b.Name + string(raw))
		}
	}
	switch m := message.(type) {
	case SystemMessage:
		count = EstimateTextTokens(GetSystemMessageText(m))
		for _, tool := range m.ToolsAdded {
			raw, _ := json.Marshal(tool)
			count += EstimateTextTokens(string(raw))
		}
	case UserMessage:
		switch blocks := m.Content.(type) {
		case UserText:
			count = EstimateTextTokens(string(blocks))
		case UserContentBlocks:
			for _, b := range blocks {
				add(b)
			}
		}
	case AssistantMessage:
		for _, b := range m.Content {
			add(b)
		}
	case ToolResultMessage:
		for _, b := range m.Content {
			add(b)
		}
	}
	return count
}
