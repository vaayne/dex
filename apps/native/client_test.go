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
