package app_test

import (
	"net/http"
	"testing"

	"github.com/vaayne/dex/internal/db/sqlc"
)

func registerCLIProvider(t *testing.T, d *dex) {
	t.Helper()
	d.must(t, http.MethodPut, "/api/settings/providers/"+cliProviderID, map[string]string{"api": "oar", "args": "codex"}, nil)
}

func readCLIBinding(t *testing.T, d *dex, id int64) sqlc.CliBinding {
	t.Helper()
	b, err := sqlc.New(sessionDB(t, d)).GetCliBinding(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
