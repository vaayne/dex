package sqlite

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/vaayne/dex/internal/durable"
	// Register the pure-Go SQLite database/sql driver.
	_ "modernc.org/sqlite"
)

//go:embed v1.sql
var schemaV1 string

//go:embed v2.sql
var schemaV2 string

//go:embed v3.sql
var schemaV3 string

const CurrentSqliteSchemaVersion = 3

type Options struct {
	Prefix   *string
	ReadOnly bool
}

type Storage struct {
	db     *sql.DB
	prefix string
	mu     sync.Mutex
	nextID int64
	closed bool
}

var _ durable.Storage = (*Storage)(nil)

func Open(ctx context.Context, path string, options Options) (*Storage, error) {
	var prefix string
	if options.Prefix != nil {
		prefix = *options.Prefix
		if !validPrefix(prefix) {
			return nil, fmt.Errorf("invalid SQLite schema prefix %q", prefix)
		}
	}
	db, err := openDatabase(path, options.ReadOnly)
	if err != nil {
		return nil, err
	}
	store := &Storage{db: db, prefix: prefix}
	if err = store.initialize(ctx, options.ReadOnly); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

func validPrefix(s string) bool {
	if s == "" || strings.HasPrefix(strings.ToLower(s), "sqlite_") {
		return false
	}
	for i, r := range s {
		if r != '_' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func (s *Storage) table(name string) string { return s.prefix + name }
func (s *Storage) stmt(before, table, after string) string {
	return before + s.table(table) + after
}

func (s *Storage) initialize(ctx context.Context, readOnly bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	meta := s.table("durable_schema")
	if !readOnly {
		_, err = tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+meta+" (singleton INTEGER PRIMARY KEY CHECK(singleton=1), version INTEGER NOT NULL CHECK(version>=0)) STRICT")
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, s.stmt("INSERT OR IGNORE INTO ", "durable_schema", " VALUES (1,0)"))
		if err != nil {
			return err
		}
	}
	var version int
	if err = tx.QueryRowContext(ctx, "SELECT version FROM "+meta+" WHERE singleton=1").Scan(&version); err != nil {
		return err
	}
	if version > CurrentSqliteSchemaVersion || readOnly && version != CurrentSqliteSchemaVersion {
		return fmt.Errorf("unsupported SQLite schema version %d", version)
	}
	for i, schema := range []string{schemaV1, schemaV2, schemaV3} {
		if i < version {
			continue
		}
		if _, err = tx.ExecContext(ctx, strings.ReplaceAll(schema, "@", s.prefix)); err != nil {
			return fmt.Errorf("SQLite migration %d: %w", i+1, err)
		}
		if _, err = tx.ExecContext(ctx, s.stmt("UPDATE ", "durable_schema", " SET version=? WHERE singleton=1"), i+1); err != nil {
			return err
		}
	}
	var next string
	if err = tx.QueryRowContext(ctx, "SELECT next_id FROM "+s.table("durable_metadata")+" WHERE singleton=1").Scan(&next); err != nil {
		return err
	}
	s.nextID, err = strconv.ParseInt(next, 10, 64)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Storage) MintID() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, sql.ErrConnDone
	}
	if s.nextID > durable.MaxID {
		return 0, fmt.Errorf("durable ID space exhausted")
	}
	id := s.nextID
	s.nextID++
	return id, nil
}

func (s *Storage) Close(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	return s.db.Close()
}

func openDatabase(path string, readOnly bool) (*sql.DB, error) {
	// A URI keeps file paths containing '?' and '#' distinct from connection options.
	if path != ":memory:" {
		location := url.URL{Scheme: "file", Path: path}
		options := url.Values{"_pragma": {"busy_timeout(5000)"}}
		if readOnly {
			options.Set("mode", "ro")
		} else {
			options.Add("_pragma", "journal_mode(WAL)")
		}
		location.RawQuery = options.Encode()
		path = location.String()
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}
