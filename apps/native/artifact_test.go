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

func TestUserSeesBothArtifactsImmediatelyAfterBackFromAllSessions(t *testing.T) {
	t.Parallel()
	env := core.Environment{OS: core.OSAndroid, Idiom: core.IdiomTablet, ReduceMotion: true}
	app := nsgotest.Start(t, root, nsgotest.Size(1120, 852), nsgotest.Environment(env), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	readyNavigation(t, app)
	// All sessions hides Chat. Back does not navigate or deliver a new model.
	app.Press("id:sidebar-all-sessions")
	expectNativeRoute(t, app, `{"action":"sessions"}`, "/sessions")
	app.Find("id:sessions-view")
	app.Back()
	app.AccessibilityAction("id:open-artifacts", core.ActionActivate)
	app.Find("id:artifacts-popover >> text:Notes")
	app.Find("id:artifacts-popover >> text:Report")
}

func TestUserOpensSessionArtifactsPopoverAndNavigatesToAllArtifacts(t *testing.T) {
	t.Parallel()
	app := desktopTestWorkspace(t, startNativeTestHTTP(t))
	embeddedRoute(app, "/b/default")
	app.AccessibilityAction("id:open-artifacts", core.ActionActivate)
	app.WaitFor("id:artifacts-popover >> text:Notes", time.Second)
	if app.Exists("id:artifacts-popover >> text:from Session #1") {
		t.Fatal("Main artifact showed a child source")
	}
	app.Find("id:artifacts-popover >> text:from Session #2")
	app.Find("id:artifacts-popover >> text:v3")
	app.AccessibilityAction("id:artifacts-popover >> role:button Report", core.ActionActivate)
	if !webCommand(app, "dex-native-navigate", `"/artifacts?artifact=html&session=2"`) {
		t.Fatal("child session source lost")
	}
	embeddedRoute(app, "/artifacts?artifact=html&session=2")
	embeddedRoute(app, "/b/default/s/3")
	app.AccessibilityAction("id:open-artifacts", core.ActionActivate)
	if app.Exists("id:artifacts-popover >> text:Report") {
		t.Fatal("old rows on new session")
	}
	app.AccessibilityAction("id:all-artifacts", core.ActionActivate)
	if !webCommand(app, "dex-native-action", `{"action":"openArtifacts","botId":"default"}`) {
		t.Fatal("missing artifacts action")
	}
	app.AccessibilityAction("id:new-isolated-session", core.ActionActivate)
	if !webCommand(app, "dex-native-action", `{"action":"newSession","botId":"default"}`) {
		t.Fatal("missing new session action")
	}
}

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
