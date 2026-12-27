package ai

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/smithy-go/eventstream"
)

func BedrockConverseStreamAPI() *ProviderStreams {
	return &ProviderStreams{Stream: streamBedrock, StreamSimple: streamBedrock}
}

func streamBedrock(ctx context.Context, model *Model, t TranscriptContext, o StreamOptions) (*AssistantMessageEventStream, error) {
	payload := JSONObject{}
	var messages, tools []any
	if system := GetCurrentSystemMessage(t.messages); system != nil {
		if text := GetSystemMessageText(*system); text != "" {
			payload["system"] = []any{JSONObject{"text": text}}
		}
		for _, tool := range system.ToolsAdded {
			tools = append(tools, JSONObject{"toolSpec": JSONObject{"name": tool.Name, "description": tool.Description, "inputSchema": JSONObject{"json": tool.Parameters}}})
		}
	}
	if len(tools) > 0 {
		payload["toolConfig"] = JSONObject{"tools": tools}
	}
	config := JSONObject{}
	if o.MaxTokens > 0 {
		config["maxTokens"] = o.MaxTokens
	}
	if o.TemperatureSet {
		config["temperature"] = o.Temperature
	}
	maxTokens := cmp.Or(o.MaxTokens, model.Capabilities.MaxOutputTokens, 4096)
	if model.ProviderMeta.Reasoning {
		lowerID := strings.ToLower(model.ID)
		isClaude := strings.Contains(lowerID, "claude")
		isGPT := strings.Contains(lowerID, "gpt-")
		switch {
		case !isClaude && !isGPT:
			// Other model families (e.g. Kimi K3, GLM, Nova, Grok): only forward a flat
			// reasoning_effort when explicitly defined in ThinkingLevelMap (including "off").
			level := ModelThinkingLevel(o.Thinking)
			if level == "" {
				level = ThinkingOff
			}
			if mapped, defined := model.ThinkingLevelMap[level]; defined && mapped != nil && *mapped != "" {
				payload["additionalModelRequestFields"] = JSONObject{
					"reasoning_effort": *mapped,
				}
			}
		case o.Thinking == "" || o.Thinking == ThinkingLevel(ThinkingOff):
			// Claude and OpenAI GPT / GPT-OSS omit additionalModelRequestFields when thinking is off/unset.
		case isClaude:
			if mapped, ok := resolveMappedThinking(model, o.Thinking); ok {
				budget, adjustedMax := anthropicThinkingBudget(ThinkingLevel(mapped), maxTokens)
				if budget > 0 {
					if o.MaxTokens > 0 || adjustedMax != maxTokens {
						config["maxTokens"] = adjustedMax
					}
					payload["additionalModelRequestFields"] = JSONObject{
						"thinking": JSONObject{"type": "enabled", "budget_tokens": budget},
					}
				}
			}
		case strings.Contains(lowerID, "gpt-oss"):
			if effort := bedrockGPTOssEffort(o.Thinking); effort != "" {
				payload["additionalModelRequestFields"] = JSONObject{
					"reasoning_effort": effort,
				}
			}
		default:
			// OpenAI GPT models (GPT-5.x, GPT-6): prefer explicit ThinkingLevelMap entry,
			// otherwise convert via bedrockOpenAIEffort (e.g. minimal -> low).
			var effort string
			if mapped, defined := model.ThinkingLevelMap[ModelThinkingLevel(o.Thinking)]; defined {
				if mapped != nil {
					effort = *mapped
				}
			} else {
				effort = bedrockOpenAIEffort(o.Thinking)
			}
			if effort != "" {
				payload["additionalModelRequestFields"] = JSONObject{
					"reasoning": JSONObject{"effort": effort},
				}
			}
		}
	}
	if len(config) > 0 {
		payload["inferenceConfig"] = config
	}
	for _, message := range t.messages {
		switch message := message.(type) {
		case UserMessage:
			var content []any
			switch user := message.Content.(type) {
			case UserText:
				content = []any{JSONObject{"text": string(user)}}
			case UserContentBlocks:
				content = bedrockUserBlocks(user)
			}
			messages = appendBedrock(messages, "user", content)
		case AssistantMessage:
			var content []any
			for _, item := range message.Content {
				switch item := item.(type) {
				case TextContent:
					content = append(content, JSONObject{"text": item.Text})
				case ToolCall:
					content = append(content, JSONObject{"toolUse": JSONObject{"toolUseId": item.ID, "name": item.Name, "input": item.Arguments}})
				}
			}
			messages = appendBedrock(messages, "assistant", content)
		case ToolResultMessage:
			status := "success"
			if message.IsError {
				status = "error"
			}
			messages = appendBedrock(messages, "user", []any{JSONObject{"toolResult": JSONObject{"toolUseId": message.ToolCallID, "content": bedrockUserBlocks(message.Content), "status": status}}})
		}
	}
	payload["messages"] = messages
	defaultRegion := "us-east-1"
	if strings.HasPrefix(model.ID, "eu.") {
		defaultRegion = "eu-central-1"
	}
	region := cmp.Or(o.Region, o.Env["AWS_REGION"], o.Env["AWS_DEFAULT_REGION"], defaultRegion)
	base := "https://bedrock-runtime." + region + ".amazonaws.com"
	if strings.TrimSpace(model.ProviderMeta.BaseURL) != "" {
		var err error
		base, err = resolveEndpointBaseURL(model, o, "", "")
		if err != nil {
			return nil, err
		}
	}
	endpoint, err := url.JoinPath(base, "model", url.PathEscape(model.ID), "converse-stream")
	if err != nil {
		return nil, err
	}
	headers := map[string]string{}
	bearer := cmp.Or(o.BearerToken, o.APIKey, o.Env["AWS_BEARER_TOKEN_BEDROCK"])
	if bearer != "" && bearer != "none" {
		headers["Authorization"] = "Bearer " + bearer
	}
	request, err := providerRequest(ctx, model, o, endpoint, "application/vnd.amazon.eventstream", payload, headers)
	if err != nil {
		return nil, err
	}
	if request.Header.Get("Authorization") == "" {
		cred := aws.Credentials{AccessKeyID: o.Env["AWS_ACCESS_KEY_ID"], SecretAccessKey: o.Env["AWS_SECRET_ACCESS_KEY"], SessionToken: o.Env["AWS_SESSION_TOKEN"]}
		if cred.AccessKeyID == "" || cred.SecretAccessKey == "" {
			return nil, fmt.Errorf("bedrock credentials are unavailable")
		}
		raw, err := io.ReadAll(request.Body)
		if err != nil {
			return nil, err
		}
		request.Body = io.NopCloser(bytes.NewReader(raw))
		sum := sha256.Sum256(raw)
		if err := v4.NewSigner().SignHTTP(ctx, cred, request, hex.EncodeToString(sum[:]), "bedrock", region, time.Now()); err != nil {
			return nil, err
		}
	}
	return consumeProvider(ctx, model, o, request, func(reader io.Reader, w *streamWriter) error {
		return readBedrock(ctx, model, o, reader, w)
	}), nil
}

func bedrockOpenAIEffort(level ThinkingLevel) string {
	switch level {
	case ThinkingLevelMinimal, ThinkingLevelLow:
		return "low"
	case ThinkingLevelMedium:
		return "medium"
	case ThinkingLevelHigh:
		return "high"
	case ThinkingLevelXHigh:
		return "xhigh"
	case ThinkingLevelMax:
		return "max"
	default:
		return ""
	}
}

func bedrockGPTOssEffort(level ThinkingLevel) string {
	switch level {
	case ThinkingLevelMinimal, ThinkingLevelLow:
		return "low"
	case ThinkingLevelMedium:
		return "medium"
	case ThinkingLevelHigh, ThinkingLevelXHigh, ThinkingLevelMax:
		return "high"
	default:
		return ""
	}
}

func bedrockUserBlocks(content []UserContentBlock) []any {
	var blocks []any
	for _, item := range content {
		switch item := item.(type) {
		case TextContent:
			if item.Text != "" {
				blocks = append(blocks, JSONObject{"text": item.Text})
			}
		case ImageContent:
			blocks = append(blocks, JSONObject{"image": JSONObject{"format": strings.TrimPrefix(item.MimeType, "image/"), "source": JSONObject{"bytes": item.Data}}})
		}
	}
	return blocks
}

func readBedrock(ctx context.Context, model *Model, o StreamOptions, reader io.Reader, w *streamWriter) error {
	decoder := eventstream.NewDecoder()
	type block struct {
		index int
		args  string
		tool  bool
	}
	blocks := make(map[int]block)
	for {
		event, err := decoder.Decode(reader, nil)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		var payload struct {
			ContentBlockIndex int `json:"contentBlockIndex"`
			Start             struct {
				ToolUse *struct {
					ToolUseID string `json:"toolUseId"`
					Name      string `json:"name"`
				} `json:"toolUse"`
			} `json:"start"`
			Delta struct {
				Text      *string `json:"text"`
				Reasoning *struct {
					Text      string `json:"text"`
					Signature string `json:"signature"`
				} `json:"reasoningContent"`
				ToolUse *struct {
					Input string `json:"input"`
				} `json:"toolUse"`
			} `json:"delta"`
			Stop  string `json:"stopReason"`
			Usage struct {
				Input      int `json:"inputTokens"`
				Output     int `json:"outputTokens"`
				Total      int `json:"totalTokens"`
				CacheRead  int `json:"cacheReadInputTokens"`
				CacheWrite int `json:"cacheWriteInputTokens"`
			} `json:"usage"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			return err
		}
		if o.OnProviderStreamEvent != nil {
			var value JSONObject
			if err := json.Unmarshal(event.Payload, &value); err != nil {
				return err
			}
			if err := o.OnProviderStreamEvent(ctx, value, model); err != nil {
				return err
			}
		}
		switch event.Headers.Get(":message-type") {
		case eventstream.StringValue("exception"), eventstream.StringValue("error"):
			return fmt.Errorf("%s", cmp.Or(payload.Message, "Bedrock stream failed"))
		}
		id := payload.ContentBlockIndex
		switch event.Headers.Get(":event-type") {
		case eventstream.StringValue("contentBlockStart"):
			if tool := payload.Start.ToolUse; tool != nil {
				blocks[id] = block{index: w.append(ToolCall{ID: tool.ToolUseID, Name: tool.Name}), tool: true}
			}
		case eventstream.StringValue("contentBlockDelta"):
			item, found := blocks[id]
			switch delta := payload.Delta; {
			case delta.Text != nil:
				if !found {
					item = block{index: w.append(TextContent{})}
					blocks[id] = item
				}
				if err := w.text(item.index, *delta.Text); err != nil {
					return err
				}
			case delta.Reasoning != nil:
				if !found {
					item = block{index: w.append(ThinkingContent{})}
					blocks[id] = item
				}
				if err := w.thinking(item.index, delta.Reasoning.Text); err != nil {
					return err
				}
				if block, ok := w.message.Content[item.index].(ThinkingContent); ok {
					block.ThinkingSignature += delta.Reasoning.Signature
					w.message.Content[item.index] = block
				}
			case delta.ToolUse != nil:
				if !found || !item.tool {
					return fmt.Errorf("bedrock sent arguments for unknown tool")
				}
				item.args += delta.ToolUse.Input
				blocks[id] = item
				w.emit(ToolCallDeltaEvent{ContentIndex: item.index, Delta: delta.ToolUse.Input, Partial: w.snapshot()})
			}
		case eventstream.StringValue("contentBlockStop"):
			if item, ok := blocks[id]; ok && item.tool {
				if err := w.args(item.index, item.args); err != nil {
					return err
				}
			}
		case eventstream.StringValue("messageStop"):
			w.message.RawStopReason = payload.Stop
			switch payload.Stop {
			case "max_tokens":
				w.finish(StopReasonLength)
			case "tool_use":
				w.finish(StopReasonToolUse)
			default:
				w.finish(StopReasonStop)
			}
		case eventstream.StringValue("metadata"):
			usage := payload.Usage
			w.message.Usage = Usage{Input: usage.Input, Output: usage.Output, TotalTokens: usage.Total, CacheRead: usage.CacheRead, CacheWrite: usage.CacheWrite}
		}
	}
}

func anthropicThinkingBudget(level ThinkingLevel, maxTokens int) (budget int, adjustedMax int) {
	switch level {
	case ThinkingLevelMinimal:
		budget = 1024
	case ThinkingLevelLow:
		budget = 4096
	case ThinkingLevelMedium:
		budget = 10000
	case ThinkingLevelHigh:
		budget = 24000
	case ThinkingLevelXHigh, ThinkingLevelMax:
		budget = 32000
	default:
		return 0, maxTokens
	}
	adjustedMax = maxTokens
	if adjustedMax <= budget {
		if adjustedMax > 2048 {
			budget = adjustedMax - 1024
		} else {
			adjustedMax = budget + 4096
		}
	}
	return budget, adjustedMax
}

func appendBedrock(messages []any, role string, content []any) []any {
	if len(content) == 0 {
		return messages
	}
	if len(messages) > 0 {
		if prior, ok := messages[len(messages)-1].(JSONObject); ok && prior["role"] == role {
			if existing, ok := prior["content"].([]any); ok {
				prior["content"] = append(existing, content...)
				return messages
			}
		}
	}
	return append(messages, JSONObject{"role": role, "content": content})
}
