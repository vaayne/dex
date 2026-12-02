package app

import (
	"path/filepath"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/vault"
)

// testVaultStoreInternal opens control.sqlite in dataDir for an engine that the test builds directly.
func testVaultStoreInternal(t *testing.T, dataDir string) *vault.Store {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(dataDir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return vault.New(conn, dataDir)
}
