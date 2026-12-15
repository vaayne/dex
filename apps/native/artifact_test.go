package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
	app.WaitFor(workspaceView, 10*time.Second)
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

func TestUserOpensSessionArtifactsPopoverAndNavigatesToAllArtifacts(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dex := startNativeDexInDir(t, "", dir)
	remote := httptest.NewServer(dex.Handler())
	t.Cleanup(func() { remote.CloseClientConnections(); remote.Close() })
	client := &workspaceClient{origin: remote.URL}
	mainSess, err := client.GetMainSession(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	var child api.Session
	if err := client.doJSON(t.Context(), http.MethodPost, "/api/bots/default/sessions", nil, &child); err != nil {
		t.Fatal(err)
	}
	mainID, _ := writeSessionVersionNote(t, dir, "default", mainSess.Id, "main-report.md")
	writeSessionVersionNote(t, dir, "default", child.Id, "child-notes.txt")

	app := desktopTestWorkspace(t, client)
	app.WaitFor("id:open-artifacts", 10*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	app.AccessibilityAction("id:open-artifacts", core.ActionActivate)
	app.WaitFor("id:artifacts-popover >> text:main-report.md", 10*time.Second)
	if app.Exists("id:artifacts-popover >> text:child-notes.txt") {
		t.Fatal("session artifacts popover showed an artifact from another session")
	}

	// Clicking an artifact row navigates the warm canvas directly to that artifact.
	app.AccessibilityAction("id:artifacts-popover >> role:button main-report.md", core.ActionActivate)
	wantItemRoute := `"/artifacts?artifact=` + mainID + `&session=` + strconv.FormatInt(mainSess.Id, 10) + `"`
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-navigate", wantItemRoute) })
	app.WaitFor("id:route-header >> text:Artifacts", 10*time.Second)

	// Returning to Main Chat and clicking All artifacts opens the full list without a pre-selected item.
	// A matching legacy report with reordered parameters acknowledges the pending native route.
	embeddedRoute(app, "/b/default/artifacts?session="+strconv.FormatInt(mainSess.Id, 10)+"&artifact="+mainID)
	embeddedRoute(app, "/b/default")
	app.WaitFor("id:open-artifacts", 10*time.Second)
	app.AccessibilityAction("id:open-artifacts", core.ActionActivate)
	app.WaitFor("id:artifacts-popover >> text:main-report.md", 10*time.Second)
	app.WaitFor("id:all-artifacts", 10*time.Second)
	app.AccessibilityAction("id:all-artifacts", core.ActionActivate)
	wantAllRoute := `"/artifacts?session=` + strconv.FormatInt(mainSess.Id, 10) + `"`
	app.WaitUntil(10*time.Second, func() bool { return webCommand(app, "dex-native-navigate", wantAllRoute) })
	app.WaitFor("id:route-header >> text:Artifacts", 10*time.Second)
	embeddedRoute(app, "/artifacts?session="+strconv.FormatInt(mainSess.Id, 10))
	app.AccessibilityAction("id:artifacts-back-to-chat", core.ActionActivate)
	app.WaitFor("id:open-artifacts", 10*time.Second)
}

// The project of the current session is not copied: its path can be invalid on the Runner of the new session.
func TestUserOpensANewIsolatedSessionWithoutTheCurrentProjectDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	projectDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dex := startNativeDexInDir(t, "", dir)
	remote := httptest.NewServer(dex.Handler())
	t.Cleanup(func() { remote.CloseClientConnections(); remote.Close() })
	client := &workspaceClient{origin: remote.URL}
	mainSess, err := client.GetMainSession(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	if err := client.doJSON(t.Context(), http.MethodPut, sessionPath("default", mainSess.Id)+"/project", api.SetSessionProjectJSONRequestBody{Cwd: projectDir}, nil); err != nil {
		t.Fatal(err)
	}

	app := desktopTestWorkspace(t, client)
	app.WaitFor("id:new-isolated-session-default", 10*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default")
	app.AccessibilityAction("id:new-isolated-session-default", core.ActionActivate)

	var createdID int64
	app.WaitUntil(10*time.Second, func() bool {
		for _, command := range app.FindMounted(workspaceView).NativeCommands {
			const prefix = `{"name":"dex-native-navigate","detail":"/b/default/s/`
			args, ok := command.Args.(string)
			if !ok || !strings.HasPrefix(args, prefix) {
				continue
			}
			raw := strings.TrimSuffix(strings.TrimPrefix(args, prefix), `"}`)
			if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
				createdID = id
				return true
			}
		}
		return false
	})
	got, err := client.GetSession(t.Context(), "default", createdID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Cwd != "" {
		t.Fatalf("new isolated session cwd = %q, want the default workspace", got.Cwd)
	}
}

func TestUserOpensANewIsolatedSessionDuringSidebarRefresh(t *testing.T) {
	t.Parallel()
	// Given a desktop workspace whose session creation waits while the sidebar rebuilds.
	dex := startNativeDex(t, "")
	started := make(chan struct{})
	release := make(chan struct{})
	var holdOnce sync.Once
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/bots/default/sessions" {
			holdOnce.Do(func() {
				close(started)
				select {
				case <-release:
				case <-r.Context().Done():
				}
			})
		}
		dex.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(func() { remote.CloseClientConnections(); remote.Close() })
	client := &workspaceClient{origin: remote.URL}

	app := desktopTestWorkspace(t, client)
	app.WaitFor("id:new-isolated-session-default", 10*time.Second)
	embeddedReady(app)
	embeddedRoute(app, "/b/default")

	// When the Owner clicks New isolated session and a Bot list update rebuilds the sidebar before the request completes.
	app.AccessibilityAction("id:new-isolated-session-default", core.ActionActivate)
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("new isolated session request did not start")
	}
	var createdBot api.Bot
	if err := client.doJSON(t.Context(), http.MethodPost, "/api/bots", api.CreateBotJSONRequestBody{Name: "Sidecar"}, &createdBot); err != nil {
		close(release)
		t.Fatal(err)
	}
	app.WaitFor("id:desktop-sidebar >> text:Sidecar", 10*time.Second)
	close(release)

	// Then the workspace still navigates to the newly created isolated session.
	app.WaitUntil(10*time.Second, func() bool {
		for _, command := range app.FindMounted(workspaceView).NativeCommands {
			const prefix = `{"name":"dex-native-navigate","detail":"/b/default/s/`
			args, ok := command.Args.(string)
			if !ok || !strings.HasPrefix(args, prefix) {
				continue
			}
			raw := strings.TrimSuffix(strings.TrimPrefix(args, prefix), `"}`)
			if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
				return true
			}
		}
		return false
	})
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
	return writeSessionVersionNote(t, dir, bot, 0, name)
}

func writeSessionVersionNote(t *testing.T, dir, bot string, sessionID int64, name string) (id, path string) {
	t.Helper()
	id = uuid.NewV7().String()
	if err := os.MkdirAll(filepath.Join(dir, "artifacts", id), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "artifacts", id, "artifact.json"), []byte(`{"name":`+strconv.Quote(name)+`}`), 0600); err != nil {
		t.Fatal(err)
	}
	return id, writeNoteVersionWithSession(t, dir, id, 1, bot, sessionID, name, name)
}

func writeNoteVersionWithSession(t *testing.T, dir, id string, version int, bot string, sessionID int64, name, body string) string {
	t.Helper()
	root := filepath.Join(dir, "artifacts", id, strconv.Itoa(version))
	path := filepath.Join(root, "file", name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	sessionField := ""
	if sessionID > 0 {
		sessionField = `,"sessionId":` + strconv.FormatInt(sessionID, 10)
	}
	meta := `{"fileName":` + strconv.Quote(name) + `,"size":` + strconv.Itoa(len(body)) + `,"botId":` + strconv.Quote(bot) + sessionField + `,"createdAt":"2026-01-0` + strconv.Itoa(version) + `T03:04:05Z"}`
	for file, content := range map[string]string{filepath.Join(root, "meta.json"): meta, path: body} {
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}
