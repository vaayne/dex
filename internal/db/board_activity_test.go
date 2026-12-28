package db

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestBoardFindsLatestInputWithoutSortingHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	// A long Session must not sort all receipts to find the latest input.
	rows, err := conn.QueryContext(ctx, `EXPLAIN QUERY PLAN
 SELECT created_at FROM submissions WHERE session_id = 473 ORDER BY created_at DESC LIMIT 1`)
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
			t.Errorf("latest input sorts history: %s", detail)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestBoardCountsActiveMonitorsWithoutReadingHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	rows, err := conn.QueryContext(ctx, `EXPLAIN QUERY PLAN
 SELECT session_id, count(*) FROM monitors
 WHERE state IN ('scheduled', 'starting', 'running') GROUP BY session_id`)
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
		if strings.Contains(detail, "SCAN monitors") && !strings.Contains(detail, "monitors_active_session") {
			t.Errorf("Board scans Monitor history: %s", detail)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
