package service

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserCLIAuthenticatesOnNetworkAndLoopbackHosts(t *testing.T) {
	// Given a data directory whose database holds the stored token.
	dataDir := t.TempDir()
	conn, err := db.Open(t.Context(), filepath.Join(dataDir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlc.New(conn).CreateAccessTokenIfMissing(t.Context(), "stored-token-0123456789abcdefghijklmnop"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	// When the CLI builds a request, both network and loopback hosts get the stored token.
	const want = "Bearer stored-token-0123456789abcdefghijklmnop"
	for _, host := range []string{"0.0.0.0", "127.0.0.1"} {
		req, err := Request(t.Context(), Config{Host: host, Port: 18787, DataDir: dataDir}, http.MethodGet, "/api/health")
		if err != nil || req.Header.Get("Authorization") != want || req.URL.Host != "127.0.0.1:18787" {
			t.Fatalf("%s: %v %q %s", host, err, req.Header.Get("Authorization"), req.URL)
		}
	}
}
