package main

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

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
	if !errors.Is(err, bot.ErrAvatarTooLarge) || data != nil {
		t.Fatalf("oversized fetch = %d bytes, err %v", len(data), err)
	}
}

func TestMainPreviewsRequireOptIn(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("mainPreviews") == "true" {
			_, _ = w.Write([]byte(`{"mainPreviews":[{"botId":"default","unread":true}]}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)
	client := &workspaceClient{origin: server.URL}
	for _, enabled := range []bool{false, true, false} {
		board, err := client.GetBoardAttention(t.Context(), enabled)
		if err != nil {
			t.Fatal(err)
		}
		if (board.MainPreviews != nil) != enabled {
			t.Fatalf("mainPreviews=%t: %+v", enabled, board)
		}
	}
}
