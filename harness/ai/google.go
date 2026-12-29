package ai

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const googleBaseURL = "https://generativelanguage.googleapis.com/v1beta"

// Only switch known Pi 1.12 gateway models. Other IDs keep their existing routes.
func openCodeGoogleModel(directory, id string) bool {
	switch directory {
	case "opencode-go":
		return id == "gemini-4-argon"
	case "opencode":
		switch id {
		case "gemini-3.5-flash", "gemini-3.5-flash-lite", "gemini-3.6-flash", "gemini-3.7-flash", "gemini-3.8-flash",
			"gemini-4-argon", "gemini-4-carbon", "gemini-4-hydrogen", "gemini-4-neon", "gemini-helium":
			return true
		}
	}
	return false
}

func GoogleGenerativeAIAPI() ModelsStreamFunction { return streamGoogle }

func streamGoogle(ctx context.Context, m *Model, t TranscriptContext, o StreamOptions) (*AssistantMessageEventStream, error) {
	if o.APIKey == "" {
		return nil, fmt.Errorf("missing API key for %s", m.ProviderID())
	}
	base, err := resolveEndpointBaseURL(m, o, googleBaseURL, "google")
	if err != nil {
		return nil, err
	}
	id := strings.TrimPrefix(m.ID, "models/")
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\?#%:") {
		return nil, fmt.Errorf("invalid Google model ID")
	}
	base = strings.TrimRight(base, "/")
	endpoint := base + "/models/" + id + ":streamGenerateContent?alt=sse"
	headers := map[string]string{"x-goog-api-key": o.APIKey}
	config, err := googleGenerationConfig(m, t, o)
	if err != nil {
		return nil, err
	}
	payload := JSONObject{"contents": googleContents(m, t)}
	if o.nativeGoogle || len(config) > 0 {
		payload["generationConfig"] = config
	}
	if system := GetCurrentSystemMessage(t.messages); system != nil {
		if text := GetSystemMessageText(*system); text != "" {
			payload["systemInstruction"] = googleContent{"user", []JSONObject{{"text": text}}}
		}
		if len(system.ToolsAdded) > 0 {
			if err := googleTools(payload, system.ToolsAdded, m, o.ToolChoice); err != nil {
				return nil, err
			}
		}
	}
	if o.OnPayload != nil {
		if err := o.OnPayload(ctx, payload, m); err != nil {
			return nil, err
		}
	}
	req, err := providerRequest(ctx, m, o, endpoint, "text/event-stream", payload, headers)
	if err != nil {
		return nil, err
	}
	var observe func(JSONObject) error
	if o.OnProviderStreamEvent != nil {
		observe = func(event JSONObject) error { return o.OnProviderStreamEvent(ctx, event, m) }
	}
	return consumeProvider(ctx, m, o, req, func(r io.Reader, w *streamWriter) error {
		return readGoogle(r, w, observe)
	}), nil
}

func googleGenerationConfig(m *Model, t TranscriptContext, o StreamOptions) (JSONObject, error) {
	config := JSONObject{}
	if o.Temperature != nil {
		config["temperature"] = *o.Temperature
	}
	tokens := o.MaxTokens
	if !o.nativeGoogle {
		tokens = simpleOutputLimit(m, t, o)
	}
	if tokens > 0 || o.MaxTokensSet {
		config["maxOutputTokens"] = tokens
	}
	if !m.ProviderMeta.Reasoning {
		return config, nil
	}
	if o.nativeGoogle {
		native := o.nativeThinking
		if native == nil {
			return config, nil
		}
		if native.Enabled {
			thinking := JSONObject{"includeThoughts": true}
			if native.Level != "" {
				switch native.Level {
				case "THINKING_LEVEL_UNSPECIFIED", "MINIMAL", "LOW", "MEDIUM", "HIGH", "XHIGH":
				default:
					return nil, fmt.Errorf("unsupported Google thinking level %q", native.Level)
				}
				thinking["thinkingLevel"] = native.Level
			} else if native.BudgetTokens != nil {
				thinking["thinkingBudget"] = *native.BudgetTokens
			}
			config["thinkingConfig"] = thinking
			return config, nil
		}
		o.Thinking = ""
	}
	thinking, err := googleThinking(m, o.Thinking, o.ThinkingBudgets)
	if err != nil {
		return nil, err
	}
	config["thinkingConfig"] = thinking
	return config, nil
}

func googleThinking(m *Model, requested ThinkingLevel, budgets map[ThinkingLevel]int) (JSONObject, error) {
	level := clampReasoningLevel(m, requested)
	budget := !m.googleLevels()
	enabled := requested != "" && requested != "off" && level != ThinkingOff
	if level == ThinkingOff || budget && !enabled {
		return JSONObject{"thinkingBudget": 0}, nil
	}
	name, _ := resolveMappedThinking(m, ThinkingLevel(level))
	name = strings.ToLower(name)
	if !slices.Contains([]string{"minimal", "low", "medium", "high", "xhigh"}, name) {
		return nil, fmt.Errorf("unsupported Google thinking level %q", name)
	}
	config := JSONObject{}
	if enabled {
		config["includeThoughts"] = true
	}
	if !budget {
		config["thinkingLevel"] = strings.ToUpper(name)
		return config, nil
	}
	if name == "xhigh" {
		name = "high"
	}
	if custom, ok := budgets[ThinkingLevel(name)]; ok {
		config["thinkingBudget"] = custom
		return config, nil
	}
	tokens := -1
	if strings.Contains(m.ID, "2.5-pro") || strings.Contains(m.ID, "2.5-flash") {
		tokens = map[string]int{"minimal": 128, "low": 2048, "medium": 8192, "high": 24576}[name]
		if name == "minimal" && strings.Contains(m.ID, "flash-lite") {
			tokens = 512
		}
		if tokens == 24576 && strings.Contains(m.ID, "2.5-pro") {
			tokens = 32768
		}
	}
	config["thinkingBudget"] = tokens
	return config, nil
}

type googleContent struct {
	Role  string       `json:"role"`
	Parts []JSONObject `json:"parts"`
}

var googleSignature = regexp.MustCompile(`^[A-Za-z0-9+/_-]+={0,2}$`)
var googleInvalidID = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func googleContents(m *Model, t TranscriptContext) []googleContent {
	var contents []googleContent
	var pending []ToolCall
	ids := map[string]string{}
	withID := m.googleToolIDs()
	major := geminiMajor(m.ID)
	legacyImages := major >= 0 && major < 3
	images := m.Capabilities.SupportsImages || slices.Contains(m.Input, ModelInputImage)
	result := func(msg ToolResultMessage) {
		var id string
		if withID {
			id = cmp.Or(ids[msg.ToolCallID], msg.ToolCallID)
		}
		contents = appendGoogleResult(contents, msg, id, images, legacyImages)
	}
	closeCalls := func() {
		for _, call := range pending {
			result(ToolResultMessage{ToolCallID: call.ID, ToolName: call.Name, IsError: true, Content: []UserContentBlock{TextContent{Text: "No result provided"}}})
		}
		pending = nil
	}
	for _, msg := range t.messages {
		var parts []JSONObject
		role := "user"
		switch msg := msg.(type) {
		case UserMessage:
			closeCalls()
			switch content := msg.Content.(type) {
			case UserText:
				parts = append(parts, JSONObject{"text": string(content)})
			case UserContentBlocks:
				for _, item := range content {
					switch b := item.(type) {
					case TextContent:
						parts = append(parts, JSONObject{"text": b.Text})
					case ImageContent:
						if images {
							parts = append(parts, JSONObject{"inlineData": JSONObject{"mimeType": b.MimeType, "data": b.Data}})
						} else {
							parts = append(parts, JSONObject{"text": "(image omitted: model does not support images)"})
						}
					}
				}
			}
		case AssistantMessage:
			closeCalls()
			if msg.StopReason == StopReasonError || msg.StopReason == StopReasonAborted {
				continue
			}
			role = "model"
			same := msg.fromModel(m)
			for _, item := range msg.Content {
				part := JSONObject{}
				var signature string
				switch b := item.(type) {
				case TextContent:
					part["text"], signature = b.Text, b.TextSignature
				case ThinkingContent:
					if !same {
						continue
					}
					part["thought"], part["text"], signature = true, b.Thinking, b.ThinkingSignature
				case ToolCall:
					pending = append(pending, b)
					call := JSONObject{"name": b.Name, "args": b.Arguments}
					if withID {
						id := b.ID
						if !same {
							id = googleInvalidID.ReplaceAllString(id, "_")
							id = id[:min(len(id), 64)]
						}
						ids[b.ID] = id
						call["id"] = id
					}
					part["functionCall"], signature = call, b.ThoughtSignature
				}
				if same && len(signature)%4 == 0 && googleSignature.MatchString(signature) {
					part["thoughtSignature"] = signature
				} else if text, ok := part["text"].(string); ok && strings.TrimSpace(text) == "" {
					continue
				}
				parts = append(parts, part)
			}
		case ToolResultMessage:
			pending = slices.DeleteFunc(pending, func(c ToolCall) bool { return c.ID == msg.ToolCallID })
			result(msg)
		}
		if len(parts) > 0 {
			contents = append(contents, googleContent{role, parts})
		}
	}
	closeCalls()
	return contents
}

func appendGoogleResult(contents []googleContent, msg ToolResultMessage, id string, images, legacy bool) []googleContent {
	var texts []string
	var pictures []JSONObject
	for _, part := range msg.Content {
		switch b := part.(type) {
		case TextContent:
			texts = append(texts, b.Text)
		case ImageContent:
			if images {
				pictures = append(pictures, JSONObject{"inlineData": JSONObject{"mimeType": b.MimeType, "data": b.Data}})
			} else {
				texts = append(texts, "(tool image omitted: model does not support images)")
			}
		}
	}
	text := strings.Join(texts, "\n")
	if strings.TrimSpace(text) == "" {
		text = ""
		if len(pictures) > 0 {
			text = "(see attached image)"
		}
	}
	key := "output"
	if msg.IsError {
		key = "error"
	}
	response := JSONObject{"name": msg.ToolName, "response": JSONObject{key: text}}
	if id != "" {
		response["id"] = id
	}
	separate := len(pictures) > 0 && legacy
	if len(pictures) > 0 && !separate {
		response["parts"] = pictures
	}
	part := JSONObject{"functionResponse": response}
	if n := len(contents); n > 0 && contents[n-1].Parts[0]["functionResponse"] != nil {
		contents[n-1].Parts = append(contents[n-1].Parts, part)
	} else {
		contents = append(contents, googleContent{"user", []JSONObject{part}})
	}
	if separate {
		contents = append(contents, googleContent{"user", append([]JSONObject{{"text": "Tool result image:"}}, pictures...)})
	}
	return contents
}

// GoogleCompat overrides the ID heuristics for custom or unversioned models.
type GoogleCompat struct {
	catalogLevels      bool
	ThinkingConfig     string // "level" or "budget"
	SupportsStrictMode *bool
	RequiresToolCallID *bool
}

var geminiVersion = regexp.MustCompile(`(?i)gemini(?:-live)?-([0-9]+)`)
var googleNamedLevels = regexp.MustCompile(`gemini-3(?:\.[0-9]+)?-(?:pro|flash)|gemma-?4`)

func geminiMajor(id string) int {
	match := geminiVersion.FindStringSubmatch(id)
	if match == nil {
		return -1
	}
	major, _ := strconv.Atoi(match[1])
	return major
}

func (m *Model) googleLevels() bool {
	if format := m.Capabilities.Google.ThinkingConfig; format != "" {
		return format == "level"
	}
	id := strings.ToLower(m.ID)
	return m.Capabilities.Google.catalogLevels || geminiMajor(id) >= 4 || googleNamedLevels.MatchString(id) || id == "gemini-flash-latest" || id == "gemini-flash-lite-latest"
}

func (m *Model) googleModernGemini() bool {
	return geminiMajor(m.ID) >= 3 || m.Capabilities.Google.catalogLevels && strings.Contains(strings.ToLower(m.ID), "gemini")
}

func (m *Model) googleToolIDs() bool {
	if ids := m.Capabilities.Google.RequiresToolCallID; ids != nil {
		return *ids
	}
	return strings.HasPrefix(m.ID, "claude-") || strings.HasPrefix(m.ID, "gpt-oss-") || m.googleModernGemini()
}

// GoogleThinking uses native wire levels. A supplied level takes precedence over a budget.
type GoogleThinking struct {
	Enabled      bool
	Level        string
	BudgetTokens *int
}

type GoogleOptions struct {
	StreamOptions
	Thinking *GoogleThinking
}

// StreamGoogle leaves omitted thinking and output limits to Google. StreamSimple
// instead derives them from the model and the requested reasoning level.
func (m *Models) StreamGoogle(ctx context.Context, model *Model, request Context, opts GoogleOptions) *AssistantMessageEventStream {
	if model == nil || model.ProviderMeta.API != APIGoogleGenerativeAI {
		return failedStream(ctx, model, fmt.Errorf("expected a Google model"))
	}
	o := opts.StreamOptions
	o.nativeGoogle = true
	o.nativeThinking = opts.Thinking
	return m.StreamSimple(ctx, model, request, o)
}
