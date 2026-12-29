package ai

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strings"
)

type JSONObject = map[string]any
type Message interface{ MessageRole() string }
type ContentBlock interface{ ContentType() string }
type AssistantContentBlock interface {
	ContentBlock
	assistantBlock()
}
type UserContentBlock interface {
	ContentBlock
	userBlock()
}
type ToolResultMessageContent = UserContentBlock

type TextContent struct {
	Text          string `json:"text"`
	TextSignature string `json:"textSignature,omitempty"`
}
type ThinkingContent struct {
	Thinking          string `json:"thinking"`
	ThinkingSignature string `json:"thinkingSignature,omitempty"`
	Redacted          bool   `json:"redacted,omitzero"`
}
type ImageContent struct {
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}
type ToolCall struct {
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	Arguments        JSONObject `json:"arguments"`
	ThoughtSignature string     `json:"thoughtSignature,omitempty"`
	Namespace        string     `json:"namespace,omitempty"`
	ArgumentsError   string     `json:"argumentsError,omitempty"`
}

func (TextContent) assistantBlock()     {}
func (ThinkingContent) assistantBlock() {}
func (ToolCall) assistantBlock()        {}
func (TextContent) userBlock()          {}
func (ImageContent) userBlock()         {}

type UserContent interface{ userContent() }
type UserText string
type UserContentBlocks []UserContentBlock

func (UserText) userContent()          {}
func (UserContentBlocks) userContent() {}

type Section struct {
	Name  string
	Value *string
}
type OrderedSections []Section

func (sections OrderedSections) MarshalJSONTo(enc *jsontext.Encoder) error {
	if err := enc.WriteToken(jsontext.BeginObject); err != nil {
		return err
	}
	for _, section := range sections {
		if err := enc.WriteToken(jsontext.String(section.Name)); err != nil {
			return err
		}
		if err := json.MarshalEncode(enc, section.Value); err != nil {
			return err
		}
	}
	return enc.WriteToken(jsontext.EndObject)
}

func (sections *OrderedSections) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if token, err := dec.ReadToken(); err != nil || token.Kind() != '{' {
		return fmt.Errorf("invalid sections object")
	}
	out := OrderedSections{}
	for dec.PeekKind() != '}' {
		name, err := dec.ReadToken()
		if err != nil {
			return err
		}
		key := name.String()
		var value *string
		if err := json.UnmarshalDecode(dec, &value); err != nil {
			return err
		}
		out = append(out, Section{Name: key, Value: value})
	}
	_, err := dec.ReadToken()
	if err == nil {
		*sections = out
	}
	return err
}

// ConstrainedSampling describes an optional per-tool sampling policy.
type ConstrainedSampling struct {
	Type     string            `json:"type"`
	Strict   string            `json:"strict,omitempty"`
	Variants map[string]string `json:"variants,omitempty"`
}

// Pi also accepts false to disable constraints.
func (c *ConstrainedSampling) UnmarshalJSON(raw []byte) error {
	if string(raw) == "false" {
		*c = ConstrainedSampling{}
		return nil
	}
	type wire ConstrainedSampling
	return json.Unmarshal(raw, (*wire)(c))
}

type ToolSchema struct {
	ConstrainedSampling ConstrainedSampling `json:"constrainedSampling,omitzero"`
	Name                string              `json:"name"`
	Description         string              `json:"description"`
	Parameters          JSONObject          `json:"parameters"`
}
type ToolReference struct {
	Name string `json:"name"`
}
type Context struct {
	SystemPrompt string       `json:"systemPrompt,omitempty"`
	Messages     []Message    `json:"messages"`
	Tools        []ToolSchema `json:"tools,omitempty"`
}
type SystemMessage struct {
	Content      string          `json:"content"`
	Sections     OrderedSections `json:"sections,omitempty"`
	ToolsAdded   []ToolSchema    `json:"toolsAdded,omitempty"`
	ToolsRemoved []ToolReference `json:"toolsRemoved,omitempty"`
	Timestamp    int64           `json:"timestamp"`
}
type UserMessage struct {
	Content   UserContent `json:"content"`
	Timestamp int64       `json:"timestamp"`
}
type UsageCost struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`
	Total      float64 `json:"total"`
}
type Usage struct {
	Cost         UsageCost `json:"cost,omitzero"`
	ImageOutput  int       `json:"imageOutput,omitzero"`
	Input        int       `json:"input"`
	Output       int       `json:"output"`
	CacheRead    int       `json:"cacheRead"`
	CacheWrite   int       `json:"cacheWrite"`
	CacheWrite1h int       `json:"cacheWrite1h,omitzero"`
	Reasoning    *int      `json:"reasoning,omitempty"`
	TotalTokens  int       `json:"totalTokens"`
}
type StopReason string

const (
	StopReasonPending StopReason = "pending"
	StopReasonStop    StopReason = "stop"
	StopReasonLength  StopReason = "length"
	StopReasonToolUse StopReason = "toolUse"
	StopReasonError   StopReason = "error"
	StopReasonAborted StopReason = "aborted"
)

type AssistantMessage struct {
	Content         []AssistantContentBlock `json:"content"`
	API             API                     `json:"api"`
	Provider        string                  `json:"provider"`
	Model           string                  `json:"model"`
	ResponseModel   string                  `json:"responseModel,omitempty"`
	ResponseID      string                  `json:"responseId,omitempty"`
	ThinkingLevel   ModelThinkingLevel      `json:"thinkingLevel,omitempty"`
	Diagnostics     []JSONObject            `json:"diagnostics,omitempty"`
	Usage           Usage                   `json:"usage"`
	StopReason      StopReason              `json:"stopReason"`
	ErrorMessage    string                  `json:"errorMessage,omitempty"`
	RawStopReason   string                  `json:"rawStopReason,omitempty"`
	Timestamp       int64                   `json:"timestamp"`
	DurationMs      *int64                  `json:"durationMs,omitempty"`
	FailureResponse *ProviderResponse       `json:"-"`
}

// Reasoning and signatures belong to the exact account, protocol and model that produced them.
func (v *AssistantMessage) fromModel(model *Model) bool {
	return v.Provider != "" && v.Provider == model.ProviderID() && v.API == model.ProviderMeta.API && v.Model == model.ID
}

type ToolResultMessage struct {
	ToolCallID string                     `json:"toolCallId"`
	ToolName   string                     `json:"toolName"`
	Content    []ToolResultMessageContent `json:"content"`
	Details    any                        `json:"details,omitempty"`
	Usage      *Usage                     `json:"usage,omitempty"`
	IsError    bool                       `json:"isError"`
	Timestamp  int64                      `json:"timestamp"`
	DurationMs *int64                     `json:"durationMs,omitempty"`
}

func ContentText[B ContentBlock](blocks []B, separator ...string) string {
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if text, ok := any(block).(TextContent); ok {
			parts = append(parts, text.Text)
		}
	}
	sep := "\n"
	if len(separator) > 0 {
		sep = separator[0]
	}
	return strings.Join(parts, sep)
}

func marshalTagged(key, tag string, value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) < 2 || raw[0] != '{' {
		return raw, err
	}
	prefix := fmt.Sprintf("{%q:%q", key, tag)
	if len(raw) == 2 {
		return []byte(prefix + "}"), nil
	}
	return append([]byte(prefix+","), raw[1:]...), nil
}

func (TextContent) ContentType() string { return "text" }
func (v TextContent) MarshalJSON() ([]byte, error) {
	type wire TextContent
	return marshalTagged("type", "text", wire(v))
}
func (ThinkingContent) ContentType() string { return "thinking" }
func (v ThinkingContent) MarshalJSON() ([]byte, error) {
	type wire ThinkingContent
	return marshalTagged("type", "thinking", wire(v))
}
func (ToolCall) ContentType() string { return "toolCall" }
func (v ToolCall) MarshalJSON() ([]byte, error) {
	type wire ToolCall
	return marshalTagged("type", "toolCall", wire(v))
}
func (ImageContent) ContentType() string { return "image" }
func (v ImageContent) MarshalJSON() ([]byte, error) {
	type wire ImageContent
	return marshalTagged("type", "image", wire(v))
}
func (AssistantMessage) MessageRole() string { return "assistant" }
func (v AssistantMessage) MarshalJSON() ([]byte, error) {
	type wire AssistantMessage
	return marshalTagged("role", "assistant", wire(v))
}
func (UserMessage) MessageRole() string { return "user" }
func (v UserMessage) MarshalJSON() ([]byte, error) {
	type wire UserMessage
	return marshalTagged("role", "user", wire(v))
}
func (SystemMessage) MessageRole() string { return "system" }
func (v SystemMessage) MarshalJSON() ([]byte, error) {
	type wire SystemMessage
	return marshalTagged("role", "system", wire(v))
}
func (ToolResultMessage) MessageRole() string { return "toolResult" }
func (v ToolResultMessage) MarshalJSON() ([]byte, error) {
	type wire ToolResultMessage
	return marshalTagged("role", "toolResult", wire(v))
}
