package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestUserExplicitOpenAIGPT54ResolvesWithoutFallback(t *testing.T) {
	t.Parallel()
	bots := coreEngine(t, Config{})
	disc, err := bots.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{
		{ID: "openai", APIKey: "sk-test-key", Models: []string{"gpt-5.4"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := disc.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	model := bots.Catalog.Models.GetModel("openai", "gpt-5.4")
	if model == nil {
		t.Fatal("expected built-in openai/gpt-5.4 to resolve with an explicit ID")
	}
	if model.ProviderID() != "openai" || model.ID != "gpt-5.4" {
		t.Fatalf("got %s/%s, want openai/gpt-5.4", model.ProviderID(), model.ID)
	}
}

func TestBotsDefaultRetryPolicy503SucceedsAnd401Once(t *testing.T) {
	t.Parallel()

	t.Run("503_then_200_succeeds", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if calls.Add(1) == 1 {
				http.Error(w, `{"error":{"message":"service unavailable"}}`, http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"recovered\"}]}]}}\n\n")
		}))
		defer srv.Close()

		bots := coreEngine(t, Config{})
		disc, err := bots.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{{
			ID: "local-retry", Name: "Local Retry", API: "openai-responses",
			BaseURL: srv.URL, APIKey: "k", Models: []string{"m1"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := disc.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
		opts := Options{Model: ModelRef{Provider: "local-retry", ModelID: "m1"}, ThinkingLevel: "off"}
		ref := coreCreate(t, bots, "retry-bot", opts)
		sub, err := bots.Submit(t.Context(), ref, Input{
			RequestID: "req-503", Content: "hello", Kind: "message", Origin: "web", Source: "dex:retry-bot/chat/1", Options: opts,
		})
		if err != nil {
			t.Fatal(err)
		}
		outcome := coreWait(t, sub)
		if outcome.Status != "done" {
			t.Fatalf("expected 503->200 to succeed, got %+v", outcome)
		}
		if calls.Load() != 2 {
			t.Fatalf("requests = %d, want 2", calls.Load())
		}
	})

	t.Run("401_not_retried", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			http.Error(w, `{"error":{"message":"invalid api key"}}`, http.StatusUnauthorized)
		}))
		defer srv.Close()

		bots := coreEngine(t, Config{})
		disc, err := bots.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{{
			ID: "local-401", Name: "Local 401", API: "openai-responses",
			BaseURL: srv.URL, APIKey: "bad", Models: []string{"m1"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := disc.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
		opts := Options{Model: ModelRef{Provider: "local-401", ModelID: "m1"}, ThinkingLevel: "off"}
		ref := coreCreate(t, bots, "auth-bot", opts)
		sub, err := bots.Submit(t.Context(), ref, Input{
			RequestID: "req-401", Content: "hello", Kind: "message", Origin: "web", Source: "dex:auth-bot/chat/1", Options: opts,
		})
		if err != nil {
			t.Fatal(err)
		}
		_ = coreWait(t, sub)
		if calls.Load() != 1 {
			t.Fatalf("401 requests = %d, want 1 (must not retry)", calls.Load())
		}
	})
}
