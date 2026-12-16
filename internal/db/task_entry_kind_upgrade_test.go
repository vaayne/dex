package db_test

import (
	"database/sql"
	"maps"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
)

func TestUserKeepsTimelineEntriesAfterKindAndTagMerge(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	// Given Timelines with every old kind and tag, a brief note, and a review.
	m, err := goose.NewProvider(goose.DialectSQLite3, old, migrationFS(t, func(name string) bool {
		return name < "20261216090100_merge_task_entry_kind_tag.sql"
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Up(ctx); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('assignee', 'Assignee', 'faux', 'echo', 1)`,
		`INSERT INTO task_numbers (number) VALUES (1), (2)`,
		`INSERT INTO tasks (id, assignee_bot_id, title, status, number, created_at, updated_at) VALUES
			('release', 'assignee', 'Release', 'in_progress', 1, 1, 1),
			('tagged', 'assignee', 'Tagged brief', 'ready', 2, 1, 1)`,
		`INSERT INTO task_entries (task_id, seq, kind, tag, actor_kind, trust, meta_json, content, created_at) VALUES
			('release', 1, 'note', '', 'owner', 'owner', '{"brief":true}', 'Ship the release', 1),
			('release', 2, 'note', 'decision', 'owner', 'owner', '{}', 'Use the main branch', 2),
			('release', 3, 'note', 'handoff', 'bot', 'agent', '{}', 'Build is ready', 3),
			('release', 4, 'note', 'update', 'bot', 'agent', '{}', 'Tests pass', 4),
			('release', 5, 'note', 'brief', 'bot', 'agent', '{}', 'Revised brief', 5),
			('release', 6, 'note', '', 'bot', 'agent', '{}', 'Plain note', 6),
			('release', 7, 'artifact', '', 'bot', 'agent', '{}', 'report.md', 7),
			('release', 8, 'status', '', 'owner', 'owner', '{"status":"in_progress"}', '', 8),
			('release', 9, 'assign', '', 'owner', 'owner', '{}', '', 9),
			('release', 10, 'review', '', 'owner', 'owner', '{"decision":"request_changes","status":"in_progress"}', 'Fix the notes', 10),
			('release', 11, 'execution', '', 'system', 'owner', '{}', '', 11),
			('release', 12, 'external', '', 'external', 'external', '{}', 'From a Source', 12),
			('release', 13, 'tombstone', '', 'owner', 'owner', '{"targetSeq":6}', '', 13),
			('tagged', 1, 'note', 'decision', 'owner', 'owner', '{"brief":true}', 'Tagged goal', 1)`,
	} {
		if _, err := old.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("fixture %q: %v", stmt, err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	// When Dex opens the database and applies the migration.
	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	// Then each entry keeps its data under one kind.
	want := map[string]string{
		"release/1": "brief", "release/2": "decision", "release/3": "handoff", "release/4": "update",
		"release/5": "brief", "release/6": "note", "release/7": "artifact", "release/8": "status",
		"release/9": "assign", "release/10": "status", "release/11": "execution", "release/12": "external",
		"release/13": "tombstone", "tagged/1": "brief",
	}
	got := map[string]string{}
	rows, err := conn.QueryContext(ctx, `SELECT task_id || '/' || seq, kind FROM task_entries`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key, kind string
		if err := rows.Scan(&key, &kind); err != nil {
			t.Fatal(err)
		}
		got[key] = kind
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got, want) {
		t.Fatalf("kinds after upgrade = %v; want %v", got, want)
	}
	q := sqlc.New(conn)
	review, err := q.GetTaskEntry(ctx, sqlc.GetTaskEntryParams{TaskID: "release", Seq: 10})
	if err != nil || review.MetaJson != `{"decision":"request_changes","status":"in_progress"}` || review.Content != "Fix the notes" {
		t.Fatalf("review entry after upgrade = %+v, %v; want its decision and text", review, err)
	}
	for task, goal := range map[string]string{"release": "Ship the release", "tagged": "Tagged goal"} {
		if g, err := q.GetTaskGoal(ctx, task); err != nil || g != goal {
			t.Fatalf("goal of %s = %q, %v; want %q", task, g, err, goal)
		}
	}
	var tagColumns int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('task_entries') WHERE name IN ('tag', 'display')`).Scan(&tagColumns); err != nil || tagColumns != 0 {
		t.Fatalf("old columns left = %d, %v; want 0", tagColumns, err)
	}

	// And the Timeline stays append-only with the new kind set.
	for _, stmt := range []string{
		`UPDATE task_entries SET kind = 'note' WHERE task_id = 'release' AND seq = 2`,
		`UPDATE task_entries SET content = 'Changed' WHERE task_id = 'release' AND seq = 2`,
		`DELETE FROM task_entries WHERE task_id = 'release' AND seq = 2`,
		`INSERT INTO task_entries (task_id, seq, kind, content, created_at) VALUES ('release', 14, 'review', '', 14)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err == nil {
			t.Fatalf("%s succeeded; want it rejected", stmt)
		}
	}
	fk, err := conn.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fk.Close() }()
	if fk.Next() {
		t.Fatal("foreign key violations after the upgrade")
	}
	if err := fk.Err(); err != nil {
		t.Fatal(err)
	}
}
