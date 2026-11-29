package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestUserKeepsEventsAcrossTableRenameAndRollback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const previousVersion = 20261126101114
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "control.sqlite")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}

	// Given one Event on a Timeline and one Event still held for the Owner.
	if _, err := provider.UpTo(ctx, previousVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot', 'Bot', '', '', 1);
		INSERT INTO tasks (id, assignee_bot_id, title, number, created_at, updated_at) VALUES ('task', 'bot', 'Ship', 42, 2, 3);
		INSERT INTO task_source_events (id, namespace, change_key, event_type, objects, revision, content, source_url, occurred_at, received_at, task_id, disposition)
			VALUES ('attached', 'github', 'review:7', 'review', '[]', '', 'Reviewed PR', '', 2, 3, 'task', 'attached'),
			       ('held', 'github', 'opened:8', 'opened', '[]', '', 'Opened PR', '', 2, 4, NULL, 'unmatched');
		INSERT INTO task_entries (task_id, seq, kind, trust, content, created_at, event_id)
			VALUES ('task', 1, 'external', 'external', 'Reviewed PR', 3, 'attached');
		INSERT INTO task_waits (task_id, namespace, object_type, object_key, event_type, revision, after_at, resolved_by)
			VALUES ('task', 'github', 'pull', '7', 'review', '', 1, 'attached');
		INSERT INTO task_source_receipts (namespace, receipt_key, event_id) VALUES ('github', 'delivery-7', 'attached'), ('github', 'delivery-8', 'held');
		INSERT INTO task_source_holds (event_id, held_at) VALUES ('held', 4);
	`); err != nil {
		t.Fatal(err)
	}

	for _, step := range []struct {
		name string
		down bool
	}{{"upgrade", false}, {"rollback", true}, {"upgrade again", false}} {
		t.Run(step.name, func(t *testing.T) {
			events, receipts, holds := "events", "event_receipts", "event_holds"
			absent := "'task_source_events', 'task_source_receipts', 'task_source_holds', 'task_source_holds_open'"
			if step.down {
				_, err = provider.Down(ctx)
				events, receipts, holds = "task_source_events", "task_source_receipts", "task_source_holds"
				absent = "'events', 'event_receipts', 'event_holds', 'event_holds_open'"
			} else {
				_, err = provider.UpByOne(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}

			assertTaskBoardRows(t, conn, "SELECT name FROM sqlite_schema WHERE name IN ("+absent+")")
			assertTaskBoardRows(t, conn, "SELECT name FROM sqlite_schema WHERE type = 'index' AND sql IS NOT NULL AND tbl_name = '"+holds+"'", holds+"_open")
			assertTaskBoardRows(t, conn, "SELECT content FROM "+events+" ORDER BY received_at", "Reviewed PR", "Opened PR")
			assertTaskBoardRows(t, conn, "SELECT r.receipt_key FROM "+receipts+" r JOIN "+events+" e ON e.id = r.event_id ORDER BY e.received_at", "delivery-7", "delivery-8")
			assertTaskBoardRows(t, conn, "SELECT e.content FROM "+holds+" h JOIN "+events+" e ON e.id = h.event_id WHERE h.decision IS NULL", "Opened PR")
			assertTaskBoardRows(t, conn, `SELECT event_id FROM task_entries`, "attached")
			assertTaskBoardRows(t, conn, `SELECT resolved_by FROM task_waits`, "attached")
			assertTaskBoardRows(t, conn, `SELECT "table" FROM pragma_foreign_key_list('task_entries') WHERE "from" = 'event_id'`, events)
			assertTaskBoardRows(t, conn, `SELECT CAST(foreign_keys AS TEXT) FROM pragma_foreign_keys`, "1")
			assertTaskBoardRows(t, conn, `SELECT json_array("table", rowid, parent, fkid) FROM pragma_foreign_key_check`)
			_, err = conn.ExecContext(ctx, `UPDATE task_entries SET content = 'changed'`)
			assertTaskBoardSQLiteError(t, err, sqlite3.SQLITE_CONSTRAINT_TRIGGER)
		})
	}
}
