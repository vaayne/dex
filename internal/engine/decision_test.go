package engine

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

func TestUserDecisionGrants(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Given a private instance with a single Bot grant.
	var version, calls atomic.Int32
	entered := make(chan struct{})
	started := make(chan struct{})
	inspected := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body ai.JSONObject
		if err := json.UnmarshalRead(r.Body, &body); err != nil || body["model"] != "route" || body["input"] != `{"ticket":"charge"}` || r.Header.Get("Authorization") != "Bearer fixture" || r.URL.Path != "/decisions" {
			t.Error("unexpected decision request", err)
		}
		switch calls.Add(1) {
		case 1:
			close(started)
			select {
			case <-inspected:
			case <-ctx.Done():
				return
			}
		case 3:
			http.Error(w, "private-error", http.StatusTooManyRequests)
			return
		case 4:
			close(entered)
			select {
			case <-r.Context().Done():
			case <-ctx.Done():
			}
			return
		case 5:
			version.Store(0)
		}
		fmt.Fprint(w, `{"answers":[{"name":"billing","type":"predicate","probability":0.93}],"usage":{"input_tokens":7,"output_tokens":2}}`)
	}))
	defer srv.Close()
	lookup := func(_ context.Context, bot, op string) (string, string, string, error) {
		if bot != "a" || op != "decision" || version.Load() == 0 {
			return "", "", "", nil
		}
		return "desk", "route", fmt.Sprint(version.Load()), nil
	}
	provider := func(_ context.Context, bot, op, v string) (ai.ProviderConfig, error) {
		if bot != "a" || op != "decision" || v != "1" {
			t.Error("wrong grant")
		}
		return ai.ProviderConfig{ID: "desk", DirectoryID: "openai", BaseURL: srv.URL, APIKey: "fixture", Models: []string{"route"}}, nil
	}
	a := new(Bots)
	cli := newCLITools()
	if ext, call, ps := a.decisionTools(ctx, "a", cli, lookup, provider); ext != nil || call != nil || ps != nil || len(cli.tools) != 0 {
		t.Fatal("enabled without a grant")
	}
	version.Store(1)
	ext, classify, ps := a.decisionTools(ctx, "a", cli, lookup, provider)
	if ext == nil || classify == nil || len(ps) != 1 {
		t.Fatal("missing decision grant")
	}
	if err := cli.compile(); err != nil {
		t.Fatal(err)
	}
	reg := harness.CreateRegistry()
	if err := reg.Install(ext); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(context.WithoutCancel(ctx))
	models := ai.CreateModels()
	defer models.Close()
	chat := aitest.NewProvider(aitest.Config{ProviderID: "local", Models: []aitest.ModelDefinition{{ID: "chat"}}, TokensPerSecond: 100000})
	const input = `{"state":{"ticket":"charge"},"questions":{"billing":{"type":"bool","instructions":"Billing?","criteria":{"true":"Payment","false":"Other"}}}}`
	const want = `{"answers":{"billing":{"probability":0.93}}}`
	var args ai.JSONObject
	if err := json.Unmarshal([]byte(input), &args); err != nil {
		t.Fatal(err)
	}
	chat.SetResponses([]aitest.ResponseStep{
		aitest.AssistantMessage([]ai.AssistantContentBlock{aitest.ToolCall("decide", args, nil)}, aitest.AssistantMessageOptions{StopReason: "toolUse"}),
		aitest.ResponseFactory(func(_ context.Context, tc ai.TranscriptContext, _ ai.StreamOptions, _ *ai.Model) (ai.AssistantMessage, error) {
			for _, m := range tc.Messages() {
				if tr, ok := m.(ai.ToolResultMessage); ok && ai.ContentText(tr.Content) == want {
					return aitest.AssistantMessage("billing", aitest.AssistantMessageOptions{}), nil
				}
			}
			t.Error("missing native answer")
			return aitest.AssistantMessage("failed", aitest.AssistantMessageOptions{}), nil
		})})
	models.SetProvider(chat.Provider())
	h, err := harness.OpenHarness(ctx, store, harness.Options{Models: models, Registry: reg, DecisionProviders: ps})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(context.WithoutCancel(ctx))
	conv, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{Agent: &harness.AgentChange{Model: harness.SetTo(durable.ModelRef{Provider: "local", ModelID: "chat"})}})
	if err != nil {
		t.Fatal(err)
	}
	// When the native model and the CLI invoke the same tool.
	sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("route")})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	inspection, err := h.Inspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, task := range inspection.Tasks {
		raw, err := json.Marshal(task.Record.State.Checkpoint)
		if err != nil {
			t.Error(err)
		}
		if strings.Contains(string(raw), `"tool":"decide"`) {
			found = true
			if strings.Contains(string(raw), "charge") {
				t.Error("decision evidence in execute checkpoint")
			}
		}
	}
	if !found {
		t.Error("no decision checkpoint")
	}
	close(inspected)
	if _, err = sub.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	catalog := cliCatalog{tools: cli}
	a.resources = map[string]*botResources{"a": {harness: h, cli: catalog}}
	meta := cliMetaTools{source: TaskContext{BotID: "a", ConversationID: int64(conv.ID())}, tools: catalog.selectTools([]*Extension{ext})}
	search, err := meta.search(ctx, []byte(`{"query":"decide"}`))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(search)
	if !strings.Contains(string(data), `decide\n`) {
		t.Fatalf("search: %s", data)
	}
	call := []byte(`{"name":"decide","arguments":` + input + `}`)
	result, err := meta.call(ctx, call)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(result)
	if !strings.Contains(string(got), "0.93") || calls.Load() != 2 {
		t.Fatal(string(got), calls.Load())
	}
	// Then failures stay private and cross-Bot or stale grants cannot spend.
	if _, err := meta.call(ctx, call); err == nil || strings.Contains(err.Error(), "private-error") || !strings.Contains(err.Error(), "429") {
		t.Fatal(err)
	}
	meta.source.BotID = "b"
	if _, err := meta.call(ctx, call); err == nil {
		t.Fatal("cross bot")
	}
	meta.source.BotID = "a"
	if _, err := meta.execute(ctx, "decide", []byte(`{"headers":{},`+input[1:])); err == nil {
		t.Fatal("override")
	}
	abort, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		select {
		case <-entered:
			stop()
		case <-abort.Done():
		}
	}()
	if _, err := meta.call(abort, call); err == nil || abort.Err() == nil {
		t.Fatal("cancel", err)
	}
	if _, err := meta.call(ctx, call); err == nil {
		t.Fatal("delivered after revocation")
	}
	for _, v := range []int32{0, 2} {
		version.Store(v)
		if _, err := meta.call(ctx, call); err == nil {
			t.Fatal("old grant")
		}
	}
	usage, err := conv.Usage(ctx)
	if err != nil || usage.Models["desk/route"].TotalTokens != 27 || len(usage.Tools) != 0 || calls.Load() != 5 {
		t.Fatal(usage, err, calls.Load())
	}
}
