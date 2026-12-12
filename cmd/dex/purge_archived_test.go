package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/db"
)

func TestUserPurgeInspectionDoesNotCreateWorkspaceLock(t *testing.T) {
	t.Parallel()
	// Given an empty offline workspace.
	dir := t.TempDir()
	// When the operator runs dry-run and verification.
	for _, verify := range []bool{false, true} {
		if err := purgeArchivedBots(t.Context(), dir, false, verify, false, new(bytes.Buffer)); err != nil {
			t.Fatal(err)
		}
	}
	// Then source storage stays empty, including the absent lock.
	rows, err := os.ReadDir(dir)
	if err != nil || len(rows) != 0 {
		t.Fatalf("workspace: %v, %v", rows, err)
	}
	// And a private directory without the database prevents a clean result.
	if err := os.MkdirAll(filepath.Join(dir, "agents", "missing"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := purgeArchivedBots(t.Context(), dir, false, true, false, new(bytes.Buffer)); err == nil {
		t.Fatal("verified private data without control.sqlite")
	}
}

func TestUserPurgesArchivedBotAndUpgradesWithoutLosingChildScope(t *testing.T) {
	t.Parallel()
	// Given an archived Bot with the highest Session ID and a surviving child.
	ctx, dir := t.Context(), t.TempDir()
	path := filepath.Join(dir, "control.sqlite")
	conn, err := sql.Open("sqlite", purgeDSN(path, "_pragma=foreign_keys(1)"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	versions, upgrade, err := db.ControlMigrationVersions()
	if err != nil {
		t.Fatal(err)
	}
	prior := slices.Index(versions, upgrade) - 1
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, os.DirFS("../../internal/db/migrations"))
	if err != nil || prior < 0 {
		t.Fatalf("load legacy schema: %v", err)
	}
	if _, err := provider.UpTo(ctx, versions[prior]); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO bots (id, name, model_provider, model_id, created_at, archived_at) VALUES ('old', 'Old', '', '', 1, 2), ('survivor', 'Survivor', '', '', 1, NULL)`,
		`INSERT INTO sessions (id, bot_id, channel_key, created_at) VALUES (99, 'old', 'main', 1)`,
		`INSERT INTO sessions (id, bot_id, channel_key, created_at, parent_id) VALUES (4, 'survivor', 'chat:child', 1, 99)`,
		`INSERT INTO sessions (id, bot_id, channel_key, created_at) VALUES (5, 'survivor', 'main', 1)`,
		`INSERT INTO tasks (id, number, assignee_bot_id, title, created_at, updated_at) VALUES ('old-task', 1, 'old', 'Retired', 1, 1), ('live-task', 2, 'survivor', 'Continue', 1, 1)`,
		`INSERT INTO submissions (id, session_id, kind, status, content, created_at) VALUES ('wake', 5, 'task_wake', 'pending', '{"items":[{"taskKey":"T-1"},{"taskKey":"T-2"}]}', 1)`,
		`INSERT INTO task_wake_admission_snapshots (submission_id, content) SELECT id, content FROM submissions WHERE id = 'wake'`,
		`INSERT INTO submissions (id, session_id, content, status, created_at, settled_at) VALUES ('approval-source', 5, 'Archive Old', 'done', 2, 3), ('task-source', 5, 'Question on Continue', 'done', 4, 5), ('next-source', 5, 'Later question on Continue', 'done', 6, 7)`,
		`INSERT INTO task_inputs (submission_id, task_id) VALUES ('task-source', 'live-task'), ('next-source', 'live-task')`,
		`INSERT INTO questions (id, bot_id, session_id, source_submission_id, tool_operation_key, text, options_json, status, created_at, action, action_bot_id, approve_text, queued) VALUES
			('approve-old', 'survivor', 5, 'approval-source', 'approve-key', 'Archive Old?', '["Archive Old","Cancel"]', 'open', 3, 'archive', 'old', 'Archive Old', 0),
			('task-question', 'survivor', 5, 'task-source', 'task-key', 'Continue with this Task?', '["Yes","No"]', 'open', 5, NULL, NULL, NULL, 1),
			('later-question', 'survivor', 5, 'next-source', 'later-key', 'Another decision?', '["Yes","No"]', 'open', 7, NULL, NULL, NULL, 1)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "agents", "old")
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "private.txt"), []byte("only for Old"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var report bytes.Buffer
	if err := purgeArchivedBots(ctx, dir, false, false, true, &report); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) || !bytes.Contains(report.Bytes(), []byte(`"id": "old"`)) {
		t.Fatalf("dry-run did not inventory an unchanged database: %s, %v", &report, err)
	}

	// A symlink that makes legacy Artifacts appear to be outside the workspace must
	// stop execution before either the database or the outside file is changed.
	external := t.TempDir()
	protected := filepath.Join(external, "unrelated.txt")
	if err := os.WriteFile(protected, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "artifacts")
	if err := os.Symlink(external, link); err != nil {
		t.Fatal(err)
	}
	if err := purgeArchivedBots(ctx, dir, true, false, false, new(bytes.Buffer)); err == nil {
		t.Fatal("purge followed an external Artifact symlink")
	}
	untouched, err := os.ReadFile(protected)
	if err != nil || string(untouched) != "outside" {
		t.Fatalf("external file changed: %q, %v", untouched, err)
	}
	after, err = os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("workspace database changed despite failed preflight: %v", err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}

	// When the operator executes and verifies the purge, the private home is gone.
	for _, execute := range []bool{true, false} {
		if err := purgeArchivedBots(ctx, dir, execute, !execute, false, new(bytes.Buffer)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("private home after purge: %v", err)
	}

	// Then the brief offline transition survives the upgrade: the child is not promoted,
	// and a new Session cannot take the deleted Bot's historic ID.
	live, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = live.Close() })
	var child, last int64
	var parent sql.NullInt64
	if err := live.QueryRowContext(ctx, `SELECT is_child, parent_id, (SELECT last_id FROM session_id_watermark) FROM sessions WHERE id = 4`).Scan(&child, &parent, &last); err != nil || child != 1 || parent.Valid || last != 99 {
		t.Fatalf("child=%d parent=%v last=%d err=%v", child, parent, last, err)
	}
	// The mixed wake has no direct Task ID. Its admission snapshot must keep the exact
	// persisted payload for native replay, not silently replace it with the remaining item.
	var snapshot, content, status string
	var taskID sql.NullString
	err = live.QueryRowContext(ctx, `SELECT s.content, snap.content, s.status, snap.task_id FROM submissions s JOIN task_wake_admission_snapshots snap ON snap.submission_id = s.id WHERE s.id = 'wake'`).Scan(&content, &snapshot, &status, &taskID)
	if err != nil || snapshot != `{"items":[{"taskKey":"T-1"},{"taskKey":"T-2"}]}` || content != snapshot || status != "pending" || taskID.Valid {
		t.Fatalf("admission replay content=%q snapshot=%q status=%q task=%v err=%v", content, snapshot, status, taskID, err)
	}

	// And the first settled Task question takes the archived approval's place on Board.
	var queued, later int
	var approval string
	err = live.QueryRowContext(ctx, `SELECT
		(SELECT queued FROM questions WHERE id = 'task-question'),
		(SELECT queued FROM questions WHERE id = 'later-question'),
		(SELECT status FROM questions WHERE id = 'approve-old')`).Scan(&queued, &later, &approval)
	if err != nil || queued != 0 || later != 1 || approval != "dismissed" {
		t.Fatalf("question promotion: queued=%d later=%d approval=%q err=%v", queued, later, approval, err)
	}
	if err := live.Close(); err != nil {
		t.Fatal(err)
	}
	a, err := app.Start(ctx, app.Config{DataDir: dir, Home: t.TempDir(), FakeModel: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	res := httptest.NewRecorder()
	a.Handler().ServeHTTP(res, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/board/attention", nil))
	var board api.BoardAttention
	if err := json.Unmarshal(res.Body.Bytes(), &board); err != nil || res.Code != http.StatusOK {
		t.Fatalf("Board status=%d body=%s err=%v", res.Code, res.Body, err)
	}
	if !slices.ContainsFunc(board.Sessions, func(s api.BoardAttentionSession) bool {
		return s.Id == 5 && s.Question != nil && s.Question.Id == "task-question"
	}) {
		t.Fatalf("the promoted question is not on Board: %s", res.Body)
	}

}
