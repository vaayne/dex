package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"github.com/vaayne/dex/internal/db/sqlc"
	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// StoredToken reads the access token of the data directory without a migration. It returns ""
// when dex has not created one: the database does not exist, or its schema is older.
func StoredToken(ctx context.Context, dataDir string) (string, error) {
	path := filepath.Join(dataDir, "control.sqlite")
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return storedTokenAfterSidecarCheck(ctx, path, hasSidecar(path))
}

func storedTokenAfterSidecarCheck(ctx context.Context, path string, hadSidecar bool) (string, error) {
	// Read-only and without migrations, so the CLI can read while a server of another version
	// runs. The URI is escaped, because SQLite reads "?" and "#" in a path as URI syntax.
	// Use immutable=1 when no SQLite sidecar exists so closing the reader does not leave empty
	// -wal/-shm files on a cleanly closed WAL database (for example during offline upgrades).
	if !hadSidecar {
		token, err := readStoredToken(ctx, path, true)
		// Even a nonempty token can be stale if a writer committed to the WAL.
		// Rechecking catches visible sidecars but cannot guarantee the main file stayed unchanged.
		if !hasSidecar(path) {
			return token, err
		}
	}
	return readStoredToken(ctx, path, false)
}

func hasSidecar(path string) bool {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return true
		}
	}
	return false
}

func readStoredToken(ctx context.Context, path string, immutable bool) (string, error) {
	query := "mode=ro&_pragma=busy_timeout(5000)"
	if immutable {
		query = "mode=ro&immutable=1"
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: query}
	conn, err := sql.Open("sqlite", u.String())
	if err != nil {
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	defer conn.Close() //nolint:errcheck // a read-only connection has nothing to flush
	var tables int
	if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = 'access_token'").Scan(&tables); err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	if tables == 0 {
		return "", nil
	}
	token, err := sqlc.New(conn).GetAccessToken(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the access token: %w", err)
	}
	return token, nil
}
