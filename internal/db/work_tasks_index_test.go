package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/db/sqlc"
)

func loadNamedQueryFrom(t *testing.T, file, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("queries", file))
	if err != nil {
		t.Fatal(err)
	}
	marker := "-- name: " + name + " "
	_, rest, ok := strings.Cut(string(raw), marker)
	if !ok {
		t.Fatalf("query %q not found in queries/%s", name, file)
	}
	_, body, ok := strings.Cut(rest, "\n")
	if !ok {
		t.Fatalf("query %q has no body", name)
	}
	query, _, _ := strings.Cut(body, ";")
	return strings.TrimSpace(query)
}

func TestListWorkTasksUsesCoveringIndexesAndPreservesResults(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	for _, stmt := range []string{
		`INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot-a', 'Alpha', '', '', 1)`,
		`INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot-b', 'Beta', '', '', 2)`,
		`INSERT INTO sessions (id, bot_id, channel_key, title, created_at, seen_at) VALUES
			(1, 'bot-a', 'chat:1', 'A1', 10, 0),
			(2, 'bot-a', 'chat:2', 'A2', 11, 0),
			(3, 'bot-b', 'chat:3', 'B3', 12, 0),
			(4, 'bot-a', 'chat:4', 'A4', 13, 0),
			(5, 'bot-a', 'chat:5', 'A5', 14, 0),
			(6, 'bot-a', 'chat:6', 'A6', 15, 0),
			(7, 'bot-a', 'chat:7', 'A7', 16, 0),
			(8, 'bot-a', 'chat:8', 'A8', 17, 0),
			(9, 'bot-a', 'chat:9', 'A9', 18, 0),
			(10, 'bot-a', 'chat:10', 'A10', 19, 0)`,
		`INSERT INTO tasks (id, number, assignee_bot_id, title, status, generation, responsible_session_id, attention_reason, created_at, updated_at) VALUES
			('t-done', 1, 'bot-a', 'Done fallback', 'done', 2, NULL, '', 10, 100),
			('t-review', 2, 'bot-a', 'In review', 'in_review', 1, 1, '', 10, 200),
			('t-run', 3, 'bot-a', 'Running', 'in_progress', 1, 5, '', 10, 300),
			('t-queue', 4, 'bot-a', 'Queued', 'in_progress', 1, 6, '', 10, 400),
			('t-mon', 5, 'bot-a', 'Monitor', 'in_progress', 1, 7, '', 10, 500),
			('t-wait', 6, 'bot-a', 'Waiting', 'in_progress', 1, 8, '', 10, 600),
			('t-q', 7, 'bot-a', 'Question', 'in_progress', 1, 9, '', 10, 700),
			('t-noin', 8, 'bot-a', 'No inputs', 'in_progress', 1, 10, '', 10, 800),
			('t-reason', 9, 'bot-a', 'Reason', 'in_progress', 1, 2, 'blocked', 10, 900),
			('t-other', 10, 'bot-b', 'Other bot', 'in_progress', 1, 3, '', 10, 1000)`,
		`INSERT INTO submissions (id, session_id, source, origin, content, status, stop_requested, created_at, admitted_at, settled_at) VALUES
			('sub-done-g1', 1, 'task', '', 'g1', 'done', 0, 50, 51, 52),
			('sub-done-g2-old', 2, 'task', '', 'g2 old', 'done', 0, 60, 61, 62),
			('sub-done-g2-new', 4, 'task', '', 'g2 new', 'done', 0, 70, 71, 72),
			('sub-done-other-bot', 3, 'task', '', 'other', 'done', 0, 80, 81, 82),
			('sub-run', 1, 'task', '', 'run', 'pending', 0, 100, 111, NULL),
			('sub-queue', 2, 'task', '', 'queue', 'pending', 0, 222, NULL, NULL),
			('sub-mon', 2, 'task', '', 'mon', 'done', 0, 300, 301, 302),
			('sub-wait', 2, 'task', '', 'wait', 'done', 0, 400, 401, 402),
			('sub-q-done', 9, 'task', '', 'qd', 'done', 0, 500, 501, 502),
			('sub-q-pend', 4, 'task', '', 'qp', 'pending', 0, 510, 511, NULL),
			('sub-reason', 2, 'task', '', 'rs', 'done', 0, 600, 601, 602),
			('sub-other', 3, 'task', '', 'ob', 'done', 0, 700, 701, 702)`,
		`INSERT INTO task_inputs (task_id, generation, submission_id) VALUES
			('t-done', 1, 'sub-done-g1'),
			('t-done', 2, 'sub-done-g2-old'),
			('t-done', 2, 'sub-done-g2-new'),
			('t-done', 3, 'sub-done-other-bot'),
			('t-run', 1, 'sub-run'),
			('t-queue', 1, 'sub-queue'),
			('t-mon', 1, 'sub-mon'),
			('t-wait', 1, 'sub-wait'),
			('t-q', 1, 'sub-q-done'),
			('t-q', 1, 'sub-q-pend'),
			('t-reason', 1, 'sub-reason'),
			('t-other', 1, 'sub-other')`,
		`INSERT INTO monitors (id, operation_key, bot_id, session_id, root_request_id, source_submission_id, chain_depth, due_at, prompt, kind, state, wait_for, created_at, updated_at, process_started_at) VALUES
			('m-cmd', 'op-cmd', 'bot-a', 7, 'sub-mon', 'sub-mon', 0, 0, '', 'command', 'running', 0, 310, 310, 333),
			('m-wait', 'op-wait', 'bot-a', 8, 'sub-wait', 'sub-wait', 0, 999, 'check', 'timer', 'scheduled', 1, 444, 444, 0)`,
		`INSERT INTO questions (id, bot_id, session_id, source_submission_id, tool_operation_key, text, options_json, status, created_at) VALUES
			('q-open', 'bot-a', 9, 'sub-q-done', 'op-q-open', 'Choose', '[]', 'open', 555),
			('q-pend', 'bot-a', 4, 'sub-q-pend', 'op-q-pend', 'Ignore', '[]', 'open', 111)`,
		`INSERT INTO task_entries (id, task_id, seq, kind, actor_kind, actor_bot_id, content, meta_json, created_at) VALUES
			(1, 't-review', 1, 'decision', 'bot', 'bot-a', 'ok', '{"reviewGeneration":1}', 211),
			(2, 't-review', 2, 'decision', 'bot', 'bot-a', 'deleted', '{"reviewGeneration":1}', 222),
			(3, 't-review', 3, 'tombstone', 'owner', '', '', '{"targetSeq":2}', 223),
			(4, 't-done', 1, 'decision', 'bot', 'bot-a', 'ignored', '{"reviewGeneration":2}', 199)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatal(stmt, err)
		}
	}

	q := sqlc.New(conn)
	rows, err := q.ListWorkTasks(ctx, sqlc.ListWorkTasksParams{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 10 {
		t.Fatalf("len(rows) = %d, want 10", len(rows))
	}
	byNum := make(map[int64]sqlc.ListWorkTasksRow, len(rows))
	for _, r := range rows {
		byNum[r.Number] = r
	}

	if r := byNum[1]; r.DeliveryID != 4 || r.ReviewAt != 0 || r.NeedsAttention != 0 {
		t.Fatalf("done fallback row = %+v", r)
	}
	if r := byNum[2]; r.ReviewAt != 211 || r.NeedsAttention != 0 {
		t.Fatalf("review row = %+v", r)
	}
	if r := byNum[3]; r.RunningAt != 111 || r.QueuedAt != 0 || r.NeedsAttention != 0 {
		t.Fatalf("running row = %+v", r)
	}
	if r := byNum[4]; r.QueuedAt != 222 || r.RunningAt != 0 || r.NeedsAttention != 0 {
		t.Fatalf("queued row = %+v", r)
	}
	if r := byNum[5]; r.MonitorAt != 333 || r.NeedsAttention != 0 {
		t.Fatalf("monitor row = %+v", r)
	}
	if r := byNum[6]; r.WaitAt != 444 || r.NeedsAttention != 0 {
		t.Fatalf("wait row = %+v", r)
	}
	if r := byNum[7]; r.QuestionAt != 555 || r.NeedsAttention != 0 {
		t.Fatalf("question row = %+v", r)
	}
	if r := byNum[8]; r.NeedsAttention != 1 {
		t.Fatalf("no-inputs row = %+v", r)
	}
	if r := byNum[9]; r.NeedsAttention != 1 {
		t.Fatalf("reason row = %+v", r)
	}
	if r := byNum[10]; r.NeedsAttention != 1 {
		t.Fatalf("other-bot row = %+v", r)
	}

	activeBotA, err := q.ListWorkTasks(ctx, sqlc.ListWorkTasksParams{ActiveOnly: 1, BotID: "bot-a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(activeBotA) != 8 {
		t.Fatalf("active bot-a len = %d, want 8", len(activeBotA))
	}

	// Verify query plan uses covering partial indexes and avoids correlated submissions table lookups.
	querySQL := loadNamedQueryFrom(t, "task_views.sql", "ListWorkTasks")
	planRows, err := conn.QueryContext(ctx, "EXPLAIN QUERY PLAN "+querySQL, sql.Named("active_only", 0), sql.Named("bot_id", ""))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = planRows.Close() }()
	var b strings.Builder
	for planRows.Next() {
		var id, parent, unused int
		var detail string
		if err := planRows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		b.WriteString(detail)
		b.WriteByte('\n')
	}
	if err := planRows.Err(); err != nil {
		t.Fatal(err)
	}
	plan := b.String()
	for _, want := range []string{
		"COVERING INDEX submissions_task_delivery",
		"submissions_pending",
		"monitors_active_session",
		"questions_one_open",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("ListWorkTasks plan missing %q:\n%s", want, plan)
		}
	}
	if _, correlated, found := strings.Cut(plan, "CORRELATED SCALAR SUBQUERY"); found && strings.Contains(correlated, "submissions") {
		t.Errorf("ListWorkTasks still references submissions inside a correlated subquery:\n%s", plan)
	}
}
