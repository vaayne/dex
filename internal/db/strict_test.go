package db

import (
	"path/filepath"
	"testing"
)

func TestEveryCoreTableIsStrict(t *testing.T) {
	t.Parallel()
	conn, err := Open(t.Context(), filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	// goose owns its version table; FTS and other virtual tables cannot be STRICT.
	rows, err := conn.QueryContext(t.Context(), `SELECT name FROM pragma_table_list
		WHERE schema = 'main' AND type = 'table' AND strict = 0
		AND name NOT LIKE 'sqlite_%' AND name != 'goose_db_version'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var loose []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		loose = append(loose, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(loose) > 0 {
		t.Fatalf("tables without STRICT: %v; add STRICT to CREATE TABLE in a new migration", loose)
	}
}
