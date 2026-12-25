package app_test

import (
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"strings"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/app"
)

func TestUserPreviewsFromConnectedCLI(t *testing.T) {
	t.Parallel()
	// Given a signed-in Owner with a local Connected CLI.
	token := uuid.NewV4().String()
	cfg := app.Config{DataDir: t.TempDir(), Token: token, ListenAddr: netip.MustParseAddrPort("127.0.0.1:18888")}
	d := startDexWith(t, cfg)
	client := d.srv.Client()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client.Jar = jar
	d.must(t, http.MethodPost, "/api/session", map[string]string{"token": token}, nil, 204)
	registerCLIProvider(t, d)
	set := func(origin, domain string, want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, d.srv.URL+"/api/settings/preview", strings.NewReader(`{"domain":"`+domain+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "dex.example.test"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("save from %s got %d want %d", origin, resp.StatusCode, want)
		}
	}
	// When the Owner saves on the HTTPS console and a CLI calls expose.
	const console = "https://dex.example.test"
	set("http://dex.example.test", "preview.example.test", 403)
	set(console, "example.test", 400)
	set(console, "preview.example.test", 204)
	project := t.TempDir()
	release := holdCLIMCP(t, project)
	id := newMachineCLISession(t, d, "", project)
	turn := d.send(t, id, "Preview my app")
	mcp := connectCLIMCP(t, awaitCLIMCP(t, project))
	args := map[string]any{"port": 5173}
	got := requireCLIToolText(t, mcp, "expose", args)
	if !strings.Contains(got, ".preview.example.test") || !strings.Contains(got, "expiresAt") {
		t.Fatalf("missing URL or expiration: %s", got)
	}
	requireCLIToolError(t, mcp, "expose", map[string]any{"port": 18888}, "Dex listener")
	requireCLIToolError(t, mcp, "expose", map[string]any{"port": 5173, "runnerId": "missing"}, "does not exist")
	// Then disabling previews blocks the tool in the same active grant.
	set(console, "", 204)
	requireCLIToolError(t, mcp, "expose", args, "unavailable")
	finishCLIMCP(t, release, d, turn)
}
