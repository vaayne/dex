package db_test

import (
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/db"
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
	const legacy = 20261229100000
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

func TestLegacyAccountDraftColdDBsUpgradeCleanly(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// Build a fresh reference DB on the latest schema for exact sqlite_schema comparison.
	freshPath := filepath.Join(t.TempDir(), "fresh.sqlite")
	freshConn, err := db.Open(ctx, freshPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = freshConn.Close() })
	wantSchema := readNormalizedSchema(t, freshConn)

	variants := []struct {
		name              string
		fs                fs.FS
		hasSingleInstruct bool
	}{
		{name: "draft_160001", fs: buildLegacyDraftFS(t, "202612281600", false, false)},
		{name: "draft_200001", fs: buildLegacyDraftFS(t, "202612282000", true, false)},
		{name: "draft_100001_15162b30", fs: buildLegacyDraftFS(t, "202612291000", true, true), hasSingleInstruct: true},
	}

	for _, variant := range variants {
		for _, multiUser := range []bool{false, true} {
			mode := "single_owner"
			if multiUser {
				mode = "multi_user"
			}
			t.Run(variant.name+"/"+mode, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				oldPath := filepath.Join(dir, "control.sqlite")
				conn, err := sql.Open("sqlite", "file:"+oldPath+"?_pragma=foreign_keys(1)")
				if err != nil {
					t.Fatal(err)
				}
				p, err := goose.NewProvider(goose.DialectSQLite3, conn, variant.fs)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := p.Up(ctx); err != nil {
					t.Fatalf("apply %s: %v", variant.name, err)
				}
				botInsert := `
					INSERT INTO bots (id, name, model_provider, model_id, instructions, main_instructions, work_instructions, owner_id, created_at)
					VALUES ('default', 'Default Bot', '', '', 'Shared', 'Main', 'Work', 'owner', 1);`
				if variant.hasSingleInstruct {
					botInsert = `
					INSERT INTO bots (id, name, model_provider, model_id, instructions, owner_id, created_at)
					VALUES ('default', 'Default Bot', '', '', 'Shared' || char(10) || char(10) || 'Main' || char(10) || char(10) || 'Work', 'owner', 1);`
				}
				if _, err := conn.ExecContext(ctx, botInsert+`
					INSERT INTO access_token (id, token) VALUES (1, 'legacy-owner-token');
					INSERT INTO providers (id, name, api, base_url, api_key, models, created_at, owner_id, shareable, builtin_id)
					VALUES ('owner-shared', 'Owner Shared', 'openai-responses', 'https://api.openai.com/v1', 'owner-secret', 'gpt-5', 1, 'owner', 1, 'openai');
					INSERT INTO sessions (id, user_id, bot_id, channel_key, created_at)
					VALUES (10, 'owner', 'default', 'main', 1);
					INSERT INTO submissions (id, user_id, session_id, content, source_key, origin, source, status, created_at)
					VALUES ('legacy-sub', 'owner', 10, 'Keep me', 'legacy-sub', 'web', 'user', 'done', 1);
				`); err != nil {
					t.Fatal(err)
				}
				if err := account.InitializeInstallation(ctx, conn, ""); err != nil {
					t.Fatal(err)
				}
				var memberToken, memberID string
				if multiUser {
					code, err := account.Create(ctx, conn, "owner", "Alice", "user")
					if err != nil {
						t.Fatal(err)
					}
					memberToken, err = account.Claim(ctx, conn, code)
					if err != nil {
						t.Fatal(err)
					}
					alice, err := account.Authenticate(ctx, sqlc.New(conn), memberToken)
					if err != nil {
						t.Fatal(err)
					}
					memberID = alice.ID
					if _, err := conn.ExecContext(ctx, `
						INSERT INTO providers (id, name, api, base_url, api_key, models, created_at, owner_id, shareable, builtin_id)
						VALUES ('alice-private', 'Alice Private', 'anthropic-messages', 'https://api.anthropic.com/v1', 'alice-secret', 'claude-sonnet', 2, ?, 0, '');
						INSERT INTO resource_grants (kind, resource_id, user_id, granted_by, created_at)
						VALUES ('provider', 'owner-shared', ?, 'owner', 2);
					`, memberID, memberID); err != nil {
						t.Fatal(err)
					}
				}
				if err := conn.Close(); err != nil {
					t.Fatal(err)
				}

				// Open cold DB with current db.Open (bridges 160001..20 or 200001..20 -> 20261229100001..20
				// and applies any missing main migrations: 180000, 190000, 20261229100000).
				upgraded, err := db.Open(ctx, oldPath)
				if err != nil {
					t.Fatalf("upgrade cold %s DB: %v", variant.name, err)
				}
				t.Cleanup(func() { _ = upgraded.Close() })

				// 1. Exact schema parity with fresh latest DB.
				gotSchema := readNormalizedSchema(t, upgraded)
				if gotSchema != wantSchema {
					t.Fatalf("upgraded %s schema differs from fresh schema", variant.name)
				}

				// 2. Single-field bot instructions merged verbatim, credentials, provider ownership/credentials/sharing, and data preserved.
				assertTaskBoardRows(t, upgraded, "SELECT instructions FROM bots WHERE id = 'default'", "Shared\n\nMain\n\nWork")
				if owner, err := account.Authenticate(ctx, sqlc.New(upgraded), "legacy-owner-token"); err != nil || owner.ID != "owner" {
					t.Fatalf("owner credential lost after upgrade: %+v, %v", owner, err)
				}
				assertTaskBoardRows(t, upgraded, `SELECT owner_id || ':' || shareable || ':' || builtin_id || ':' || api_key FROM providers WHERE id = 'owner-shared'`,
					"owner:1:openai:owner-secret")
				if multiUser {
					if alice, err := account.Authenticate(ctx, sqlc.New(upgraded), memberToken); err != nil || alice.Name != "Alice" {
						t.Fatalf("member credential lost after upgrade: %+v, %v", alice, err)
					}
					assertTaskBoardRows(t, upgraded, `SELECT owner_id || ':' || shareable || ':' || api_key FROM providers WHERE id = 'alice-private'`,
						memberID+":0:alice-secret")
					// pin_shared_provider trigger must still block endpoint changes while grant is active.
					if _, err := upgraded.ExecContext(ctx, `UPDATE providers SET base_url = 'https://evil.example/v1' WHERE id = 'owner-shared'`); err == nil || !strings.Contains(err.Error(), "revoke provider grants before changing the endpoint or protocol") {
						t.Fatalf("pin_shared_provider trigger did not fire after %s upgrade: %v", variant.name, err)
					}
					// fresh_provider_grants trigger must still revoke active grants when a provider is recreated.
					if _, err := upgraded.ExecContext(ctx, `
						DELETE FROM providers WHERE id = 'owner-shared';
						INSERT INTO providers (id, name, api, base_url, api_key, models, created_at, owner_id, shareable, builtin_id)
						VALUES ('owner-shared', 'Owner Shared Rebuilt', 'openai-responses', 'https://api.openai.com/v1', 'owner-secret-2', 'gpt-5', 3, 'owner', 1, 'openai');
					`); err != nil {
						t.Fatal(err)
					}
					assertTaskBoardRows(t, upgraded, `SELECT CAST(count(*) AS TEXT) FROM resource_grants WHERE kind='provider' AND resource_id='owner-shared' AND revoked_at IS NULL`, "0")
				}
				// Google Generative AI provider is now supported by providers.api CHECK constraint.
				if _, err := upgraded.ExecContext(ctx, `
					INSERT INTO providers (id, name, api, base_url, api_key, models, created_at, owner_id, shareable, builtin_id)
					VALUES ('google-conn', 'Google', 'google-generative-ai', 'https://generativelanguage.googleapis.com/v1beta', 'g-key', 'gemini-2.5-pro', 4, 'owner', 0, '');
				`); err != nil {
					t.Fatalf("google-generative-ai provider insert failed after %s upgrade: %v", variant.name, err)
				}
				assertTaskBoardRows(t, upgraded, "SELECT content FROM submissions WHERE id = 'legacy-sub'", "Keep me")

				// 3. Version ordering in goose_db_version has 163237, 180000, 190000, 20261229100000 before 20261229100001..20.
				assertTaskBoardRows(t, upgraded, `
					SELECT CAST(version_id AS TEXT)
					FROM goose_db_version
					WHERE is_applied = 1 AND version_id >= 20261228163237
					ORDER BY id
				`,
					"20261228163237", "20261228180000", "20261228190000", "20261229100000",
					"20261229100001", "20261229100002", "20261229100003", "20261229100004", "20261229100005",
					"20261229100006", "20261229100007", "20261229100008", "20261229100009", "20261229100010",
					"20261229100011", "20261229100012", "20261229100013", "20261229100014", "20261229100015",
					"20261229100016", "20261229100017", "20261229100018", "20261229100019", "20261229100020",
				)

				// 4. Both 180000/190000 triggers actively enforce admission, and 4 ephemeral FKs enforce.
				if _, err := upgraded.ExecContext(ctx, `
					INSERT INTO runners (id, name, kind, owner_id, created_at, updated_at)
					VALUES ('docker-host', 'Host', 'runner', 'owner', 1, 1),
					       ('docker-0123456789abcdef0123456789abcdef', 'Ready', 'runner', 'owner', 1, 1),
					       ('docker-fedcba9876543210fedcba9876543210', 'Creating', 'runner', 'owner', 1, 1);
					INSERT INTO docker_runner_hosts (runner_id, image_id, origin) VALUES ('docker-host', 'sha256:x', 'https://dex.example');
					INSERT INTO docker_runners (runner_id, host_id, marker, container_id, phase)
					VALUES ('docker-0123456789abcdef0123456789abcdef', 'docker-host', 'm1', 'c1', 'ready'),
					       ('docker-fedcba9876543210fedcba9876543210', 'docker-host', 'm2', '', 'creating');
					INSERT INTO sessions (id, user_id, bot_id, channel_key, created_at, runner_id)
					VALUES (11, 'owner', 'default', 'chat:creating', 1, 'docker-fedcba9876543210fedcba9876543210'),
					       (12, 'owner', 'default', 'chat:unauth', 1, 'docker-0123456789abcdef0123456789abcdef');
					INSERT INTO tasks (id, user_id, number, title, status, assignee_bot_id, creator_kind, creator_id, created_at, updated_at, responsible_session_id, generation)
					VALUES ('task-eph', 'owner', 1, 'Ephemeral', 'in_progress', 'default', 'owner', '', 1, 1, 10, 1);
					INSERT INTO task_runner_leases (runner_id, task_id, generation)
					VALUES ('docker-0123456789abcdef0123456789abcdef', 'task-eph', 1);
				`); err != nil {
					t.Fatal(err)
				}
				if _, err := upgraded.ExecContext(ctx, `
					INSERT INTO submissions (id, user_id, session_id, content, source_key, origin, source, status, created_at)
					VALUES ('blocked-docker', 'owner', 11, 'blocked', 'blocked-docker', 'web', 'user', 'pending', 1);
				`); err == nil || !strings.Contains(err.Error(), "managed Docker Runner is unavailable") {
					t.Fatalf("check_docker_runner_submission did not fire after %s upgrade: %v", variant.name, err)
				}
				if _, err := upgraded.ExecContext(ctx, `
					INSERT INTO submissions (id, user_id, session_id, content, source_key, origin, source, status, created_at)
					VALUES ('blocked-task-runner', 'owner', 12, 'blocked', 'blocked-task-runner', 'web', 'user', 'pending', 1);
				`); err == nil || !strings.Contains(err.Error(), "Task Runner Session is not authorized") {
					t.Fatalf("check_task_runner_submission did not fire after %s upgrade: %v", variant.name, err)
				}
				for name, stmt := range map[string]string{
					"task_ephemeral_configs":    `INSERT INTO task_ephemeral_configs (task_id, workdir) VALUES ('missing-task', '/home/dex/workspace')`,
					"task_runner_leases":        `INSERT INTO task_runner_leases (runner_id, task_id, generation) VALUES ('missing-runner', 'task-eph', 2)`,
					"task_runner_collaborators": `INSERT INTO task_runner_collaborators (task_id, bot_id, created_at) VALUES ('missing-task', 'default', 2)`,
					"task_runner_sessions":      `INSERT INTO task_runner_sessions (task_id, generation, session_id, bot_id) VALUES ('task-eph', 1, 999999, 'default')`,
				} {
					if _, err := upgraded.ExecContext(ctx, stmt); err == nil || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
						t.Fatalf("%s: %s foreign key not enforced: %v", variant.name, name, err)
					}
				}

				// 5. Multi-user upgraded DB still blocks rollback; single-owner allows rollback to 20261229100000.
				curProvider, err := goose.NewProvider(goose.DialectSQLite3, upgraded, migrationFS(t, func(string) bool { return true }))
				if err != nil {
					t.Fatal(err)
				}
				_, downErr := curProvider.DownTo(ctx, 20261229100000)
				if multiUser {
					if downErr == nil || !strings.Contains(downErr.Error(), "CHECK constraint failed") {
						t.Fatalf("multi-user upgraded %s DB should block rollback: %v", variant.name, downErr)
					}
				} else {
					if downErr != nil {
						t.Fatalf("single-owner upgraded %s DB rollback failed: %v", variant.name, downErr)
					}
					if ver, err := curProvider.GetDBVersion(ctx); err != nil || ver != 20261229100000 {
						t.Fatalf("single-owner upgraded %s DB version after rollback: got %d, err %v", variant.name, ver, err)
					}
				}
			})
		}
	}
}

func readNormalizedSchema(t *testing.T, conn *sql.DB) string {
	t.Helper()
	rows, err := conn.QueryContext(t.Context(), `
		SELECT type, name, tbl_name, coalesce(sql, '')
		FROM sqlite_schema
		WHERE name NOT LIKE 'sqlite_%' AND name <> 'goose_db_version'
		ORDER BY type, name
	`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var b strings.Builder
	for rows.Next() {
		var kind, name, tbl, ddl string
		if err := rows.Scan(&kind, &name, &tbl, &ddl); err != nil {
			t.Fatal(err)
		}
		b.WriteString(kind + "|" + name + "|" + tbl + "|" + strings.Join(strings.Fields(ddl), " ") + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func buildLegacyDraftFS(t *testing.T, accountPrefix string, includeDockerAndTask, includeSingleInstructions bool) fs.FS {
	t.Helper()
	all := migrationFS(t, func(string) bool { return true })
	entries, err := fs.ReadDir(all, ".")
	if err != nil {
		t.Fatal(err)
	}
	out := fstest.MapFS{}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "20261228163237_") {
			continue
		}
		if !includeSingleInstructions && strings.HasPrefix(name, "20261229100000_") {
			continue
		}
		if !includeDockerAndTask && (strings.HasPrefix(name, "20261228180000_") || strings.HasPrefix(name, "20261228190000_")) {
			continue
		}
		data, err := fs.ReadFile(all, name)
		if err != nil {
			t.Fatal(err)
		}
		if rest, ok := strings.CutPrefix(name, "202612291000"); ok {
			name = accountPrefix + rest
			if !includeDockerAndTask {
				// Legacy 160002/160013 ran before 180000/190000 existed, so they had no Docker triggers.
				text := string(data)
				text = strings.ReplaceAll(text, "DROP TRIGGER check_docker_runner_submission;\nDROP TRIGGER check_task_runner_submission;\n", "")
				for _, trig := range []string{"check_docker_runner_submission", "check_task_runner_submission"} {
					for {
						start := strings.Index(text, "-- +goose StatementBegin\nCREATE TRIGGER "+trig)
						if start < 0 {
							break
						}
						end := strings.Index(text[start:], "-- +goose StatementEnd\n")
						if end < 0 {
							t.Fatalf("unterminated trigger block %s in %s", trig, name)
						}
						text = text[:start] + text[start+end+len("-- +goose StatementEnd\n"):]
					}
				}
				data = []byte(text)
			}
		}
		out[name] = &fstest.MapFile{Data: data}
	}
	return out
}
