package server

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
)

func TestUserCanOnlyUseTheSelectedMachineTransport(t *testing.T) {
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
	mcp, err := engine.NewCLIMCP(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	h := &handler{Runners: mgr.Runners(), CLIMCP: mcp}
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
		var paired struct {
			Token string `json:"token"`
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
			if res.Code == http.StatusOK {
				if err := json.Unmarshal(res.Body.Bytes(), &paired); err != nil || paired.Token == "" {
					t.Fatal("missing machine token")
				}
			}
		}

		// A valid machine token reaches protocol negotiation and release lookup only
		// on the selected listener. Only MCP itself challenges for a turn grant.
		for _, route := range []struct {
			method, path string
			status       int
			challenge    string
		}{
			{http.MethodGet, "connect", http.StatusUpgradeRequired, ""},
			{http.MethodGet, "release/checksums.txt", http.StatusServiceUnavailable, ""},
			{http.MethodPost, "mcp", http.StatusUnauthorized, "Bearer"},
		} {
			request := func(entry http.Handler) *httptest.ResponseRecorder {
				req := httptest.NewRequestWithContext(t.Context(), route.method, "/machine/"+id+"/"+route.path, nil)
				req.Header.Set("Authorization", "Bearer "+paired.Token)
				res := httptest.NewRecorder()
				entry.ServeHTTP(res, req)
				return res
			}
			if res := request(right); res.Code != route.status || res.Header().Get("WWW-Authenticate") != route.challenge {
				t.Errorf("%s %s: selected listener returned %d with challenge %q", id, route.path, res.Code, res.Header().Get("WWW-Authenticate"))
			}
			if res := request(wrong); res.Code != http.StatusUnauthorized || res.Header().Get("WWW-Authenticate") != "" {
				t.Errorf("%s %s: wrong listener returned %d with challenge %q", id, route.path, res.Code, res.Header().Get("WWW-Authenticate"))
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
