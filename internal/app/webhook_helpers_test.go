package app_test

import (
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
)

// pendingTaskWakes returns the content of the Task wakes that no Session has handled.
func pendingTaskWakes(t *testing.T, dir string) []string {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rows, err := conn.QueryContext(t.Context(), `SELECT content FROM submissions
WHERE source = 'task' AND status = 'pending' ORDER BY created_at`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var wakes []string
	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			t.Fatal(err)
		}
		wakes = append(wakes, content)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return wakes
}
