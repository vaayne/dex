package engine

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/vault"
	"github.com/recally-io/dex/internal/vault/vaulttest"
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

func seedEngineBot(t *testing.T, conn *sql.DB, id string) {
	t.Helper()
	if _, err := conn.ExecContext(t.Context(), `INSERT OR IGNORE INTO bots (id, name, model_provider, model_id, created_at) VALUES (?1, ?1, '', '', 1)`, id); err != nil {
		t.Fatal(err)
	}
}

func testSetMCP(t *testing.T, store *MCPStore, botID, name string, config serverConfig) {
	t.Helper()
	if botID != "" {
		seedEngineBot(t, store.db, botID)
	}
	if err := store.set(t.Context(), botID, name, config); err != nil {
		t.Fatal(err)
	}
}

func testVault(t *testing.T, data string) *vault.Store {
	t.Helper()
	return vaulttest.Open(t, testControlDB(t, data), data)
}

// testVaultAt creates the data directory first, for tests that build the engine before it exists.
func testVaultAt(t *testing.T, data string) *vault.Store {
	t.Helper()
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	return testVault(t, data)
}
