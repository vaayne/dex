package db_test

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func seedUnifiedV4(t *testing.T, path string, corrupt bool) {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(name string) bool {
		return name <= "20261231100000_single_database.sql"
	}))
	if err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	if _, err := provider.Up(t.Context()); err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	sessionBot := "alpha"
	if corrupt {
		sessionBot = "beta"
	}
	for _, stmt := range []string{
		`INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES ('alpha','Alpha','faux','echo',1),('beta','Beta','faux','echo',1)`,
		`INSERT INTO sessions(id,bot_id,channel_key,execution_id,created_at) VALUES (1,'alpha','chat:alpha-main',10,1),(2,'beta','chat:beta-main',20,1)`,
		`INSERT INTO exec_record_ids(id,bot_id,record_type) VALUES
		 (10,'alpha','conversation'),(12,'alpha','conversation'),(20,'beta','conversation'),
		 (30,'alpha','document'),(40,'beta','document'),
		 (50,'alpha','entry'),(51,'beta','entry')`,
		`INSERT INTO exec_conversations(id,owner_conversation_id,owner_task_id,record) VALUES
		 (10,NULL,NULL,'{"id":10}'),
		 (12,NULL,NULL,'{"id":12,"parent":{"conversationId":10,"at":50}}'),
		 (20,NULL,NULL,'{"id":20}')`,
		`INSERT INTO exec_entries(id,conversation_id,head,commit_seq,record) VALUES
		 (50,10,NULL,1,'{"id":50,"conversationId":10}'),
		 (51,20,NULL,2,'{"id":51,"conversationId":20}')`,
		`INSERT INTO exec_documents(id,kind,family,key_value,scope_kind,owner_id,created_at,retired_at,record) VALUES
		 (30,'dex.compact.receipt',1,'same','session',0,1,NULL,'{"id":30,"kind":"dex.compact.receipt","key":"same","scope":{"kind":"session"}}'),
		 (40,'dex.compact.receipt',1,'same','session',0,1,NULL,'{"id":40,"kind":"dex.compact.receipt","key":"same","scope":{"kind":"session"}}')`,
	} {
		if _, err := conn.ExecContext(t.Context(), stmt); err != nil {
			_ = conn.Close()
			t.Fatal(err)
		}
	}
	if _, err := conn.ExecContext(t.Context(), `UPDATE sessions SET bot_id=? WHERE id=1`, sessionBot); err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestUserUpgradesUnifiedExecutionOwnershipAndRekeysReceipts(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	seedUnifiedV4(t, path, false)
	conn, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	missing, err := sqlc.New(conn).HasMissingExecution(t.Context())
	if err != nil || missing {
		t.Fatalf("missing=%v err=%v", missing, err)
	}
	var botColumns int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM pragma_table_info('exec_record_ids') WHERE name='bot_id'`).Scan(&botColumns); err != nil || botColumns != 0 {
		t.Fatalf("exec_record_ids still has bot_id: %d %v", botColumns, err)
	}
	var retiredTriggers, retiredIndexes int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM sqlite_schema WHERE name='delete_bot_execution' AND type='trigger'`).Scan(&retiredTriggers); err != nil || retiredTriggers != 0 {
		t.Fatalf("retired business trigger count = %d, %v", retiredTriggers, err)
	}
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM sqlite_schema WHERE name='exec_record_ids_bot' AND type='index'`).Scan(&retiredIndexes); err != nil || retiredIndexes != 0 {
		t.Fatalf("retired v4 index count = %d, %v", retiredIndexes, err)
	}
	for conversation, want := range map[int64]string{10: "alpha", 12: "alpha", 20: "beta"} {
		var got string
		if err := conn.QueryRowContext(t.Context(), `SELECT bot_id FROM conversation_owners WHERE conversation_id=?`, conversation).Scan(&got); err != nil || got != want {
			t.Fatalf("owner conversation %d = %q, %v; want %q", conversation, got, err, want)
		}
	}
	for id, want := range map[int64]string{30: "5:alphasame", 40: "4:betasame"} {
		var keyValue, record string
		if err := conn.QueryRowContext(t.Context(), `SELECT key_value, record FROM exec_documents WHERE id=?`, id).Scan(&keyValue, &record); err != nil {
			t.Fatal(err)
		}
		if keyValue != want || !strings.Contains(record, `"key":"`+want+`"`) {
			t.Fatalf("receipt %d key_value=%q record=%s; want %q", id, keyValue, record, want)
		}
	}
	var sessions string
	if err := conn.QueryRowContext(t.Context(), `SELECT group_concat(execution_id,',') FROM (SELECT execution_id FROM sessions ORDER BY id)`).Scan(&sessions); err != nil || sessions != "10,20" {
		t.Fatalf("session execution IDs = %q, %v", sessions, err)
	}
	var violations int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM pragma_foreign_key_check`).Scan(&violations); err != nil || violations != 0 {
		t.Fatalf("foreign key violations = %d, %v", violations, err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var keyValue string
	if err := reopened.QueryRowContext(t.Context(), `SELECT key_value FROM exec_documents WHERE id=30`).Scan(&keyValue); err != nil || keyValue != "5:alphasame" {
		t.Fatalf("second start changed receipt key to %q: %v", keyValue, err)
	}
}

func TestUserRejectsMismatchedExecutionOwnerAtomically(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	seedUnifiedV4(t, path, true)
	if _, err := db.Open(t.Context(), path); err == nil || !strings.Contains(err.Error(), "session_execution_owner_mismatch") {
		t.Fatalf("mismatched execution owner was accepted: %v", err)
	}
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var columns, owners int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM pragma_table_info('exec_record_ids') WHERE name='bot_id'`).Scan(&columns); err != nil || columns != 1 {
		t.Fatalf("failed migration changed exec_record_ids: columns=%d %v", columns, err)
	}
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM sqlite_schema WHERE name='conversation_owners'`).Scan(&owners); err != nil || owners != 0 {
		t.Fatalf("failed migration left ownership table: %d %v", owners, err)
	}
	var keyValue string
	if err := conn.QueryRowContext(t.Context(), `SELECT key_value FROM exec_documents WHERE id=30`).Scan(&keyValue); err != nil || keyValue != "same" {
		t.Fatalf("failed migration changed receipt key to %q: %v", keyValue, err)
	}
	if _, err := conn.ExecContext(t.Context(), `UPDATE sessions SET bot_id='alpha' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("retry after correction: %v", err)
	}
	if err := upgraded.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestUserFreshDatabaseStartsWithSharedExecutionOwner(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	conn, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	assertQueryString(t, conn, `SELECT version FROM durable_schema WHERE singleton = 1`, "5")
	assertQueryString(t, conn, `SELECT count(*) FROM sqlite_schema WHERE name = 'conversation_owners' AND type = 'table'`, "1")
	assertQueryString(t, conn, `SELECT count(*) FROM pragma_table_info('exec_record_ids') WHERE name = 'bot_id'`, "0")
	assertQueryString(t, conn, `SELECT count(*) FROM sqlite_schema WHERE name = 'delete_bot_execution' AND type = 'trigger'`, "0")
	assertQueryString(t, conn, `SELECT count(*) FROM sqlite_schema WHERE name = 'exec_record_ids_bot' AND type = 'index'`, "0")
}

const sharedExecutionOwnerVersion = 20270101000000

func openMigrationProvider(t *testing.T, path string) (*sql.DB, *goose.Provider) {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	return conn, provider
}

func seedDowngradeFixture(t *testing.T, conn *sql.DB) {
	t.Helper()
	for _, stmt := range []string{
		`INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES ('alpha','Alpha','faux','echo',1),('beta','Beta','faux','echo',1)`,
		`INSERT INTO sessions(id,bot_id,channel_key,execution_id,created_at) VALUES
		 (1,'alpha','chat:alpha-main',10,1),(2,'beta','chat:beta-main',20,1),(3,'alpha','chat:alpha-child',12,1)`,
		`INSERT INTO exec_record_ids(id,bot_id,record_type) VALUES
		 (10,'alpha','conversation'),(12,'alpha','conversation'),(14,'alpha','conversation'),(20,'beta','conversation'),
		 (30,'alpha','document'),(31,'alpha','document'),(32,'alpha','document'),(33,'beta','document'),(34,'beta','document'),(35,'beta','document'),
		 (50,'alpha','entry'),(52,'alpha','entry'),(51,'beta','entry'),
		 (60,'alpha','task'),(61,'beta','task'),
		 (70,'alpha','submission'),(71,'beta','submission')`,
		`INSERT INTO exec_conversations(id,owner_conversation_id,owner_task_id,record) VALUES
		 (10,NULL,NULL,'{"id":10}'),
		 (12,NULL,NULL,'{"id":12,"parent":{"conversationId":10,"at":50}}'),
		 (14,10,60,'{"id":14,"owner":{"conversationId":10,"taskId":60}}'),
		 (20,NULL,NULL,'{"id":20}')`,
		`INSERT INTO exec_entries(id,conversation_id,head,commit_seq,record) VALUES
		 (50,10,NULL,1,'{"id":50,"conversationId":10}'),
		 (52,12,NULL,2,'{"id":52,"conversationId":12}'),
		 (51,20,NULL,3,'{"id":51,"conversationId":20}')`,
		`INSERT INTO exec_tasks(id,conversation_id,kind,status,abort_requested,background,record) VALUES
		 (60,10,'pi.compaction','terminal',0,0,'{"id":60,"conversationId":10}'),
		 (61,20,'pi.generation','terminal',0,0,'{"id":61,"conversationId":20}')`,
		`INSERT INTO exec_submissions(id,conversation_id,request_id,status,record) VALUES
		 (70,10,'req-a','done','{"id":70,"conversationId":10}'),
		 (71,20,'req-b','done','{"id":71,"conversationId":20}')`,
		`INSERT INTO exec_documents(id,kind,family,key_value,scope_kind,owner_id,created_at,retired_at,record) VALUES
		 (30,'pi.live',0,'','conversation',10,1,NULL,'{"id":30,"kind":"pi.live","scope":{"kind":"conversation","conversationId":10},"createdAt":1,"retiredAt":null}'),
		 (31,'pi.tool.nested-call',1,'call-1','task',60,2,NULL,'{"id":31,"kind":"pi.tool.nested-call","key":"call-1","scope":{"kind":"task","taskId":60},"createdAt":2,"retiredAt":null}'),
		 (32,'dex.compact.receipt',1,'same','session',0,3,NULL,'{"id":32,"kind":"dex.compact.receipt","key":"same","scope":{"kind":"session"},"createdAt":3,"retiredAt":null}'),
		 (33,'dex.compact.receipt',1,'same','session',0,4,NULL,'{"id":33,"kind":"dex.compact.receipt","key":"same","scope":{"kind":"session"},"createdAt":4,"retiredAt":null}'),
		 (34,'pi.codemode.run',1,'run-key','task',61,5,NULL,'{"id":34,"kind":"pi.codemode.run","key":"run-key","scope":{"kind":"task","taskId":61},"createdAt":5,"retiredAt":null}'),
		 (35,'pi.codemode.store',0,'','conversation',20,6,NULL,'{"id":35,"kind":"pi.codemode.store","scope":{"kind":"conversation","conversationId":20},"createdAt":6,"retiredAt":null}')`,
		`INSERT INTO exec_document_revisions(document_id,seq,kind,version,content) VALUES
		 (32,1,'base',1,'{"taskId":60,"conversationId":10,"instructions":"keep alpha"}'),
		 (33,1,'base',1,'{"taskId":61,"conversationId":20,"instructions":"keep beta"}')`,
	} {
		if _, err := conn.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
}

func assertQueryString(t *testing.T, conn *sql.DB, query, want string) {
	t.Helper()
	var got string
	if err := conn.QueryRowContext(t.Context(), query).Scan(&got); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	if got != want {
		t.Fatalf("%s = %q, want %q", query, got, want)
	}
}

func TestUserRoundTripsSharedExecutionOwnershipDowngrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	conn, provider := openMigrationProvider(t, path)
	defer func() { _ = conn.Close() }()

	// Given a v4 database covering every execution record type and both Bots.
	if _, err := provider.UpTo(ctx, 20261231100000); err != nil {
		t.Fatal(err)
	}
	seedDowngradeFixture(t, conn)
	if _, err := provider.UpTo(ctx, sharedExecutionOwnerVersion); err != nil {
		t.Fatal(err)
	}
	// When the latest migration is applied, every record has a single owner
	// and per-Bot compact receipt keys no longer collide.
	assertQueryString(t, conn, `SELECT group_concat(conversation_id || ':' || bot_id, ' ') FROM (SELECT conversation_id, bot_id FROM conversation_owners ORDER BY conversation_id)`,
		"10:alpha 12:alpha 14:alpha 20:beta")
	assertQueryString(t, conn, `SELECT group_concat(id || ':' || key_value || ':' || json_extract(record, '$.key'), ' ') FROM (SELECT id, key_value, record FROM exec_documents WHERE id IN (32, 33) ORDER BY id)`,
		"32:5:alphasame:5:alphasame 33:4:betasame:4:betasame")
	assertQueryString(t, conn, `SELECT version FROM durable_schema WHERE singleton = 1`, "5")

	// When the migration is rolled back, then old per-Bot ownership, raw receipt
	// keys, the Bot delete trigger, and the schema version return together.
	if _, err := provider.DownTo(ctx, 20261231100000); err != nil {
		t.Fatal(err)
	}
	assertQueryString(t, conn, `SELECT group_concat(id || ':' || bot_id, ' ') FROM (SELECT id, bot_id FROM exec_record_ids ORDER BY id)`,
		"10:alpha 12:alpha 14:alpha 20:beta 30:alpha 31:alpha 32:alpha 33:beta 34:beta 35:beta 50:alpha 51:beta 52:alpha 60:alpha 61:beta 70:alpha 71:beta")
	assertQueryString(t, conn, `SELECT group_concat(id || ':' || key_value || ':' || json_extract(record, '$.key'), ' ') FROM (SELECT id, key_value, record FROM exec_documents WHERE id IN (32, 33) ORDER BY id)`,
		"32:same:same 33:same:same")
	assertQueryString(t, conn, `SELECT group_concat(id, ',') FROM (SELECT id FROM exec_documents JOIN exec_record_ids USING(id) WHERE bot_id = 'alpha' AND kind = 'dex.compact.receipt' AND scope_kind = 'session' AND key_value = 'same' ORDER BY id)`, "32")
	assertQueryString(t, conn, `SELECT group_concat(id, ',') FROM (SELECT id FROM exec_documents JOIN exec_record_ids USING(id) WHERE bot_id = 'beta' AND kind = 'dex.compact.receipt' AND scope_kind = 'session' AND key_value = 'same' ORDER BY id)`, "33")
	assertQueryString(t, conn, `SELECT version FROM durable_schema WHERE singleton = 1`, "4")
	assertQueryString(t, conn, `SELECT count(*) FROM sqlite_schema WHERE name = 'conversation_owners'`, "0")
	assertQueryString(t, conn, `SELECT count(*) FROM sqlite_schema WHERE name = 'exec_record_ids_bot' AND type = 'index'`, "1")
	assertQueryString(t, conn, `SELECT count(*) FROM sqlite_schema WHERE name = 'delete_bot_execution' AND type = 'trigger'`, "1")
	assertQueryString(t, conn, `SELECT group_concat(document_id || ':' || seq || ':' || content, ' ') FROM (SELECT document_id, seq, content FROM exec_document_revisions ORDER BY document_id, seq)`,
		`32:1:{"taskId":60,"conversationId":10,"instructions":"keep alpha"} 33:1:{"taskId":61,"conversationId":20,"instructions":"keep beta"}`)
	assertIntactSchema(t, conn)

	// And deleting a Bot still removes all execution records owned by it.
	if _, err := conn.ExecContext(ctx, `INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES ('gamma','Gamma','faux','echo',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO exec_record_ids(id,bot_id,record_type) VALUES (999,'gamma','conversation')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM bots WHERE id = 'gamma'`); err != nil {
		t.Fatal(err)
	}
	assertQueryString(t, conn, `SELECT count(*) FROM exec_record_ids WHERE id = 999`, "0")

	// When the migration is applied again, then the v5 ownership and receipt
	// addresses return without double-prefixing.
	if _, err := provider.UpTo(ctx, sharedExecutionOwnerVersion); err != nil {
		t.Fatal(err)
	}
	assertQueryString(t, conn, `SELECT count(*) FROM pragma_table_info('exec_record_ids') WHERE name = 'bot_id'`, "0")
	assertQueryString(t, conn, `SELECT group_concat(conversation_id || ':' || bot_id, ' ') FROM (SELECT conversation_id, bot_id FROM conversation_owners ORDER BY conversation_id)`,
		"10:alpha 12:alpha 14:alpha 20:beta")
	assertQueryString(t, conn, `SELECT group_concat(id || ':' || key_value || ':' || json_extract(record, '$.key'), ' ') FROM (SELECT id, key_value, record FROM exec_documents WHERE id IN (32, 33) ORDER BY id)`,
		"32:5:alphasame:5:alphasame 33:4:betasame:4:betasame")
	assertQueryString(t, conn, `SELECT version FROM durable_schema WHERE singleton = 1`, "5")
	assertIntactSchema(t, conn)
}

func migrationSnapshot(t *testing.T, conn *sql.DB) string {
	t.Helper()
	queries := []string{
		`SELECT coalesce(group_concat(sql, char(10)), '') FROM (SELECT sql FROM sqlite_schema WHERE sql IS NOT NULL ORDER BY type, name)`,
		`SELECT version FROM durable_schema WHERE singleton = 1`,
		`SELECT coalesce(group_concat(id || '|' || record_type, ' '), '') FROM (SELECT id, record_type FROM exec_record_ids ORDER BY id)`,
		`SELECT coalesce(group_concat(conversation_id || '|' || bot_id || '|' || created_at, ' '), '') FROM (SELECT conversation_id, bot_id, created_at FROM conversation_owners ORDER BY conversation_id)`,
		`SELECT coalesce(group_concat(id || '|' || owner_conversation_id || '|' || owner_task_id || '|' || record, ' '), '') FROM (SELECT id, owner_conversation_id, owner_task_id, record FROM exec_conversations ORDER BY id)`,
		`SELECT coalesce(group_concat(id || '|' || conversation_id || '|' || coalesce(head, '') || '|' || commit_seq || '|' || record, ' '), '') FROM (SELECT id, conversation_id, head, commit_seq, record FROM exec_entries ORDER BY id)`,
		`SELECT coalesce(group_concat(id || '|' || conversation_id || '|' || kind || '|' || status || '|' || record, ' '), '') FROM (SELECT id, conversation_id, kind, status, record FROM exec_tasks ORDER BY id)`,
		`SELECT coalesce(group_concat(id || '|' || conversation_id || '|' || coalesce(request_id, '') || '|' || status || '|' || record, ' '), '') FROM (SELECT id, conversation_id, request_id, status, record FROM exec_submissions ORDER BY id)`,
		`SELECT coalesce(group_concat(id || '|' || kind || '|' || family || '|' || key_value || '|' || scope_kind || '|' || owner_id || '|' || created_at || '|' || coalesce(retired_at, '') || '|' || record, ' '), '') FROM (SELECT id, kind, family, key_value, scope_kind, owner_id, created_at, retired_at, record FROM exec_documents ORDER BY id)`,
		`SELECT coalesce(group_concat(document_id || '|' || seq || '|' || kind || '|' || version || '|' || content, ' '), '') FROM (SELECT document_id, seq, kind, version, content FROM exec_document_revisions ORDER BY document_id, seq)`,
		`SELECT coalesce(group_concat(version_id || '|' || is_applied, ' '), '') FROM (SELECT version_id, is_applied FROM goose_db_version ORDER BY version_id)`,
	}
	var b strings.Builder
	for _, query := range queries {
		var value string
		if err := conn.QueryRowContext(t.Context(), query).Scan(&value); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		b.WriteString(value)
		b.WriteByte('\n')
	}
	return b.String()
}

func TestUserRejectsUnrestorableExecutionOwnershipDowngradeAtomically(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		mutate string
	}{
		{"missing conversation owner", `DELETE FROM conversation_owners WHERE conversation_id = 10`},
		{"session document without owner namespace", `INSERT INTO exec_record_ids(id, record_type) VALUES (90, 'document');
			INSERT INTO exec_documents(id, kind, family, key_value, scope_kind, owner_id, created_at, retired_at, record)
			VALUES (90, 'custom.session', 1, 'note', 'session', 0, 9, NULL,
				'{"id":90,"kind":"custom.session","key":"note","scope":{"kind":"session"},"createdAt":9,"retiredAt":null}')`},
		{"compact receipt without owner prefix", `INSERT INTO exec_record_ids(id, record_type) VALUES (91, 'document');
			INSERT INTO exec_documents(id, kind, family, key_value, scope_kind, owner_id, created_at, retired_at, record)
			VALUES (91, 'dex.compact.receipt', 1, 'same', 'session', 0, 9, NULL,
				'{"id":91,"kind":"dex.compact.receipt","key":"same","scope":{"kind":"session"},"createdAt":9,"retiredAt":null}')`},
		{"compact receipt record key mismatch", `INSERT INTO exec_record_ids(id, record_type) VALUES (92, 'document');
			INSERT INTO exec_documents(id, kind, family, key_value, scope_kind, owner_id, created_at, retired_at, record)
			VALUES (92, 'dex.compact.receipt', 1, '5:alphasame', 'session', 0, 9, NULL,
				'{"id":92,"kind":"dex.compact.receipt","key":"5:alphadiff","scope":{"kind":"session"},"createdAt":9,"retiredAt":null}')`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "control.sqlite")
			conn, provider := openMigrationProvider(t, path)
			if _, err := provider.UpTo(ctx, 20261231100000); err != nil {
				t.Fatal(err)
			}
			seedDowngradeFixture(t, conn)
			if _, err := provider.UpTo(ctx, sharedExecutionOwnerVersion); err != nil {
				t.Fatal(err)
			}
			if _, err := conn.ExecContext(ctx, tc.mutate); err != nil {
				t.Fatal(err)
			}
			before := migrationSnapshot(t, conn)

			// When Dex tries to roll back an unrestorable database, then the
			// downgrade fails before schema changes and leaves v5 usable.
			if _, err := provider.DownTo(ctx, 20261231100000); err == nil || !strings.Contains(err.Error(), "malformed JSON") {
				t.Fatalf("unsafe downgrade error = %v, want ownership guard failure", err)
			}
			if after := migrationSnapshot(t, conn); after != before {
				t.Fatalf("failed downgrade changed the database:\nbefore:\n%s\nafter:\n%s", before, after)
			}
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := db.Open(ctx, path)
			if err != nil {
				t.Fatalf("reopen unchanged v5 database: %v", err)
			}
			defer func() { _ = reopened.Close() }()
			assertQueryString(t, reopened, `SELECT version FROM durable_schema WHERE singleton = 1`, "5")
			assertQueryString(t, reopened, `SELECT key_value FROM exec_documents WHERE id = 32`, "5:alphasame")
			assertQueryString(t, reopened, `SELECT count(*) FROM sqlite_schema WHERE name = 'conversation_owners' AND type = 'table'`, "1")
			assertIntactSchema(t, reopened)
		})
	}
}

func executionTablesSnapshot(t *testing.T, conn *sql.DB) string {
	t.Helper()
	tables := []string{
		"exec_record_ids", "exec_conversations", "exec_entries", "exec_tasks",
		"exec_submissions", "exec_documents", "exec_document_revisions",
		"durable_schema", "goose_db_version",
	}
	var b strings.Builder
	for _, table := range tables {
		func() {
			rows, err := conn.QueryContext(t.Context(), `SELECT * FROM `+table+` ORDER BY 1`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			cols, err := rows.Columns()
			if err != nil {
				t.Fatal(err)
			}
			b.WriteString(table + ":" + strings.Join(cols, ",") + "\n")
			for rows.Next() {
				vals := make([]any, len(cols))
				ptrs := make([]any, len(cols))
				for i := range vals {
					ptrs[i] = &vals[i]
				}
				if err := rows.Scan(ptrs...); err != nil {
					t.Fatal(err)
				}
				for _, v := range vals {
					switch x := v.(type) {
					case []byte:
						b.Write(x)
					case nil:
						b.WriteString("<nil>")
					default:
						fmt.Fprint(&b, x)
					}
					b.WriteByte(0x1f)
				}
				b.WriteByte('\n')
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
		}()
	}
	return b.String()
}

func TestUserRejectsInvalidV4ExecutionIdentityAtomically(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		mutate string
		want   string
	}{
		{"session missing execution 99", `UPDATE sessions SET execution_id=99 WHERE id=1`, "session_execution_owner_mismatch"},
		{"session owner mismatch", `UPDATE sessions SET bot_id='beta' WHERE id=1`, "session_execution_owner_mismatch"},
		{"alpha entry 50 points to beta conversation 20", `
			INSERT INTO exec_record_ids(id,bot_id,record_type) VALUES (49,'alpha','entry');
			INSERT INTO exec_entries(id,conversation_id,head,commit_seq,record) VALUES (49,10,NULL,1,'{"id":49,"conversationId":10}');
			UPDATE exec_conversations SET record='{"id":12,"parent":{"conversationId":10,"at":49}}' WHERE id=12;
			UPDATE exec_entries SET conversation_id=20, record=json_set(record,'$.conversationId',20) WHERE id=50;
		`, "record_conversation_mismatch"},
		{"entry missing conversation", `UPDATE exec_entries SET conversation_id=999, record=json_set(record,'$.conversationId',999) WHERE id=52`, "record_conversation_mismatch"},
		{"entry record conversation mismatch", `UPDATE exec_entries SET record=json_set(record,'$.conversationId',20) WHERE id=50`, "record_conversation_mismatch"},
		{"task in another bot conversation", `
			INSERT INTO exec_record_ids(id,bot_id,record_type) VALUES (62,'beta','task');
			INSERT INTO exec_tasks(id,conversation_id,kind,status,abort_requested,background,record) VALUES (62,10,'pi.generation','terminal',0,0,'{"id":62,"conversationId":10}');
		`, "record_conversation_mismatch"},
		{"submission in another bot conversation", `UPDATE exec_submissions SET conversation_id=20, record=json_set(record,'$.conversationId',20) WHERE id=70`, "record_conversation_mismatch"},
		{"orphan record id without submission", `DELETE FROM exec_submissions WHERE id=70`, "execution_record_type_mismatch"},
		{"record id wrong record_type", `UPDATE exec_record_ids SET record_type='task' WHERE id=50`, "execution_record_type_mismatch"},
		{"owner task belongs to other conversation", `UPDATE exec_conversations SET owner_task_id=61, record='{"id":14,"owner":{"conversationId":10,"taskId":61}}' WHERE id=14`, "conversation_owner_mismatch"},
		{"owner column mismatch", `UPDATE exec_conversations SET owner_task_id=61 WHERE id=14`, "conversation_owner_mismatch"},
		{"owner bot mismatch with matching task", `UPDATE exec_conversations SET owner_conversation_id=20, owner_task_id=61, record='{"id":14,"owner":{"conversationId":20,"taskId":61}}' WHERE id=14`, "conversation_owner_mismatch"},
		{"parent at entry from another bot", `UPDATE exec_conversations SET record='{"id":12,"parent":{"conversationId":10,"at":51}}' WHERE id=12`, "conversation_parent_owner_mismatch"},
		{"parent at zero", `UPDATE exec_conversations SET record='{"id":12,"parent":{"conversationId":10,"at":0}}' WHERE id=12`, "conversation_parent_owner_mismatch"},
		{"parent bot mismatch", `UPDATE exec_conversations SET record='{"id":12,"parent":{"conversationId":20,"at":51}}' WHERE id=12`, "conversation_parent_owner_mismatch"},
		{"parent at beyond ancestor fork boundary", `
			INSERT INTO exec_record_ids(id,bot_id,record_type) VALUES (5,'alpha','conversation'),(16,'alpha','conversation'),(40,'alpha','entry'),(41,'alpha','entry');
			INSERT INTO exec_conversations(id,record) VALUES (5,'{"id":5}'),(16,'{"id":16}');
			INSERT INTO exec_entries(id,conversation_id,head,commit_seq,record) VALUES (40,5,NULL,10,'{"id":40,"conversationId":5}'),(41,5,NULL,11,'{"id":41,"conversationId":5}');
			UPDATE exec_conversations SET record='{"id":10,"parent":{"conversationId":5,"at":40}}' WHERE id=10;
			UPDATE exec_conversations SET record='{"id":16,"parent":{"conversationId":10,"at":41}}' WHERE id=16;
		`, "conversation_parent_owner_mismatch"},
		{"conversation document owner bot mismatch", `UPDATE exec_documents SET owner_id=10, record=json_set(record,'$.scope.conversationId',10) WHERE id=35`, "document_scope_mismatch"},
		{"task document task missing", `UPDATE exec_documents SET owner_id=999, record=json_set(record,'$.scope.taskId',999) WHERE id=31`, "document_scope_mismatch"},
		{"task document bot mismatch", `UPDATE exec_documents SET owner_id=61, record=json_set(record,'$.scope.taskId',61) WHERE id=31`, "document_scope_mismatch"},
		{"session document nonzero owner", `UPDATE exec_documents SET kind='custom.session', record='{"id":32,"kind":"custom.session","key":"same","scope":{"kind":"session"}}', owner_id=10 WHERE id=32`, "document_scope_mismatch"},
		{"document scope record kind mismatch", `UPDATE exec_documents SET record=json_set(record,'$.scope.kind','task') WHERE id=30`, "document_scope_mismatch"},
		{"compact receipt key mismatch", `UPDATE exec_documents SET key_value='other' WHERE id=32`, "compact_receipt_key_mismatch"},
		{"entry ID 50 also has conversation row", `INSERT INTO exec_conversations(id,record) VALUES (50,'{"id":50}')`, "execution_record_identity_mismatch"},
		{"conversation JSON id missing", `UPDATE exec_conversations SET record=json_remove(record,'$.id') WHERE id=10`, "execution_record_identity_mismatch"},
		{"entry JSON id missing", `UPDATE exec_entries SET record=json_remove(record,'$.id') WHERE id=52`, "execution_record_identity_mismatch"},
		{"task JSON id missing", `UPDATE exec_tasks SET record=json_remove(record,'$.id') WHERE id=61`, "execution_record_identity_mismatch"},
		{"submission JSON id missing", `UPDATE exec_submissions SET record=json_remove(record,'$.id') WHERE id=70`, "execution_record_identity_mismatch"},
		{"document JSON id missing", `UPDATE exec_documents SET record=json_remove(record,'$.id') WHERE id=30`, "execution_record_identity_mismatch"},
		{"conversation JSON id string", `UPDATE exec_conversations SET record=json_set(record,'$.id','10') WHERE id=10`, "execution_record_identity_mismatch"},
		{"entry JSON id string", `UPDATE exec_entries SET record=json_set(record,'$.id','52') WHERE id=52`, "execution_record_identity_mismatch"},
		{"task JSON id string", `UPDATE exec_tasks SET record=json_set(record,'$.id','61') WHERE id=61`, "execution_record_identity_mismatch"},
		{"submission JSON id string", `UPDATE exec_submissions SET record=json_set(record,'$.id','70') WHERE id=70`, "execution_record_identity_mismatch"},
		{"document JSON id string", `UPDATE exec_documents SET record=json_set(record,'$.id','30') WHERE id=30`, "execution_record_identity_mismatch"},
		{"conversation JSON id mismatched", `UPDATE exec_conversations SET record=json_set(record,'$.id',20) WHERE id=10`, "execution_record_identity_mismatch"},
		{"entry JSON id mismatched", `UPDATE exec_entries SET record=json_set(record,'$.id',51) WHERE id=52`, "execution_record_identity_mismatch"},
		{"alpha task 60 JSON id is beta task 61", `UPDATE exec_tasks SET record=json_set(record,'$.id',61) WHERE id=60`, "execution_record_identity_mismatch"},
		{"submission JSON id mismatched", `UPDATE exec_submissions SET record=json_set(record,'$.id',71) WHERE id=70`, "execution_record_identity_mismatch"},
		{"document JSON id mismatched", `UPDATE exec_documents SET record=json_set(record,'$.id',31) WHERE id=30`, "execution_record_identity_mismatch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "control.sqlite")
			conn, provider := openMigrationProvider(t, path)
			defer func() { _ = conn.Close() }()
			if _, err := provider.UpTo(ctx, 20261231100000); err != nil {
				t.Fatal(err)
			}
			seedDowngradeFixture(t, conn)
			if _, err := conn.ExecContext(ctx, tc.mutate); err != nil {
				t.Fatal(err)
			}
			before := executionTablesSnapshot(t, conn)

			if _, err := provider.UpTo(ctx, sharedExecutionOwnerVersion); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("migration error = %v, want constraint %s", err, tc.want)
			}
			if after := executionTablesSnapshot(t, conn); after != before {
				t.Fatalf("failed migration changed v4 tables\nbefore:\n%s\nafter:\n%s", before, after)
			}
			assertQueryString(t, conn, `SELECT version FROM durable_schema WHERE singleton=1`, "4")
			assertQueryString(t, conn, `SELECT count(*) FROM pragma_table_info('exec_record_ids') WHERE name='bot_id'`, "1")
			assertQueryString(t, conn, `SELECT count(*) FROM sqlite_schema WHERE name='conversation_owners' AND type='table'`, "0")
		})
	}
}

func TestUserAllowsInheritedAncestorForkAtOnV4Upgrade(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	conn, provider := openMigrationProvider(t, path)
	defer func() { _ = conn.Close() }()
	if _, err := provider.UpTo(ctx, 20261231100000); err != nil {
		t.Fatal(err)
	}
	seedDowngradeFixture(t, conn)
	// Entry 40 belongs to ancestor 5. Child 10 forks at 40, and grandchild 16
	// forks from 10 also at entry 40 (inherited from the ancestor lineage).
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO exec_record_ids(id,bot_id,record_type) VALUES (5,'alpha','conversation'),(16,'alpha','conversation'),(40,'alpha','entry');
		INSERT INTO exec_conversations(id,record) VALUES (5,'{"id":5}'),(16,'{"id":16,"parent":{"conversationId":10,"at":40}}');
		INSERT INTO exec_entries(id,conversation_id,head,commit_seq,record) VALUES (40,5,NULL,10,'{"id":40,"conversationId":5}');
		UPDATE exec_conversations SET record='{"id":10,"parent":{"conversationId":5,"at":40}}' WHERE id=10;
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, sharedExecutionOwnerVersion); err != nil {
		t.Fatalf("valid inherited parent.at rejected: %v", err)
	}
	assertQueryString(t, conn, `SELECT bot_id FROM conversation_owners WHERE conversation_id=16`, "alpha")
	assertQueryString(t, conn, `SELECT bot_id FROM conversation_owners WHERE conversation_id=5`, "alpha")
}

func TestUserRejectsMissingSessionExecutionOnEmptyOrPopulatedV4(t *testing.T) {
	t.Parallel()
	t.Run("empty native tables with execution 99", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "control.sqlite")
		conn, provider := openMigrationProvider(t, path)
		defer func() { _ = conn.Close() }()
		if _, err := provider.UpTo(ctx, 20261231100000); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES ('alpha','Alpha','faux','echo',1);
			INSERT INTO sessions(id,bot_id,channel_key,execution_id,created_at) VALUES (1,'alpha','chat:alpha-main',99,1);
		`); err != nil {
			t.Fatal(err)
		}
		assertQueryString(t, conn, `SELECT count(*) FROM exec_record_ids`, "0")
		before := executionTablesSnapshot(t, conn)
		if _, err := provider.UpTo(ctx, sharedExecutionOwnerVersion); err == nil || !strings.Contains(err.Error(), "session_execution_owner_mismatch") {
			t.Fatalf("empty native migration error = %v, want session_execution_owner_mismatch", err)
		}
		if after := executionTablesSnapshot(t, conn); after != before {
			t.Fatalf("failed migration changed empty-native v4 state")
		}
		assertQueryString(t, conn, `SELECT version FROM durable_schema WHERE singleton=1`, "4")
		assertQueryString(t, conn, `SELECT count(*) FROM sqlite_schema WHERE name='conversation_owners' AND type='table'`, "0")
	})

	t.Run("populated native with execution 99", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "control.sqlite")
		conn, provider := openMigrationProvider(t, path)
		defer func() { _ = conn.Close() }()
		if _, err := provider.UpTo(ctx, 20261231100000); err != nil {
			t.Fatal(err)
		}
		seedDowngradeFixture(t, conn)
		if _, err := conn.ExecContext(ctx, `UPDATE sessions SET execution_id=99 WHERE id=1`); err != nil {
			t.Fatal(err)
		}
		before := executionTablesSnapshot(t, conn)
		if _, err := provider.UpTo(ctx, sharedExecutionOwnerVersion); err == nil || !strings.Contains(err.Error(), "session_execution_owner_mismatch") {
			t.Fatalf("populated native migration error = %v, want session_execution_owner_mismatch", err)
		}
		if after := executionTablesSnapshot(t, conn); after != before {
			t.Fatalf("failed migration changed populated v4 state")
		}
	})

	t.Run("legal empty execution stays allowed", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "control.sqlite")
		conn, provider := openMigrationProvider(t, path)
		defer func() { _ = conn.Close() }()
		if _, err := provider.UpTo(ctx, 20261231100000); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES ('alpha','Alpha','faux','echo',1);
			INSERT INTO sessions(id,bot_id,channel_key,execution_id,created_at) VALUES (1,'alpha','chat:alpha-main',NULL,1);
		`); err != nil {
			t.Fatal(err)
		}
		if _, err := provider.UpTo(ctx, sharedExecutionOwnerVersion); err != nil {
			t.Fatalf("NULL session execution rejected: %v", err)
		}
		assertQueryString(t, conn, `SELECT version FROM durable_schema WHERE singleton=1`, "5")
		assertQueryString(t, conn, `SELECT count(*) FROM pragma_table_info('exec_record_ids') WHERE name='bot_id'`, "0")
	})
}

func TestUserAddsProjectProfilesAfterV5(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	// Given a v5 database with a later release marker and no Project profiles.
	seedUnifiedV4(t, path, false)
	c, migrations := openMigrationProvider(t, path)
	if _, err := migrations.UpTo(ctx, sharedExecutionOwnerVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ExecContext(ctx, "INSERT INTO goose_db_version(version_id,is_applied) VALUES(20270110000000,1)"); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	// When Dex opens the database, Goose installs the missing lower migration.
	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	// Then private profiles stay empty and the existing owner and receipt survive.
	assertQueryString(t, conn, "SELECT count(*) FROM conversation_profiles", "0")
	assertQueryString(t, conn, "SELECT bot_id FROM conversation_owners WHERE conversation_id=12", "alpha")
	assertQueryString(t, conn, "SELECT key_value FROM exec_documents WHERE id=30", "5:alphasame")
}
