package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserUpgradesToTaskWorkdirAndBotTemplates(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })

	m, err := goose.NewProvider(goose.DialectSQLite3, old, migrationFS(t, func(name string) bool {
		return name < "20270102130000_task_workdir.sql"
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}

	for _, stmt := range []string{
		`INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('coder', 'Coder', 'faux', 'echo', 1), ('coordinator', 'Coordinator', '', '', 1)`,
		`INSERT INTO runners (id, name, kind, config, secret, created_at, updated_at) VALUES ('r-netcup', 'Netcup', 'runner', '{}', '', 1, 1)`,
		`BEGIN;
		 INSERT INTO sessions (id, bot_id, channel_key, project_id, title, runner_id, cwd, created_at) VALUES
			(10, 'coder', 'chat:10', NULL, 'nonproj-implicit-local', '', '/wt/nonproj', 1),
			(11, 'coder', 'chat:11', NULL, 'explicit-remote', 'r-netcup', '/wt/remote', 1),
			(20, 'coordinator', 'project:p1', 'p1', 'p1 main', '', '', 1);
		 INSERT INTO projects (id, name, icon, description, instructions, workdir, main_session_id, created_at, updated_at, creation_hash)
			VALUES ('p1', 'Dex', '', '', '', '{"runnerId":"r-netcup","path":"/repo/main"}', 20, 1, 1, X'01020304');
		 COMMIT;`,
		`INSERT INTO sessions (id, bot_id, channel_key, project_id, title, runner_id, cwd, created_at) VALUES
			(21, 'coder', 'chat:21', 'p1', 'proj-inherit', '', '', 1),
			(22, 'coder', 'chat:22', 'p1', 'proj-custom-cwd', '', '/wt/custom', 1)`,
		`INSERT INTO task_numbers (number) VALUES (1), (2), (3), (4), (5), (6)`,
		`INSERT INTO tasks (id, assignee_bot_id, project_id, title, status, number, responsible_session_id, created_at, updated_at) VALUES
			('t-nonproj', 'coder', NULL, 'Non-project active', 'in_progress', 1, 10, 1, 1),
			('t-remote', 'coder', NULL, 'Remote explicit', 'in_progress', 2, 11, 1, 1),
			('t-proj-inherit', 'coder', 'p1', 'Project inherit', 'in_progress', 3, 21, 1, 1),
			('t-proj-cwd', 'coder', 'p1', 'Project custom cwd', 'in_review', 4, 22, 1, 1),
			('t-ready', 'coder', 'p1', 'Ready unpinned', 'ready', 5, NULL, 1, 1),
			('t-done', 'coder', NULL, 'Done unpinned', 'done', 6, NULL, 1, 1)`,
	} {
		if _, err := old.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("fixture %q: %v", stmt, err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)

	want := map[string]struct{ runner, cwd string }{
		"t-nonproj":      {runner: "local", cwd: "/wt/nonproj"},
		"t-remote":       {runner: "r-netcup", cwd: "/wt/remote"},
		"t-proj-inherit": {runner: "r-netcup", cwd: "/repo/main"},
		"t-proj-cwd":     {runner: "r-netcup", cwd: "/wt/custom"},
		"t-ready":        {runner: "", cwd: ""},
		"t-done":         {runner: "", cwd: ""},
	}
	for id, exp := range want {
		got, err := q.GetTask(ctx, id)
		if err != nil {
			t.Fatalf("GetTask(%q): %v", id, err)
		}
		if got.RunnerID != exp.runner || got.Cwd != exp.cwd {
			t.Fatalf("Task %q after backfill = (%q, %q), want (%q, %q)", id, got.RunnerID, got.Cwd, exp.runner, exp.cwd)
		}
	}

	// CHECK constraint rejects non-empty cwd with empty runner_id.
	if _, err := conn.ExecContext(ctx, `UPDATE tasks SET runner_id = '', cwd = '/bad' WHERE id = 't-ready'`); err == nil {
		t.Fatal("expected CHECK constraint failure for cwd != '' with runner_id = ''")
	}

	// active_profiles view exposes the template columns aligned with bots & execution_profiles.
	if _, err := q.UpdateBotTemplate(ctx, sqlc.UpdateBotTemplateParams{
		ID: "coder", Instructions: "custom", TemplateID: "coder", TemplateVersion: 1, TemplateHash: "abc",
	}); err != nil {
		t.Fatalf("UpdateBotTemplate: %v", err)
	}
	prof, err := q.ActiveProfileByKey(ctx, "coder")
	if err != nil {
		t.Fatalf("ActiveProfileByKey: %v", err)
	}
	if prof.TemplateID != "coder" || prof.TemplateVersion != 1 || prof.TemplateHash != "abc" {
		t.Fatalf("ActiveProfileByKey template = (%q, %d, %q), want (coder, 1, abc)", prof.TemplateID, prof.TemplateVersion, prof.TemplateHash)
	}

	// Down migrations roll back cleanly (two steps: bot_templates then task_workdir).
	full, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := full.Down(ctx); err != nil {
		t.Fatalf("Down bot_templates: %v", err)
	}
	if _, err := full.Down(ctx); err != nil {
		t.Fatalf("Down task_workdir: %v", err)
	}
	if _, err := full.Up(ctx); err != nil {
		t.Fatalf("Re-Up after Down: %v", err)
	}
}
