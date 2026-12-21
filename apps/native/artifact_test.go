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

func TestUserSeesArtifactsMenuAfterBackFromAllSessions(t *testing.T) {
	t.Parallel()
	env := core.Environment{OS: core.OSAndroid, Idiom: core.IdiomTablet, ReduceMotion: true}
	app := nsgotest.Start(t, root, nsgotest.Size(1120, 852), nsgotest.Environment(env), nsgotest.Storage(map[string]string{savedOriginKey: localWorkspaceTarget}))
	readyNavigation(t, app)
	embeddedRoute(app, "/b/default")
	// The switcher footer opens All sessions with the selected Bot.
	app.Press("id:bot-header-menu")
	app.WaitFor("id:session-switcher", time.Second)
	app.Press("id:sheet-all-sessions")
	expectNativeRoute(t, app, `{"action":"openAllSessions","botId":"default"}`, "/sessions?bot=default")
	app.Find("id:sessions-view")
	app.Back()
	app.WaitFor("id:route-header", time.Second)
	// The unified ••• menu owns Artifacts instead of a separate header icon.
	app.Press("id:chat-more")
	app.WaitFor("id:bot-menu-artifacts", time.Second)
	app.Press("id:bot-menu-artifacts")
	if !webCommand(app, "dex-native-action", `{"action":"openArtifacts","botId":"default"}`) {
		t.Fatal("missing artifacts action")
	}
}

func TestUnifiedSessionMenuShowsOnlyToolsAndBotManagement(t *testing.T) {
	t.Parallel()
	app := desktopTestWorkspace(t, startNativeTestHTTP(t))
	embeddedRoute(app, "/b/default")
	model := sampleNavigation(t)
	model.Bots[0].AutomationFailed = true
	model.Bots[0].DraftDirty = true
	sendNavigation(t, app, model)
	app.Emit(workspaceView, "hostMessage", `{"op":"embeddedDesktop","route":"/b/default","available":true,"open":false,"runnerName":"Netcup"}`)
	app.Press("id:chat-more")
	for _, id := range []string{"bot-menu-artifacts", "bot-menu-runner", "bot-menu-automations", "bot-menu-settings"} {
		app.WaitFor("id:"+id, time.Second)
	}
	for _, id := range []string{"bot-menu-new-session", "bot-menu-main-chat", "bot-menu-all-sessions"} {
		if app.Exists("id:" + id) {
			t.Fatalf("unified menu still mixes session navigation: %s", id)
		}
	}
	app.Press("id:bot-menu-runner")
	app.WaitUntil(time.Second, func() bool { return webCommand(app, "dex-native-desktop-toggle", "true") })
	app.Press("id:chat-more")
	app.Press("id:bot-menu-automations")
	if !webCommand(app, "dex-native-action", `{"action":"openAutomations","botId":"default"}`) {
		t.Fatal("missing automations action")
	}
	app.Press("id:chat-more")
	app.Press("id:bot-menu-settings")
	if !webCommand(app, "dex-native-action", `{"action":"openBotSettings","botId":"default"}`) {
		t.Fatal("missing bot settings action")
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
