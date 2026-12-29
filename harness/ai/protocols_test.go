package ai_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/smithy-go/eventstream"

	"github.com/vaayne/dex/harness/ai"
)

func TestUserAnthropicMessagesStreamingAndCancel(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "ant-key" {
			t.Errorf("request = %s, key = %q", r.URL.Path, r.Header.Get("x-api-key"))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []string{
			`{"type":"message_start","message":{"id":"msg_1","model":"claude-test","usage":{"input_tokens":12}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Checking..."}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_1","name":"lookup","input":{}}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"city\":"}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"Berlin\"}"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":7}}`,
			`{"type":"message_stop"}`,
		} {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
			w.(http.Flusher).Flush()
		}
	}))
	defer server.Close()

	models := ai.CreateModels()
	defer models.Close()
	models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
		ID: "anthropic-local", BaseURL: server.URL + "/v1", API: ai.AnthropicMessagesAPI(),
		Models: []*ai.Model{{ID: "claude-test", ProviderMeta: ai.ProviderMetadata{API: ai.APIAnthropicMessages}}},
	}))
	model := models.GetModel("anthropic-local", "claude-test")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	stream := models.StreamSimple(ctx, model, ai.Context{
		Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("weather")}},
	}, ai.StreamOptions{APIKey: "ant-key"})
	for range stream.Events(ctx) {
	}
	res, err := stream.ResultContext(ctx)
	if err != nil || res.StopReason != ai.StopReasonToolUse || len(res.Content) != 2 {
		t.Fatalf("anthropic result = %+v, %v", res, err)
	}
	if text, ok := res.Content[0].(ai.TextContent); !ok || text.Text != "Checking..." {
		t.Fatalf("anthropic text = %+v", res.Content[0])
	}
	if call, ok := res.Content[1].(ai.ToolCall); !ok || call.ID != "toolu_1" || call.Name != "lookup" || call.Arguments["city"] != "Berlin" {
		t.Fatalf("anthropic tool call = %+v", res.Content[1])
	}
	if res.Usage.Input != 12 || res.Usage.Output != 7 {
		t.Fatalf("anthropic usage = %+v", res.Usage)
	}
}

func TestUserOpenAIResponsesStreamingAndError(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer resp-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []string{
			`{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"Done: "}`,
			`{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"ok"}`,
			`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","call_id":"fc_1","name":"ping"}}`,
			`{"type":"response.function_call_arguments.delta","output_index":1,"delta":"{\"host\":"}`,
			`{"type":"response.function_call_arguments.delta","output_index":1,"delta":"\"local\"}"}`,
			`{"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","call_id":"fc_1","name":"ping","arguments":"{\"host\":\"local\"}"}}`,
			`{"type":"response.completed","response":{"id":"resp_1","model":"gpt-test","usage":{"input_tokens":5,"output_tokens":4,"total_tokens":9}}}`,
		} {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
			w.(http.Flusher).Flush()
		}
	}))
	defer server.Close()

	models := ai.CreateModels()
	defer models.Close()
	models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
		ID: "responses-local", BaseURL: server.URL + "/v1", API: ai.OpenAIResponsesAPI(),
		Models: []*ai.Model{{ID: "gpt-test", ProviderMeta: ai.ProviderMetadata{API: ai.APIOpenAIResponses}}},
	}))
	model := models.GetModel("responses-local", "gpt-test")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	stream := models.StreamSimple(ctx, model, ai.Context{
		Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("ping")}},
	}, ai.StreamOptions{APIKey: "resp-key"})
	for range stream.Events(ctx) {
	}
	res, err := stream.ResultContext(ctx)
	if err != nil || res.StopReason != ai.StopReasonToolUse || len(res.Content) != 2 {
		t.Fatalf("responses result = %+v, %v", res, err)
	}
	if text, ok := res.Content[0].(ai.TextContent); !ok || text.Text != "Done: ok" {
		t.Fatalf("responses text = %+v", res.Content[0])
	}
	if call, ok := res.Content[1].(ai.ToolCall); !ok || call.ID != "fc_1" || call.Name != "ping" || call.Arguments["host"] != "local" {
		t.Fatalf("responses tool call = %+v", res.Content[1])
	}
	if res.Usage.TotalTokens != 9 {
		t.Fatalf("responses usage = %+v", res.Usage)
	}

	// HTTP 401 produces a terminal error message.
	errStream := models.StreamSimple(ctx, model, ai.Context{}, ai.StreamOptions{APIKey: "wrong"})
	for range errStream.Events(ctx) {
	}
	errRes, err := errStream.ResultContext(ctx)
	if err != nil || errRes.StopReason != ai.StopReasonError {
		t.Fatalf("responses error result = %+v, %v", errRes, err)
	}
}

func TestUserBedrockConverseStreamingAndError(t *testing.T) {
	t.Parallel()
	writeFrame := func(w http.ResponseWriter, eventType string, payload string) {
		msg := eventstream.Message{
			Headers: eventstream.Headers{
				{Name: ":message-type", Value: eventstream.StringValue("event")},
				{Name: ":event-type", Value: eventstream.StringValue(eventType)},
			},
			Payload: []byte(payload),
		}
		if err := eventstream.NewEncoder().Encode(w, msg); err != nil {
			t.Errorf("encode bedrock frame: %v", err)
		}
		w.(http.Flusher).Flush()
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer br-token" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		writeFrame(w, "contentBlockDelta", `{"contentBlockIndex":0,"delta":{"text":"Bedrock says hi"}}`)
		writeFrame(w, "contentBlockStart", `{"contentBlockIndex":1,"start":{"toolUse":{"toolUseId":"br_1","name":"status"}}}`)
		writeFrame(w, "contentBlockDelta", `{"contentBlockIndex":1,"delta":{"toolUse":{"input":"{\"id\":"}}}`)
		writeFrame(w, "contentBlockDelta", `{"contentBlockIndex":1,"delta":{"toolUse":{"input":"42}"}}}`)
		writeFrame(w, "contentBlockStop", `{"contentBlockIndex":1}`)
		writeFrame(w, "messageStop", `{"stopReason":"tool_use"}`)
		writeFrame(w, "metadata", `{"usage":{"inputTokens":8,"outputTokens":6,"totalTokens":14}}`)
	}))
	defer server.Close()

	models := ai.CreateModels()
	defer models.Close()
	models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
		ID: "bedrock-local", BaseURL: server.URL, API: ai.BedrockConverseStreamAPI(),
		Models: []*ai.Model{{ID: "anthropic.claude-test", ProviderMeta: ai.ProviderMetadata{API: ai.APIBedrockConverseStream}}},
	}))
	model := models.GetModel("bedrock-local", "anthropic.claude-test")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	stream := models.StreamSimple(ctx, model, ai.Context{
		Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("status")}},
	}, ai.StreamOptions{BearerToken: "br-token"})
	var args string
	for event := range stream.Events(ctx) {
		if event.Type == ai.EventToolCallDelta {
			if event.ContentIndex != 1 {
				t.Fatalf("tool index %d", event.ContentIndex)
			}
			args += event.Delta
		}
	}
	if args != `{"id":42}` {
		t.Fatalf("argument fragments %q", args)
	}
	res, err := stream.ResultContext(ctx)
	if err != nil || res.StopReason != ai.StopReasonToolUse || len(res.Content) != 2 {
		t.Fatalf("bedrock result = %+v, %v", res, err)
	}
	if text, ok := res.Content[0].(ai.TextContent); !ok || text.Text != "Bedrock says hi" {
		t.Fatalf("bedrock text = %+v", res.Content[0])
	}
	if call, ok := res.Content[1].(ai.ToolCall); !ok || call.ID != "br_1" || call.Name != "status" || call.Arguments["id"] != float64(42) {
		t.Fatalf("bedrock tool call = %+v", res.Content[1])
	}
	if res.Usage.TotalTokens != 14 {
		t.Fatalf("bedrock usage = %+v", res.Usage)
	}

	errStream := models.StreamSimple(ctx, model, ai.Context{}, ai.StreamOptions{BearerToken: "bad"})
	for range errStream.Events(ctx) {
	}
	errRes, err := errStream.ResultContext(ctx)
	if err != nil || errRes.StopReason != ai.StopReasonError {
		t.Fatalf("bedrock error result = %+v, %v", errRes, err)
	}
}
