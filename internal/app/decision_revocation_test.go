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

func TestUserDecisionBotRevocation(t *testing.T) {
	t.Parallel()
	// Given a Bot with an explicit decision binding and an isolated provider.
	d := startDex(t, t.TempDir(), "")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/decisions" {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		var body map[string]any
		if err := json.UnmarshalRead(r.Body, &body); err != nil || body["model"] != "gpt-6-luna" || body["input"] != `{"ticket":"charge"}` || r.Header.Get("Authorization") != "Bearer fixture-only" {
			t.Error("unexpected decision request", err)
		}

		fmt.Fprint(w, `{"answers":[{"name":"billing","type":"predicate","probability":0.93}],"usage":{"input_tokens":7,"output_tokens":2}}`)
	}))
	defer srv.Close()
	d.must(t, http.MethodPut, "/api/settings/providers/desk", map[string]string{"directoryId": "openai", "name": "desk", "api": "openai-responses", "baseUrl": srv.URL, "apiKey": "fixture-only"}, nil)
	bind := func(provider, model string) {
		t.Helper()
		d.must(t, http.MethodPut, "/api/bots/default/tool-models", map[string]string{"slot": "decision", "provider": provider, "modelId": model}, nil, http.StatusNoContent)
	}
	// When the same Bot has no model, a valid binding, and then no binding.
	id := newParent(t, d)
	args := map[string]any{"state": map[string]any{"ticket": "charge"}, "questions": map[string]any{"billing": map[string]any{"type": "bool", "instructions": "Billing?", "criteria": map[string]string{"true": "Payment", "false": "Other"}}}}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	check := func(enabled bool, want int32) {
		t.Helper()
		native := callSessionTool(t, d, id, "decide", map[string]any{"state": args["state"], "questions": args["questions"]})
		script := callSessionTool(t, d, id, "codemode", map[string]any{"code": `if(typeof models==="undefined" || typeof models.classify!=="function")return "hidden";const a=await models.classify({provider:"desk",id:"gpt-6-luna"},` + string(raw) + `);return a.answers.billing.probability`})
		if strings.Contains(native, "0.93") != enabled || strings.Contains(script, "0.93") != enabled || !enabled && !strings.Contains(script, "hidden") || calls.Load() != want {
			t.Fatal(native, script, calls.Load())
		}
	}
	check(false, 0)
	bind("desk", "gpt-6-luna")
	if status, body := d.reload(t); status != http.StatusOK {
		t.Fatal(status, body)
	}
	check(true, 2)
	// Then removal hides the script function and stops direct calls in this session.
	bind("", "")
	check(false, 2)
}
