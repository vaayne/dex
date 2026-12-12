package db_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/recally-io/dex/internal/db"
)

// beforeGoPluginRemoval is the last migration before Dex removed the legacy Go plugins.
const beforeGoPluginRemoval = 20261129170000

// goPluginTables are all the table names that the legacy Go GitHub and Email plugins used.
const goPluginTables = `SELECT name FROM sqlite_schema WHERE name IN (
	'plugin_github_webhook_settings', 'plugin_github_review_pulls', 'plugin_email_sources', 'plugin_email_imap_pulls',
	'github_webhook_settings', 'github_review_pulls', 'email_sources', 'email_imap_pulls',
	'enabled_plugins', 'applied_plugin_migrations') ORDER BY name`

func execFixture(t *testing.T, conn *sql.DB, file string, statements ...string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range append([]string{string(data)}, statements...) {
		if _, err := conn.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%.80s: %v", statement, err)
		}
	}
}

func assertIntactSchema(t *testing.T, conn *sql.DB) {
	t.Helper()
	assertTaskBoardRows(t, conn, `PRAGMA foreign_key_check`)
	assertTaskBoardRows(t, conn, `PRAGMA integrity_check`, "ok")
}

func TestUserKeepsTaskHistoryWhenLegacyGoPluginsAreRemoved(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	provider, err := goose.NewProvider(goose.DialectSQLite3, old, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	// Given a database with the tables of the Go GitHub and Email plugins, their settings and
	// credentials, and Tasks with links, Events, held Events, and waits in old and new namespaces.
	if _, err := provider.UpTo(ctx, beforeGoPluginRemoval); err != nil {
		t.Fatal(err)
	}
	secret := strings.Repeat("s", 40)
	execFixture(t, old, "go_plugin_tables.sql", `
		INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot', 'Bot', '', '', 1);
		INSERT INTO plugin_github_webhook_settings VALUES (7, '`+secret+`', 'bot', 1);
		INSERT INTO plugin_github_review_pulls VALUES (7, 3, 'token', 'c1', 'etag');
		INSERT INTO plugin_email_sources VALUES ('mail', '`+secret+`', 'bot', 1);
		INSERT INTO plugin_email_imap_pulls VALUES ('mail', 'imaps://127.0.0.1:1', 'owner', 'password', 'Dex', 'c1', 7, 42);
		INSERT INTO plugins (name, package, digest, manifest, enabled) VALUES ('github', x'00', 'digest', '{}', 1);
		INSERT INTO plugin_sources (id, plugin_name, name, enabled, config, task_bot_id, hold_unmatched) VALUES ('repo', 'github', 'Repo', 1, '{}', 'bot', 1);
		INSERT INTO bot_plugins VALUES ('bot', 'github');
		INSERT INTO tasks (id, assignee_bot_id, title, number, created_at, updated_at, next_entry_seq, revision, status) VALUES
		  ('pull', 'bot', 'Review the pull', 1, 1, 2, 2, 3, 'in_review'),
		  ('mail', 'bot', 'Answer the mail', 2, 1, 2, 1, 1, 'ready'),
		  ('both', 'bot', 'Both', 3, 1, 2, 1, 1, 'done'),
		  ('new', 'bot', 'New plugins', 4, 1, 2, 1, 1, 'ready'),
		  ('closed', 'bot', 'Closed by the Webhook removal', 5, 1, 2, 1, 1, 'ready');
		INSERT INTO events (id, namespace, event_type, objects, revision, content, source_url, occurred_at, received_at, task_id, disposition) VALUES
		  ('review', 'github.com/repository/7', 'pull_request_review.submitted', '[]', 'r1', 'A review', 'https://github.com/o/r/pull/3', 1, 2, 'pull', 'attached'),
		  ('held', 'email/mail', 'message', '[]', '', 'A held message', '', 1, 2, NULL, 'unmatched');
		INSERT INTO event_holds (event_id, held_at) VALUES ('held', 2);
		INSERT INTO task_entries (task_id, seq, kind, content, created_at, event_id) VALUES ('pull', 1, 'external', 'A review', 2, 'review');
		INSERT INTO task_objects VALUES
		  ('github.com/repository/7', 'pull_request', '3', 'pull'), ('email/mail', 'thread', 'm1', 'mail'),
		  ('github/repo', 'pull_request', '4', 'new');
		INSERT INTO task_waits (task_id, namespace, object_type, object_key, event_type, revision, after_at, resolved_by, closed_at) VALUES
		  ('pull', 'github.com/repository/7', 'pull_request', '3', 'pull_request_review.submitted', 'r1', 1, 'review', NULL),
		  ('pull', 'github.com/repository/7', 'pull_request', '3', 'pull_request_review.submitted', '', 2, NULL, NULL),
		  ('pull', 'github.com/repository/7', 'pull_request', '3', 'check_suite.completed', '', 2, NULL, NULL),
		  ('mail', 'email/mail', 'thread', 'm1', 'message', '', 2, NULL, NULL),
		  ('both', 'github.com/repository/8', 'pull_request', '9', 'check_suite.completed', '', 2, NULL, NULL),
		  ('both', 'email/deleted', 'thread', 'm2', 'message', '', 2, NULL, NULL),
		  ('new', 'github/repo', 'pull_request', '4', 'pull_request_review.submitted', '', 2, NULL, NULL),
		  ('new', 'webhook/calendar', 'entry', '1', 'update', '', 2, NULL, NULL),
		  ('new', 'emails/other', 'thread', 'm3', 'message', '', 2, NULL, NULL),
		  ('closed', 'github.com/repository/7', 'pull_request', '5', 'check_suite.completed', '', 2, NULL, 5);
	`)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	// This rollback scenario stays below the later irreversible workspace migration.
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	upgradeFiles := migrationFS(t, func(name string) bool { return !strings.HasSuffix(name, "_remove_archive.sql") })
	provider, err = goose.NewProvider(goose.DialectSQLite3, conn, upgradeFiles)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}

	// Then the plugin tables, their settings and credentials, and the seam tables are gone.
	assertTaskBoardRows(t, conn, goPluginTables)
	// Open waits in the old namespaces are closed. Resolved waits, waits that are already closed,
	// and waits of other namespaces do not change.
	assertTaskBoardRows(t, conn, `SELECT printf('%s %s %s', task_id, namespace, event_type) FROM task_waits
		WHERE resolved_by IS NULL AND closed_at IS NULL ORDER BY id`,
		"new github/repo pull_request_review.submitted", "new webhook/calendar update", "new emails/other message")
	assertTaskBoardRows(t, conn, `SELECT printf('%s %s', task_id, closed_at > 5) FROM task_waits WHERE closed_at IS NOT NULL ORDER BY id`,
		"pull 1", "pull 1", "mail 1", "both 1", "both 1", "closed 0")
	assertTaskBoardRows(t, conn, `SELECT printf('%s %s', task_id, closed_at IS NULL) FROM task_waits WHERE resolved_by = 'review'`, "pull 1")
	// Each affected Task gets one Timeline entry for each removed plugin. Other Tasks do not change.
	assertTaskBoardRows(t, conn, `SELECT printf('%s %d %s %s %s', task_id, seq, kind, actor_kind, content) FROM task_entries ORDER BY task_id, seq`,
		"both 1 note system Closed waits because Dex removed the legacy GitHub plugin.",
		"both 2 note system Closed waits because Dex removed the legacy Email plugin.",
		"mail 1 note system Closed waits because Dex removed the legacy Email plugin.",
		"pull 1 external owner A review",
		"pull 2 note system Closed waits because Dex removed the legacy GitHub plugin.")
	assertTaskBoardRows(t, conn, `SELECT printf('%s %d/%d %s', id, revision, next_entry_seq, updated_at > 2) FROM tasks ORDER BY number`,
		"pull 4/3 1", "mail 2/2 1", "both 3/3 1", "new 1/1 0", "closed 1/1 0")
	// The Events, the held Event, the links, and the new plugins stay.
	assertTaskBoardRows(t, conn, `SELECT printf('%s %s %s', id, namespace, ifnull(task_id, '-')) FROM events ORDER BY id`,
		"held email/mail -", "review github.com/repository/7 pull")
	assertTaskBoardRows(t, conn, `SELECT printf('%s %s', event_id, ifnull(decision, 'open')) FROM event_holds`, "held open")
	assertTaskBoardRows(t, conn, `SELECT printf('%s %s %s', namespace, object_key, task_id) FROM task_objects ORDER BY namespace`,
		"email/mail m1 mail", "github.com/repository/7 3 pull", "github/repo 4 new")
	assertTaskBoardRows(t, conn, `SELECT printf('%s %s %s', p.name, s.id, b.bot_id) FROM plugins p JOIN plugin_sources s ON s.plugin_name = p.name JOIN bot_plugins b ON b.plugin_name = p.name`,
		"github repo bot")
	assertIntactSchema(t, conn)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	// When the Owner rolls back and upgrades again, the old build gets empty seam tables, and the
	// upgrade adds no Timeline entry again.
	old, err = sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	provider, err = goose.NewProvider(goose.DialectSQLite3, old, upgradeFiles)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.DownTo(ctx, beforeGoPluginRemoval); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	assertTaskBoardRows(t, old, goPluginTables, "applied_plugin_migrations", "enabled_plugins")
	assertTaskBoardRows(t, old, `SELECT count(*) FROM enabled_plugins JOIN applied_plugin_migrations`, "0")
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, old, goPluginTables)
	assertTaskBoardRows(t, old, `SELECT count(*) FROM task_entries`, "5")
	assertIntactSchema(t, old)
}

func TestUserUpgradesFromBeforePluginMigrationsWithoutGoPluginTables(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	provider, err := goose.NewProvider(goose.DialectSQLite3, old, migrationFS(t, func(name string) bool { return name < "20261121200000_" }))
	if err != nil {
		t.Fatal(err)
	}
	// Given a database from before plugin migrations, with the plugin tables without the prefix,
	// their rows, and plugin choices.
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	secret := strings.Repeat("s", 40)
	execFixture(t, old, "pre_plugin_migrations.sql", `
		INSERT INTO plugin_settings (name, enabled) VALUES ('webhook', 1), ('email', 1);
		INSERT INTO github_webhook_settings (repository_id, secret, hold_unmatched) VALUES (10, '`+secret+`', 1);
		INSERT INTO github_review_pulls VALUES (10, 3, 'token', 'c1', '');
		INSERT INTO webhook_sources (id, secret) VALUES ('calendar', '`+secret+`');
		INSERT INTO email_sources (id, secret) VALUES ('mail', '`+secret+`');
		INSERT INTO email_imap_pulls VALUES ('mail', 'imaps://127.0.0.1:1', 'owner', 'password', 'Dex', 'c1', 7, 42);
	`)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	// When Dex opens the workspace, no legacy plugin table is left, and the schema is intact.
	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	assertTaskBoardRows(t, conn, goPluginTables)
	assertTaskBoardRows(t, conn, `SELECT name FROM sqlite_schema WHERE name GLOB '*webhook_sources'`)
	assertIntactSchema(t, conn)
}
