package app_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestUserRevokesCachedDecisionProvider(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"remove", "rotate", "clear-and-restore"} {
		t.Run(mode, func(t *testing.T) {
			d := startDex(t, t.TempDir(), "")
			const path = "/api/bots/default/tool-models"
			const instance = "/api/settings/providers/desk"
			grant := map[string]string{"slot": "decision", "provider": "desk", "modelId": "gpt-6-luna"}
			var calls atomic.Int32
			var srv *httptest.Server
			change := func(method, url string, body any, expected int) {
				if status, _ := d.call(t, method, url, body); status != expected {
					t.Errorf("change failed: %d", status)
				}
			}
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/decisions" {
					http.NotFound(w, r)
					return
				}
				if calls.Add(1) != 1 {
					t.Error("stale request")
					http.Error(w, "stale", http.StatusForbidden)
					return
				}
				if r.Header.Get("Authorization") != "Bearer fixture-only" {
					t.Error("unexpected instance")
				}
				switch mode {
				case "remove":
					change("DELETE", instance, nil, 200)
				case "rotate":
					change("PUT", instance, map[string]string{"directoryId": "openai", "name": "desk", "api": "openai-responses", "baseUrl": srv.URL, "apiKey": "replacement"}, 200)
				case "clear-and-restore":
					change("PUT", path, map[string]string{"slot": "decision", "provider": "", "modelId": ""}, 204)
					change("PUT", path, grant, 204)
				}
				fmt.Fprint(w, `{"answers":[{"name":"billing","type":"predicate","probability":0.93}],"usage":{"input_tokens":7,"output_tokens":2}}`)
			}))
			defer srv.Close()
			d.must(t, "PUT", instance, map[string]string{"directoryId": "openai", "name": "desk", "api": "openai-responses", "baseUrl": srv.URL, "apiKey": "fixture-only"}, nil)
			d.must(t, "PUT", path, grant, nil, 204)
			d.setModel(t, "tool")
			if status, body := d.reload(t); status != 200 {
				t.Fatal(status, body)
			}
			registerCLIProvider(t, d)
			project := t.TempDir()
			release := holdCLIMCP(t, project)
			cliID := newMachineCLISession(t, d, "", project)
			turn := d.send(t, cliID, "decide")
			client := connectCLIMCP(t, awaitCLIMCP(t, project))
			args := map[string]any{"state": map[string]any{"ticket": "charge"}, "questions": map[string]any{"billing": map[string]any{"type": "bool", "instructions": "Billing?", "criteria": map[string]string{"true": "Payment", "false": "Other"}}}}
			for i := range 2 {
				res := callCLITool(t, client, "decide", args)
				if !res.IsError || strings.Contains(cliMCPText(t, res), "0.93") || calls.Load() != 1 {
					t.Fatal("stale response or request", i, calls.Load())
				}
			}
			hidden := callCLIMeta(t, client, "tool_search", map[string]any{"query": "decide", "limit": 1})
			if hidden.IsError || strings.HasPrefix(cliMCPText(t, hidden), "decide\n") {
				t.Fatal("revoked tool remains visible")
			}
			if mode != "remove" {
				finishCLIMCP(t, release, d, turn)
				return
			}
			var pending apiExtensionsPending
			d.must(t, "GET", "/api/bots/default/integrations", nil, &pending)
			if !pending.ReloadPending {
				t.Fatal("delete did not request an idle reload")
			}
			var hits atomic.Int32
			replacement := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/decisions" {
					http.NotFound(w, r)
					return
				}
				hits.Add(1)
				fmt.Fprint(w, `{"answers":[{"name":"billing","type":"predicate","probability":0.77}],"usage":{"input_tokens":7,"output_tokens":2}}`)
			}))
			defer replacement.Close()
			d.must(t, "PUT", "/api/settings/providers/second", map[string]string{"directoryId": "openai", "name": "second", "api": "openai-responses", "baseUrl": replacement.URL, "apiKey": "replacement"}, nil)
			grant["provider"] = "second"
			d.must(t, "PUT", path, grant, nil, 204)
			if !callCLITool(t, client, "decide", args).IsError || hits.Load() != 0 {
				t.Fatal("old CLI used replacement")
			}
			finishCLIMCP(t, release, d, turn)
			d.applied(t)
			id := d.newSessionWithMessage(t, "decide "+childJSON(t, args))
			d.watch(t, id).until(t, "new provider after idle reload", answeredWith("0.77"))
			if hits.Load() != 1 || calls.Load() != 1 {
				t.Fatal("unexpected provider request count", hits.Load(), calls.Load())
			}
		})
	}
}
