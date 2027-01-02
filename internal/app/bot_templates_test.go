package app_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/prompts"
)

func instructionsHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

type templateBot struct {
	ID                      string `json:"id"`
	Name                    string `json:"name"`
	Instructions            string `json:"instructions"`
	InstructionsHash        string `json:"instructionsHash"`
	TemplateID              string `json:"templateId"`
	TemplateVersion         int    `json:"templateVersion"`
	TemplateLatestVersion   int    `json:"templateLatestVersion"`
	TemplateCustomized      bool   `json:"templateCustomized"`
	TemplateUpdateAvailable bool   `json:"templateUpdateAvailable"`
	SettingsReadOnly        bool   `json:"settingsReadOnly"`
}

func TestBotTemplateHTTPLifecycle(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	tpl, ok := prompts.LookupTemplate("assistant")
	if !ok {
		t.Fatal("missing assistant template")
	}
	// GET /api/bot-templates returns the built-in catalog.
	var catalog struct {
		Templates []prompts.BotTemplate `json:"templates"`
	}
	d.must(t, http.MethodGet, "/api/bot-templates", nil, &catalog)
	if len(catalog.Templates) != 3 {
		t.Fatalf("templates: %+v", catalog.Templates)
	}
	ids := make([]string, len(catalog.Templates))
	for i, tpl := range catalog.Templates {
		ids[i] = tpl.ID
	}
	if !slices.Equal(ids, []string{"assistant", "coder", "researcher"}) {
		t.Fatalf("template ids: %v", ids)
	}
	// POST /api/bots with templateId copies instructions when omitted.
	var created templateBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Helper", "templateId": "assistant"}, &created, http.StatusCreated)
	if created.Instructions != tpl.Instructions || created.TemplateID != "assistant" || created.TemplateVersion != tpl.Version {
		t.Fatalf("created: %+v", created)
	}
	if created.TemplateCustomized || created.TemplateUpdateAvailable || created.TemplateLatestVersion != tpl.Version {
		t.Fatalf("created status: %+v", created)
	}
	if created.InstructionsHash != instructionsHash(tpl.Instructions) {
		t.Fatalf("hash: %s", created.InstructionsHash)
	}
	// An unknown template is a bad request.
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Bad", "templateId": "missing"}, nil, http.StatusBadRequest)
	base := "/api/bots/" + created.ID
	// PUT /api/bots/{id} preserves the template link on ordinary edits.
	var saved templateBot
	d.must(t, http.MethodPut, base, map[string]string{"name": "Renamed", "instructions": "custom text"}, &saved)
	if saved.Name != "Renamed" || saved.Instructions != "custom text" || saved.TemplateID != "assistant" || saved.TemplateVersion != tpl.Version {
		t.Fatalf("ordinary edit: %+v", saved)
	}
	if !saved.TemplateCustomized {
		t.Fatalf("customized flag: %+v", saved)
	}
	// PUT /api/bots/{id}/template unlink clears the link and keeps instructions.
	var unlinked templateBot
	d.must(t, http.MethodPut, base+"/template", map[string]string{"action": "unlink"}, &unlinked)
	if unlinked.TemplateID != "" || unlinked.Instructions != "custom text" {
		t.Fatalf("unlink: %+v", unlinked)
	}
	// link preserves current instructions and records version 0 (not yet applied).
	var linked templateBot
	d.must(t, http.MethodPut, base+"/template", map[string]string{"action": "link", "templateId": "assistant"}, &linked)
	if linked.Instructions != "custom text" || linked.TemplateID != "assistant" || linked.TemplateVersion != 0 || !linked.TemplateCustomized || linked.TemplateUpdateAvailable {
		t.Fatalf("link: %+v", linked)
	}
	// apply with a stale instructions hash conflicts with HTTP 409 and keeps the text.
	d.must(t, http.MethodPut, base+"/template", map[string]any{
		"action": "apply", "templateId": "assistant", "expectedVersion": tpl.Version, "expectedInstructionsHash": instructionsHash("old snapshot"),
	}, nil, http.StatusConflict)
	var after templateBot
	d.must(t, http.MethodGet, base, nil, &after)
	if after.Instructions != "custom text" {
		t.Fatalf("409 overwrote instructions: %+v", after)
	}
	// apply with the current hash restores the default template instructions.
	var applied templateBot
	d.must(t, http.MethodPut, base+"/template", map[string]any{
		"action": "apply", "templateId": "assistant", "expectedVersion": tpl.Version, "expectedInstructionsHash": instructionsHash("custom text"),
	}, &applied)
	if applied.Instructions != tpl.Instructions || applied.TemplateVersion != tpl.Version || applied.TemplateCustomized || applied.TemplateUpdateAvailable {
		t.Fatalf("apply: %+v", applied)
	}
	// apply on an unlinked bot conflicts.
	d.must(t, http.MethodPut, "/api/bots/default/template", map[string]any{
		"action": "apply", "templateId": "assistant", "expectedVersion": tpl.Version, "expectedInstructionsHash": instructionsHash(""),
	}, nil, http.StatusConflict)
}

func TestBotTemplateRuntimeSingleInjection(t *testing.T) {
	t.Parallel()
	// Given a local OpenAI-compatible endpoint that records each request body.
	var mu sync.Mutex
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, string(raw))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":2,\"total_tokens\":12}}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	d := startDex(t, t.TempDir(), "")
	d.must(t, http.MethodPut, "/api/settings/providers/inject", map[string]any{
		"api": "openai-completions", "name": "Inject", "baseUrl": srv.URL + "/v1", "apiKey": "k", "models": []string{"m1"},
	}, nil)
	tpl, _ := prompts.LookupTemplate("assistant")
	// Take a distinctive multi-word phrase from the template body.
	phrases := strings.Fields(tpl.Instructions)
	marker := strings.Join(phrases[:min(12, len(phrases))], " ")
	// When a Bot created from the template runs one turn.
	var created templateBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Injected", "provider": "inject", "modelId": "m1", "thinkingLevel": "off", "templateId": "assistant"}, &created, http.StatusCreated)
	var main sessionListItem
	d.must(t, http.MethodGet, "/api/bots/"+created.ID+"/sessions/main", nil, &main)
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/%s/sessions/%d/messages", created.ID, main.ID),
		map[string]string{"id": uuid.NewString(), "text": "hello"}, nil, http.StatusAccepted)
	eventually(t, "model request recorded", func() (bool, any) {
		mu.Lock()
		defer mu.Unlock()
		return len(requests) > 0, len(requests)
	})
	// Then the template instructions are injected into the system prompt exactly once.
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(requests[0], marker) {
		t.Fatalf("template instructions missing from model request")
	}
	if n := strings.Count(requests[0], marker); n != 1 {
		t.Fatalf("template instructions appear %d times in model request; want 1", n)
	}
}

func TestSharedCoordinatorHiddenFromBotListOnly(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	// Given a Project, which creates the shared Coordinator bot.
	var project bot.Project
	d.must(t, http.MethodPost, "/api/projects", map[string]string{"name": "Atlas"}, &project, http.StatusCreated)
	// GET /api/bots still lists the shared Coordinator for the web.
	var listed struct {
		Bots []templateBot `json:"bots"`
	}
	d.must(t, http.MethodGet, "/api/bots", nil, &listed)
	var coordinator *templateBot
	for i := range listed.Bots {
		if listed.Bots[i].ID == "coordinator" {
			coordinator = &listed.Bots[i]
		}
	}
	if coordinator == nil || !coordinator.SettingsReadOnly {
		t.Fatalf("coordinator missing from GET /api/bots: %+v", listed.Bots)
	}
	// bot_list hides it, so tools never reassign work to the shared Coordinator.
	got := taskTool(t, d, d.mainSession(t), "bot_list", map[string]string{})
	if strings.Contains(got, "coordinator") || strings.Contains(got, "Coordinator") {
		t.Fatalf("bot_list leaked the shared Coordinator: %s", got)
	}
	// bot_get (via resolveBot -> ListBots) still resolves it by name or ID.
	if got := taskTool(t, d, d.mainSession(t), "bot_get", map[string]string{"bot": "coordinator"}); !strings.Contains(got, `"id":"coordinator"`) {
		t.Fatalf("bot_get must still resolve the shared Coordinator: %s", got)
	}
	// Template mutations on the shared Coordinator are rejected.
	d.must(t, http.MethodPut, "/api/bots/coordinator/template", map[string]string{"action": "link", "templateId": "assistant"}, nil, http.StatusBadRequest)
	var after templateBot
	d.must(t, http.MethodGet, "/api/bots/coordinator", nil, &after)
	if after.TemplateID != "" {
		t.Fatalf("coordinator linked: %+v", after)
	}
}

func TestBotCreateToolWithTemplateID(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	tpl, _ := prompts.LookupTemplate("researcher")
	// bot_create with templateId and omitted instructions copies the template.
	got := taskTool(t, d, d.mainSession(t), "bot_create", map[string]string{"name": "Scholar", "templateId": "researcher"})
	var created struct {
		ID           string `json:"id"`
		Instructions string `json:"instructions"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(got, "tool: ")), &created); err != nil || created.ID == "" {
		t.Fatalf("bot_create result: %v %s", err, got)
	}
	var b templateBot
	d.must(t, http.MethodGet, "/api/bots/"+created.ID, nil, &b)
	if b.Instructions != tpl.Instructions || b.TemplateID != "researcher" || b.TemplateVersion != tpl.Version {
		t.Fatalf("bot_create with template: %+v", b)
	}
	// bot_update does not accept templateId (schema additionalProperties=false) and
	// ordinary updates preserve the link.
	if got := taskTool(t, d, d.mainSession(t), "bot_update", map[string]string{"bot": "Scholar", "name": "Scholar2"}); !strings.Contains(got, `"name":"Scholar2"`) {
		t.Fatalf("bot_update: %s", got)
	}
	d.must(t, http.MethodGet, "/api/bots/"+created.ID, nil, &b)
	if b.Name != "Scholar2" || b.TemplateID != "researcher" {
		t.Fatalf("bot_update link: %+v", b)
	}
}
