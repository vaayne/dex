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
	"github.com/recally-io/dex/internal/vault/vaulttest"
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

// putCredential writes one credential in its own committed transaction.
func putCredential(t *testing.T, conn *sql.DB, store *vault.Store, name, value string) {
	t.Helper()
	tx, err := conn.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PutCredential(t.Context(), sqlc.New(tx), name, value); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestUserCannotOpenCopiedVaultWithoutIdentity(t *testing.T) {
	t.Parallel()
	// Given a vault with one value and the files of its data directory.
	ctx := t.Context()
	data := t.TempDir()
	conn := openDB(t, data)
	store := vaulttest.Open(t, conn, data)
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
	if _, err := conn.ExecContext(ctx, "VACUUM INTO ?", filepath.Join(copyDir, "control.sqlite")); err != nil {
		t.Fatal(err)
	}
	copied := vaulttest.Open(t, openDB(t, copyDir), copyDir)

	// Then the copy cannot decrypt or replace the key.
	if _, err := copied.Load(ctx, "bot"); err == nil || !strings.Contains(err.Error(), "identity is missing") {
		t.Fatalf("vault without identity: %v", err)
	}
	if err := copied.Edit(ctx, "bot", "agent", "NEW", new("new-test-credential")); err == nil {
		t.Fatal("an edit replaced the missing identity")
	}
	if _, err := os.Stat(filepath.Join(copyDir, "vault", "identity.txt")); !os.IsNotExist(err) {
		t.Fatalf("identity exists: %v", err)
	}
	snapshot, err := store.Load(ctx, "bot")
	if err != nil {
		t.Fatal(err)
	}
	got, err := snapshot.Resolve(map[string]string{"TOKEN": "vault:TOKEN"}, false)
	if err != nil || got["TOKEN"] != secret {
		t.Fatalf("original vault did not decrypt: %v", err)
	}
}

func TestUserCredentialsStayOutsideToolVault(t *testing.T) {
	t.Parallel()
	// Given a tool secret and a control credential.
	ctx := t.Context()
	data := t.TempDir()
	conn := openDB(t, data)
	store := vaulttest.Open(t, conn, data)
	if err := store.Edit(ctx, "bot", "dex", "TOOL_TOKEN", new("tool-value")); err != nil {
		t.Fatal(err)
	}
	putCredential(t, conn, store, "SERVICE_TOKEN", "service-value")

	// When the control service reads its credential.
	value, err := store.Credential(ctx, "SERVICE_TOKEN")
	if err != nil || value != "service-value" {
		t.Fatalf("control credential did not decrypt: %q %v", value, err)
	}
	snapshot, err := store.Load(ctx, "bot")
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
	store := vaulttest.New(t, data)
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
	conn := openDB(t, data)
	store := vaulttest.Open(t, conn, data)
	stamp := store.Stamp(ctx)
	changed := func(action string) {
		t.Helper()
		if next := store.Stamp(ctx); next == stamp {
			t.Fatalf("%s did not change the stamp", action)
		}
		stamp = store.Stamp(ctx)
	}

	if _, err := sqlc.New(conn).CreateBot(ctx, sqlc.CreateBotParams{ID: "bot", Name: "Bot", ThinkingLevel: "off"}); err != nil {
		t.Fatal(err)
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
	putCredential(t, conn, store, "SERVICE", "service-value")
	if err := store.SaveMCPGrant(ctx, [32]byte{1}, "grant"); err != nil {
		t.Fatal(err)
	}
	if got := store.Stamp(ctx); got != stamp {
		t.Fatalf("credential writes changed the stamp: %q to %q", stamp, got)
	}
}

func TestUserStampKeepsStableValueWhenDatabaseFails(t *testing.T) {
	t.Parallel()
	// Given a vault whose database is closed.
	data := t.TempDir()
	conn := openDB(t, data)
	store := vaulttest.Open(t, conn, data)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	// When the stamp is read twice, then both reads return the same error value.
	if a, b := store.Stamp(t.Context()), store.Stamp(t.Context()); a != "vault-error" || a != b {
		t.Fatalf("stamps: %q %q", a, b)
	}
}

func TestUserCredentialsCommitWithCallerTransaction(t *testing.T) {
	t.Parallel()
	// Given a vault and a transaction that writes a credential.
	ctx := t.Context()
	data := t.TempDir()
	conn := openDB(t, data)
	store := vaulttest.Open(t, conn, data)
	write := func(finish func(*sql.Tx) error) {
		t.Helper()
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.PutCredential(ctx, sqlc.New(tx), "SERVICE", "service-value"); err != nil {
			t.Fatal(err)
		}
		if err := finish(tx); err != nil {
			t.Fatal(err)
		}
	}

	// When the caller rolls back, then no credential exists.
	write((*sql.Tx).Rollback)
	if value, err := store.Credential(ctx, "SERVICE"); err != nil || value != "" {
		t.Fatalf("rolled back credential: %q %v", value, err)
	}

	// When the caller commits, then the credential exists.
	write((*sql.Tx).Commit)
	if value, err := store.Credential(ctx, "SERVICE"); err != nil || value != "service-value" {
		t.Fatalf("committed credential: %q %v", value, err)
	}
}

// legacySetup writes an identity and age files with the given plain JSON into <data>/vault.
func legacySetup(t *testing.T, data string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(data, "vault")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	identity, err := age.GenerateX25519Identity() //nolint:staticcheck // SA1019: The test writes the X25519 format that the vault uses.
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

func TestUserLegacyVaultFilesImportIntoControlDatabase(t *testing.T) {
	t.Parallel()
	// Given age files that an older build wrote for all four kinds, and a file that Dex ignores.
	ctx := t.Context()
	data := t.TempDir()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Format(time.RFC3339Nano)
	key := [32]byte{7}
	files := map[string]string{
		"dex.age":         `{"WIDE":{"value":"wide-value","updatedAt":"` + at + `"}}`,
		"agent-bot.age":   `{"NARROW":{"value":"narrow-value","updatedAt":"` + at + `"}}`,
		"credentials.age": `{"plugin-source/s1":{"value":"source-value","updatedAt":"` + at + `"}}`,
		"mcp-" + hex.EncodeToString(key[:]) + ".age": `{"grant":{"value":"grant-value","updatedAt":"` + at + `"}}`,
	}
	dir := legacySetup(t, data, files)
	if err := os.WriteFile(filepath.Join(dir, "backup.age"), []byte("not age data"), 0o600); err != nil {
		t.Fatal(err)
	}

	// When Dex starts twice.
	conn := openDB(t, data)
	for range 2 {
		store := vaulttest.Open(t, conn, data)
		if err := store.ImportLegacy(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// Then values, scopes, and times are in SQLite and every file stays in place.
	store := vaulttest.Open(t, conn, data)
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
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("legacy file %s: %v", name, err)
		}
	}
}

func TestUserDeletedSecretIsNotImportedAgain(t *testing.T) {
	t.Parallel()
	// Given an imported legacy secret that the user then deletes.
	ctx := t.Context()
	data := t.TempDir()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Format(time.RFC3339Nano)
	legacySetup(t, data, map[string]string{"dex.age": `{"WIDE":{"value":"old-value","updatedAt":"` + at + `"}}`})
	conn := openDB(t, data)
	store := vaulttest.Open(t, conn, data)
	if err := store.ImportLegacy(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Edit(ctx, "bot", "dex", "WIDE", nil); err != nil {
		t.Fatal(err)
	}

	// When Dex opens and imports again.
	store = vaulttest.Open(t, conn, data)
	if err := store.ImportLegacy(ctx); err != nil {
		t.Fatal(err)
	}

	// Then the deleted secret does not return.
	snapshot, err := store.Load(ctx, "bot")
	if err != nil || len(snapshot.All()) != 0 {
		t.Fatalf("secrets after second import: %+v %v", snapshot.All(), err)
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
	store := vaulttest.New(t, data)

	// When the import runs or a user writes a value, then neither creates a replacement key.
	err := store.ImportLegacy(ctx)
	if err == nil || !strings.Contains(err.Error(), "dex.age") || !strings.Contains(err.Error(), "restore "+filepath.Join(dir, "identity.txt")) {
		t.Fatalf("import without identity: %v", err)
	}
	if err := store.Edit(ctx, "bot", "dex", "TOKEN", new("value")); err == nil {
		t.Fatal("a write created a replacement identity")
	}
	if _, err := os.Stat(filepath.Join(dir, "identity.txt")); !os.IsNotExist(err) {
		t.Fatalf("identity exists: %v", err)
	}
}

func TestUserVaultWriteWithoutIdentityShowsRestoreHint(t *testing.T) {
	t.Parallel()
	// Given a database with rows and no identity.txt.
	ctx := t.Context()
	data := t.TempDir()
	conn := openDB(t, data)
	if err := vaulttest.Open(t, conn, data).Edit(ctx, "bot", "dex", "TOKEN", new("value")); err != nil {
		t.Fatal(err)
	}
	identity := filepath.Join(data, "vault", "identity.txt")
	if err := os.Remove(identity); err != nil {
		t.Fatal(err)
	}

	// When a new Store writes a value.
	err := vaulttest.Open(t, conn, data).Edit(ctx, "bot", "dex", "OTHER", new("value"))

	// Then the error tells the user to restore the identity, and no new identity exists.
	if err == nil || !strings.Contains(err.Error(), "restore "+identity) {
		t.Fatalf("write error: %v", err)
	}
	if _, err := os.Stat(identity); !os.IsNotExist(err) {
		t.Fatalf("identity exists: %v", err)
	}
}
