// Package vaulttest opens real vault stores for tests.
package vaulttest

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/vault"
)

// New opens control.sqlite in dataDir and returns a vault over it.
func New(t testing.TB, dataDir string) *vault.Store {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(dataDir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return Open(t, conn, dataDir)
}

// Open returns a vault over a connection that the test already owns.
func Open(t testing.TB, conn *sql.DB, dataDir string) *vault.Store {
	t.Helper()
	store, err := vault.Open(t.Context(), conn, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	return store
}
