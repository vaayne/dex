package service

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserCLIReachesAServiceOnANetworkHost(t *testing.T) {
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

	// When the CLI builds a request while the database is open, then a network host gets the
	// stored token and a loopback host gets none.
	for host, want := range map[string]string{"0.0.0.0": "Bearer stored-token-0123456789abcdefghijklmnop", "127.0.0.1": ""} {
		req, err := Request(t.Context(), Config{Host: host, Port: 18787, DataDir: dataDir}, http.MethodGet, "/api/health")
		if err != nil || req.Header.Get("Authorization") != want || req.URL.Host != "127.0.0.1:18787" {
			t.Fatalf("%s: %v %q %s", host, err, req.Header.Get("Authorization"), req.URL)
		}
	}
}

func assertNoSidecars(t *testing.T, dbPath string) {
	t.Helper()
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(dbPath + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected SQLite sidecar %s (err=%v)", dbPath+suffix, err)
		}
	}
}

func TestUserStatusAndTokenDoNotCreateSQLiteSidecars(t *testing.T) {
	t.Parallel()
	const storedToken = "stored-token-0123456789abcdefghijklmnop"
	const liveToken = "live-wal-token-0123456789abcdefghijklmnop"

	// Given a cleanly closed WAL control database with a stored token and no sidecars.
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "control.sqlite")
	conn, err := db.Open(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlc.New(conn).CreateAccessTokenIfMissing(t.Context(), storedToken); err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	assertNoSidecars(t, dbPath)

	// When reading the stored token on a closed database, then no sidecars are created.
	t.Run("StoredTokenOnClosedWAL", func(t *testing.T) {
		got, err := StoredToken(t.Context(), dataDir)
		if err != nil {
			t.Fatalf("StoredToken: %v", err)
		}
		if got != storedToken {
			t.Fatalf("token = %q, want %q", got, storedToken)
		}
		assertNoSidecars(t, dbPath)
	})

	// When probing an unreachable network-host service, then no sidecars are created.
	t.Run("ProbeUnreachableService", func(t *testing.T) {
		var lc net.ListenConfig
		ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		unusedPort := ln.Addr().(*net.TCPAddr).Port
		if err := ln.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := Probe(t.Context(), Config{Host: "0.0.0.0", Port: unusedPort, DataDir: dataDir}); err == nil {
			t.Fatal("Probe unexpectedly succeeded against closed port")
		}
		assertNoSidecars(t, dbPath)
	})

	// When probing a live network-host service requiring a token, then it probes without auth first,
	// retries with the stored token on 401, succeeds, and creates no sidecars.
	t.Run("ProbeLiveServiceWithToken", func(t *testing.T) {
		var calls atomic.Int32
		var sawUnauth atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			auth := r.Header.Get("Authorization")
			if n == 1 && auth == "" {
				sawUnauth.Store(true)
			}
			if auth != "Bearer "+storedToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, fmt.Sprintf(`{"status":"ok","version":"v27.101.2","dataDir":%q,"runtimeReady":true}`, dataDir))
		}))
		t.Cleanup(srv.Close)

		port := srv.Listener.Addr().(*net.TCPAddr).Port
		h, err := Probe(t.Context(), Config{Host: "0.0.0.0", Port: port, DataDir: dataDir})
		if err != nil {
			t.Fatalf("Probe: %v", err)
		}
		if h.Version != "v27.101.2" || !h.RuntimeReady || h.DataDir != dataDir {
			t.Fatalf("unexpected health: %+v", h)
		}
		if !sawUnauth.Load() || calls.Load() != 2 {
			t.Fatalf("sawUnauth=%t calls=%d, want true and 2", sawUnauth.Load(), calls.Load())
		}
		assertNoSidecars(t, dbPath)
	})

	// When reading the stored token from an open WAL database with an uncheckpointed write,
	// then StoredToken still returns the live token.
	t.Run("StoredTokenOnLiveWAL", func(t *testing.T) {
		liveDir := t.TempDir()
		liveConn, err := db.Open(t.Context(), filepath.Join(liveDir, "control.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = liveConn.Close() })
		if err := sqlc.New(liveConn).CreateAccessTokenIfMissing(t.Context(), liveToken); err != nil {
			t.Fatal(err)
		}
		got, err := StoredToken(t.Context(), liveDir)
		if err != nil {
			t.Fatalf("StoredToken on live WAL: %v", err)
		}
		if got != liveToken {
			t.Fatalf("token = %q, want %q", got, liveToken)
		}
	})

	t.Run("WriterStartsAfterSidecarCheck", func(t *testing.T) {
		// Keep the writer open so the new token stays in the WAL after the first check.
		hadSidecar := hasSidecar(dbPath)
		writer, err := db.Open(t.Context(), dbPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = writer.Close() })
		if _, err := writer.ExecContext(t.Context(), "UPDATE access_token SET token = ? WHERE id = 1", liveToken); err != nil {
			t.Fatal(err)
		}

		got, err := storedTokenAfterSidecarCheck(t.Context(), dbPath, hadSidecar)
		if err != nil {
			t.Fatal(err)
		}
		if got != liveToken {
			t.Fatalf("token = %q, want %q", got, liveToken)
		}
	})
}
