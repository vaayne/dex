package vault_test

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/vault"
)

func openDB(t *testing.T, dir string) *sql.DB {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func TestUserCannotOpenCopiedVaultWithoutIdentity(t *testing.T) {
	t.Parallel()
	// Given a vault with one value and the files of its data directory.
	ctx := t.Context()
	data := t.TempDir()
	store := vault.New(openDB(t, data), data)
	const secret = "test-vault-credential"
	if err := store.Edit(ctx, "bot", "dex", "TOKEN", new(secret)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(data, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	// Then the secret is not in the database bytes, including the write-ahead log.
	wal, _ := os.ReadFile(filepath.Join(data, "control.sqlite-wal"))
	if bytes.Contains(raw, []byte(secret)) || bytes.Contains(wal, []byte(secret)) {
		t.Fatal("the plaintext of a vault value is stored in control.sqlite")
	}
	info, err := os.Stat(filepath.Join(data, "vault", "identity.txt"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("identity permissions: %v %v", info, err)
	}

	// When a user copies the database without the identity file.
	copyDir := t.TempDir()
	conn := openDB(t, data)
	if _, err := conn.ExecContext(ctx, "VACUUM INTO ?", filepath.Join(copyDir, "control.sqlite")); err != nil {
		t.Fatal(err)
	}
	copied := vault.New(openDB(t, copyDir), copyDir)

	// Then the copy cannot decrypt or replace the key.
	if _, err := copied.Load(ctx, "bot"); err == nil || !strings.Contains(err.Error(), "identity is missing") {
		t.Fatalf("vault without identity: %v", err)
	}
	if err := copied.Edit(ctx, "bot", "agent", "NEW", new("new-test-credential")); err == nil {
		t.Fatal("an edit replaced the missing identity")
	}
	original, err := vault.New(conn, data).Load(ctx, "bot")
	if err != nil {
		t.Fatal(err)
	}
	got, err := original.Resolve(map[string]string{"TOKEN": "vault:TOKEN"}, false)
	if err != nil || got["TOKEN"] != secret {
		t.Fatalf("original vault did not decrypt: %v", err)
	}
}

func TestUserCredentialsStayOutsideToolVault(t *testing.T) {
	t.Parallel()
	// Given a new data directory and two services that write their first entries concurrently.
	ctx := t.Context()
	data := t.TempDir()
	conn := openDB(t, data)
	tools, control := vault.New(conn, data), vault.New(conn, data)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		<-start
		if err := tools.Edit(ctx, "bot", "dex", "TOOL_TOKEN", new("tool-value")); err != nil {
			t.Error(err)
		}
	})
	wg.Go(func() {
		<-start
		if err := control.EditCredential(ctx, "SERVICE_TOKEN", new("service-value")); err != nil {
			t.Error(err)
		}
	})
	close(start)
	wg.Wait()

	// When both services open their scopes again, they decrypt with the same identity.
	value, err := vault.New(conn, data).Credential(ctx, "SERVICE_TOKEN")
	if err != nil || value != "service-value" {
		t.Fatalf("control credential did not decrypt: %v", err)
	}
	snapshot, err := vault.New(conn, data).Load(ctx, "bot")
	if err != nil {
		t.Fatal(err)
	}
	// Then tools can list and resolve only the tool entry.
	if list := snapshot.List(); len(list) != 1 || list[0].Name != "TOOL_TOKEN" {
		t.Fatalf("tool vault metadata: %+v", list)
	}
	if _, err := snapshot.Resolve(map[string]string{"VALUE": "vault:SERVICE_TOKEN"}, false); err == nil {
		t.Fatal("the tool scope resolved the control credential")
	}
}

func TestUserConcurrentVaultEditsDoNotLoseEntries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	data := t.TempDir()
	store := vault.New(openDB(t, data), data)
	var wg sync.WaitGroup
	for _, name := range []string{"FIRST", "SECOND"} {
		wg.Go(func() {
			if err := store.Edit(ctx, "bot", "dex", name, new("test-vault-credential-"+name)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	snapshot, err := store.Load(ctx, "bot")
	if err != nil || len(snapshot.List()) != 2 {
		t.Fatalf("vault metadata: %+v, %v", snapshot.List(), err)
	}
}

func TestUserVaultStampChangesOnlyForToolSecrets(t *testing.T) {
	t.Parallel()
	// Given a vault with a stamp.
	ctx := t.Context()
	data := t.TempDir()
	store := vault.New(openDB(t, data), data)
	stamp := store.Stamp(ctx)
	changed := func(action string) {
		t.Helper()
		if next := store.Stamp(ctx); next == stamp {
			t.Fatalf("%s did not change the stamp", action)
		}
		stamp = store.Stamp(ctx)
	}

	// When a tool secret is added, updated, and deleted, then the stamp changes each time.
	if err := store.Edit(ctx, "bot", "agent", "TOKEN", new("first-value")); err != nil {
		t.Fatal(err)
	}
	changed("add")
	if err := store.Edit(ctx, "bot", "agent", "TOKEN", new("second-value")); err != nil {
		t.Fatal(err)
	}
	changed("update")
	if err := store.Edit(ctx, "bot", "agent", "TOKEN", nil); err != nil {
		t.Fatal(err)
	}
	changed("delete")

	// When a credential or an MCP grant changes, then the stamp stays.
	if err := store.EditCredential(ctx, "SERVICE", new("service-value")); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveMCPGrant(ctx, [32]byte{1}, "grant"); err != nil {
		t.Fatal(err)
	}
	if got := store.Stamp(ctx); got != stamp {
		t.Fatalf("credential writes changed the stamp: %q to %q", stamp, got)
	}
}

func TestUserLegacyVaultFilesMoveIntoControlDatabase(t *testing.T) {
	t.Parallel()
	// Given age files that an older build wrote for all four kinds.
	ctx := t.Context()
	data := t.TempDir()
	dir := filepath.Join(data, "vault")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "identity.txt"), []byte(identity.String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Format(time.RFC3339Nano)
	key := [32]byte{7}
	files := map[string]string{
		"dex.age":         `{"WIDE":{"value":"wide-value","updatedAt":"` + at + `"}}`,
		"agent-bot.age":   `{"NARROW":{"value":"narrow-value","updatedAt":"` + at + `"}}`,
		"credentials.age": `{"plugin-source/s1":{"value":"source-value","updatedAt":"` + at + `"}}`,
		"mcp-" + hex.EncodeToString(key[:]) + ".age": `{"grant":{"value":"grant-value","updatedAt":"` + at + `"}}`,
	}
	for name, plain := range files {
		var buf bytes.Buffer
		w, err := age.Encrypt(&buf, identity.Recipient())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(plain)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// When the app starts twice.
	conn := openDB(t, data)
	store := vault.New(conn, data)
	for range 2 {
		if err := store.ImportLegacy(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// Then values, scopes, and times are in SQLite and the files moved away.
	snapshot, err := store.Load(ctx, "bot")
	if err != nil {
		t.Fatal(err)
	}
	all := snapshot.All()
	if len(all) != 2 || all[0].Name != "WIDE" || all[0].Scope != "dex" || all[1].Name != "NARROW" || all[1].Scope != "agent" || all[0].UpdatedAt.Format(time.RFC3339Nano) != at {
		t.Fatalf("imported metadata: %+v", all)
	}
	got, err := snapshot.Resolve(map[string]string{"A": "vault:WIDE", "B": "vault:NARROW"}, false)
	if err != nil || got["A"] != "wide-value" || got["B"] != "narrow-value" {
		t.Fatalf("imported values: %v %v", got, err)
	}
	if value, err := store.Credential(ctx, "plugin-source/s1"); err != nil || value != "source-value" {
		t.Fatalf("imported credential: %q %v", value, err)
	}
	if value, err := store.MCPGrant(ctx, key); err != nil || value != "grant-value" {
		t.Fatalf("imported grant: %q %v", value, err)
	}
	for name := range files {
		if moved, _ := filepath.Glob(filepath.Join(dir, "imported", "*", name)); len(moved) != 1 {
			t.Fatalf("file %s did not move into one imported directory: %v", name, moved)
		}
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("legacy file %s remains: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "identity.txt")); err != nil {
		t.Fatalf("identity moved: %v", err)
	}
}

func TestUserLegacyVaultWithoutIdentityFailsImport(t *testing.T) {
	t.Parallel()
	// Given an age file and no identity.
	ctx := t.Context()
	data := t.TempDir()
	dir := filepath.Join(data, "vault")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dex.age"), []byte("age-encryption.org/v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := vault.New(openDB(t, data), data)

	// When the import runs or a user writes a value, then neither creates a replacement key.
	if err := store.ImportLegacy(ctx); err == nil || !strings.Contains(err.Error(), "identity is missing") {
		t.Fatalf("import without identity: %v", err)
	}
	if err := store.Edit(ctx, "bot", "dex", "TOKEN", new("value")); err == nil {
		t.Fatal("a write created a replacement identity")
	}
	if _, err := os.Stat(filepath.Join(dir, "identity.txt")); !os.IsNotExist(err) {
		t.Fatalf("identity exists: %v", err)
	}
}

func TestUserPreparedCredentialsCommitWithCallerTransaction(t *testing.T) {
	t.Parallel()
	// Given prepared credential changes and a transaction that rolls back.
	ctx := t.Context()
	data := t.TempDir()
	conn := openDB(t, data)
	store := vault.New(conn, data)
	prepared, err := store.PrepareCredentials(ctx, map[string]*string{"SERVICE": new("service-value")})
	if err != nil {
		t.Fatal(err)
	}

	// When the caller rolls back, then no credential exists.
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := prepared.Apply(ctx, vaultQueries(tx)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if value, err := store.Credential(ctx, "SERVICE"); err != nil || value != "" {
		t.Fatalf("rolled back credential: %q %v", value, err)
	}

	// When the caller commits, then the credential exists.
	tx, err = conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := prepared.Apply(ctx, vaultQueries(tx)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if value, err := store.Credential(ctx, "SERVICE"); err != nil || value != "service-value" {
		t.Fatalf("committed credential: %q %v", value, err)
	}
}

func vaultQueries(tx *sql.Tx) *sqlc.Queries { return sqlc.New(tx) }

// legacySetup writes an identity and age files with the given plain JSON into <data>/vault.
func legacySetup(t *testing.T, data string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(data, "vault")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "identity.txt"), []byte(identity.String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, plain := range files {
		var buf bytes.Buffer
		w, err := age.Encrypt(&buf, identity.Recipient())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(plain)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestUserLegacyImportRecoversAfterCrashBeforeFileMove(t *testing.T) {
	t.Parallel()
	// Given committed rows and legacy files that are still in vault/.
	ctx := t.Context()
	data := t.TempDir()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Format(time.RFC3339Nano)
	dir := legacySetup(t, data, map[string]string{"dex.age": `{"WIDE":{"value":"old-value","updatedAt":"` + at + `"}}`})
	store := vault.New(openDB(t, data), data)
	if err := store.ImportLegacy(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Edit(ctx, "bot", "dex", "WIDE", new("new-value")); err != nil {
		t.Fatal(err)
	}
	moved, _ := filepath.Glob(filepath.Join(dir, "imported", "*", "dex.age"))
	if len(moved) != 1 {
		t.Fatalf("first import files: %v", moved)
	}
	if err := os.Rename(moved[0], filepath.Join(dir, "dex.age")); err != nil {
		t.Fatal(err)
	}

	// When the import runs again.
	if err := store.ImportLegacy(ctx); err != nil {
		t.Fatalf("second import: %v", err)
	}

	// Then the existing row wins and the file moves again without overwriting the first copy.
	snapshot, err := store.Load(ctx, "bot")
	if err != nil {
		t.Fatal(err)
	}
	got, err := snapshot.Resolve(map[string]string{"A": "vault:WIDE"}, false)
	if err != nil || got["A"] != "new-value" {
		t.Fatalf("value after second import: %v %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "dex.age")); !os.IsNotExist(err) {
		t.Fatalf("legacy file remains: %v", err)
	}
}

func TestUserLegacyImportLeavesUnknownAgeFileInPlace(t *testing.T) {
	t.Parallel()
	// Given a known file and an unknown .age file.
	ctx := t.Context()
	data := t.TempDir()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Format(time.RFC3339Nano)
	dir := legacySetup(t, data, map[string]string{
		"dex.age":    `{"WIDE":{"value":"wide-value","updatedAt":"` + at + `"}}`,
		"backup.age": `{"X":{"value":"x","updatedAt":"` + at + `"}}`,
		"agent-.age": `{"X":{"value":"x","updatedAt":"` + at + `"}}`,
	})

	// When the startup import runs.
	store := vault.New(openDB(t, data), data)
	if err := store.ImportLegacy(ctx); err != nil {
		t.Fatalf("import: %v", err)
	}

	// Then only the known file moves.
	for _, name := range []string{"backup.age", "agent-.age"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("unknown file %s moved: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "dex.age")); !os.IsNotExist(err) {
		t.Fatalf("known file remains: %v", err)
	}
}

func TestUserVaultWriteWithoutIdentityShowsRestoreHint(t *testing.T) {
	t.Parallel()
	// Given a database with rows and no identity.txt.
	ctx := t.Context()
	data := t.TempDir()
	conn := openDB(t, data)
	if err := vault.New(conn, data).Edit(ctx, "bot", "dex", "TOKEN", new("value")); err != nil {
		t.Fatal(err)
	}
	identity := filepath.Join(data, "vault", "identity.txt")
	if err := os.Remove(identity); err != nil {
		t.Fatal(err)
	}

	// When a new Store writes a value.
	err := vault.New(conn, data).Edit(ctx, "bot", "dex", "OTHER", new("value"))

	// Then the error tells the user to restore the identity, and no new identity exists.
	if err == nil || !strings.Contains(err.Error(), "restore "+identity) {
		t.Fatalf("write error: %v", err)
	}
	if _, err := os.Stat(identity); !os.IsNotExist(err) {
		t.Fatalf("identity exists: %v", err)
	}
}

func TestUserLegacyImportCreatesPrivateDirectoryPerImport(t *testing.T) {
	t.Parallel()
	// Given a legacy file.
	data := t.TempDir()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Format(time.RFC3339Nano)
	dir := legacySetup(t, data, map[string]string{"dex.age": `{"WIDE":{"value":"v","updatedAt":"` + at + `"}}`})

	// When it is imported.
	if err := vault.New(openDB(t, data), data).ImportLegacy(t.Context()); err != nil {
		t.Fatal(err)
	}

	// Then the per-import directory has mode 0700 and the file keeps mode 0600.
	dirs, _ := filepath.Glob(filepath.Join(dir, "imported", "*"))
	if len(dirs) != 1 {
		t.Fatalf("imported directories: %v", dirs)
	}
	if info, err := os.Stat(dirs[0]); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("imported directory: %v %v", info, err)
	}
	if info, err := os.Stat(filepath.Join(dirs[0], "dex.age")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("imported file: %v %v", info, err)
	}
}
