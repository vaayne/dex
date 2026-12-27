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
					system.Content = SystemText(c.SystemPrompt)
				}
				system.ToolsAdded = append(slices.Clone(system.ToolsAdded), c.Tools...)
				messages[0] = system
				return TranscriptContext{messages}
			}
		}
		messages = slices.Insert(messages, 0, Message(SystemMessage{Content: SystemText(c.SystemPrompt), ToolsAdded: slices.Clone(c.Tools)}))
	}
	return TranscriptContext{messages}
}
func (t TranscriptContext) Len() int               { return len(t.messages) }
func (t TranscriptContext) At(i int) Message       { return t.messages[i] }
func (t TranscriptContext) Messages() []Message    { return slices.Clone(t.messages) }
func (t TranscriptContext) FrozenContext() Context { return Context{Messages: t.Messages()} }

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
		if text := systemText(s.Content); text != "" {
			instructions = append(instructions, text)
		}
		for _, section := range s.Sections {
			i := slices.IndexFunc(sections, func(current Section) bool { return current.Name == section.Name })
			if i < 0 {
				sections = append(sections, section)
			} else {
				sections[i] = section
			}
		}
		for _, removed := range s.ToolsRemoved {
			tools = slices.DeleteFunc(tools, func(tool ToolSchema) bool { return removed.Name == tool.Name })
		}
		for _, tool := range s.ToolsAdded {
			i := slices.IndexFunc(tools, func(current ToolSchema) bool { return current.Name == tool.Name })
			if i < 0 {
				tools = append(tools, tool)
			} else {
				tools[i] = tool
			}
		}
	}
	if merged != nil {
		merged.Content = SystemText(strings.Join(instructions, "\n\n"))
		merged.Sections = sections
		merged.ToolsAdded = tools
		merged.ToolsRemoved = nil
	}
	return merged
}
func systemText(content SystemContent) string {
	switch value := content.(type) {
	case SystemText:
		return string(value)
	case SystemTextBlocks:
		return ContentText(value)
	default:
		return ""
	}
}
func GetSystemMessageText(message SystemMessage) string {
	var parts []string
	if text := systemText(message.Content); text != "" {
		parts = append(parts, text)
	}
	for _, section := range message.Sections {
		if section.Value != nil {
			parts = append(parts, *section.Value)
		}
	}
	return strings.Join(parts, "\n\n")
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
		var m SystemMessage
		err := json.Unmarshal(raw, &m)
		return m, err
	case "user":
		var m UserMessage
		err := json.Unmarshal(raw, &m)
		return m, err
	case "assistant":
		var m AssistantMessage
		err := json.Unmarshal(raw, &m)
		return m, err
	case "toolResult":
		var m ToolResultMessage
		err := json.Unmarshal(raw, &m)
		return m, err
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
		var b TextContent
		err := json.Unmarshal(raw, &b)
		return b, err
	case "image":
		var b ImageContent
		err := json.Unmarshal(raw, &b)
		return b, err
	case "thinking":
		var b ThinkingContent
		err := json.Unmarshal(raw, &b)
		return b, err
	case "toolCall":
		var b ToolCall
		err := json.Unmarshal(raw, &b)
		return b, err
	default:
		return nil, fmt.Errorf("unknown content type %q", tag.Type)
	}
}
func decodeBlocks[B ContentBlock](raw []byte) ([]B, error) {
	var values []jsontext.Value
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	if values == nil {
		return nil, nil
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
		var text SystemText
		err := json.Unmarshal(w.Content, &text)
		m.Content = text
		return err
	}
	blocks, err := decodeBlocks[TextContent](w.Content)
	m.Content = SystemTextBlocks(blocks)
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
	blocks, err := decodeBlocks[AssistantContentBlock](w.Content)
	m.Content = blocks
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
	blocks, err := decodeBlocks[ToolResultMessageContent](w.Content)
	m.Content = blocks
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
