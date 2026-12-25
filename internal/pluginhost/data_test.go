package pluginhost

import (
	"bytes"
	"database/sql"
	"encoding/json/jsontext"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func dataFixture(t *testing.T) (*DataStore, *sql.DB, string) {
	t.Helper()
	dir := t.TempDir()
	conn, err := db.Open(t.Context(), filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	for _, name := range []string{"alpha", "beta"} {
		installDataFixture(t, conn, name)
	}
	return NewDataStore(conn, dir, DataLimits{KVBytes: 12, KVEntries: 2}), conn, dir
}

func installDataFixture(t *testing.T, conn *sql.DB, name string) {
	t.Helper()
	if _, err := sqlc.New(conn).EnsureInstalledPlugin(t.Context(), name); err != nil {
		t.Fatal(err)
	}
}

func TestUserSharesPluginFilesWithManagement(t *testing.T) {
	t.Parallel()
	// Given two installed plugins and a file above the management chunk size.
	store, _, _ := dataFixture(t)
	ctx := t.Context()
	payload := bytes.Repeat([]byte{0, 0xff, 'a', 'b'}, 20_000)
	if err := store.Mkdir(ctx, "alpha", "feed/archive"); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteBytes(ctx, "alpha", "feed/archive/data", payload); err != nil {
		t.Fatal(err)
	}

	// When the caller lists, stats, and reads the file in chunks.
	entries, err := store.ListFiles(ctx, "alpha", "feed/archive")
	if err != nil || len(entries) != 1 || entries[0].Path != "feed/archive/data" || entries[0].Size != int64(len(payload)) || entries[0].UpdatedAt.IsZero() {
		t.Fatalf("list = %+v, %v", entries, err)
	}
	entry, err := store.Stat(ctx, "alpha", "feed/archive/data")
	if err != nil || entry.Size != entries[0].Size || entry.IsDir {
		t.Fatalf("stat = %+v, %v", entry, err)
	}
	first, err := store.ReadFile(ctx, "alpha", entry.Path, 0, 0)
	if err != nil || first.EOF || first.NextOffset != 64<<10 {
		t.Fatalf("first chunk = %d bytes, next %d, EOF %v, %v", len(first.Data), first.NextOffset, first.EOF, err)
	}
	last, err := store.ReadFile(ctx, "alpha", entry.Path, first.NextOffset, 64<<10)
	if err != nil || !last.EOF || !bytes.Equal(append(first.Data, last.Data...), payload) {
		t.Fatalf("last chunk = %d bytes, EOF %v, %v", len(last.Data), last.EOF, err)
	}

	// Then other plugins cannot read it, and quota failures keep the old file.
	if _, err := store.ReadFile(ctx, "beta", entry.Path, 0, 0); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("cross-plugin read = %v", err)
	}
	if err := store.WriteBytes(ctx, "alpha", entry.Path, make([]byte, (10<<20)+1)); !errors.Is(err, ErrDataQuota) {
		t.Fatalf("quota error = %v", err)
	}
	all, err := store.ReadBytes(ctx, "alpha", entry.Path)
	if err != nil || !bytes.Equal(all, payload) {
		t.Fatalf("unchanged file = %d bytes, %v", len(all), err)
	}
	if err := store.WriteText(ctx, "alpha", "readme", "中文"); err != nil {
		t.Fatal(err)
	}
	if value, err := store.ReadText(ctx, "alpha", "readme"); err != nil || value != "中文" {
		t.Fatalf("text = %q, %v", value, err)
	}
	// Independent files can each reach the single-file limit.
	for _, name := range []string{"first", "second"} {
		if err := store.WriteBytes(ctx, "alpha", name, make([]byte, 10<<20)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := store.Remove(ctx, "alpha", "feed", true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Stat(ctx, "alpha", entry.Path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("recursive delete = %v", err)
	}
}

func TestUserCannotReachFilesOutsidePluginData(t *testing.T) {
	t.Parallel()
	// Given an installed plugin and symlinks inside and outside its directory.
	store, _, dir := dataFixture(t)
	ctx := t.Context()
	if err := store.WriteText(ctx, "alpha", "own", "local"); err != nil {
		t.Fatal(err)
	}
	peer := filepath.Join(dir, "plugin-data", "peer")
	if err := os.Mkdir(peer, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(peer, "private")
	if err := os.WriteFile(outside, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(dir, "plugin-data", "alpha")
	for name, target := range map[string]string{"link": outside, "dirlink": "../peer", "local": "own"} {
		if err := os.Symlink(target, filepath.Join(dataDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("alpha", filepath.Join(dir, "plugin-data", "beta")); err != nil {
		t.Fatal(err)
	}

	// When read, write, and delete use unsafe paths, each operation fails.
	for _, path := range []string{".", "../private", "/private", "a/../own", `a\..\own`, "dirlink/private"} {
		if _, err := store.ReadFile(ctx, "alpha", path, 0, 0); err == nil {
			t.Errorf("read accepted %q", path)
		}
		if err := store.WriteText(ctx, "alpha", path, "replaced"); err == nil {
			t.Errorf("write accepted %q", path)
		}
		if err := store.Remove(ctx, "alpha", path, true); err == nil {
			t.Errorf("remove accepted %q", path)
		}
	}
	if _, err := store.ReadText(ctx, "alpha", "link"); err == nil {
		t.Error("read followed a link outside the plugin root")
	}
	if got, err := store.ReadText(ctx, "alpha", "local"); err != nil || got != "local" {
		t.Fatalf("read via an in-root link = %q, %v", got, err)
	}
	if _, err := store.Stat(ctx, "beta", "own"); err == nil {
		t.Error("stat followed a plugin root symlink to another plugin")
	}
	if err := store.WriteText(ctx, "absent", "new", "value"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("absent plugin write = %v", err)
	}
	// Then the outside file has its original content.
	if got, err := os.ReadFile(outside); err != nil || string(got) != "private" {
		t.Fatalf("outside file = %q, %v", got, err)
	}
}

func TestUserStoresAndExpiresPluginKV(t *testing.T) {
	t.Parallel()
	// Given a plugin value with a TTL and a literal prefix.
	store, conn, dir := dataFixture(t)
	now := time.Unix(1_800_000_000, 0)
	store.now = func() time.Time { return now }
	ctx := t.Context()
	value := jsontext.Value(`{"n":1}`)
	if err := store.SetKV(ctx, "alpha", "feed_%", value, 2); err != nil {
		t.Fatal(err)
	}
	if err := store.SetKV(ctx, "alpha", "feed-other", jsontext.Value("true"), 0); err != nil {
		t.Fatal(err)
	}
	reader := NewDataStore(conn, dir, DataLimits{})
	reader.now = store.now
	entries, err := reader.ListKV(ctx, "alpha", "feed_")
	if err != nil || len(entries) != 1 || entries[0].Key != "feed_%" || entries[0].Size != 7 || !entries[0].ExpiresAt.Equal(now.Add(2*time.Second)) {
		t.Fatalf("list = %+v, %v", entries, err)
	}
	if got, err := reader.GetKV(ctx, "alpha", "feed_%"); err != nil || !bytes.Equal(got, value) {
		t.Fatalf("persisted value = %s, %v", got, err)
	}
	if _, err := reader.GetKV(ctx, "beta", "feed_%"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("cross-plugin read = %v", err)
	}

	// When the TTL ends, the key is hidden and no longer consumes quota.
	now = now.Add(2 * time.Second)
	if _, err := reader.GetKV(ctx, "alpha", "feed_%"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expired read = %v", err)
	}
	if entries, err := reader.ListKV(ctx, "alpha", "feed_"); err != nil || len(entries) != 0 {
		t.Fatalf("expired list = %+v, %v", entries, err)
	}
	if err := store.SetKV(ctx, "alpha", "fresh", jsontext.Value(`"123456"`), 0); err != nil {
		t.Fatal(err)
	}
	if err := store.SetKV(ctx, "alpha", "extra", jsontext.Value("1"), 0); !errors.Is(err, ErrDataQuota) {
		t.Fatalf("quota error = %v", err)
	}
	if err := store.SetKV(ctx, "alpha", "fresh", jsontext.Value(`"abcdef"`), 0); err != nil {
		t.Fatalf("replace at quota: %v", err)
	}
	if err := store.SetKV(ctx, "alpha", "fresh", jsontext.Value("bad JSON"), 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid JSON error = %v", err)
	}
	if err := store.SetKV(ctx, "alpha", "fresh", jsontext.Value("null"), -1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid TTL error = %v", err)
	}
	if err := reader.DeleteKV(ctx, "alpha", "fresh"); err != nil {
		t.Fatal(err)
	}
	// Then deletion through the other caller is visible to the first caller.
	if _, err := store.GetKV(ctx, "alpha", "fresh"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted read = %v", err)
	}
	if _, err := sqlc.New(conn).DeleteInstalledPlugin(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ListKV(ctx, "alpha", ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("list after uninstall = %v", err)
	}
	installDataFixture(t, conn, "alpha")
	if entries, err := reader.ListKV(ctx, "alpha", ""); err != nil || len(entries) != 0 {
		t.Fatalf("list after reinstall = %+v, %v", entries, err)
	}
}

func TestUserCannotExceedPluginKVQuotaWithConcurrentWrites(t *testing.T) {
	t.Parallel()
	// Given room for one of two values.
	store, _, _ := dataFixture(t)
	var wg sync.WaitGroup
	var stored atomic.Int32
	start := make(chan struct{})
	for _, key := range []string{"first", "second"} {
		wg.Go(func() {
			<-start
			err := store.SetKV(t.Context(), "alpha", key, jsontext.Value(`"123456"`), 0)
			switch {
			case err == nil:
				stored.Add(1)
			case !errors.Is(err, ErrDataQuota):
				t.Errorf("set %s: %v", key, err)
			}
		})
	}
	// When both writers race, then at most one write succeeds.
	close(start)
	wg.Wait()
	if stored.Load() != 1 {
		t.Fatalf("stored %d values, want 1", stored.Load())
	}
}
