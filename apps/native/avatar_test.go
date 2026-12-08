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
