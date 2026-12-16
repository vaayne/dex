package app_test

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/recally-io/dex/internal/db/sqlc"
)

func registerCLIProvider(t *testing.T, d *dex) {
	t.Helper()
	program := filepath.Join(t.TempDir(), cliProviderID)
	if err := os.WriteFile(program, []byte(oarFixtureScript), 0o700); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPut, "/api/settings/providers/"+cliProviderID, map[string]string{"api": "oar", "command": program, "args": "demo"}, nil)
}

func readCLIBinding(t *testing.T, d *dex, id int64) sqlc.CliBinding {
	t.Helper()
	b, err := sqlc.New(sessionDB(t, d)).GetCliBinding(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
