package db

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestSessionDetailsFindsLastSettlementWithoutSorting(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	// Given two inputs that settled at the same time and one that still waits.
	for _, stmt := range []string{
		`INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('default', 'Dex', '', '', 1)`,
		`INSERT INTO sessions (id, bot_id, channel_key, created_at) VALUES (1, 'default', 'main', 1)`,
		`INSERT INTO submissions (user_id, id, session_id, content, status, created_at, settled_at, reason) VALUES
			('owner', 'z-first', 1, '', 'done', 2, 9, NULL),
			('owner', 'a-last', 1, '', 'unanswered', 3, 9, 'last result'),
			('owner', 'pending', 1, '', 'pending', 10, NULL, NULL)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	// When Dex reads the details, the most recently inserted settlement wins the tie.
	row, err := sqlc.New(conn).GetSessionDetails(ctx, sqlc.GetSessionDetailsParams{ID: 1, BotID: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if row.LastStatus.String != "unanswered" || row.LastReason.String != "last result" || row.Pending != 1 {
		t.Fatalf("last status = %q, reason = %q, pending = %d", row.LastStatus.String, row.LastReason.String, row.Pending)
	}

	// The lookup can use the index order, including the implicit rowid tie-breaker.
	rows, err := conn.QueryContext(ctx, `EXPLAIN QUERY PLAN
		SELECT id FROM submissions WHERE session_id = 1 AND status <> 'pending'
		ORDER BY settled_at DESC, rowid DESC LIMIT 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(detail, "TEMP B-TREE") {
			t.Errorf("settlement lookup sorts instead of reading in index order: %s", detail)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
