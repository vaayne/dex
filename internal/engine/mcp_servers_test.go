package engine

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/vault"
)

func testControlDB(t *testing.T, data string) *sql.DB {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(data, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func testMCPStore(t *testing.T, data string) *MCPStore { return NewMCPStore(testControlDB(t, data)) }

func testSetMCP(t *testing.T, store *MCPStore, botID, name string, config serverConfig) {
	t.Helper()
	if err := store.set(t.Context(), botID, name, config); err != nil {
		t.Fatal(err)
	}
}

func testVault(t *testing.T, data string) *vault.Store {
	t.Helper()
	return vault.New(testControlDB(t, data), data)
}
