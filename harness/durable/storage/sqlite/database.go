package sqlite

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"sync"

	"github.com/vaayne/dex/harness/durable"
	// Register the pure-Go SQLite database/sql driver.
	_ "modernc.org/sqlite"
)

//go:embed v1.sql
var schemaV1 string

//go:embed v2.sql
var schemaV2 string

//go:embed v3.sql
var schemaV3 string

//go:embed v4.sql
var schemaV4 string

//go:embed v5.sql
var schemaV5 string

const CurrentSqliteSchemaVersion = 5

type Options struct {
	ReadOnly bool
	// Publish runs before committing one validated batch to an in-memory index.
	// A journal uses it to publish durable data before readers can see it.
	Publish func(durable.Seq, []durable.StorageWrite) error
}

type Storage struct {
	db       *sql.DB
	readDB   *sql.DB
	mu       sync.Mutex
	closed   bool
	readOnly bool
	publish  func(durable.Seq, []durable.StorageWrite) error
}

var _ durable.Storage = (*Storage)(nil)

func Open(ctx context.Context, path string, options Options) (*Storage, error) {
	return OpenUpTo(ctx, path, options, CurrentSqliteSchemaVersion)
}

// OpenUpTo opens or migrates storage to target schema version. Legacy split
// stores import into a unified database before the latest migration runs.
func OpenUpTo(ctx context.Context, path string, options Options, target int) (*Storage, error) {
	if target < 1 || target > CurrentSqliteSchemaVersion {
		return nil, fmt.Errorf("unsupported SQLite schema target %d", target)
	}
	if options.Publish != nil && path != ":memory:" {
		return nil, fmt.Errorf("publication requires an in-memory index")
	}
	db, err := openDatabase(path, options.ReadOnly)
	if err != nil {
		return nil, err
	}
	store := &Storage{db: db, readDB: db, readOnly: options.ReadOnly, publish: options.Publish}
	if options.ReadOnly {
		var version int
		err = db.QueryRowContext(ctx, "SELECT version FROM durable_schema WHERE singleton=1").Scan(&version)
		if err == nil && version != target {
			err = fmt.Errorf("storage requires schema %d, got %d", target, version)
		}
		if err != nil {
			_ = db.Close()
			return nil, err
		}
		return store, nil
	}
	if err = store.initialize(ctx, target); err != nil {
		_ = db.Close()
		return nil, err
	}
	if path != ":memory:" {
		readDB, err := openReadDatabase(path)
		if err != nil {
			_ = db.Close()
			return nil, err
		}
		store.readDB = readDB
	}
	return store, nil
}

func (s *Storage) initialize(ctx context.Context, target int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS durable_schema (singleton INTEGER PRIMARY KEY CHECK(singleton=1), version INTEGER NOT NULL CHECK(version>=0)) STRICT"); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO durable_schema VALUES (1,0)"); err != nil {
		return err
	}
	var version int
	if err = tx.QueryRowContext(ctx, "SELECT version FROM durable_schema WHERE singleton=1").Scan(&version); err != nil {
		return err
	}
	if version > target {
		return fmt.Errorf("storage requires schema %d, got %d", target, version)
	}
	for i, schema := range []string{schemaV1, schemaV2, schemaV3, schemaV4, schemaV5} {
		if i >= target {
			break
		}
		if i < version {
			continue
		}
		if _, err = tx.ExecContext(ctx, schema); err != nil {
			return fmt.Errorf("SQLite migration %d: %w", i+1, err)
		}
		if _, err = tx.ExecContext(ctx, "UPDATE durable_schema SET version=? WHERE singleton=1", i+1); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Storage) MintID() (int64, error) {
	if s.readOnly {
		return 0, &durable.ReadOnlySessionError{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, sql.ErrConnDone
	}
	// IDs can have gaps. A reservation survives a crash and other open Bot handles.
	var id int64
	err := s.db.QueryRowContext(context.Background(), `UPDATE durable_metadata SET next_id=next_id+1
 WHERE singleton=1 AND CAST(next_id AS INTEGER) BETWEEN 2 AND ?
 AND next_id=CAST(CAST(next_id AS INTEGER) AS TEXT) RETURNING next_id-1`, durable.MaxID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("invalid or exhausted durable ID sequence")
	}
	return id, err
}

func (s *Storage) Close(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	var readErr error
	if s.readDB != nil && s.readDB != s.db {
		readErr = s.readDB.Close()
	}
	return errors.Join(readErr, s.db.Close())
}

func openDatabase(path string, readOnly bool) (*sql.DB, error) {
	// A URI keeps file paths containing '?' and '#' distinct from connection options.
	if path != ":memory:" {
		location := url.URL{
			Scheme:   "file",
			Path:     path,
			RawQuery: url.Values{"_txlock": {"immediate"}, "_pragma": {"busy_timeout(5000)", "journal_mode(WAL)", "foreign_keys(1)"}}.Encode(),
		}
		if readOnly {
			location.RawQuery = url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)"}}.Encode()
		}
		path = location.String()
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// Separate read-only pool lets long history/context scans run alongside WAL
// commits without stalling writes on the single writer connection.
func openReadDatabase(path string) (*sql.DB, error) {
	location := url.URL{
		Scheme:   "file",
		Path:     path,
		RawQuery: url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)", "query_only(1)"}}.Encode(),
	}
	db, err := sql.Open("sqlite", location.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	return db, nil
}
