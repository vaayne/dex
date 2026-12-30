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

func TestUserDecisionBotIsolation(t *testing.T) {
	t.Parallel()
	// Given two Bots with different bindings for the same model.
	s := startBots(t)
	d := s.d
	registerCLIProvider(t, d)
	ids := []string{"default", s.b.ID}
	var calls [2]atomic.Int32
	bind := func(i int, provider, model string) {
		t.Helper()
		d.must(t, "PUT", "/api/bots/"+ids[i]+"/tool-models", map[string]string{"slot": "decision", "provider": provider, "modelId": model}, nil, 204)
	}
	for i := range ids {
		provider := fmt.Sprintf("desk%d", i)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/decisions" {
				http.NotFound(w, r)
				return
			}
			calls[i].Add(1)
			var body map[string]any
			if err := json.UnmarshalRead(r.Body, &body); err != nil || body["model"] != "gpt-6-luna" || body["input"] != fmt.Sprintf(`{"bot":%d}`, i) || r.Header.Get("Authorization") != "Bearer local-"+provider {
				t.Error("wrong Bot, model or credentials", err)
			}
			fmt.Fprintf(w, `{"answers":[{"name":"billing","type":"predicate","probability":0.9%d}]}`, i+1)
		}))
		defer srv.Close()
		d.must(t, "PUT", "/api/settings/providers/"+provider, map[string]string{"directoryId": "openai", "name": provider, "api": "openai-responses", "baseUrl": srv.URL, "apiKey": "local-" + provider}, nil)
		bind(i, provider, "gpt-6-luna")
	}
	if status, body := d.reload(t); status != http.StatusOK {
		t.Fatal(status, body)
	}
	for i, bot := range ids {
		// When each Bot uses all three entry points.
		cli := s.session(bot)
		project := t.TempDir()
		release := holdCLIMCP(t, project)
		path := fmt.Sprintf("/api/bots/%s/sessions/%d", bot, cli.id)
		d.must(t, "PUT", path+"/settings", map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)
		d.must(t, "PUT", path+"/workdir", map[string]string{"cwd": project}, nil)
		cli.send("decide")
		client := connectCLIMCP(t, awaitCLIMCP(t, project))
		c := s.session(bot)
		input := fmt.Sprintf(`{"state":{"bot":%d},"questions":{"billing":{"type":"bool","instructions":"Billing?","criteria":{"true":"Payment","false":"Other"}}}}`, i)
		want := fmt.Sprintf("0.9%d", i+1)
		check := func(enabled bool) {
			t.Helper()
			var args map[string]any
			if err := json.Unmarshal([]byte(input), &args); err != nil {
				t.Fatal(err)
			}
			search := callCLIMeta(t, client, "tool_search", map[string]any{"query": "decide", "limit": 1})
			if search.IsError || strings.HasPrefix(cliMCPText(t, search), "decide\n") != enabled {
				t.Fatal("search", bot, cliMCPText(t, search))
			}
			result := callCLITool(t, client, "decide", args)
			if result.IsError == enabled || strings.Contains(cliMCPText(t, result), want) != enabled {
				t.Fatal("CLI", bot, cliMCPText(t, result))
			}
			native := c.call("decide", args)
			code := fmt.Sprintf(`if(typeof models==="undefined"||typeof models.classify!=="function")return "hidden";const a=await models.classify({provider:"desk%d",id:"gpt-6-luna"},%s);return a.answers.billing.probability`, i, input)
			script := c.call("codemode", map[string]any{"code": code})
			if strings.Contains(native, want) != enabled || strings.Contains(script, want) != enabled || !enabled && !strings.Contains(script, "hidden") || calls[i].Load() != 3 {
				t.Fatal(bot, native, script, calls[i].Load())
			}
		}
		check(true)
		// Then the same sessions lose access without any new provider requests.
		bind(i, "", "")
		check(false)
		if _, err := release.WriteString("release\n"); err != nil {
			t.Fatal(err)
		}
	}
	if calls[0].Load() != 3 || calls[1].Load() != 3 {
		t.Fatal(calls[0].Load(), calls[1].Load())
	}
}
