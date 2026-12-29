package ai

import (
	"cmp"
	"encoding/json/v2"
	"fmt"
	"io"
	"uuid"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

type googleChunk struct {
	ResponseID string `json:"responseId"`
	Error      *struct {
		Message string `json:"message"`
	} `json:"error"`
	PromptFeedback struct {
		BlockReason string `json:"blockReason"`
		Message     string `json:"blockReasonMessage"`
	} `json:"promptFeedback"`
	Usage      *dto.GeminiUsageMetadata `json:"usageMetadata"`
	Candidates []struct {
		FinishReason string `json:"finishReason"`
		Content      struct {
			Parts []struct {
				Text      *string           `json:"text"`
				Thought   bool              `json:"thought"`
				Signature string            `json:"thoughtSignature"`
				Call      *dto.FunctionCall `json:"functionCall"`
			} `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
}

func readGoogle(r io.Reader, w *streamWriter, observe func(JSONObject) error) error {
	m := w.message
	index := -1
	var thinking bool
	end := func() {
		if index < 0 {
			return
		}
		if thinking {
			w.emit(EventThinkingEnd, index, "")
		} else {
			w.emit(EventTextEnd, index, "")
		}
		index = -1
	}
	ids := map[string]bool{}
	for raw, err := range streamSSE(r) {
		if err != nil {
			return err
		}
		var chunk googleChunk
		if err := json.Unmarshal(raw, &chunk); err != nil {
			return fmt.Errorf("invalid Google stream event: %w", err)
		}
		if observe != nil {
			var event JSONObject
			if err := json.Unmarshal(raw, &event); err != nil {
				return err
			}
			if err := observe(event); err != nil {
				return err
			}
		}
		if chunk.Error != nil {
			return fmt.Errorf("provider stream error: %s", chunk.Error.Message)
		}
		if f := chunk.PromptFeedback; f.BlockReason != "" {
			return fmt.Errorf("provider prompt blocked: %s %s", f.BlockReason, f.Message)
		}
		m.ResponseID = cmp.Or(m.ResponseID, chunk.ResponseID)
		if u := chunk.Usage; u != nil {
			m.Usage = Usage{Input: u.PromptTokenCount - u.CachedContentTokenCount, Output: u.CandidatesTokenCount + u.ThoughtsTokenCount, CacheRead: u.CachedContentTokenCount, Reasoning: new(u.ThoughtsTokenCount), TotalTokens: u.TotalTokenCount}
		}
		if len(chunk.Candidates) == 0 {
			continue
		}
		c := chunk.Candidates[0]
		for _, p := range c.Content.Parts {
			if p.Text != nil {
				if index < 0 || thinking != p.Thought {
					end()
					thinking = p.Thought
					if thinking {
						index = w.append(ThinkingContent{})
					} else {
						index = w.append(TextContent{})
					}
				}
				if thinking {
					if b, ok := w.block(index).(ThinkingContent); ok && p.Signature != "" {
						b.ThinkingSignature = p.Signature
						m.Content[index] = b
					}
					if err := w.thinking(index, *p.Text); err != nil {
						return err
					}
				} else {
					if b, ok := w.block(index).(TextContent); ok && p.Signature != "" {
						b.TextSignature = p.Signature
						m.Content[index] = b
					}
					if err := w.text(index, *p.Text); err != nil {
						return err
					}
				}
			}
			if call := p.Call; call != nil {
				end()
				id := call.ID
				if id == "" || ids[id] {
					id = uuid.NewV4().String()
				}
				ids[id] = true
				args, ok := call.Arguments.(JSONObject)
				if call.Arguments == nil {
					args = JSONObject{}
				} else if !ok {
					return fmt.Errorf("invalid Google function arguments")
				}
				if call.FunctionName == "" || len(call.PartialArgs) > 0 || call.WillContinue != nil && *call.WillContinue {
					return fmt.Errorf("incomplete Google function call")
				}
				delta, err := json.Marshal(args, json.Deterministic(true))
				if err != nil {
					return fmt.Errorf("encode Google function arguments: %w", err)
				}
				pos := w.append(ToolCall{ID: id, Name: call.FunctionName, Arguments: args, ThoughtSignature: p.Signature})
				w.emit(EventToolCallDelta, pos, string(delta))
				w.emit(EventToolCallEnd, pos, "")
			}
		}
		if c.FinishReason != "" {
			m.RawStopReason = c.FinishReason
		}
	}
	end()
	switch m.RawStopReason {
	case "STOP":
		w.finish(StopReasonStop)
	case "MAX_TOKENS", "CONTINUATION":
		w.finish(StopReasonLength)
	case "": // consumeProvider rejects a stream without a terminal event.
	default:
		return fmt.Errorf("provider stopped with: %s", m.RawStopReason)
	}
	return nil
}
