//go:build !js

package main

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/apitypes"
	"github.com/vaayne/dex/internal/bloub"
	"github.com/vaayne/dex/internal/bot"
)

func TestUserDownloadsBotAvatarWithWorkspaceCredentialsAndETag(t *testing.T) {
	t.Parallel()
	// Given a workspace with a protected avatar and a known ETag.
	image, err := bot.RenderBloubPNG(bot.ResolveBloubAvatar("default", "Dex", ""), 64)
	if err != nil {
		t.Fatal(err)
	}
	const etag = `"nexo"`
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/bots/{botID}/avatar-image", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("botID") != "a/b" || r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write(image)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client := &workspaceClient{origin: server.URL, token: "test-token"}

	// When the client fetches the image, it receives the bytes and ETag.
	data, tag, err := client.GetBotAvatarImage(t.Context(), "a/b", "")
	if err != nil || tag != etag || !bytes.Equal(data, image) {
		t.Fatalf("first fetch = %d bytes, ETag %q, err %v", len(data), tag, err)
	}

	// Then revalidation of the same image needs no body.
	data, tag, err = client.GetBotAvatarImage(t.Context(), "a/b", tag)
	if err != nil || tag != etag || data != nil {
		t.Fatalf("revalidation = %d bytes, ETag %q, err %v", len(data), tag, err)
	}
}

func TestUserFallsBackWhenUploadedBotAvatarIsOversized(t *testing.T) {
	t.Parallel()
	// Given a workspace that streams an oversized avatar.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, bot.AvatarMaxSize+1))
	}))
	t.Cleanup(server.Close)

	// When the client fetches it, it rejects the image so callers can fall back.
	client := &workspaceClient{origin: server.URL}
	data, _, err := client.GetBotAvatarImage(t.Context(), "default", "")
	if !errors.Is(err, bot.ErrAvatarTooLarge) || !errors.Is(err, bloub.ErrAvatarTooLarge) || data != nil {
		t.Fatalf("oversized fetch = %d bytes, err %v", len(data), err)
	}
}

func TestWorkspaceClientSettingsModelsBotsSeenAndQuota(t *testing.T) {
	t.Parallel()

	var (
		updateBodies        []string
		contextWindowBodies []string
		seenPath            string
	)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"apis":{},"builtins":[],"contextWindow":64000,"providerGroups":[],"providers":[],"quietHours":{"start":"","end":""}}`))
	})
	mux.HandleFunc("GET /api/models", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"models":[{"id":"claude-sonnet-4-5","name":"Claude Sonnet","provider":"anthropic","input":["text"],"reasoning":true,"thinkingLevels":["low","high"]}]}`))
	})
	mux.HandleFunc("GET /api/bots/{botID}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"` + r.PathValue("botID") + `","name":"Dex","provider":"anthropic","modelId":"claude-sonnet-4-5","thinkingLevel":"high","fallbackProvider":"","fallbackModelId":"","instructions":"","workdir":{"runnerId":"","path":""}}`))
	})
	mux.HandleFunc("POST /api/bots", func(w http.ResponseWriter, r *http.Request) {
		var in apitypes.CreateBotInput
		if err := json.UnmarshalRead(r.Body, &in); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"bot-2","name":"` + in.Name + `","provider":"","modelId":"","thinkingLevel":"","fallbackProvider":"","fallbackModelId":"","instructions":"","workdir":{"runnerId":"","path":""}}`))
	})
	mux.HandleFunc("PUT /api/bots/{botID}", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		updateBodies = append(updateBodies, string(raw))
		_, _ = w.Write([]byte(`{"id":"` + r.PathValue("botID") + `","name":"Dex","provider":"anthropic","modelId":"claude-sonnet-4-5","thinkingLevel":"high","fallbackProvider":"","fallbackModelId":"","instructions":"","workdir":{"runnerId":"","path":""}}`))
	})
	mux.HandleFunc("PUT /api/settings/context-window", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		contextWindowBodies = append(contextWindowBodies, string(raw))
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/bots/{botID}/sessions/{sessionID}/seen", func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/settings/providers/{providerID}/quota", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("providerID") != "claude-main" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"supported":true,"rateLimited":false,"windows":[{"usedPercent":42.5}]}`))
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client := &workspaceClient{origin: server.URL, token: "tok"}

	settings, err := client.GetSettings(t.Context())
	if err != nil || settings.ContextWindow == nil || *settings.ContextWindow != 64000 {
		t.Fatalf("GetSettings = %+v, %v", settings, err)
	}

	models, err := client.ListModels(t.Context())
	if err != nil || len(models) != 1 || models[0].Id != "claude-sonnet-4-5" {
		t.Fatalf("ListModels = %+v, %v", models, err)
	}

	gotBot, err := client.GetBot(t.Context(), "default")
	if err != nil || botIDValue(*gotBot) != "default" {
		t.Fatalf("GetBot = %+v, %v", gotBot, err)
	}

	created, err := client.CreateBot(t.Context(), apitypes.CreateBotInput{Name: "Writer"})
	if err != nil || botIDValue(*created) != "bot-2" || created.Name != "Writer" {
		t.Fatalf("CreateBot = %+v, %v", created, err)
	}

	// UpdateBot: omitted ContextWindow must NOT send null; explicit null and number must be sent verbatim.
	updated, err := client.UpdateBot(t.Context(), "default", apitypes.BotInput{Name: "Dex", Provider: "anthropic", ModelId: "claude-sonnet-4-5"})
	if err != nil || botIDValue(*updated) != "default" || updated.ModelId != "claude-sonnet-4-5" {
		t.Fatalf("UpdateBot(omit) = %+v, %v", updated, err)
	}
	if _, err := client.UpdateBot(t.Context(), "default", apitypes.BotInput{Name: "Dex", Provider: "anthropic", ModelId: "claude-sonnet-4-5", ContextWindow: jsontext.Value("null")}); err != nil {
		t.Fatalf("UpdateBot(null): %v", err)
	}
	if _, err := client.UpdateBot(t.Context(), "default", apitypes.BotInput{Name: "Dex", Provider: "anthropic", ModelId: "claude-sonnet-4-5", ContextWindow: jsontext.Value("128000")}); err != nil {
		t.Fatalf("UpdateBot(128000): %v", err)
	}
	if len(updateBodies) != 3 {
		t.Fatalf("updateBodies count = %d, want 3", len(updateBodies))
	}
	if strings.Contains(updateBodies[0], "contextWindow") {
		t.Errorf("omitted ContextWindow leaked into wire JSON: %s", updateBodies[0])
	}
	if !strings.Contains(updateBodies[1], `"contextWindow":null`) {
		t.Errorf("explicit null ContextWindow missing from wire JSON: %s", updateBodies[1])
	}
	if !strings.Contains(updateBodies[2], `"contextWindow":128000`) {
		t.Errorf("explicit 128000 ContextWindow missing from wire JSON: %s", updateBodies[2])
	}

	if err := client.SetContextWindow(t.Context(), new(int64(128000))); err != nil {
		t.Fatalf("SetContextWindow(128000): %v", err)
	}
	if err := client.SetContextWindow(t.Context(), nil); err != nil {
		t.Fatalf("SetContextWindow(nil): %v", err)
	}
	if len(contextWindowBodies) != 2 || contextWindowBodies[0] != `{"contextWindow":128000}` || contextWindowBodies[1] != `{"contextWindow":null}` {
		t.Fatalf("SetContextWindow payloads = %v", contextWindowBodies)
	}

	if err := client.MarkSessionSeen(t.Context(), "default", 42); err != nil {
		t.Fatalf("MarkSessionSeen: %v", err)
	}
	if seenPath != "/api/bots/default/sessions/42/seen" {
		t.Fatalf("seenPath = %q", seenPath)
	}

	quota, err := client.GetProviderQuota(t.Context(), "claude-main")
	if err != nil || !quota.Supported || len(quota.Windows) != 1 || quota.Windows[0].UsedPercent != 42.5 {
		t.Fatalf("GetProviderQuota = %+v, %v", quota, err)
	}
}

func TestWorkspaceClientPromptsAndSystemMethods(t *testing.T) {
	t.Parallel()
	var seenLogsQuery string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/settings/prompts", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"prompts":[{"id":"p1","name":"review"}]}`)
	})
	mux.HandleFunc("GET /api/settings/prompts/p1", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"p1","name":"review","body":"Check carefully"}`)
	})
	mux.HandleFunc("POST /api/settings/prompts", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"p2","name":"ship","body":"Ship cleanly"}`)
	})
	mux.HandleFunc("PUT /api/settings/prompts/p1", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":"conflict"}`)
	})
	mux.HandleFunc("DELETE /api/settings/prompts/p1", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"ok","version":"0.36.0","dataDir":"/tmp/dex","startedAt":1,"runtimeReady":true}`)
	})
	mux.HandleFunc("GET /api/system/status", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"version":"0.36.0","state":"idle","updateChannel":"stable","updateAvailable":false,"startedAt":1,"capability":{"supported":false,"canRestart":true},"backups":[]}`)
	})
	mux.HandleFunc("GET /api/system/logs", func(w http.ResponseWriter, r *http.Request) {
		seenLogsQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"entries":[{"seq":1,"level":"INFO","message":"hello","time":1}]}`)
	})
	mux.HandleFunc("PUT /api/system/settings", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"version":"0.36.0","state":"idle","updateChannel":"prerelease","updateAvailable":false,"startedAt":1,"capability":{"supported":false,"canRestart":true},"backups":[]}`)
	})
	mux.HandleFunc("POST /api/system/check-update", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"version":"0.36.0","state":"checking","updateChannel":"stable","updateAvailable":false,"startedAt":1,"capability":{"supported":false,"canRestart":true},"backups":[]}`)
	})
	mux.HandleFunc("POST /api/system/upgrade", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"version":"0.36.0","state":"downloading","updateChannel":"stable","updateAvailable":true,"startedAt":1,"capability":{"supported":true,"canRestart":true},"backups":[]}`)
	})
	mux.HandleFunc("POST /api/system/restart", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"version":"0.36.0","state":"restarting","updateChannel":"stable","updateAvailable":false,"startedAt":1,"capability":{"supported":true,"canRestart":true},"backups":[]}`)
	})
	mux.HandleFunc("POST /api/system/cancel", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"version":"0.36.0","state":"idle","updateChannel":"stable","updateAvailable":false,"startedAt":1,"capability":{"supported":true,"canRestart":true},"backups":[]}`)
	})
	mux.HandleFunc("POST /api/system/backup", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"name":"control-1.sqlite","sizeBytes":100,"createdAt":1}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client := &workspaceClient{origin: srv.URL}

	list, err := client.ListPrompts(t.Context())
	if err != nil || len(list) != 1 || list[0].Name != "review" {
		t.Fatalf("ListPrompts = %+v, %v", list, err)
	}
	got, err := client.GetPrompt(t.Context(), "p1")
	if err != nil || got.Body != "Check carefully" {
		t.Fatalf("GetPrompt = %+v, %v", got, err)
	}
	created, err := client.CreatePrompt(t.Context(), apitypes.PromptInput{Name: "ship", Body: "Ship cleanly"})
	if err != nil || created.Id != "p2" {
		t.Fatalf("CreatePrompt = %+v, %v", created, err)
	}
	err = client.UpdatePrompt(t.Context(), "p1", apitypes.PromptUpdate{Name: "review", Body: "x"})
	var conflict *workspaceConflictError
	if !errors.As(err, &conflict) || conflict.Status != http.StatusConflict {
		t.Fatalf("UpdatePrompt conflict = %v, want 409", err)
	}
	if err := client.DeletePrompt(t.Context(), "p1"); err != nil {
		t.Fatalf("DeletePrompt: %v", err)
	}
	health, err := client.GetHealth(t.Context())
	if err != nil || health.DataDir != "/tmp/dex" {
		t.Fatalf("GetHealth = %+v, %v", health, err)
	}
	status, err := client.GetSystemStatus(t.Context())
	if err != nil || status.Version != "0.36.0" {
		t.Fatalf("GetSystemStatus = %+v, %v", status, err)
	}
	logs, err := client.GetSystemLogs(t.Context(), 200)
	if err != nil || len(logs.Entries) != 1 || seenLogsQuery != "limit=200" {
		t.Fatalf("GetSystemLogs = %+v query=%q err=%v", logs, seenLogsQuery, err)
	}
	ch, err := client.UpdateSystemSettings(t.Context(), apitypes.Prerelease)
	if err != nil || ch.UpdateChannel != apitypes.Prerelease {
		t.Fatalf("UpdateSystemSettings = %+v, %v", ch, err)
	}
	chk, err := client.CheckSystemUpdate(t.Context())
	if err != nil || chk.State != apitypes.SystemStatusStateChecking {
		t.Fatalf("CheckSystemUpdate = %+v, %v", chk, err)
	}
	ver := "v0.37.0"
	upg, err := client.UpgradeSystem(t.Context(), &ver, false)
	if err != nil || upg.State != apitypes.SystemStatusStateDownloading {
		t.Fatalf("UpgradeSystem = %+v, %v", upg, err)
	}
	rst, err := client.RestartSystem(t.Context(), false)
	if err != nil || rst.State != apitypes.SystemStatusStateRestarting {
		t.Fatalf("RestartSystem = %+v, %v", rst, err)
	}
	cxl, err := client.CancelSystemOperation(t.Context())
	if err != nil || cxl.State != apitypes.SystemStatusStateIdle {
		t.Fatalf("CancelSystemOperation = %+v, %v", cxl, err)
	}
	bak, err := client.BackupSystemDatabase(t.Context())
	if err != nil || bak.Name != "control-1.sqlite" {
		t.Fatalf("BackupSystemDatabase = %+v, %v", bak, err)
	}
}

func TestWorkspaceClientProviderAndRunnerMethods(t *testing.T) {
	t.Parallel()
	var seenExclude string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/settings/runners", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"runners":[{"id":"r1","name":"Mac Mini","kind":"runner","config":{},"secretSet":false,"createdAt":1,"updatedAt":1}]}`)
	})
	mux.HandleFunc("GET /api/models", func(w http.ResponseWriter, r *http.Request) {
		seenExclude = r.URL.Query().Get("excludeProvider")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"models":[{"provider":"openai","id":"gpt-5","name":"GPT-5","thinkingLevels":[]}]}`)
	})
	mux.HandleFunc("PUT /api/settings/providers/ollama", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"ollama","name":"Ollama","api":"openai-completions","baseUrl":"http://127.0.0.1:11434/v1","keySet":false,"models":[]}`)
	})
	mux.HandleFunc("DELETE /api/settings/providers/ollama", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/settings/provider-models", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"models":[{"id":"qwen3","name":"Qwen 3"}]}`)
	})
	mux.HandleFunc("PUT /api/settings/provider-groups", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client := &workspaceClient{origin: srv.URL}

	runners, err := client.ListRunners(t.Context())
	if err != nil || len(runners) != 1 || runners[0].Name != "Mac Mini" {
		t.Fatalf("ListRunners = %+v, %v", runners, err)
	}
	models, err := client.ListModelsExcludingProvider(t.Context(), "ollama")
	if err != nil || len(models) != 1 || seenExclude != "ollama" {
		t.Fatalf("ListModelsExcludingProvider = %+v exclude=%q err=%v", models, seenExclude, err)
	}
	name := "Ollama"
	saved, err := client.SetProvider(t.Context(), "ollama", apitypes.ProviderInput{Api: "openai-completions", Name: &name})
	if err != nil || saved.Id != "ollama" {
		t.Fatalf("SetProvider = %+v, %v", saved, err)
	}
	discovered, err := client.ListProviderModels(t.Context(), apitypes.ProviderModelsInput{Api: "openai-completions"})
	if err != nil || len(discovered) != 1 || discovered[0].Id != "qwen3" {
		t.Fatalf("ListProviderModels = %+v, %v", discovered, err)
	}
	if err := client.SetProviderGroups(t.Context(), []apitypes.ProviderGroup{{Runtime: "claude", Members: []string{"a", "b"}}}); err != nil {
		t.Fatalf("SetProviderGroups: %v", err)
	}
	if err := client.DeleteProvider(t.Context(), "ollama"); err != nil {
		t.Fatalf("DeleteProvider: %v", err)
	}
}

func TestWorkspaceClientRunnerAdminAndPreviewMethods(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/settings/runners", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"r1","name":"Box","kind":"ssh","config":{"host":"box.test"},"secretSet":false,"createdAt":1,"updatedAt":1}`)
	})
	mux.HandleFunc("PUT /api/settings/runners/r1", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"r1","name":"Box2","kind":"ssh","config":{"host":"box.test"},"secretSet":false,"createdAt":1,"updatedAt":2}`)
	})
	mux.HandleFunc("DELETE /api/settings/runners/r1", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/settings/runners/r1/test", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"platform":"linux"}`)
	})
	mux.HandleFunc("POST /api/settings/runners/probe", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"platform":"darwin"}`)
	})
	mux.HandleFunc("GET /api/settings/runners/ssh-config", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"hosts":[{"alias":"dev"}],"identityFiles":[]}`)
	})
	mux.HandleFunc("POST /api/settings/runners/r1/pairing", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":"ABCDEFGHIJ0123456789"}`)
	})
	mux.HandleFunc("DELETE /api/settings/runners/r1/pairing", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/settings/runners/r1/forget-host-key", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/settings/preview", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"domain":""}`)
	})
	mux.HandleFunc("PUT /api/settings/preview", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"domain":"preview.example.com"}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client := &workspaceClient{origin: srv.URL}

	created, err := client.CreateRunner(t.Context(), apitypes.RunnerInput{Kind: apitypes.RunnerKindSsh, Name: "Box"})
	if err != nil || created.Id != "r1" {
		t.Fatalf("CreateRunner = %+v, %v", created, err)
	}
	updated, err := client.UpdateRunner(t.Context(), "r1", apitypes.RunnerInput{Kind: apitypes.RunnerKindSsh, Name: "Box2"})
	if err != nil || updated.Name != "Box2" {
		t.Fatalf("UpdateRunner = %+v, %v", updated, err)
	}
	res, err := client.TestRunner(t.Context(), "r1")
	if err != nil || !res.Ok {
		t.Fatalf("TestRunner = %+v, %v", res, err)
	}
	prb, err := client.ProbeRunner(t.Context(), apitypes.RunnerProbeInput{Kind: apitypes.RunnerKindSsh})
	if err != nil || !prb.Ok {
		t.Fatalf("ProbeRunner = %+v, %v", prb, err)
	}
	cfg, err := client.DiscoverSSHConfig(t.Context())
	if err != nil || len(cfg.Hosts) != 1 || cfg.Hosts[0].Alias != "dev" {
		t.Fatalf("DiscoverSSHConfig = %+v, %v", cfg, err)
	}
	code, err := client.IssueRunnerCode(t.Context(), "r1")
	if err != nil || code.Code != "ABCDEFGHIJ0123456789" {
		t.Fatalf("IssueRunnerCode = %+v, %v", code, err)
	}
	if err := client.RevokeRunner(t.Context(), "r1"); err != nil {
		t.Fatalf("RevokeRunner: %v", err)
	}
	if err := client.ForgetRunnerHostKey(t.Context(), "r1"); err != nil {
		t.Fatalf("ForgetRunnerHostKey: %v", err)
	}
	if err := client.DeleteRunner(t.Context(), "r1"); err != nil {
		t.Fatalf("DeleteRunner: %v", err)
	}
	prev, err := client.GetPreviewSettings(t.Context())
	if err != nil || prev.Domain != "" {
		t.Fatalf("GetPreviewSettings = %+v, %v", prev, err)
	}
	savedPrev, err := client.SetPreviewSettings(t.Context(), "preview.example.com")
	if err != nil || savedPrev.Domain != "preview.example.com" {
		t.Fatalf("SetPreviewSettings = %+v, %v", savedPrev, err)
	}
}
