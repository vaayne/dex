package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
)

func TestUserCanOnlyPairThroughTheSelectedTransport(t *testing.T) {
	t.Parallel()
	// Given two Runners with different transports and valid one-time codes.
	dir := t.TempDir()
	conn, err := db.Open(t.Context(), filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	q := sqlc.New(conn)
	mgr := runner.NewManager(runner.ManagerConfig{Queries: q, DataDir: dir})
	defer mgr.Close(context.Background())
	h := &handler{Runners: mgr.Runners()}
	public := New(h.Config)
	private := h.tunnelRoutes()
	for id, config := range map[string]string{"tls": "{}", "tunnel": `{"transport":"tailcat"}`} {
		if _, err := q.CreateRunner(t.Context(), sqlc.CreateRunnerParams{ID: id, Name: id, Kind: "runner", Config: config}); err != nil {
			t.Fatal(err)
		}
		code, err := h.Runners.IssueCode(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		right, wrong := public, private
		if id == "tunnel" {
			right, wrong = private, public
		}
		// When the other listener receives the code, it cannot consume it.
		for i, entry := range []http.Handler{wrong, right, right} {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/machine/"+id+"/pair", nil)
			req.Header.Set("Authorization", "Bearer "+code)
			res := httptest.NewRecorder()
			entry.ServeHTTP(res, req)
			// Then only the first use on the selected listener succeeds.
			if res.Code != []int{401, 200, 401}[i] {
				t.Fatalf("%s attempt %d: %d", id, i, res.Code)
			}
		}
	}
	for _, path := range []string{"/", "/api/health", "/install-machine.sh", "/machine-release/checksums.txt", "/api/cli/mcp"} {
		res := httptest.NewRecorder()
		private.ServeHTTP(res, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		if res.Code != 404 {
			t.Errorf("tunnel exposed %s: %d", path, res.Code)
		}
	}
}
