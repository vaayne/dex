package app_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
)

func TestUserSeesLegacyGitHubAndEmailHistoryAfterTheGoPluginsAreRemoved(t *testing.T) {
	t.Parallel()
	// Given a workspace with a Task that has history from the legacy Go GitHub plugin, a wait that
	// the upgrade closed, and a held Email Event.
	dir := t.TempDir()
	startDexWith(t, app.Config{DataDir: dir}).stop()
	conn := controlWriteDB(t, dir)
	if _, err := conn.ExecContext(t.Context(), `
		INSERT INTO tasks (id, assignee_bot_id, title, number, created_at, updated_at, next_entry_seq, revision) VALUES ('legacy', 'default', 'Review the pull', 900, 1, 2, 2, 1);
		INSERT INTO events (id, namespace, event_type, objects, revision, content, source_url, occurred_at, received_at, task_id, disposition) VALUES
		  ('review', 'github.com/repository/7', 'pull_request_review.submitted', '[]', 'r1', 'A review', '', 1, 2, 'legacy', 'attached'),
		  ('held', 'email/mail', 'message', '[]', '', 'A held message', '', 1, 2, NULL, 'unmatched');
		INSERT INTO event_holds (event_id, held_at) VALUES ('held', 2);
		INSERT INTO task_entries (task_id, seq, kind, actor_kind, trust, content, created_at, event_id) VALUES ('legacy', 1, 'external', 'external', 'external', 'A review', 2, 'review');
		INSERT INTO task_objects VALUES ('github.com/repository/7', 'pull_request', '3', 'legacy');
		INSERT INTO task_waits (task_id, namespace, object_type, object_key, event_type, revision, after_at, closed_at) VALUES
		  ('legacy', 'github.com/repository/7', 'pull_request', '3', 'check_suite.completed', '', 2, 3);
	`); err != nil {
		t.Fatal(err)
	}

	// When Dex starts.
	d := startDexWith(t, app.Config{DataDir: dir})

	// Then the legacy routes and settings do not exist.
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/hooks/github/7"},
		{http.MethodPost, "/hooks/email/mail"},
		{http.MethodGet, "/api/plugins/github/webhooks/7"},
		{http.MethodGet, "/api/plugins/email/sources/mail"},
		{http.MethodGet, "/api/settings/sources"},
		{http.MethodPut, "/api/settings/sources/github"},
	} {
		if status, body := d.call(t, c.method, c.path, map[string]bool{"enabled": true}); status != http.StatusNotFound {
			t.Fatalf("%s %s: %d %s", c.method, c.path, status, body)
		}
	}
	if status, body := d.call(t, http.MethodGet, "/api/health", nil); status != http.StatusOK || strings.Contains(body, `"plugins"`) {
		t.Fatalf("health: %d %s", status, body)
	}

	// The Task still shows the link, the Event, and the closed wait. The held Event still waits.
	var detail api.TaskDetail
	d.must(t, http.MethodGet, "/api/tasks/legacy", nil, &detail)
	if len(detail.Links) != 1 || detail.Links[0].Namespace != "github.com/repository/7" || detail.Links[0].Key != "3" ||
		len(detail.Links[0].Waits) != 1 || detail.Links[0].Waits[0].Closed == nil || !*detail.Links[0].Waits[0].Closed {
		t.Fatalf("links: %+v", detail.Links)
	}
	if !slices.ContainsFunc(detail.Entries, func(e api.TaskEntry) bool { return e.Content == "A review" }) {
		t.Fatalf("entries: %+v", detail.Entries)
	}
	var held struct {
		Events []api.HeldEvent `json:"events"`
	}
	d.must(t, http.MethodGet, "/api/events/held", nil, &held)
	if len(held.Events) != 1 || held.Events[0].Namespace != "email/mail" {
		t.Fatalf("held: %+v", held.Events)
	}

	// The model has no legacy GitHub link tool.
	var main sessionListItem
	d.must(t, http.MethodGet, "/api/bots/default/sessions/main", nil, &main)
	if got := taskTool(t, d, main.ID, "task_link_github_pull", map[string]any{"id": "legacy", "repositoryId": 7, "pullNumber": 4}); !strings.Contains(got, "Tool task_link_github_pull is not available") {
		t.Fatalf("the legacy tool ran: %s", got)
	}

	// The JS GitHub plugin is installable, and Dex did not install it.
	var plugins api.PluginList
	d.must(t, http.MethodGet, "/api/settings/plugins", nil, &plugins)
	if len(plugins.Installed) != 0 || !slices.ContainsFunc(plugins.Builtins, func(p api.PluginPackageView) bool { return p.Manifest.Name == "github" }) {
		t.Fatalf("plugins: %+v", plugins)
	}
}
