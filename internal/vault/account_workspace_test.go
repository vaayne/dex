package vault

import (
	"bytes"
	"path/filepath"
	"testing"

	"filippo.io/age"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserVaultWorkspaceEncryptsEachBotWithItsOwnKey(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	store, err := Open(ctx, conn, dir)
	if err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(conn)
	for _, id := range []string{"alice", "bob"} {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.EditWorkspace(ctx, q.WithTx(tx), id, "TOKEN", new("fixture-value-"+id)); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	for _, pair := range [][2]string{{"alice", "bob"}, {"bob", "alice"}} {
		own, other := workspaceOwner(pair[0]), workspaceOwner(pair[1])
		key, err := store.workspaceKey(ctx, q, own)
		if err != nil {
			t.Fatal(err)
		}
		row, err := q.VaultGetEntry(ctx, sqlc.VaultGetEntryParams{Kind: kindCredential, Owner: own, Name: "TOKEN"})
		if err != nil {
			t.Fatal(err)
		}
		plain, err := decryptWith(key, row.Ciphertext)
		if err != nil || plain != "fixture-value-"+pair[0] {
			t.Fatal("workspace cannot decrypt its own saved value")
		}
		foreign, err := q.VaultGetEntry(ctx, sqlc.VaultGetEntryParams{Kind: kindCredential, Owner: other, Name: "TOKEN"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := age.Decrypt(bytes.NewReader(foreign.Ciphertext), key); err == nil {
			t.Fatal("workspace key can decrypt another workspace")
		}
		list, err := store.ListWorkspace(ctx, pair[0])
		if err != nil || len(list) != 1 || list[0].Name != "TOKEN" {
			t.Fatal("Vault metadata must exclude the encrypted workspace key")
		}
	}
}
