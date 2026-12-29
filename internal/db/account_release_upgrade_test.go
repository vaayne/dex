package db_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserUpgradesRollsBackAndKeepsTheOriginalAdmin(t *testing.T) {
	t.Parallel()

	ctx, dir := t.Context(), t.TempDir()
	oldPath := filepath.Join(dir, "control.sqlite")
	conn, err := sql.Open("sqlite", "file:"+oldPath+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	migrations := migrationFS(t, func(string) bool { return true })
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, migrations)
	if err != nil {
		t.Fatal(err)
	}
	const legacy = 20261228190000
	if _, err := p.UpTo(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots (id, name, model_provider, model_id, created_at)
            VALUES ('default', 'Legacy Bot', '', '', 1),
                   ('collab', 'Collaborator Bot', '', '', 1);
		INSERT INTO prompts (id, name, body) VALUES ('existing', 'Legacy Prompt', 'Keep this text');
		INSERT INTO access_token (id, token) VALUES (1, 'fixture');
		INSERT INTO providers (id,name,api,base_url,models,created_at,directory_id,legacy_route,connection,session_token)
            VALUES ('aws','AWS','bedrock-converse-stream','https://bedrock.example','test',1,'amazon-bedrock','','{"region":"us-east-1"}','synthetic'),
                   ('openai','OpenAI','openai-responses','https://api.openai.com/v1','test',1,'openai','openai','',''),
                   ('azure','Azure','azure-openai','https://azure.example','test',1,'azure','','{"deployment":"test"}','');
        INSERT INTO sessions (id,bot_id,channel_key,created_at,runner_id)
            VALUES (9,'default','main',1,''),
                   (10,'default','chat:ephemeral',1,'docker-0123456789abcdef0123456789abcdef'),
                   (11,'collab','chat:unauth',1,'docker-0123456789abcdef0123456789abcdef'),
                   (12,'default','chat:notready',1,'docker-fedcba9876543210fedcba9876543210');
        INSERT INTO submissions (id,session_id,content,source_key,origin,source,status,created_at) VALUES ('drill-web',9,'Legacy queued message','drill-web','web','user','pending',1);
        INSERT INTO telegram_settings (bot_id, token, allowed_users) VALUES ('default', '42:fixture', '91');
        INSERT INTO runners (id, name, kind, created_at, updated_at)
            VALUES ('docker-host', 'Docker Host', 'outbound', 1, 1),
                   ('docker-0123456789abcdef0123456789abcdef', 'Docker Child', 'outbound', 1, 1),
                   ('docker-fedcba9876543210fedcba9876543210', 'Docker Pending', 'outbound', 1, 1);
        INSERT INTO docker_runner_hosts (runner_id, image_id, origin)
            VALUES ('docker-host', 'sha256:fixture', 'https://dex.example');
        INSERT INTO docker_runners (runner_id, host_id, marker, container_id, phase)
            VALUES ('docker-0123456789abcdef0123456789abcdef', 'docker-host', 'fixture-marker', 'fixture-container', 'ready'),
                   ('docker-fedcba9876543210fedcba9876543210', 'docker-host', 'fixture-marker-2', '', 'creating');
        INSERT INTO tasks (id, number, title, status, assignee_bot_id, creator_kind, creator_id, created_at, updated_at, responsible_session_id, generation)
            VALUES ('task-eph', 1, 'Legacy Ephemeral Task', 'in_progress', 'default', 'owner', '', 1, 1, 10, 1);
        INSERT INTO task_entries (id, task_id, seq, kind, actor_kind, actor_bot_id, trust, content, created_at)
            VALUES (1, 'task-eph', 1, 'status', 'owner', '', 'owner', '', 1);
        INSERT INTO task_ephemeral_configs (task_id, workdir, pending_wake_entry_id)
            VALUES ('task-eph', '/home/dex/workspace', 1);
        INSERT INTO task_runner_leases (runner_id, task_id, generation)
            VALUES ('docker-0123456789abcdef0123456789abcdef', 'task-eph', 1);
        INSERT INTO task_runner_collaborators (task_id, bot_id, created_at)
            VALUES ('task-eph', 'collab', 1);
        INSERT INTO task_runner_sessions (task_id, generation, session_id, bot_id)
            VALUES ('task-eph', 1, 10, 'default');
	`); err != nil {
		t.Fatal(err)
	}
	// Close the old database before taking the cold copy. Exercise upgrades and
	// rollback only on a separate copy, as with a restored backup.
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot, err := os.ReadFile(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	restore := filepath.Join(t.TempDir(), "control.sqlite")
	if err := os.WriteFile(restore, snapshot, 0600); err != nil {
		t.Fatal(err)
	}
	conn, err = sql.Open("sqlite", "file:"+restore+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	p, err = goose.NewProvider(goose.DialectSQLite3, conn, migrations)
	if err != nil {
		t.Fatal(err)
	}
	check := func(wantVersion int64) {
		t.Helper()
		if version, err := p.GetDBVersion(ctx); err != nil || version != wantVersion {
			t.Fatalf("schema version: got %d, want %d, error %v", version, wantVersion, err)
		}
		assertTaskBoardRows(t, conn, "SELECT name FROM bots WHERE id = 'default'", "Legacy Bot")
		assertTaskBoardRows(t, conn, "SELECT body FROM prompts WHERE id = 'existing'", "Keep this text")
		assertTaskBoardRows(t, conn, "SELECT allowed_users FROM telegram_settings WHERE bot_id = 'default'", "91")
		assertTaskBoardRows(t, conn, "SELECT * FROM pragma_foreign_key_check")
		assertTaskBoardRows(t, conn, "PRAGMA integrity_check", "ok")
		assertTaskBoardRows(t, conn, `SELECT directory_id || ':' || api || ':' || connection || ':' || (session_token <> '') FROM providers WHERE id = 'aws'`,
			`amazon-bedrock:bedrock-converse-stream:{"region":"us-east-1"}:1`)
		assertTaskBoardRows(t, conn, "SELECT directory_id || ':' || legacy_route FROM providers WHERE id = 'openai'", "openai:openai")
		assertTaskBoardRows(t, conn, "SELECT directory_id || ':' || api FROM providers WHERE id = 'azure'", "azure:azure-openai")
		assertTaskBoardRows(t, conn, "SELECT image_id FROM docker_runner_hosts WHERE runner_id = 'docker-host'", "sha256:fixture")
		assertTaskBoardRows(t, conn, "SELECT host_id || ':' || phase FROM docker_runners WHERE runner_id = 'docker-0123456789abcdef0123456789abcdef'", "docker-host:ready")
		assertTaskBoardRows(t, conn, "SELECT workdir || ':' || pending_wake_entry_id FROM task_ephemeral_configs WHERE task_id = 'task-eph'", "/home/dex/workspace:1")
		assertTaskBoardRows(t, conn, "SELECT task_id || ':' || generation FROM task_runner_leases WHERE runner_id = 'docker-0123456789abcdef0123456789abcdef'", "task-eph:1")
		assertTaskBoardRows(t, conn, "SELECT bot_id FROM task_runner_collaborators WHERE task_id = 'task-eph'", "collab")
		assertTaskBoardRows(t, conn, "SELECT CAST(session_id AS TEXT) || ':' || bot_id FROM task_runner_sessions WHERE task_id = 'task-eph'", "10:default")
		assertTaskBoardRows(t, conn, "SELECT name FROM sqlite_schema WHERE type = 'trigger' AND name IN ('check_docker_runner_submission', 'check_task_runner_submission') ORDER BY name",
			"check_docker_runner_submission", "check_task_runner_submission")

		// Verify both submission triggers actually fire after table rebuilds.
		subInsert := `INSERT INTO submissions (id,session_id,content,source_key,origin,source,status,created_at) VALUES (?,?,'probe',?,'web','user','pending',2)`
		if wantVersion > legacy {
			subInsert = `INSERT INTO submissions (id,session_id,content,source_key,origin,source,status,created_at,user_id) VALUES (?,?,'probe',?,'web','user','pending',2,'owner')`
		}
		if _, err := conn.ExecContext(ctx, subInsert, "probe-docker", 12, "probe-docker"); err == nil || !strings.Contains(err.Error(), "managed Docker Runner is unavailable") {
			t.Fatalf("version %d: check_docker_runner_submission trigger did not fire: %v", wantVersion, err)
		}
		if _, err := conn.ExecContext(ctx, subInsert, "probe-task-runner", 11, "probe-task-runner"); err == nil || !strings.Contains(err.Error(), "Task Runner Session is not authorized") {
			t.Fatalf("version %d: check_task_runner_submission trigger did not fire: %v", wantVersion, err)
		}

		// Verify foreign keys on all four task ephemeral runner tables remain enforced.
		for name, stmt := range map[string]string{
			"task_ephemeral_configs":    `INSERT INTO task_ephemeral_configs (task_id, workdir) VALUES ('missing-task', '/home/dex/workspace')`,
			"task_runner_leases":        `INSERT INTO task_runner_leases (runner_id, task_id, generation) VALUES ('missing-runner', 'task-eph', 2)`,
			"task_runner_collaborators": `INSERT INTO task_runner_collaborators (task_id, bot_id, created_at) VALUES ('missing-task', 'collab', 2)`,
			"task_runner_sessions":      `INSERT INTO task_runner_sessions (task_id, generation, session_id, bot_id) VALUES ('task-eph', 1, 999999, 'default')`,
		} {
			if _, err := conn.ExecContext(ctx, stmt); err == nil || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
				t.Fatalf("version %d: %s foreign key not enforced: %v", wantVersion, name, err)
			}
		}
	}
	check(legacy)
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	latest, err := p.GetDBVersion(ctx)
	if err != nil || latest <= legacy {
		t.Fatalf("upgraded schema: %d, %v", latest, err)
	}
	check(latest)
	assertTaskBoardRows(t, conn, "SELECT name FROM sqlite_schema WHERE name='account_enrollment'")
	if err := account.InitializeInstallation(ctx, conn, ""); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, "SELECT status || ':' || reason || ':' || content FROM submissions WHERE id = 'drill-web'", "unanswered:resource access denied:Legacy queued message")
	if owner, err := account.Authenticate(ctx, sqlc.New(conn), "fixture"); err != nil || owner.ID != "owner" {
		t.Fatalf("stored credential for initial admin: %v", err)
	}
	if _, err := conn.ExecContext(ctx, "UPDATE account_preferences SET context_window=32768 WHERE user_id='owner'"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	check(legacy)
	assertTaskBoardRows(t, conn, "SELECT token FROM access_token", "fixture")
	assertTaskBoardRows(t, conn, "SELECT CAST(context_window AS TEXT) FROM system_settings WHERE id=1", "32768")
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	check(latest)
	if err := account.InitializeInstallation(ctx, conn, ""); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, "SELECT owner_id || ':' || shareable || ':' || builtin_id FROM providers WHERE id = 'openai'", "owner:0:openai")
	assertTaskBoardRows(t, conn, "SELECT status FROM submissions WHERE id = 'drill-web'", "unanswered")
	// Legacy tables do not all have a foreign key to users. The downgrade
	// must keep a non-owner resource even if its user record is missing.
	if _, err := conn.ExecContext(ctx, "UPDATE providers SET owner_id='unregistered' WHERE id='aws'"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, legacy); err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
		t.Fatalf("downgrade with non-owner data should fail: %v", err)
	}
	check(latest)
	if err := account.InitializeInstallation(ctx, conn, ""); err != nil {
		t.Fatal(err)
	}
	assertTaskBoardRows(t, conn, "SELECT owner_id FROM providers WHERE id = 'aws'", "unregistered")
	if _, err := conn.ExecContext(ctx, "UPDATE providers SET owner_id='owner' WHERE id='aws'"); err != nil {
		t.Fatal(err)
	}
	if err := account.InitializeInstallation(ctx, conn, ""); err != nil {
		t.Fatal(err)
	}
	if owner, err := account.Authenticate(ctx, sqlc.New(conn), "fixture"); err != nil || owner.ID != "owner" {
		t.Fatalf("stored credential after re-upgrade: %v", err)
	}
	code, err := account.Create(ctx, conn, "owner", "Member", "user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := account.Claim(ctx, conn, code); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, legacy); err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
		t.Fatalf("downgrade after adding a member should fail: %v", err)
	}
	check(latest)
	assertTaskBoardRows(t, conn, "SELECT name FROM users WHERE id<>'owner'", "Member")
}
