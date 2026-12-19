package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/recally-io/dex/apps/web"
)

func TestUserSeesTheSameBotMascotInNativeAndWeb(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ id, name, asset string }{
		{"default", "Dex", "dex-avatar.png"},
		{"researcher", "Researcher", "bots/octopus.webp"},
		{"ops", "Operations", "bots/fox.webp"},
		{"writer", "Writer", "bots/bear.webp"},
		{"", "🐱Bot", "bots/hamster.webp"},
	} {
		image, ok := botAvatar(tc.id, tc.name, 20).(core.Image)
		if !ok {
			t.Fatalf("no embedded image for %q (%s)", tc.id, tc.name)
		}
		data := image.Source.Data
		if tc.id == "default" {
			if !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
				t.Fatal("Dex avatar is not a PNG")
			}
		} else if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
			t.Fatalf("mascot for %q is not a WebP image", tc.id)
		}
		response := httptest.NewRecorder()
		web.Handler().ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/assets/"+tc.asset, nil))
		if response.Code != http.StatusOK || !bytes.Equal(data, response.Body.Bytes()) {
			t.Fatalf("avatar for %q (%s) does not match %s", tc.id, tc.name, tc.asset)
		}
	}
}

func TestUserSeesCustomBotAvatarInNativeAndWeb(t *testing.T) {
	t.Parallel()
	uploaded := []byte("\x89PNG\r\n\x1a\nuploaded")
	for _, tc := range []struct {
		name     string
		id       string
		avatar   string
		uploaded []byte
		want     []byte
		asset    string
	}{
		{name: "chosen mascot", id: "ops", avatar: "mascot:cat", asset: "bots/cat.webp"},
		{name: "upload wins", id: "ops", avatar: "upload", uploaded: uploaded, want: uploaded},
		{name: "upload placeholder until fetched", id: "ops", avatar: "upload", asset: "bots/fox.webp"},
		{name: "default bot mascot", id: "default", avatar: "mascot:panda", asset: "bots/panda.webp"},
		{name: "unknown mascot falls back", id: "ops", avatar: "mascot:nope", asset: "bots/fox.webp"},
	} {
		image, ok := botAvatarFor(tc.id, "Operations", tc.avatar, tc.uploaded, 20).(core.Image)
		if !ok {
			t.Fatalf("%s: no image", tc.name)
		}
		want := tc.want
		if want == nil {
			response := httptest.NewRecorder()
			web.Handler().ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/assets/"+tc.asset, nil))
			if response.Code != http.StatusOK {
				t.Fatalf("%s: asset %s: %d", tc.name, tc.asset, response.Code)
			}
			want = response.Body.Bytes()
		}
		if !bytes.Equal(image.Source.Data, want) {
			t.Fatalf("%s: avatar bytes differ", tc.name)
		}
	}
}
