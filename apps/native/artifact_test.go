package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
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
		if id != "" && r.URL.Path == "/api/artifacts/"+id+"/versions/1" {
			checked <- r.Header.Get("Authorization") == "Bearer "+token && r.URL.RawQuery == ""
		}
		dex.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(func() { remote.CloseClientConnections(); remote.Close() })
	client := &workspaceClient{origin: remote.URL, token: token}
	var list api.ListArtifacts200JSONResponse
	if err := client.doJSON(t.Context(), http.MethodGet, "/api/artifacts?botId=default", nil, &list); err != nil || len(list.Artifacts) != 1 {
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

func TestUserSavesAnEarlierArtifactVersionFromTheVersionList(t *testing.T) {
	t.Parallel()
	const name = "plan.txt"
	dir := t.TempDir()
	// Given an Artifact with two Versions.
	id, _ := writeVersionNote(t, dir, "default", name)
	writeNoteVersion(t, dir, id, 2, "default", name, "second")
	dex := startNativeDexInDir(t, "", dir)
	var savedV1 atomic.Bool
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/versions/1") {
			savedV1.Store(true)
		}
		dex.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(func() { remote.CloseClientConnections(); remote.Close() })
	app := desktopTestWorkspace(t, &workspaceClient{origin: remote.URL})
	dest := filepath.Join(t.TempDir(), name)
	app.SaveFile = func(nsgotest.FileSave) string { return dest }
	app.WaitFor("role:button Artifacts", 10*time.Second)
	app.Press("role:button Artifacts")
	app.WaitFor("text:"+name, 15*time.Second)
	// When the user opens the Versions of the Artifact.
	app.Press("role:button " + name)
	app.Press("role:menuitem Versions")
	app.WaitFor("text:v2 ·", 10*time.Second)
	// Then the newest Version is first, and Save downloads the older one.
	app.Press("role:button Save >> nth=1")
	app.WaitUntil(10*time.Second, func() bool { data, err := os.ReadFile(dest); return err == nil && string(data) == name })
	if !savedV1.Load() {
		t.Fatal("Save did not request /versions/1")
	}
}

func TestUserSeesArtifactsOfAnotherBotWithAllBots(t *testing.T) {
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
	writeVersionNote(t, dir, "default", "mine.txt")
	writeVersionNote(t, dir, other.ID, "theirs.txt")
	app := desktopTestWorkspace(t, client)
	app.WaitFor("role:button Artifacts", 10*time.Second)
	app.Press("role:button Artifacts")
	app.WaitFor("text:mine.txt", 10*time.Second)
	if app.Exists("text:theirs.txt") {
		t.Fatal("the default scope shows another Bot's Artifact")
	}
	app.Press("role:switch All bots")
	app.WaitFor("text:theirs.txt", 10*time.Second)
	app.WaitFor("text:· Workshop", 10*time.Second)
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
	if err := os.MkdirAll(filepath.Join(dir, "artifacts", id), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "artifacts", id, "artifact.json"), []byte(`{"name":`+strconv.Quote(name)+`}`), 0600); err != nil {
		t.Fatal(err)
	}
	return id, writeNoteVersion(t, dir, id, 1, bot, name, name)
}

// writeNoteVersion writes one Version of an Artifact and returns the path of its file.
func writeNoteVersion(t *testing.T, dir, id string, version int, bot, name, body string) string {
	t.Helper()
	root := filepath.Join(dir, "artifacts", id, strconv.Itoa(version))
	path := filepath.Join(root, "file", name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	meta := `{"fileName":` + strconv.Quote(name) + `,"size":` + strconv.Itoa(len(body)) + `,"botId":` + strconv.Quote(bot) + `,"createdAt":"2026-01-0` + strconv.Itoa(version) + `T03:04:05Z"}`
	for file, content := range map[string]string{filepath.Join(root, "meta.json"): meta, path: body} {
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}
