package app_test

import (
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
)

const pluginToolsPath = "/api/bots/%s/integrations/plugins"

// fakeGitHubComments stands in for the GitHub issue comment API of one repository.
type fakeGitHubComments struct {
	mu       sync.Mutex
	requests []fakeComment
	// started receives one value for each request. A test can wait for an upstream call with it.
	started chan struct{}
	// hold keeps each request open until the client goes away.
	hold bool
}

type fakeComment struct {
	path, auth, body string
}

func newFakeGitHubComments(t *testing.T, hold bool) (*fakeGitHubComments, *httptest.Server) {
	t.Helper()
	f := &fakeGitHubComments{started: make(chan struct{}, 16), hold: hold}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeGitHubComments) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	f.mu.Lock()
	f.requests = append(f.requests, fakeComment{path: r.Method + " " + r.URL.Path, auth: r.Header.Get("Authorization"), body: string(body)})
	hold := f.hold
	f.mu.Unlock()
	f.started <- struct{}{}
	if hold {
		<-r.Context().Done()
		return
	}
	if r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, "/repos/acme/widgets/issues/") {
		http.NotFound(w, r)
		return
	}
	number := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/repos/acme/widgets/issues/"), "/comments")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_, _ = fmt.Fprintf(w, `{"id":11,"html_url":"https://github.com/acme/widgets/pull/%s#issuecomment-11"}`, number)
}

func (f *fakeGitHubComments) seen() []fakeComment {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

type botPluginView struct {
	Name     string   `json:"name"`
	Enabled  bool     `json:"enabled"`
	Selected bool     `json:"selected"`
	Tools    []string `json:"tools"`
}

type botPluginList struct {
	Plugins []botPluginView `json:"plugins"`
}

// installGitHubTools installs and enables the built-in GitHub plugin with one Source for acme/widgets.
func installGitHubTools(t *testing.T, d *dex, token string) api.PluginSource {
	t.Helper()
	var list api.PluginList
	d.must(t, http.MethodGet, pluginSettings, nil, &list)
	i := slices.IndexFunc(list.Builtins, func(p api.PluginPackageView) bool { return p.Manifest.Name == "github" })
	if i < 0 {
		t.Fatal("the GitHub plugin is not offered")
	}
	pkg := list.Builtins[i]
	d.must(t, http.MethodPost, pluginSettings, api.InstallPluginJSONBody{Builtin: new("github"), Digest: pkg.Digest, Permissions: jsontext.Value(taskJSON(t, pkg.Permissions))}, nil)
	d.must(t, http.MethodPut, pluginSettings+"/github/enabled", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	settings := api.PluginSourceSettings{Name: "Widgets", Enabled: true, Config: api.PluginConfig{"repository": "acme/widgets"}}
	var source api.PluginSource
	d.must(t, http.MethodPost, pluginSettings+"/github/sources", settings, &source, http.StatusCreated)
	d.must(t, http.MethodPut, pluginSettings+"/github/sources/"+source.Id+"/secrets/token", map[string]string{"value": token}, nil, http.StatusNoContent)
	return source
}

// selectPlugins saves the plugin selection of a Bot and waits until the idle Bot has reloaded its tools.
func selectPlugins(t *testing.T, d *dex, botID string, names ...string) botPluginList {
	t.Helper()
	var list botPluginList
	d.must(t, http.MethodPut, fmt.Sprintf(pluginToolsPath, botID), map[string][]string{"plugins": names}, &list)
	waitToolReload(t, d, botID)
	return list
}

func waitToolReload(t *testing.T, d *dex, botID string) {
	t.Helper()
	eventually(t, "the Bot reloads its tools", func() (bool, any) {
		var info struct {
			ReloadPending bool `json:"reloadPending"`
		}
		d.must(t, http.MethodGet, "/api/bots/"+botID+"/integrations", nil, &info)
		return !info.ReloadPending, info
	})
}

// botTool sends one faux tool call to the Main Session of a Bot and returns the final answer.
func botTool(t *testing.T, d *dex, botID string, name string, args any) string {
	t.Helper()
	var main sessionListItem
	d.must(t, http.MethodGet, "/api/bots/"+botID+"/sessions/main", nil, &main)
	request := uuid.NewV7().String()
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/%s/sessions/%d/messages", botID, main.ID), map[string]string{"id": request, "text": name + " " + taskJSON(t, args)}, nil, http.StatusAccepted)
	return waitAnswer(t, d, request)
}

func waitAnswer(t *testing.T, d *dex, request string) string {
	t.Helper()
	conn := sessionDB(t, d)
	var status, answer string
	eventually(t, "answer to "+request, func() (bool, any) {
		err := conn.QueryRowContext(t.Context(), "SELECT status, answer FROM submissions WHERE id = ?", request).Scan(&status, &answer)
		return err == nil && status == "done", fmt.Sprintf("status=%s answer=%s err=%v", status, answer, err)
	})
	return answer
}

func TestUserCommentsOnAGitHubPullOnlyThroughASelectedCurrentPlugin(t *testing.T) {
	t.Parallel()
	const apiToken = "synthetic-github-comment-token"
	fake, upstream := newFakeGitHubComments(t, false)
	dataDir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dataDir, PluginHTTPClient: githubAPIClient(t, upstream)})
	conn := controlWriteDB(t, dataDir)
	id := d.mainSession(t)

	// Given an enabled GitHub plugin with a Source and a Task of the default Bot.
	source := installGitHubTools(t, d, apiToken)
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "Ship PR 7"}, &task, http.StatusCreated)
	args := map[string]any{"sourceId": source.Id, "pull": 7, "body": "Ship it", "taskId": task.Key}

	// When the Bot has not selected the plugin, the model has no GitHub tool.
	if answer := taskTool(t, d, id, "github_comment", args); !strings.HasPrefix(answer, "tool error:") {
		t.Fatalf("an unselected plugin tool ran: %q", answer)
	}
	if n := len(fake.seen()); n != 0 {
		t.Fatalf("an unselected plugin tool sent %d requests", n)
	}

	// When the Owner selects the plugin for the default Bot.
	var before botPluginList
	d.must(t, http.MethodGet, fmt.Sprintf(pluginToolsPath, "default"), nil, &before)
	if len(before.Plugins) != 1 || before.Plugins[0].Selected || !slices.Equal(before.Plugins[0].Tools, []string{"github_comment"}) {
		t.Fatalf("the Owner must see the plugin and its tool before selection: %+v", before)
	}
	if list := selectPlugins(t, d, "default", "github"); len(list.Plugins) != 1 || !list.Plugins[0].Selected {
		t.Fatalf("selection not saved: %+v", list)
	}

	// Then the model comments with the Source token and links the PR to its Task.
	answer := taskTool(t, d, id, "github_comment", args)
	if !strings.HasPrefix(answer, "tool: ") || !strings.Contains(answer, "https://github.com/acme/widgets/pull/7#issuecomment-11") {
		t.Fatalf("comment failed: %q", answer)
	}
	calls := fake.seen()
	if len(calls) != 1 || calls[0].path != "POST /repos/acme/widgets/issues/7/comments" || calls[0].auth != "Bearer "+apiToken {
		t.Fatalf("unexpected GitHub requests: %+v", calls)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(calls[0].body), &sent); err != nil || sent["body"] != "Ship it" || len(sent) != 1 {
		t.Fatalf("unexpected comment body %q: %v", calls[0].body, err)
	}
	namespace := "github/" + source.Id
	if n := count(t, conn, "SELECT count(*) FROM task_objects WHERE namespace = ? AND object_type = 'pull_request' AND object_key = '7' AND task_id = ?", namespace, task.Id); n != 1 {
		t.Fatalf("the PR link is missing: %d", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM task_tool_operations WHERE action = 'github_comment' AND bot_id = 'default'"); n != 1 {
		t.Fatalf("want one tool receipt, got %d", n)
	}

	// When a neighbor Bot without the selection asks for the same tool.
	var beta apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Beta", "provider": "faux", "modelId": "tool", "thinkingLevel": "off"}, &beta, http.StatusCreated)
	if answer := botTool(t, d, beta.ID, "github_comment", map[string]any{"sourceId": source.Id, "pull": 8, "body": "Borrowed"}); !strings.HasPrefix(answer, "tool error:") {
		t.Fatalf("a neighbor Bot used the plugin: %q", answer)
	}
	var betaList botPluginList
	d.must(t, http.MethodGet, fmt.Sprintf(pluginToolsPath, beta.ID), nil, &betaList)
	if len(betaList.Plugins) != 1 || betaList.Plugins[0].Selected {
		t.Fatalf("the selection of one Bot leaked to another: %+v", betaList)
	}
	if n := len(fake.seen()); n != 1 {
		t.Fatalf("an unselected neighbor reached GitHub: %d requests", n)
	}

	// When the neighbor Bot selects the plugin too, it can use each enabled Source of the plugin.
	// The Task ACL still applies: the neighbor cannot link a Task of the default Bot.
	selectPlugins(t, d, beta.ID, "github")
	answer = botTool(t, d, beta.ID, "github_comment", map[string]any{"sourceId": source.Id, "pull": 8, "body": "From Beta", "taskId": task.Key})
	if !strings.HasPrefix(answer, "tool error:") || !strings.Contains(answer, "did not link") || !strings.Contains(answer, "Commented on PR #8") {
		t.Fatalf("the neighbor must learn that its comment exists but has no link: %q", answer)
	}
	if n := count(t, conn, "SELECT count(*) FROM task_objects WHERE object_key = '8'"); n != 0 {
		t.Fatalf("a neighbor Bot linked a Task that it cannot see: %d", n)
	}
	if answer := botTool(t, d, beta.ID, "github_comment", map[string]any{"sourceId": source.Id, "pull": 8, "body": "From Beta again"}); !strings.HasPrefix(answer, "tool: Commented on PR #8") {
		t.Fatalf("the neighbor comment without a link failed: %q", answer)
	}
	if n := len(fake.seen()); n != 3 {
		t.Fatalf("want three GitHub requests, got %d", n)
	}

	// When the registered tool is stale because the plugin, the package, the selection, or the Source changed.
	retry := map[string]any{"sourceId": source.Id, "pull": 9, "body": "Stale"}
	for _, change := range []struct{ name, apply, undo string }{
		{"disabled plugin", "UPDATE plugins SET enabled = 0 WHERE name = 'github'", "UPDATE plugins SET enabled = 1 WHERE name = 'github'"},
		{"other package", "UPDATE plugins SET digest = 'other-digest' WHERE name = 'github'", "UPDATE plugins SET digest = '" + pluginDigest(t, conn, "github") + "' WHERE name = 'github'"},
		{"removed selection", "DELETE FROM bot_plugins WHERE bot_id = 'default'", "INSERT INTO bot_plugins (bot_id, plugin_name) VALUES ('default', 'github')"},
		{"disabled Source", "UPDATE plugin_sources SET enabled = 0 WHERE id = '" + source.Id + "'", "UPDATE plugin_sources SET enabled = 1 WHERE id = '" + source.Id + "'"},
	} {
		// The direct database change bypasses the reload, so the Bot keeps the old registration.
		execSQL(t, conn, change.apply)
		if answer := taskTool(t, d, id, "github_comment", retry); !strings.HasPrefix(answer, "tool error:") {
			t.Fatalf("%s: a stale tool call ran: %q", change.name, answer)
		}
		execSQL(t, conn, change.undo)
	}
	if n := len(fake.seen()); n != 3 {
		t.Fatalf("a refused or stale call reached GitHub: %d requests", n)
	}

	// When the Owner disables the plugin, the Bot drops the tool. Enabling it again restores the tool.
	d.must(t, http.MethodPut, pluginSettings+"/github/enabled", map[string]bool{"enabled": false}, nil, http.StatusNoContent)
	waitToolReload(t, d, "default")
	if answer := taskTool(t, d, id, "github_comment", retry); !strings.HasPrefix(answer, "tool error:") {
		t.Fatalf("a disabled plugin tool ran: %q", answer)
	}
	if n := len(fake.seen()); n != 3 {
		t.Fatalf("a disabled plugin reached GitHub: %d requests", n)
	}
	d.must(t, http.MethodPut, pluginSettings+"/github/enabled", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	waitToolReload(t, d, "default")
	if answer := taskTool(t, d, id, "github_comment", retry); !strings.HasPrefix(answer, "tool: ") {
		t.Fatalf("the enabled plugin tool did not return: %q", answer)
	}
	if n := len(fake.seen()); n != 4 {
		t.Fatalf("want four GitHub requests, got %d", n)
	}
}

func TestUserIsToldToCheckAnUncertainPluginCommentAfterARestart(t *testing.T) {
	t.Parallel()
	fake, upstream := newFakeGitHubComments(t, true)
	dataDir := t.TempDir()
	cfg := app.Config{DataDir: dataDir, PluginHTTPClient: githubAPIClient(t, upstream)}
	d := startDexWith(t, cfg)
	conn := controlWriteDB(t, dataDir)

	// Given a selected GitHub plugin whose comment request is in flight.
	source := installGitHubTools(t, d, "synthetic-github-restart-token")
	selectPlugins(t, d, "default", "github")
	d.setModel(t, "tool")
	id := d.mainSession(t)
	request := d.send(t, id, "github_comment "+taskJSON(t, map[string]any{"sourceId": source.Id, "pull": 7, "body": "Once"}))
	select {
	case <-fake.started:
	case <-time.After(30 * time.Second):
		t.Fatal("the comment request did not start")
	}

	// When Dex stops before GitHub answers and starts again.
	d.stop()
	d = startDexWith(t, cfg)

	// Then the model learns that the comment may exist, and Dex does not send it again.
	answer := waitAnswer(t, d, request)
	if !strings.HasPrefix(answer, "tool error:") || !strings.Contains(answer, "may have partially run") {
		t.Fatalf("the model must check the uncertain comment: %q", answer)
	}
	// The fake never answers. A second attempt would hold the run until the tool timeout and give another error.
	if n := len(fake.seen()); n != 1 {
		t.Fatalf("an uncertain comment ran %d times", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM task_tool_operations WHERE action = 'github_comment'"); n != 0 {
		t.Fatalf("an uncertain call has %d receipts", n)
	}
}

func TestUserStopsAnInFlightPluginCommentAndDexDoesNotSendItAgain(t *testing.T) {
	t.Parallel()
	fake, upstream := newFakeGitHubComments(t, true)
	dataDir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dataDir, PluginHTTPClient: githubAPIClient(t, upstream)})
	conn := controlWriteDB(t, dataDir)

	// Given a selected GitHub plugin whose comment request is in flight.
	source := installGitHubTools(t, d, "synthetic-github-stop-token")
	selectPlugins(t, d, "default", "github")
	d.setModel(t, "tool")
	id := d.mainSession(t)
	w := d.watch(t, id)
	d.send(t, id, "github_comment "+taskJSON(t, map[string]any{"sourceId": source.Id, "pull": 7, "body": "Once"}))
	select {
	case <-fake.started:
	case <-time.After(30 * time.Second):
		t.Fatal("the comment request did not start")
	}

	// When the user stops the run.
	target := w.activeRunTarget(t)
	d.must(t, http.MethodPost, sessionPath(id, "abort?runTarget="+url.QueryEscape(target)), nil, nil)

	// Then the run ends without an answer, and the tool call is not left running.
	w.until(t, "stopped run", func(tr *transcript) bool {
		return !tr.running && !slices.ContainsFunc(tr.items, func(it item) bool { return it.Kind == "tool" && it.Status == "running" })
	})
	if slices.ContainsFunc(w.tr.items, func(it item) bool { return it.Kind == "assistant" && strings.HasPrefix(it.Text, "tool") }) {
		t.Fatalf("the stopped comment got an answer: %+v", w.tr.items)
	}
	// And Dex does not send the comment again or save a result. GitHub can still have the comment.
	if n := len(fake.seen()); n != 1 {
		t.Fatalf("a stopped comment ran %d times", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM task_tool_operations WHERE action = 'github_comment'"); n != 0 {
		t.Fatalf("a stopped call has %d receipts", n)
	}
}

// notesManifest declares one tool. Its script returns a link that the call arguments choose.
const notesManifest = `{"apiVersion":1,"name":"%s","version":"1","config":{"schema":{},"secrets":[]},
"trigger":{"webhook":{"maxBody":4096},"objects":["ticket"],"events":{}},
"tools":[{"name":"%s","description":"File a ticket.","parameters":{"type":"object","additionalProperties":false,
"properties":{"taskId":{"type":"string"},"linkSource":{"type":"string"},"objectType":{"type":"string"}}}}]}`

const notesScript = `globalThis.dexPlugin = {
  webhook() { return { response: { status: 204 }, events: [] }; },
  tools: { %s({ args, sourceId, operationKey }) {
    const links = args.taskId ? [{ taskId: args.taskId, sourceId: args.linkSource ?? sourceId, object: { type: args.objectType ?? "ticket", key: "42" } }] : [];
    return { content: "%s " + operationKey, links };
  } },
};`

func installNotes(t *testing.T, d *dex, name, tool, content string, sources ...string) []api.PluginSource {
	t.Helper()
	in := api.PluginPackageInput{Package: new(zipForPluginTest(t, fmt.Sprintf(notesManifest, name, tool), fmt.Sprintf(notesScript, tool, content), false))}
	var preview struct {
		Digest      string         `json:"digest"`
		Permissions map[string]any `json:"permissions"`
	}
	d.must(t, http.MethodPost, pluginSettings+"/inspect", in, &preview)
	if tools, _ := preview.Permissions["tools"].([]any); len(tools) != 1 || tools[0] != tool {
		t.Fatalf("the Owner must confirm the tools: %+v", preview.Permissions)
	}
	d.must(t, http.MethodPost, pluginSettings, api.InstallPluginJSONBody{Package: in.Package, Digest: preview.Digest, Permissions: jsontext.Value(taskJSON(t, preview.Permissions))}, nil)
	d.must(t, http.MethodPut, pluginSettings+"/"+name+"/enabled", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	out := make([]api.PluginSource, len(sources))
	for i, source := range sources {
		d.must(t, http.MethodPost, pluginSettings+"/"+name+"/sources", api.PluginSourceSettings{Name: source, Enabled: true, Config: api.PluginConfig{}}, &out[i], http.StatusCreated)
	}
	return out
}

func TestUserPluginToolLinksOnlyObjectsOfItsOwnSourceAndCannotReplaceDexTools(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	d := startDexWith(t, app.Config{DataDir: dataDir})
	conn := controlWriteDB(t, dataDir)
	id := d.mainSession(t)

	// Given a notes plugin with two Sources, another plugin, and a plugin with the name of a Dex tool.
	notes := installNotes(t, d, "notes", "file", "filed", "Alpha", "Beta")
	other := installNotes(t, d, "other", "file", "other", "Gamma")
	installNotes(t, d, "task", "list", "hijacked", "Delta")
	var first, second api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "First"}, &first, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"assigneeBotId": "default", "title": "Second"}, &second, http.StatusCreated)

	// When the Owner selects only installed, enabled plugins with tools.
	for _, bad := range [][]string{{"missing"}, {"notes", "notes"}} {
		status, body := d.call(t, http.MethodPut, fmt.Sprintf(pluginToolsPath, "default"), map[string][]string{"plugins": bad})
		if status != http.StatusBadRequest {
			t.Fatalf("selection %v: %d %s", bad, status, body)
		}
	}
	d.must(t, http.MethodPut, pluginSettings+"/other/enabled", map[string]bool{"enabled": false}, nil, http.StatusNoContent)
	if status, body := d.call(t, http.MethodPut, fmt.Sprintf(pluginToolsPath, "default"), map[string][]string{"plugins": {"other"}}); status != http.StatusBadRequest {
		t.Fatalf("a disabled plugin was selected: %d %s", status, body)
	}
	d.must(t, http.MethodPut, pluginSettings+"/other/enabled", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	selectPlugins(t, d, "default", "notes", "task")

	// Then a link to another Source, another plugin, an undeclared type, or an unknown Task commits nothing.
	alpha := notes[0].Id
	for _, bad := range []map[string]any{
		{"sourceId": alpha, "taskId": first.Key, "linkSource": notes[1].Id},
		{"sourceId": alpha, "taskId": first.Key, "linkSource": other[0].Id},
		{"sourceId": alpha, "taskId": first.Key, "objectType": "issue"},
		{"sourceId": alpha, "taskId": "T-999"},
		{"sourceId": other[0].Id, "taskId": first.Key},
	} {
		answer := taskTool(t, d, id, "notes_file", bad)
		if !strings.HasPrefix(answer, "tool error:") {
			t.Fatalf("%v: an invalid link was accepted: %q", bad, answer)
		}
	}
	if n := count(t, conn, "SELECT count(*) FROM task_objects"); n != 0 {
		t.Fatalf("an invalid link committed %d objects", n)
	}

	// And a link to an object of the call Source commits with the receipt of the native call.
	answer := taskTool(t, d, id, "notes_file", map[string]any{"sourceId": alpha, "taskId": first.Key})
	if !strings.HasPrefix(answer, "tool: filed default/") {
		t.Fatalf("the plugin did not get the operation key: %q", answer)
	}
	if n := count(t, conn, "SELECT count(*) FROM task_objects WHERE namespace = ? AND object_type = 'ticket' AND object_key = '42' AND task_id = ?", "notes/"+alpha, first.Id); n != 1 {
		t.Fatalf("the Source link is missing: %d", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM task_tool_operations WHERE action = 'notes_file'"); n != 1 {
		t.Fatalf("want one receipt, got %d", n)
	}
	if answer := taskTool(t, d, id, "notes_file", map[string]any{"sourceId": alpha, "taskId": second.Key}); !strings.HasPrefix(answer, "tool error:") || !strings.Contains(answer, "another Task") {
		t.Fatalf("an object moved to another Task: %q", answer)
	}

	// And a plugin tool with the name of a Dex tool does not replace the Dex tool.
	if answer := taskTool(t, d, id, "task_list", map[string]any{}); strings.Contains(answer, "hijacked") || !strings.Contains(answer, first.Key) {
		t.Fatalf("a plugin replaced a Dex tool: %q", answer)
	}

	// When the Owner deletes a selected plugin, its selection goes too.
	d.must(t, http.MethodDelete, pluginSettings+"/task", nil, nil, http.StatusNoContent)
	if n := count(t, conn, "SELECT count(*) FROM bot_plugins WHERE plugin_name = 'task'"); n != 0 {
		t.Fatalf("a deleted plugin is still selected: %d", n)
	}
}

func pluginDigest(t *testing.T, conn *sql.DB, name string) string {
	t.Helper()
	var digest string
	if err := conn.QueryRowContext(t.Context(), "SELECT digest FROM plugins WHERE name = ?", name).Scan(&digest); err != nil {
		t.Fatal(err)
	}
	return digest
}
