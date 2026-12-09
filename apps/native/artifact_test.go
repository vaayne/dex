package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
	"uuid"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/recally-io/dex/internal/api"
)

func TestUserSavesAnArtifactFromAnAuthenticatedRemoteWorkspace(t *testing.T) {
	t.Parallel()
	const token = "artifact-qa-token"
	const name = "notes #1.txt"
	const contents = "Workspace notes"
	dir := t.TempDir()
	// Given a file from before Versions, which Dex upgrades at start.
	writeLegacyNote(t, dir, "default", name, contents)
	dex := startNativeDexInDir(t, token, dir)
	var id string
	checked := make(chan bool, 1)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id != "" && r.URL.Path == "/api/bots/default/artifacts/"+id+"/versions/1" {
			checked <- r.Header.Get("Authorization") == "Bearer "+token && r.URL.RawQuery == ""
		}
		dex.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(func() { remote.CloseClientConnections(); remote.Close() })
	client := &workspaceClient{origin: remote.URL, token: token}
	var list api.ListArtifacts200JSONResponse
	if err := client.doJSON(t.Context(), http.MethodGet, "/api/bots/default/artifacts", nil, &list); err != nil || len(list.Artifacts) != 1 {
		t.Fatalf("artifacts=%+v err=%v", list, err)
	}
	id = list.Artifacts[0].Id
	app := desktopTestWorkspace(t, client)
	dest := filepath.Join(t.TempDir(), name)
	app.SaveFile = func(nsgotest.FileSave) string { return dest }
	app.WaitFor("role:button Artifacts", 10*time.Second)
	app.Press("role:button Artifacts")
	app.WaitFor("text:"+name, 15*time.Second)
	embeddedReady(app)
	app.Emit(workspaceView, "hostMessage", `{"op":"saveArtifact","botId":"default","artifactId":"`+id+`","version":1}`)
	if !waitQuickAsk(t, checked) {
		t.Fatal("the download did not use a Bearer header on the workspace API")
	}
	app.WaitUntil(10*time.Second, func() bool { data, err := os.ReadFile(dest); return err == nil && string(data) == contents })
	if len(app.Saves) != 1 || app.Saves[0].Name != name || len(app.OpenedURLs) != 0 {
		t.Fatalf("save requests = %+v; opened browser URLs = %d", app.Saves, len(app.OpenedURLs))
	}
}

func TestUserOpensArtifactsForTheActiveBotAfterSwitching(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dex := startNativeDexInDir(t, "", dir)
	remote := httptest.NewServer(dex.Handler())
	t.Cleanup(func() { remote.CloseClientConnections(); remote.Close() })
	client := &workspaceClient{origin: remote.URL}
	var other api.Bot
	if err := client.doJSON(t.Context(), http.MethodPost, "/api/bots", api.CreateBotInput{Name: "Workshop"}, &other); err != nil {
		t.Fatal(err)
	}
	const first, second = "dex-notes.txt", "workshop-notes.txt"
	writeVersionNote(t, dir, "default", first)
	writeVersionNote(t, dir, other.ID, second)
	app := desktopTestWorkspace(t, client)
	for _, step := range []struct{ bot, want, other string }{
		{"Dex", first, second}, {"Workshop", second, first}, {"Dex", first, second},
	} {
		row := "id:desktop-sidebar >> role:button " + step.bot
		app.WaitFor(row, 10*time.Second)
		app.AccessibilityAction(row, core.ActionActivate)
		app.WaitFor("id:route-header >> text:"+step.bot, 10*time.Second)
		app.Press("role:button Artifacts")
		app.WaitFor("text:"+step.want, 10*time.Second)
		if app.Exists("text:" + step.other) {
			t.Fatalf("%s artifacts still show %s", step.bot, step.other)
		}
		app.Press("role:button Cancel")
		app.WaitForGone("text:"+step.want, 10*time.Second)
	}
}

// writeLegacyNote writes a file in the flat artifacts directory of a Bot before Dex starts.
func writeLegacyNote(t *testing.T, dir, bot, name, contents string) {
	t.Helper()
	folder := filepath.Join(dir, "agents", bot, "artifacts")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, name), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

// writeVersionNote writes version 1 of an Artifact in the directory layout and returns the path of its file.
func writeVersionNote(t *testing.T, dir, bot, name string) (id, path string) {
	t.Helper()
	id = uuid.NewV7().String()
	root := filepath.Join(dir, "agents", bot, "artifacts", id)
	path = filepath.Join(root, "1", "file", name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	meta := `{"fileName":` + strconv.Quote(name) + `,"size":1,"createdAt":"2026-01-02T03:04:05Z"}`
	for file, body := range map[string]string{
		filepath.Join(root, "artifact.json"):  `{"name":` + strconv.Quote(name) + `,"createdAt":"2026-01-02T03:04:05Z"}`,
		filepath.Join(root, "1", "meta.json"): meta,
		path:                                  name,
	} {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return id, path
}
