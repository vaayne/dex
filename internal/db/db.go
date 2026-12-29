// Package db opens control.sqlite and applies the goose migrations in migrations/.
package db

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

const sqlitePragmas = "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"

var sqliteHeader = []byte("SQLite format 3\x00")

//go:embed migrations/*.sql
var migrations embed.FS

// Tests open many fresh control.sqlite files in isolated temp directories. Running all historical
// goose migrations through modernc.org/sqlite under -race takes several seconds per database, so
// test binaries migrate one real SQLite template keyed by the SHA-256 of the embedded migrations
// and copy its bytes into new paths. Existing files (all upgrade and restart tests) and production
// binaries always run migrate directly.
var (
	freshTemplateMu    sync.Mutex
	freshTemplateBytes []byte
)

// Open opens the database at path and migrates it to the newest schema. dex is a local
// application with no separate deploy step, so it migrates on start.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	seeded, err := seedFreshTestDB(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("seed %s: %w", path, err)
	}
	dsn := "file:" + path + sqlitePragmas
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if seeded {
		if err := db.PingContext(ctx); err != nil {
			return nil, errors.Join(fmt.Errorf("open %s: %w", path, err), db.Close())
		}
		return db, nil
	}
	if err := migrate(ctx, db); err != nil {
		return nil, errors.Join(fmt.Errorf("migrate %s: %w", path, err), db.Close())
	}
	return db, nil
}

func seedFreshTestDB(ctx context.Context, path string) (bool, error) {
	if !testing.Testing() || path == "" || path == ":memory:" || strings.Contains(path, "?") {
		return false, nil
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	dir := filepath.Dir(path)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return false, nil
	}
	data, err := freshTestTemplate(ctx)
	if err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(dir, ".control-seed-*.tmp")
	if err != nil {
		return false, err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, err := tmp.Write(data); err != nil {
		return false, errors.Join(err, tmp.Close())
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := os.Link(tmpPath, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func freshTestTemplate(ctx context.Context) ([]byte, error) {
	freshTemplateMu.Lock()
	defer freshTemplateMu.Unlock()
	if freshTemplateBytes != nil {
		return freshTemplateBytes, nil
	}
	cacheName, err := migrationsTemplateFilename()
	if err != nil {
		return nil, err
	}
	if data, ok := readCachedTemplate(cacheName); ok {
		freshTemplateBytes = data
		return freshTemplateBytes, nil
	}
	dir, err := os.MkdirTemp("", "dex-db-template-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	tmpPath := filepath.Join(dir, "control.sqlite")
	conn, err := sql.Open("sqlite", "file:"+tmpPath+sqlitePragmas)
	if err != nil {
		return nil, err
	}
	buildCtx := context.WithoutCancel(ctx)
	if err := migrate(buildCtx, conn); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	if _, err := conn.ExecContext(buildCtx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	if err := conn.Close(); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	data, err := root.ReadFile("control.sqlite")
	if err != nil {
		return nil, err
	}
	writeCachedTemplate(cacheName, data)
	freshTemplateBytes = data
	return freshTemplateBytes, nil
}

func migrationsTemplateFilename() (string, error) {
	h := sha256.New()
	err := fs.WalkDir(migrations, "migrations", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		data, err := migrations.ReadFile(path)
		if err != nil {
			return err
		}
		_, _ = h.Write([]byte(path))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
		return nil
	})
	if err != nil {
		return "", err
	}
	return "dex-test-db-" + hex.EncodeToString(h.Sum(nil))[:16] + ".sqlite", nil
}

func readCachedTemplate(name string) ([]byte, bool) {
	root, err := os.OpenRoot(os.TempDir())
	if err != nil {
		return nil, false
	}
	defer func() { _ = root.Close() }()
	data, err := root.ReadFile(name)
	if err != nil || len(data) < 4096 || !bytes.HasPrefix(data, sqliteHeader) {
		return nil, false
	}
	return data, true
}

func writeCachedTemplate(name string, data []byte) {
	tmp, err := os.CreateTemp(os.TempDir(), ".dex-test-db-*.tmp")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	if err := os.Rename(tmpPath, filepath.Join(os.TempDir(), name)); err != nil {
		_ = os.Remove(tmpPath)
	}
}

func migrate(ctx context.Context, db *sql.DB) error {
	bridged, err := bridgeLegacyAccountDraftMigrations(ctx, db)
	if err != nil {
		return err
	}
	dir, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	// A release branch can ship a migration with a later version than migrations that main
	// already has. Upgrading such a database must apply the lower versions too, so each
	// migration must not depend on a migration from a different branch.
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, dir, goose.WithAllowOutofOrder(true))
	if err != nil {
		return err
	}
	if _, err := provider.Up(ctx); err != nil {
		return err
	}
	if bridged {
		if err := normalizeBridgedAccountVersionOrder(ctx, db); err != nil {
			return err
		}
	}
	return nil
}

func normalizeBridgedAccountVersionOrder(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM goose_db_version WHERE version_id BETWEEN ? AND ?`, currentAccountMin, currentAccountMax); err != nil {
		return err
	}
	for ver := currentAccountMin; ver <= currentAccountMax; ver++ {
		if _, err := tx.ExecContext(ctx, `INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)`, ver); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const (
	legacyAccountDraft1Min int64 = 20261228160001
	legacyAccountDraft1Max int64 = 20261228160020
	legacyAccountDraft2Min int64 = 20261228200001
	legacyAccountDraft2Max int64 = 20261228200020
	currentAccountMin      int64 = 20261229100001
	currentAccountMax      int64 = 20261229100020
	dockerAdmissionVer     int64 = 20261228180000
	taskEphemeralVer       int64 = 20261228190000
	singleInstructionsVer  int64 = 20261229100000
)

// bridgeLegacyAccountDraftMigrations upgrades databases created by earlier T-242 Draft builds
// that applied account migrations under 20261228160001..20 (before 180000/190000/100000) or
// 20261228200001..20 (after 180000/190000, before 20261229100000_single_bot_instructions).
// After verifying schema and foreign-key integrity and that the expected main migrations are
// present or absent, remapping the applied prefix to 20261229100001..N lets Goose apply any
// missing main migrations (180000, 190000, 20261229100000) and remaining account migrations
// cleanly without losing single- or multi-user data.
func bridgeLegacyAccountDraftMigrations(ctx context.Context, db *sql.DB) (bool, error) {
	var hasGoose int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = 'goose_db_version'`).Scan(&hasGoose); err != nil {
		return false, err
	}
	if hasGoose == 0 {
		return false, nil
	}
	rows, err := db.QueryContext(ctx, `
		SELECT v.version_id
		FROM goose_db_version v
		JOIN (
			SELECT version_id, max(id) AS max_id
			FROM goose_db_version
			GROUP BY version_id
		) latest ON latest.version_id = v.version_id AND latest.max_id = v.id
		WHERE v.is_applied = 1
		ORDER BY v.version_id
	`)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	applied := map[int64]bool{}
	var legacy1, legacy2 []int64
	for rows.Next() {
		var ver int64
		if err := rows.Scan(&ver); err != nil {
			return false, err
		}
		applied[ver] = true
		switch {
		case ver >= legacyAccountDraft1Min && ver <= legacyAccountDraft1Max:
			legacy1 = append(legacy1, ver)
		case ver >= legacyAccountDraft2Min && ver <= legacyAccountDraft2Max:
			legacy2 = append(legacy2, ver)
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	if len(legacy1) == 0 && len(legacy2) == 0 {
		return false, nil
	}
	if len(legacy1) > 0 && len(legacy2) > 0 {
		return false, errors.New("database mixes legacy account Draft migrations (20261228160001..20 and 20261228200001..20); restore a backup")
	}
	var legacy []int64
	var minVer, maxVer int64
	if len(legacy1) > 0 {
		legacy, minVer, maxVer = legacy1, legacyAccountDraft1Min, legacyAccountDraft1Max
		if applied[dockerAdmissionVer] || applied[taskEphemeralVer] || applied[singleInstructionsVer] {
			return false, errors.New("database mixes legacy account Draft migrations (20261228160001..20) with 20261228180000/190000/20261229100000; restore a pre-upgrade backup")
		}
	} else {
		legacy, minVer, maxVer = legacy2, legacyAccountDraft2Min, legacyAccountDraft2Max
		if !applied[dockerAdmissionVer] || !applied[taskEphemeralVer] {
			return false, errors.New("database records 20261228200001..20 without 20261228180000/190000; restore a pre-upgrade backup")
		}
		if applied[singleInstructionsVer] {
			return false, errors.New("database mixes legacy account Draft migrations (20261228200001..20) with 20261229100000; restore a pre-upgrade backup")
		}
	}
	for ver := currentAccountMin; ver <= currentAccountMax; ver++ {
		if applied[ver] {
			return false, errors.New("database mixes legacy and renumbered (20261229100001..20) account migrations; restore a backup")
		}
	}
	for i, ver := range legacy {
		if ver != minVer+int64(i) {
			return false, fmt.Errorf("legacy account Draft migrations are not contiguous at %d", ver)
		}
	}
	stepCount := len(legacy)
	// Verify real schema objects exist for the recorded legacy prefix before remapping.
	var usersTable int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = 'users'`).Scan(&usersTable); err != nil {
		return false, err
	}
	if usersTable != 1 {
		return false, errors.New("legacy account Draft version recorded without users table")
	}
	if stepCount >= 2 {
		var sessionUserCol int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('sessions') WHERE name = 'user_id'`).Scan(&sessionUserCol); err != nil {
			return false, err
		}
		if sessionUserCol != 1 {
			return false, fmt.Errorf("legacy account Draft migration %d recorded without sessions.user_id", minVer+1)
		}
	}
	if stepCount >= 13 {
		var triggerCount int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'trigger' AND name = 'require_task_input_user'`).Scan(&triggerCount); err != nil {
			return false, err
		}
		if triggerCount != 1 {
			return false, fmt.Errorf("legacy account Draft migration %d recorded without require_task_input_user trigger", minVer+12)
		}
	}
	fkRows, err := db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return false, err
	}
	defer func() { _ = fkRows.Close() }()
	hasFKViolation := fkRows.Next()
	if err := fkRows.Err(); err != nil {
		return false, err
	}
	if err := fkRows.Close(); err != nil {
		return false, err
	}
	if hasFKViolation {
		return false, errors.New("legacy account Draft database failed PRAGMA foreign_key_check before upgrade")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM goose_db_version WHERE version_id BETWEEN ? AND ?`, minVer, maxVer); err != nil {
		return false, err
	}
	for i := range legacy {
		if _, err := tx.ExecContext(ctx, `INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)`, currentAccountMin+int64(i)); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
