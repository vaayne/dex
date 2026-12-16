package app_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"uuid"
)

func registerCLITestAPI(t *testing.T, d *dex, release <-chan struct{}) <-chan string {
	t.Helper()
	requests := make(chan string, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case requests <- string(body):
		case <-r.Context().Done():
			return
		}
		if release != nil {
			select {
			case <-release:
			case <-r.Context().Done():
				return
			case <-t.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"test\",\"object\":\"chat.completion.chunk\",\"model\":\"test-api\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"API reply\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(upstream.Close)
	d.must(t, http.MethodPut, "/api/settings/providers/cli-test-api", map[string]any{
		"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "test-key", "models": []string{"test-api"},
	}, nil)
	return requests
}

func TestUserSwitchesOARToAPIAndBack(t *testing.T) {
	t.Parallel()
	// Given an OAR turn and its saved native session.
	d := startDex(t, t.TempDir(), "")
	registerCLIProvider(t, d)
	requests := registerCLITestAPI(t, d, nil)
	project := t.TempDir()
	id := newMachineCLISession(t, d, "", project)
	d.send(t, id, "CLI question")
	d.watch(t, id).until(t, "OAR reply", answered("new: CLI question"))
	d.waitSettled(t, id)
	// When the Owner switches to an API, its request includes the CLI answer.
	d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{"provider": "cli-test-api", "modelId": "test-api"}, nil)
	d.send(t, id, "API question")
	d.watch(t, id).until(t, "API reply", answered("API reply"))
	d.waitSettled(t, id)
	if request := <-requests; !strings.Contains(request, "new: CLI question") || !strings.Contains(request, "\"name\":\"bash\"") {
		t.Fatal("missing CLI answer or API tools")
	}
	// Then the same OAR session receives just the missed API turn.
	d.must(t, http.MethodPut, sessionPath(id, "settings"), map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)
	d.send(t, id, "back to CLI")
	d.watch(t, id).until(t, "missed history", answeredWith("loaded: Context from earlier"))
	d.waitSettled(t, id)
	log := waitTaskFile(t, filepath.Join(project, "cli-prompts"))
	if strings.Count(log, "CLI question") != 1 || !strings.Contains(log, "API reply") || strings.Count(log, "back to CLI") != 1 {
		t.Fatalf("history: %q", log)
	}
	// Clear invalidates the anchor and limits the next handoff to the new context.
	d.must(t, http.MethodPost, sessionPath(id, "clear"), map[string]string{"id": uuid.NewV7().String(), "handoff": "new topic"}, nil, http.StatusAccepted)
	d.send(t, id, "after clear")
	d.watch(t, id).until(t, "cleared context", answeredWith("new: Context from earlier"))
	log = waitTaskFile(t, filepath.Join(project, "cli-prompts"))
	if strings.Count(log, "API reply") != 1 || !strings.Contains(log, "new topic") || strings.Count(log, "after clear") != 1 {
		t.Fatalf("cleared history: %q", log)
	}
}
