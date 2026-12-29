package ai_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
)

func TestUserChatStreamsTextAndToolArguments(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer local-test" {
			t.Errorf("request = %s, auth = %q", r.URL.Path, r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var payload struct {
			Model string `json:"model"`
			Tools []any  `json:"tools"`
		}
		if err := json.UnmarshalRead(r.Body, &payload); err != nil || payload.Model != "example" || len(payload.Tools) != 1 {
			t.Errorf("stream payload = %+v, %v", payload, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, data := range []string{
			`{"choices":[{"index":0,"delta":{"content":"Let's check."}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"check","arguments":"{\"name\":"}}]}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"dex\"}"}}]},"finish_reason":"tool_calls"}]}`,
			"[DONE]",
		} {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
			w.(http.Flusher).Flush()
		}
	}))
	defer server.Close()
	models, model := chatModels(t, server.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stream := models.StreamSimple(ctx, model, ai.Context{
		Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("check")}},
		Tools:    []ai.ToolSchema{{Name: "check", Parameters: ai.JSONObject{"type": "object"}}},
	}, ai.StreamOptions{APIKey: "local-test"})
	var args string
	var order []ai.AssistantEventType
	for event := range stream.Events(ctx) {
		order = append(order, event.EventType())
		if event.Type == ai.EventToolCallDelta {
			if event.ContentIndex != 1 {
				t.Fatalf("tool index %d", event.ContentIndex)
			}
			args += event.Delta
		}
		if event.Type == ai.EventTextDelta && (event.ContentIndex != 0 || event.Delta != "Let's check.") {
			t.Fatalf("text delta %+v", event)
		}
	}
	if args != `{"name":"dex"}` {
		t.Fatalf("argument fragments %q", args)
	}
	want := []ai.AssistantEventType{ai.EventStart, ai.EventTextStart, ai.EventTextDelta, ai.EventToolCallStart,
		ai.EventToolCallDelta, ai.EventToolCallDelta, ai.EventTextEnd, ai.EventToolCallEnd, ai.EventDone}
	if !slices.Equal(order, want) {
		t.Fatalf("stream events = %v, want %v", order, want)
	}
	result, err := stream.ResultContext(ctx)
	if err != nil || result.StopReason != ai.StopReasonToolUse || len(result.Content) != 2 {
		t.Fatalf("stream result = %+v, %v", result, err)
	}
	call, ok := result.Content[1].(ai.ToolCall)
	if !ok || call.ID != "call-1" || call.Name != "check" || call.Arguments["name"] != "dex" {
		t.Fatalf("tool call = %+v", result.Content[1])
	}
}

func TestUserChatCancelsLocalResponse(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	ended := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
		close(ended)
	}))
	defer server.Close()
	models, model := chatModels(t, server.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	out := models.StreamSimple(ctx, model, ai.Context{})
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("provider request did not start")
	}
	cancel()
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("provider connection stayed open")
	}
	wait, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	final, err := out.ResultContext(wait)
	if err != nil || final.StopReason != ai.StopReasonAborted {
		t.Fatalf("canceled response = %+v, %v", final, err)
	}
}

func chatModels(t *testing.T, address string) (*ai.Models, *ai.Model) {
	t.Helper()
	models := ai.CreateModels()
	t.Cleanup(models.Close)
	models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
		ID: "local", BaseURL: address + "/v1", API: ai.OpenAICompletionsAPI(),
		Models: []*ai.Model{{ID: "example", ProviderMeta: ai.ProviderMetadata{API: ai.APIOpenAICompletions}}},
	}))
	return models, models.GetModel("local", "example")
}
