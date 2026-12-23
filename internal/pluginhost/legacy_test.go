package pluginhost

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/event"
	"github.com/vaayne/dex/internal/task"
	"github.com/vaayne/dex/internal/vault/vaulttest"
	"github.com/vaayne/dex/plugins/github"
)

func TestUserRestartsWithLegacyGitHubAndCustomPlugins(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	q := sqlc.New(conn)
	if err := q.CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: "default", Name: "Dex", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	shipped := Builtin{Manifest: github.Manifest, Script: github.Script, Source: github.Source}
	custom := Builtin{
		Manifest: []byte(`{"apiVersion":2,"name":"custom","version":"1","sources":{"config":{"schema":{},"secrets":[]},"webhook":{"maxBody":1024}}}`),
		Script:   []byte(`globalThis.dexPlugin = {webhook: () => ({response: {status: 200, body: "old custom"}, events: []})};`),
	}
	oldDigests := map[string]string{}
	sourceIDs := map[string]string{}
	for _, fixture := range []Builtin{shipped, custom} {
		var data bytes.Buffer
		writer := zip.NewWriter(&data)
		// Different ZIP entry order still describes the same approved files.
		for _, file := range []struct {
			name string
			data []byte
		}{{"index.js", fixture.Script}, {"plugin.json", fixture.Manifest}} {
			out, err := writer.Create(file.name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := out.Write(file.data); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		pkg, err := unpack(data.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		name := pkg.view.Manifest.Name
		oldDigests[name] = pkg.view.Digest
		if _, err := conn.ExecContext(ctx, `INSERT INTO plugins(name, package, digest, manifest, sources_enabled)
VALUES (?, ?, ?, ?, 1)`, name, data.Bytes(), pkg.view.Digest, string(pkg.manifest)); err != nil {
			t.Fatal(err)
		}
		config := "{}"
		if name == "github" {
			config = `{"repository":"example/repo"}`
		}
		sourceIDs[name] = uuid.New().String()
		if _, err := q.CreateSource(ctx, sqlc.CreateSourceParams{
			ID: sourceIDs[name], PluginName: name, Name: name, Config: config,
			Enabled: 1, BotID: "default", Mode: "collect",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.ExecContext(ctx, "UPDATE sources SET poll_cursor = '{\"page\":2}' WHERE plugin_name = 'github'"); err != nil {
		t.Fatal(err)
	}
	managed := filepath.Join(dir, "plugins")
	if err := os.Mkdir(managed, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(managed, "custom.ts"), []byte("export default (invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := New(t.Context(), conn, event.New(conn, task.New(conn, func(int64) {})), vaulttest.Open(t, conn, dir), dir, []Builtin{shipped}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.StartSources(ctx); err != nil {
		t.Fatal(err)
	}
	state, err := q.GetSourceState(ctx, sourceIDs["github"])
	if err != nil || state.Digest == oldDigests["github"] || !s.isBuiltin(state, "github") ||
		state.Source.Config != `{"repository":"example/repo"}` || state.Source.PollCursor != (sql.NullString{String: `{"page":2}`, Valid: true}) {
		t.Fatalf("built-in upgrade did not retain approved state: %+v, %v", state, err)
	}
	response, err := s.ListPlugins(ctx, api.ListPluginsRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	list := response.(api.ListPlugins200JSONResponse)
	if len(list.Drafts) != 1 || list.Drafts[0].Status != "error" || list.Drafts[0].ActiveDigest == nil ||
		*list.Drafts[0].ActiveDigest != oldDigests["custom"] {
		t.Fatalf("bad draft replaced the stored custom plugin: %+v", list.Drafts)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/hooks/sources/"+sourceIDs["custom"], nil)
	r.SetPathValue("id", sourceIDs["custom"])
	s.ServeWebhook(w, r)
	if w.Code != http.StatusOK || w.Body.String() != "old custom" {
		t.Fatalf("stored webhook did not survive the upgrade: %d %q", w.Code, w.Body.String())
	}
}
