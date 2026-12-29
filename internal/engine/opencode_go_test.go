package engine

import (
	"context"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

type openCodeLoopback struct {
	server *httptest.Server
}

func (o openCodeLoopback) RoundTrip(r *http.Request) (*http.Response, error) {
	local := r.Clone(r.Context())
	local.URL.Scheme, local.URL.Host = "http", o.server.Listener.Addr().String()
	return o.server.Client().Transport.RoundTrip(local)
}

func TestUserOpenCodeGoSession(t *testing.T) {
	// Given a gateway that rejects requests without a conversation ID.
	const model = "deepseek-v4.1-flash"
	const path = "/inference/go/openai/v1"
	goModel := ModelRef{Provider: "opencode-go-connection", ModelID: model}
	other := ModelRef{Provider: "other", ModelID: model}
	sessions := make(chan string, 16)
	var retry atomic.Bool
	var otherCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		if err := json.UnmarshalRead(r.Body, &body); err != nil || body.Model != model || !body.Stream || r.Method != http.MethodPost || r.URL.Path != path+"/chat/completions" {
			t.Errorf("unexpected request %s %s %+v: %v", r.Method, r.URL.Path, body, err)
		}
		id := r.Header.Get("x-opencode-session")
		switch r.Header.Get("Authorization") {
		case "Bearer synthetic-go":
			sessions <- id
			if id == "" {
				t.Error("missing x-opencode-session on OpenCode Go request")
				http.Error(w, "missing session", http.StatusBadRequest)
				return
			}
		case "Bearer synthetic-other":
			otherCalls.Add(1)
			if r.Header.Values("x-opencode-session") != nil {
				t.Error("session leaked to other provider")
			}
		default:
			t.Error("unexpected authorization")
		}
		if retry.Swap(false) {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	// Route the official URL to loopback without changing the request builder.
	previous := http.DefaultTransport
	http.DefaultTransport = openCodeLoopback{server}
	t.Cleanup(func() { http.DefaultTransport = previous })
	config := Config{DataDir: t.TempDir(), Home: t.TempDir(), FallbackModel: func(_ context.Context, bot string) ModelRef {
		switch bot {
		case "from-go":
			return other
		case "to-go":
			return goModel
		}
		return ModelRef{}
	}}
	open := func() *Bots {
		t.Helper()
		bots := coreEngine(t, config)
		disc, err := bots.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{
			{ID: goModel.Provider, DirectoryID: "opencode-go", API: "openai-completions", APIKey: "synthetic-go", BaseURL: "https://opencode.ai" + path, Models: []string{model}},
			{ID: other.Provider, DirectoryID: "openai", API: "openai-completions", APIKey: "synthetic-other", BaseURL: "https://opencode.ai" + path, Models: []string{model}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := disc.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
		return bots
	}
	bots := open()
	opts := Options{Model: goModel, ThinkingLevel: "high"}
	send := func(ref Ref, request string, primary ModelRef) string {
		t.Helper()
		sub, err := bots.Submit(t.Context(), ref, Input{RequestID: request, Content: "synthetic " + request, Kind: "message", Model: primary, ThinkingLevel: "high"})
		if err != nil {
			t.Fatal(err)
		}
		if got := coreWait(t, sub); got.Status != "done" || got.Answer != "ok" {
			t.Fatalf("expected SSE answer, got %+v", got)
		}
		select {
		case id := <-sessions:
			return id
		default:
			t.Fatal("no OpenCode Go request")
			return ""
		}
	}
	// When a turn is retried and the bot reopens the same SQLite database.
	ref := coreCreate(t, bots, "alpha", opts)
	retry.Store(true)
	first := send(ref, "one", goModel)
	if _, err := hex.DecodeString(first); err != nil || len(first) != 64 {
		t.Fatal("expected an opaque session digest")
	}
	if len(sessions) != 1 || <-sessions != first {
		t.Fatal("expected one retry with the same session")
	}
	if send(ref, "two", goModel) != first {
		t.Fatal("session changed on next turn")
	}
	if err := bots.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	bots = open()
	// Then only this conversation reuses the same session.
	if send(ref, "three", goModel) != first {
		t.Fatal("session changed after reopen")
	}
	second := send(coreCreate(t, bots, "alpha", opts), "four", goModel)
	third := send(coreCreate(t, bots, "beta", opts), "five", goModel)
	if first == second || first == third || second == third {
		t.Fatal("shared session across conversations or bots")
	}
	// A failing primary must neither leak nor suppress the fallback's session.
	retry.Store(true)
	send(coreCreate(t, bots, "from-go", opts), "six", goModel)
	if otherCalls.Load() != 1 || len(sessions) != 0 {
		t.Fatal("expected OpenCode Go to fail over to the other provider")
	}
	retry.Store(true)
	send(coreCreate(t, bots, "to-go", Options{Model: other, ThinkingLevel: "high"}), "seven", other)
	if otherCalls.Load() != 2 || len(sessions) != 0 {
		t.Fatal("expected the other provider to fail over to OpenCode Go")
	}
}
