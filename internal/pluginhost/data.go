package pluginhost

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/vaayne/dex/internal/db/sqlc"
)

const (
	DefaultDataFileBytes   = 50 << 20
	DefaultDataFileEntries = 4096
	DefaultDataKVBytes     = 10 << 20
	DefaultDataKVEntries   = 4096
	MaxDataChunkBytes      = 1 << 20
	MaxDataKVValueBytes    = 256 << 10
	defaultDataChunkBytes  = 64 << 10
	maxDataKeyBytes        = 256
	maxDataTTLSeconds      = 100 * 365 * 24 * 60 * 60
)

var ErrDataQuota = errors.New("plugin data quota exceeded")

// DataLimits sets the total bytes and entries for each plugin. Zero selects the default.
type DataLimits struct {
	FileBytes   int64
	FileEntries int64
	KVBytes     int64
	KVEntries   int64
}

// DataStore owns Plugin data. Share one instance across management tools and VM
// calls. Callers authorize the operation and supply the trusted Plugin name.
type DataStore struct {
	db      *sql.DB
	q       *sqlc.Queries
	dataDir string
	limits  DataLimits
	now     func() time.Time
	fsMu    sync.Mutex
}

// NewDataStore uses the host's data directory and control database.
func NewDataStore(conn *sql.DB, dataDir string, limits DataLimits) *DataStore {
	if limits.FileBytes <= 0 {
		limits.FileBytes = DefaultDataFileBytes
	}
	if limits.FileEntries <= 0 {
		limits.FileEntries = DefaultDataFileEntries
	}
	if limits.KVBytes <= 0 {
		limits.KVBytes = DefaultDataKVBytes
	}
	if limits.KVEntries <= 0 {
		limits.KVEntries = DefaultDataKVEntries
	}
	return &DataStore{db: conn, q: sqlc.New(conn), dataDir: dataDir, limits: limits, now: time.Now}
}

func (s *DataStore) requireInstalled(ctx context.Context, plugin string) error {
	if !pluginName.MatchString(plugin) {
		return invalid("invalid plugin name")
	}
	_, err := s.q.PluginDataInstalled(ctx, plugin)
	return err
}

type DataKVEntry struct {
	Key       string    `json:"key"`
	Size      int64     `json:"size"`
	UpdatedAt time.Time `json:"updatedAt"`
	ExpiresAt time.Time `json:"expiresAt,omitzero"`
}

func validDataKey(key string) bool {
	return len(key) <= maxDataKeyBytes && utf8.ValidString(key) && !strings.ContainsRune(key, 0)
}

func (s *DataStore) GetKV(ctx context.Context, plugin, key string) (jsontext.Value, error) {
	if key == "" || !validDataKey(key) {
		return nil, invalid("invalid plugin data key")
	}
	if err := s.requireInstalled(ctx, plugin); err != nil {
		return nil, err
	}
	value, err := s.q.GetPluginKV(ctx, sqlc.GetPluginKVParams{PluginName: plugin, Key: key, Now: s.now().UnixMilli()})
	if err != nil {
		return nil, err
	}
	return jsontext.Value(value), nil
}

// SetKV stores a JSON value. A zero TTL keeps the value until it is replaced or deleted.
func (s *DataStore) SetKV(ctx context.Context, plugin, key string, value jsontext.Value, ttlSeconds int64) error {
	if key == "" || !validDataKey(key) {
		return invalid("invalid plugin data key")
	}
	if len(value) > MaxDataKVValueBytes || int64(len(value)) > s.limits.KVBytes {
		return ErrDataQuota
	}
	if !value.IsValid() || ttlSeconds < 0 || ttlSeconds > maxDataTTLSeconds {
		return invalid("invalid JSON value or TTL")
	}
	if err := s.requireInstalled(ctx, plugin); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	now := s.now()
	var expires sql.NullInt64
	if ttlSeconds > 0 {
		expires = sql.NullInt64{Int64: now.Add(time.Duration(ttlSeconds) * time.Second).UnixMilli(), Valid: true}
	}
	// The first statement is a write. It serializes concurrent writers before the quota check.
	if err := q.DeleteExpiredPluginKV(ctx, sqlc.DeleteExpiredPluginKVParams{PluginName: plugin, Now: now.UnixMilli()}); err != nil {
		return err
	}
	rows, err := q.SetPluginKV(ctx, sqlc.SetPluginKVParams{
		PluginName: plugin, Key: key, Value: string(value), UpdatedAt: now.UnixMilli(), ExpiresAt: expires,
		MaxBytes: s.limits.KVBytes, MaxEntries: s.limits.KVEntries,
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrDataQuota
	}
	return tx.Commit()
}

func (s *DataStore) ListKV(ctx context.Context, plugin, prefix string) ([]DataKVEntry, error) {
	if !validDataKey(prefix) {
		return nil, invalid("invalid plugin data prefix")
	}
	if err := s.requireInstalled(ctx, plugin); err != nil {
		return nil, err
	}
	rows, err := s.q.ListPluginKV(ctx, sqlc.ListPluginKVParams{PluginName: plugin, Prefix: prefix, Now: s.now().UnixMilli()})
	if err != nil {
		return nil, err
	}
	out := make([]DataKVEntry, 0, len(rows))
	for _, row := range rows {
		entry := DataKVEntry{Key: row.Key, Size: row.Size, UpdatedAt: time.UnixMilli(row.UpdatedAt).UTC()}
		if row.ExpiresAt.Valid {
			entry.ExpiresAt = time.UnixMilli(row.ExpiresAt.Int64).UTC()
		}
		out = append(out, entry)
	}
	return out, nil
}

func (s *DataStore) DeleteKV(ctx context.Context, plugin, key string) error {
	if key == "" || !validDataKey(key) {
		return invalid("invalid plugin data key")
	}
	if err := s.requireInstalled(ctx, plugin); err != nil {
		return err
	}
	return s.q.DeletePluginKV(ctx, sqlc.DeletePluginKVParams{PluginName: plugin, Key: key})
}
