package engine

import (
	"context"
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/testutil/fakecodex"
)

func TestUserDiscoversOARModelsAndQuota(t *testing.T) {
	t.Parallel()
	bin, _ := writeFakeCodex(t, &fakecodex.Behavior{
		Models: []fakecodex.Model{
			{ID: "other"},
			{ID: "m", DisplayName: "Model", Default: true, EffortLevels: []string{"off", "high"}},
			{ID: "old", Hidden: true},
		},
		Config: map[string]any{"model": "m"},
		RateLimits: map[string]any{
			"limitId": "codex", "planType": "Pro", "rateLimitReachedType": "rate_limit_reached",
			"primary": map[string]any{"usedPercent": 25, "windowDurationMins": 1440, "resetsAt": 1767225600},
		},
	})
	a := coreEngine(t, Config{BaseEnv: map[string]string{"PATH": pathWith(bin)}})
	c := a.Catalog
	p := ProviderSettings{ID: "test-oar", API: "oar", Command: "oar", Args: "codex"}
	op, err := c.ConfigureAsync(t.Context(), []ProviderSettings{p})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatal(failures, err)
	}
	models, err := c.ListProviderModels(t.Context(), p)
	if err != nil || len(models) != 2 || models[0].ID != "m" || models[0].Name != "Model" || !models[0].SupportsImages || !models[0].Reasoning {
		t.Fatal(models, err)
	}
	q, err := c.CLIQuota(t.Context(), p.ID)
	wantReset := time.Unix(1767225600, 0).UTC().Format(time.RFC3339)
	if err != nil || !q.Supported || q.Plan != "Pro" || len(q.Windows) != 1 ||
		q.Windows[0] != (CLIQuotaWindow{Label: "Codex · 1 day", UsedPercent: 25, DurationMs: 86400000, ResetsAt: wantReset}) {
		t.Fatal(q, err)
	}
	data, err := json.Marshal(q)
	if err != nil || !strings.Contains(string(data), `"rateLimited":true`) || !strings.Contains(string(data), `"windows":[`) || strings.Contains(string(data), `"pools"`) {
		t.Fatalf("account quota: %s (%v)", data, err)
	}

	// An API-key account has no ChatGPT subscription windows.
	binKey, _ := writeFakeCodex(t, &fakecodex.Behavior{AccountType: "apiKey"})
	aKey := coreEngine(t, Config{BaseEnv: map[string]string{"PATH": pathWith(binKey)}})
	pKey := ProviderSettings{ID: "key-codex", API: "oar", Command: "oar", Args: "codex", Models: []string{"m"}}
	if _, err := aKey.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{pKey}); err != nil {
		t.Fatal(err)
	}
	if q, err := aKey.Catalog.CLIQuota(t.Context(), pKey.ID); err != nil || q.Supported || len(q.Windows) != 0 {
		t.Fatal(q, err)
	}

	// A rejected credential asks the owner to sign in again.
	binAuth, _ := writeFakeCodex(t, &fakecodex.Behavior{RateLimitsError: &fakecodex.RPCError{Message: "authentication required"}})
	aAuth := coreEngine(t, Config{BaseEnv: map[string]string{"PATH": pathWith(binAuth)}})
	pAuth := ProviderSettings{ID: "auth-codex", API: "oar", Command: "oar", Args: "codex", Models: []string{"m"}}
	if _, err := aAuth.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{pAuth}); err != nil {
		t.Fatal(err)
	}
	if _, err := aAuth.Catalog.CLIQuota(t.Context(), pAuth.ID); err == nil || !strings.Contains(err.Error(), "Log in") {
		t.Fatalf("reauth quota error = %v", err)
	}
}

func TestUserStreamsCodexWithImagesBridgeAndResume(t *testing.T) {
	t.Parallel()
	project := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "requests.log")
	bin, _ := writeFakeCodex(t, &fakecodex.Behavior{RequestLogFile: logPath})
	a := coreEngine(t, Config{
		CLITimeout: 15 * time.Second,
		BaseEnv:    map[string]string{"PATH": pathWith(bin)},
		OpenUpload: func(_ string, id string) (io.ReadCloser, Attachment, error) {
			if id == "first" {
				return io.NopCloser(strings.NewReader("first")), Attachment{MimeType: "image/png"}, nil
			}
			return io.NopCloser(strings.NewReader(id)), Attachment{MimeType: "text/plain"}, nil
		},
	})
	p := ProviderSettings{ID: "demo-cli", API: "oar", Command: "oar", Args: "codex", Models: []string{"m"}}
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{p})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatal(failures, err)
	}
	b, err := a.pinCLI(t.Context(), project)
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = "oar", "codex"
	b.bridge = &cliBridge{command: "dex", url: "http://example.invalid", token: "test-value", routing: "bridge enabled"}
	target := &CLITarget{Model: ModelRef{Provider: p.ID, ModelID: "m"}, ThinkingLevel: "high", Instructions: "bot instructions"}
	prompt := CLIPrompt{Request: CLIRequest{
		Target: target, EntryKind: "dex.user", Text: "-hello world\nline two\n\nAttached files:\n- /a\n- /notes.txt",
		Attachments: []Attachment{{ID: "first", Name: "A", Path: "/a"}, {ID: "notes", Name: "notes.txt", Path: "/notes.txt"}},
	}}
	var text strings.Builder
	hooks := fixtureCLIHooks(&b)
	answer, failure := a.PromptCLI(t.Context(), b, prompt, CLIStream{OnText: func(delta string) { text.WriteString(delta) }}, hooks)
	if failure != "" || answer != "new: -hello world" || text.String() != answer || b.ExternalID == "" {
		t.Fatalf("answer=%q stream=%q session=%q failure=%q", answer, text.String(), b.ExternalID, failure)
	}
	if data, err := os.ReadFile(filepath.Join(project, "cli-image-1")); err != nil || string(data) != "first" {
		t.Fatalf("captured image = %q, %v", data, err)
	}
	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(logData)
	for _, want := range []string{`"method":"thread/start"`, `"model":"m"`, `"model_reasoning_effort":"high"`, `bridge enabled`, `bot instructions`, `"DEX_MCP_TOKEN":"test-value"`} {
		if !strings.Contains(log, want) {
			t.Errorf("request log missing %s: %s", want, log)
		}
	}

	// The next turn resumes the Codex thread.
	b.ProcessGroup = 0
	prompt.Request.Text, prompt.Request.Attachments = "second", nil
	if _, failure := a.PromptCLI(t.Context(), b, prompt, CLIStream{}, fixtureCLIHooks(&b)); failure != "" {
		t.Fatal(failure)
	}
	logData, err = os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logData), `"method":"thread/resume"`) || !strings.Contains(string(logData), b.ExternalID) {
		t.Fatalf("resume request = %s", logData)
	}
}

func TestUserRetriesOARAfterOpenFailure(t *testing.T) {
	t.Parallel()
	project := t.TempDir()
	ready := filepath.Join(project, "ready")
	bin, _ := writeFakeCodex(t, &fakecodex.Behavior{FailIfMissing: ready})
	a := coreEngine(t, Config{CLITimeout: 15 * time.Second, BaseEnv: map[string]string{"PATH": pathWith(bin)}})
	p := ProviderSettings{ID: "retry-cli", API: "oar", Command: "oar", Args: "codex", Models: []string{"m"}}
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{p})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatal(failures, err)
	}
	b, err := a.pinCLI(t.Context(), project)
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = "oar", "codex"
	target := &CLITarget{Model: ModelRef{Provider: p.ID, ModelID: "m"}}
	prompt := CLIPrompt{Request: CLIRequest{Target: target, EntryKind: "dex.user", Text: "first"}}
	hooks := fixtureCLIHooks(&b)
	_, failure := a.PromptCLI(t.Context(), b, prompt, CLIStream{}, hooks)
	if !strings.Contains(failure, "offline") || b.ProcessGroup != 0 || b.ExternalID != "" {
		t.Fatalf("failure=%q group=%d session=%q", failure, b.ProcessGroup, b.ExternalID)
	}
	if err := os.WriteFile(ready, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, failure := a.PromptCLI(t.Context(), b, prompt, CLIStream{}, fixtureCLIHooks(&b)); failure != "" || b.ExternalID == "" {
		t.Fatalf("retry failure=%q session=%q", failure, b.ExternalID)
	}
}

func TestUserDiscardsOARSessionOnTurnFailure(t *testing.T) {
	t.Parallel()
	project := t.TempDir()
	bin, _ := writeFakeCodex(t, &fakecodex.Behavior{TurnFailure: "quota exceeded"})
	a := coreEngine(t, Config{CLITimeout: 15 * time.Second, BaseEnv: map[string]string{"PATH": pathWith(bin)}})
	p := ProviderSettings{ID: "fail-cli", API: "oar", Command: "oar", Args: "codex", Models: []string{"m"}}
	if _, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	b, err := a.pinCLI(t.Context(), project)
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = "oar", "codex"
	target := &CLITarget{Model: ModelRef{Provider: p.ID, ModelID: "m"}}
	_, failure := a.PromptCLI(t.Context(), b, CLIPrompt{Request: CLIRequest{Target: target, EntryKind: "dex.user", Text: "fail"}}, CLIStream{}, fixtureCLIHooks(&b))
	if !strings.Contains(failure, "quota exceeded") || b.ExternalID != "" || b.ProcessGroup != 0 {
		t.Fatalf("failure=%q session=%q group=%d", failure, b.ExternalID, b.ProcessGroup)
	}
}

func TestUserNeedsAnAvailableBridgeForAnotherRunner(t *testing.T) {
	t.Parallel()
	bin, _ := writeFakeCodex(t, nil)
	a := coreEngine(t, Config{CLITimeout: 15 * time.Second, BaseEnv: map[string]string{"PATH": pathWith(bin)}})
	p := ProviderSettings{ID: "bridge-cli", API: "oar", Command: "oar", Args: "codex", Models: []string{"m"}}
	if _, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	b, err := a.pinCLI(t.Context(), project)
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = "oar", "codex"
	b.project = CLIToolProject{RunnerID: "other", Remote: true}
	target := &CLITarget{Model: ModelRef{Provider: p.ID, ModelID: "m"}}
	_, failure := a.PromptCLI(t.Context(), b, CLIPrompt{Request: CLIRequest{Target: target, EntryKind: "dex.user", Text: "hello"}}, CLIStream{}, fixtureCLIHooks(&b))
	if !strings.Contains(failure, "Dex MCP bridge") {
		t.Fatal(failure)
	}
	if _, err := os.Stat(filepath.Join(project, "cli-prompts")); !os.IsNotExist(err) {
		t.Fatalf("unexpected launch: %v", err)
	}
}

func TestUserGetsConfirmedAnswerAfterCLIProviderRemoval(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	started, release := make(chan struct{}), make(chan struct{})
	a := coreEngine(t, Config{CLITurn: func(ctx context.Context, r CLIRequest, _ CLIStream) (string, string) {
		if r.RequestID == "active" {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return "", "cancelled"
			}
		}
		if r.RequestID == "queued" && r.Target != nil {
			t.Error("removed provider still executable")
		}
		return "saved " + r.RequestID, ""
	}})
	if _, err := a.Catalog.ConfigureAsync(ctx, []ProviderSettings{{ID: "saved", API: "oar", Command: "oar", Args: "codex", Models: []string{"m"}}}); err != nil {
		t.Fatal(err)
	}
	opts := Options{CLI: true, Model: ModelRef{Provider: "saved", ModelID: "m"}}
	ref := coreCreate(t, a, "alpha", opts)
	submit := func(id string) *Submission {
		s, err := a.Submit(ctx, ref, Input{Options: opts, Kind: "message", RequestID: id, Content: "prompt", Origin: "web"})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := submit("active")
	select {
	case <-started:
	case <-time.After(15 * time.Second):
		t.Fatal("turn never started")
	}
	second := submit("queued")
	_, err := a.Catalog.ConfigureAsync(ctx, nil)
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	coreWait(t, first)
	if got := coreWait(t, second); got.Answer != "saved queued" {
		t.Fatalf("missing confirmed answer: %+v", got)
	}
}

func TestUserSeesCodexModelDiscoveryFailure(t *testing.T) {
	t.Parallel()
	bin, _ := writeFakeCodex(t, &fakecodex.Behavior{ModelListError: &fakecodex.RPCError{Code: -32601, Message: "Method not found"}})
	a := coreEngine(t, Config{BaseEnv: map[string]string{"PATH": pathWith(bin)}})
	p := ProviderSettings{ID: "missing-models", API: "oar", Command: "oar", Args: "codex"}
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{p})
	if err != nil {
		t.Fatal(err)
	}
	failures, err := op.Wait(t.Context())
	if err != nil || len(failures) == 0 || !strings.Contains(failures[p.ID], "Method not found") {
		t.Fatalf("discovery failures = %v, err=%v", failures, err)
	}
	if _, err := a.Catalog.ListProviderModels(t.Context(), p); err == nil || !strings.Contains(err.Error(), "Method not found") {
		t.Fatalf("list models error = %v", err)
	}
}

var _ = slices.Equal[[]int]
