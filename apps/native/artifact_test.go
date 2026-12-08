package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestUserSavesAnArtifactFromAnAuthenticatedRemoteWorkspace(t *testing.T) {
	t.Parallel()
	const token = "artifact-qa-token"
	const name = "notes #1.txt"
	const contents = "Workspace notes"
	dir := t.TempDir()
	dex := startNativeDexInDir(t, token, dir)
	artifacts := filepath.Join(dir, "agents", "default", "artifacts")
	if err := os.MkdirAll(artifacts, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifacts, name), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	checked := make(chan bool, 1)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/bots/default/artifacts/"+name {
			checked <- r.Header.Get("Authorization") == "Bearer "+token && r.URL.RawQuery == ""
		}
		dex.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(func() { remote.CloseClientConnections(); remote.Close() })
	app := desktopTestWorkspace(t, &workspaceClient{origin: remote.URL, token: token})
	dest := filepath.Join(t.TempDir(), name)
	app.SaveFile = func(nsgotest.FileSave) string { return dest }
	app.WaitFor("role:button Artifacts", 10*time.Second)
	app.Press("role:button Artifacts")
	app.WaitFor("text:"+name, 15*time.Second)
	app.Press("role:button Save")
	if !waitQuickAsk(t, checked) {
		t.Fatal("the download did not use a Bearer header on the workspace API")
	}
	app.WaitUntil(10*time.Second, func() bool { data, err := os.ReadFile(dest); return err == nil && string(data) == contents })
	if len(app.Saves) != 1 || app.Saves[0].Name != name || len(app.OpenedURLs) != 0 {
		t.Fatalf("save requests = %+v; opened browser URLs = %d", app.Saves, len(app.OpenedURLs))
	}
}

func TestUserArtifactLinkUsesOneOriginRelativeFile(t *testing.T) {
	t.Parallel()
	bot, name, ok := parseArtifactLink("/api/bots/default/artifacts/notes%20%231.txt")
	if !ok || bot != "default" || name != "notes #1.txt" {
		t.Fatalf("artifact link = %q, %q, %v", bot, name, ok)
	}
	for _, raw := range []string{"https://example.com/api/bots/default/artifacts/notes.txt", "/api/bots/default/artifacts/%2e%2e", "/api/bots/default/artifacts/a%2fb", "/api/bots/default/artifacts/name?x=y"} {
		if _, _, ok := parseArtifactLink(raw); ok {
			t.Fatalf("accepted a non-artifact link: %q", raw)
		}
	}
}
