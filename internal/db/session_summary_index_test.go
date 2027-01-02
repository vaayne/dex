package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/db/sqlc"
)

func loadNamedQuery(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("queries", "queries.sql"))
	if err != nil {
		t.Fatal(err)
	}
	marker := "-- name: " + name + " "
	_, rest, ok := strings.Cut(string(raw), marker)
	if !ok {
		t.Fatalf("query %q not found in queries/queries.sql", name)
	}
	_, body, ok := strings.Cut(rest, "\n")
	if !ok {
		t.Fatalf("query %q has no body", name)
	}
	query, _, _ := strings.Cut(body, ";")
	return strings.TrimSpace(query)
}

func TestSessionSummaryQueriesUseCoveringIndexesAndPreserveResults(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	// Given two bots, a parent session, a cross-bot child session, and a tie on settled_at.
	for _, stmt := range []string{
		`INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot-a', 'Alpha', '', '', 1)`,
		`INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot-b', 'Beta', '', '', 2)`,
		`INSERT INTO sessions (id, bot_id, channel_key, title, created_at, seen_at) VALUES (1, 'bot-a', 'chat:one', 'One', 10, 5)`,
		`INSERT INTO sessions (id, bot_id, channel_key, title, parent_id, created_at, seen_at) VALUES (2, 'bot-b', 'chat:child', 'Child', 1, 11, 0)`,
		`INSERT INTO sessions (id, bot_id, channel_key, title, created_at, seen_at) VALUES (3, 'bot-b', 'chat:other', 'Other', 12, 0)`,
		`INSERT INTO submissions (id, session_id, source, origin, content, status, created_at, settled_at, reason) VALUES
			('s1-first', 1, 'user', 'web', 'hi', 'done', 20, 30, NULL),
			('s1-last', 1, 'parent', '', 'tie', 'unanswered', 21, 30, 'last tie'),
			('s2-child', 2, 'parent', '', 'child msg', 'done', 22, 35, NULL),
			('s3-other', 3, 'user', 'web', 'other msg', 'done', 23, 40, NULL)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	q := sqlc.New(conn)

	// Behavioral checks: tie-breaker (highest rowid), cross-bot child, has_owner_message.
	rows, err := q.ListSessionSummaries(ctx, sqlc.ListSessionSummariesParams{BotID: "bot-a", AllBots: 0})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("ListSessionSummaries(bot-a) len = %d, want 2: %+v", len(rows), rows)
	}
	if rows[0].ID != 2 || rows[0].ParentBotID.String != "bot-a" || rows[0].LastStatus.String != "done" || rows[0].HasOwnerMessage != 0 {
		t.Fatalf("cross-bot child row = %+v", rows[0])
	}
	if rows[1].ID != 1 || rows[1].LastStatus.String != "unanswered" || rows[1].LastReason.String != "last tie" || rows[1].LastSource.String != "parent" || rows[1].HasOwnerMessage != 1 {
		t.Fatalf("parent tie-break row = %+v", rows[1])
	}

	allRows, err := q.ListSessionSummaries(ctx, sqlc.ListSessionSummariesParams{AllBots: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(allRows) != 3 {
		t.Fatalf("ListSessionSummaries(all) len = %d, want 3", len(allRows))
	}

	boardRows, err := q.ListBoardSessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(boardRows) != 3 {
		t.Fatalf("ListBoardSessions len = %d, want 3", len(boardRows))
	}

	// Query plan checks: must use covering indexes and avoid submissions rowid lookup.
	// Also single-bot ListSessionSummaries must not scan all sessions.
	readPlan := func(query string, args ...any) string {
		t.Helper()
		r, err := conn.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Close() }()
		var b strings.Builder
		for r.Next() {
			var id, parent, unused int
			var detail string
			if err := r.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			b.WriteString(detail)
			b.WriteByte('\n')
		}
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}

	listSummarySQL := loadNamedQuery(t, "ListSessionSummaries")
	listBoardSQL := loadNamedQuery(t, "ListBoardSessions")

	for _, tc := range []struct {
		name      string
		query     string
		args      []any
		wantAll   []string
		forbidAny []string
	}{
		{
			name:  "ListSessionSummaries(all)",
			query: listSummarySQL,
			args:  []any{sql.Named("all_bots", 1), sql.Named("bot_id", "")},
			wantAll: []string{
				"COVERING INDEX submissions_session_settled_summary",
				"COVERING INDEX submissions_session_web_user",
			},
			forbidAny: []string{
				"SEARCH e USING INTEGER PRIMARY KEY",
			},
		},
		{
			name:  "ListSessionSummaries(single bot)",
			query: listSummarySQL,
			args:  []any{sql.Named("all_bots", 0), sql.Named("bot_id", "bot-a")},
			wantAll: []string{
				"COVERING INDEX submissions_session_settled_summary",
				"COVERING INDEX submissions_session_web_user",
			},
			forbidAny: []string{
				"SEARCH e USING INTEGER PRIMARY KEY",
				"SCAN c\n",
			},
		},
		{
			name:  "ListBoardSessions",
			query: listBoardSQL,
			wantAll: []string{
				"COVERING INDEX submissions_session_settled_summary",
				"COVERING INDEX submissions_session_web_user",
			},
			forbidAny: []string{
				"SEARCH e USING INTEGER PRIMARY KEY",
			},
		},
	} {
		plan := readPlan(tc.query, tc.args...)
		for _, want := range tc.wantAll {
			if !strings.Contains(plan, want) {
				t.Errorf("%s plan missing %q:\n%s", tc.name, want, plan)
			}
		}
		for _, forbid := range tc.forbidAny {
			if strings.Contains(plan, forbid) {
				t.Errorf("%s plan unexpectedly contains %q:\n%s", tc.name, forbid, plan)
			}
		}
	}

	// Verify ListSessionAttributionTasks drives from materialized target using indexes (no full scans).
	rawAttrSQL, err := os.ReadFile(filepath.Join("queries", "session_attribution.sql"))
	if err != nil {
		t.Fatal(err)
	}
	_, attrRest, ok := strings.Cut(string(rawAttrSQL), "-- name: ListSessionAttributionTasks ")
	if !ok {
		t.Fatal("ListSessionAttributionTasks not found")
	}
	_, attrBody, _ := strings.Cut(attrRest, "\n")
	attrQuery, _, _ := strings.Cut(attrBody, ";")
	attrPlan := readPlan(strings.TrimSpace(attrQuery), sql.Named("ids", "[1,2,3]"))
	for _, want := range []string{
		"MATERIALIZE target",
		"USING INDEX live_task_responsible_session",
		"USING INDEX task_sessions_session",
	} {
		if !strings.Contains(attrPlan, want) {
			t.Errorf("ListSessionAttributionTasks plan missing %q:\n%s", want, attrPlan)
		}
	}
	for _, forbid := range []string{"SCAN t\n", "SCAN ts\n", "SCAN s\n"} {
		if strings.Contains(attrPlan, forbid) {
			t.Errorf("ListSessionAttributionTasks plan unexpectedly scans table %q:\n%s", strings.TrimSpace(forbid), attrPlan)
		}
	}
}
