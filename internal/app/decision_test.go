package app_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestUserDecidesFromNativeAndCLI(t *testing.T) {
	t.Parallel()
	// Given a Bot with an explicit decision binding and an isolated provider.
	d := startDex(t, t.TempDir(), "")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/decisions" {
			http.NotFound(w, r)
			return
		}
		n := calls.Add(1)
		var body map[string]any
		if err := json.UnmarshalRead(r.Body, &body); err != nil || body["model"] != "gpt-6-luna" || body["input"] != `{"ticket":"charge"}` || r.Header.Get("Authorization") != "Bearer fixture-only" {
			t.Error("unexpected decision request", err)
		}
		if n == 3 {
			http.Error(w, "private-error", http.StatusTooManyRequests)
			return
		}
		fmt.Fprint(w, `{"answers":[{"name":"billing","type":"predicate","probability":0.93}],"usage":{"input_tokens":7,"output_tokens":2}}`)
	}))
	defer srv.Close()
	d.must(t, http.MethodPut, "/api/settings/providers/desk", map[string]string{"directoryId": "openai", "name": "desk", "api": "openai-responses", "baseUrl": srv.URL, "apiKey": "fixture-only"}, nil)
	bind := func(provider, model string) {
		t.Helper()
		d.must(t, http.MethodPut, "/api/bots/default/tool-models", map[string]string{"slot": "decision", "provider": provider, "modelId": model}, nil, http.StatusNoContent)
	}
	bind("desk", "gpt-6-luna")
	d.setModel(t, "tool")
	if status, body := d.reload(t); status != http.StatusOK {
		t.Fatal(status, body)
	}
	const input = `{"state":{"ticket":"charge"},"questions":{"billing":{"type":"bool","instructions":"Billing?","criteria":{"true":"Payment","false":"Other"}}}}`
	// When the native Agent calls decide, it receives the named probability.
	id := d.newSessionWithMessage(t, "decide "+input)
	d.watch(t, id).until(t, "native answer", answeredWith(`"billing":{"probability":0.93}`))
	d.waitSettled(t, id)
	registerCLIProvider(t, d)
	project := t.TempDir()
	release := holdCLIMCP(t, project)
	cliID := newMachineCLISession(t, d, "", project)
	turn := d.send(t, cliID, "decide")
	client := connectCLIMCP(t, awaitCLIMCP(t, project))
	// Then search lists the paid tool and the same input works without JavaScript.
	search := callCLIMeta(t, client, "tool_search", map[string]any{"query": "decide", "limit": 1})
	if search.IsError || !strings.HasPrefix(cliMCPText(t, search), "decide\n") {
		t.Fatal(cliMCPText(t, search))
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(input), &args); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"model", "provider", "headers", "baseURL", "apiKey"} {
		args[field] = "forged"
		if !callCLITool(t, client, "decide", args).IsError {
			t.Fatal(field)
		}
		delete(args, field)
	}
	var result struct {
		Answers map[string]struct {
			Probability float64 `json:"probability"`
		} `json:"answers"`
	}
	text := requireCLIToolText(t, client, "decide", args)
	if json.Unmarshal([]byte(text), &result) != nil || result.Answers["billing"].Probability != 0.93 || calls.Load() != 2 {
		t.Fatal(text, calls.Load())
	}
	failed := callCLITool(t, client, "decide", args)
	if !failed.IsError || strings.Contains(cliMCPText(t, failed), "private-error") || !strings.Contains(cliMCPText(t, failed), "429") {
		t.Fatal(cliMCPText(t, failed))
	}
	// Clearing and restoring the same pair must not revive an old grant.
	bind("", "")
	hidden := callCLIMeta(t, client, "tool_search", map[string]any{"query": "decide", "limit": 1})
	if hidden.IsError || strings.HasPrefix(cliMCPText(t, hidden), "decide\n") {
		t.Fatal("disabled decision still visible")
	}
	if !callCLITool(t, client, "decide", args).IsError {
		t.Fatal("disabled")
	}
	bind("desk", "gpt-6-luna")
	if !callCLITool(t, client, "decide", args).IsError || calls.Load() != 3 {
		t.Fatal("stale grant", calls.Load())
	}
	finishCLIMCP(t, release, d, turn)
}
