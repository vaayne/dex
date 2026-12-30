package app_test

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/vaayne/dex/internal/api"
)

func TestUserRejectsBedrockDecision(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	var calls atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); w.WriteHeader(http.StatusBadRequest) }))
	defer endpoint.Close()
	d.must(t, "PUT", "/api/settings/providers/desk", map[string]any{"directoryId": "openai", "name": "desk", "api": "bedrock-converse-stream", "baseUrl": endpoint.URL, "connection": map[string]string{"region": "us-east-1", "accessKeyId": "fixture-id"}, "apiKey": "fixture-only", "models": []string{"chat"}}, nil)
	for _, path := range []string{"/api/bots/default/tool-models", "/api/settings/tool-models"} {
		var choices []api.ToolModel
		d.must(t, "GET", path, nil, &choices)
		for _, m := range choices {
			if m.Provider == "desk" && m.Slot == "decision" {
				t.Fatal("listed wrong protocol")
			}
		}
		d.must(t, "PUT", path, map[string]string{"slot": "decision", "provider": "desk", "modelId": "gpt-6-luna"}, nil, 400)
	}
	d.setModel(t, "tool")
	id := d.newSessionWithMessage(t, `decide {"state":{"ticket":"charge"},"questions":{"billing":{"type":"bool","instructions":"Billing?","criteria":{"true":"Payment","false":"Other"}}}}`)
	d.watch(t, id).until(t, "unavailable", answeredWith("tool error:"))
	if calls.Load() != 0 {
		t.Fatal("incompatible endpoint called")
	}
}
