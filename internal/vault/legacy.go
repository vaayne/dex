package vault

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"

	"github.com/recally-io/dex/internal/db/sqlc"
)

// legacyFiles lists the age files of the file-based vault that an older build wrote.
func (s *Store) legacyFiles() ([]string, error) {
	files, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, file := range files {
		if !file.IsDir() && strings.HasSuffix(file.Name(), ".age") {
			names = append(names, file.Name())
		}
	}
	return names, nil
}

// ImportLegacy moves the age files of the file-based vault into control.sqlite in one transaction,
// then moves the files to <data dir>/vault/imported/. It is safe to run again after a crash
// between the commit and the move, because existing rows win.
func (s *Store) ImportLegacy(ctx context.Context) error {
	names, err := s.legacyFiles()
	if err != nil || len(names) == 0 {
		return err
	}
	identity, err := s.loadIdentity(ctx, false)
	if err != nil {
		return fmt.Errorf("import legacy vault: %w", err)
	}
	type row struct {
		kind, owner, name string
		entry             entry
	}
	var rows []row
	for _, file := range names {
		entries, err := readLegacy(filepath.Join(s.dir, file), identity)
		if err != nil {
			return fmt.Errorf("import legacy vault %s: %w", file, err)
		}
		base := strings.TrimSuffix(file, ".age")
		switch {
		case base == "dex":
			for name, e := range entries {
				rows = append(rows, row{kindDex, "", name, e})
			}
		case base == "credentials":
			for name, e := range entries {
				rows = append(rows, row{kindCredential, "", name, e})
			}
		case strings.HasPrefix(base, "agent-"):
			for name, e := range entries {
				rows = append(rows, row{kindAgent, strings.TrimPrefix(base, "agent-"), name, e})
			}
		case strings.HasPrefix(base, "mcp-"):
			if e, ok := entries["grant"]; ok {
				rows = append(rows, row{kindMCP, "", strings.TrimPrefix(base, "mcp-"), e})
			}
		default:
			return fmt.Errorf("import legacy vault: unknown file %s", file)
		}
	}
	// Encrypt each value again: the legacy files were whole-file ciphertext.
	type sealed struct {
		row
		ciphertext []byte
	}
	seal := make([]sealed, len(rows))
	for i, r := range rows {
		ciphertext, err := s.encrypt(ctx, r.entry.Value)
		if err != nil {
			return err
		}
		seal[i] = sealed{r, ciphertext}
	}
	err = s.inTx(ctx, func(q *sqlc.Queries) error {
		for _, r := range seal {
			err := q.VaultImportEntry(ctx, sqlc.VaultImportEntryParams{Kind: r.kind, Owner: r.owner, Name: r.name, Ciphertext: r.ciphertext, UpdatedAt: r.entry.UpdatedAt.UnixMilli()})
			if err != nil {
				return err
			}
		}
		return q.VaultBumpRevision(ctx)
	})
	if err != nil {
		return fmt.Errorf("import legacy vault: %w", err)
	}
	imported := filepath.Join(s.dir, "imported")
	if err := os.MkdirAll(imported, 0o700); err != nil {
		return fmt.Errorf("import legacy vault: %w", err)
	}
	for _, file := range names {
		if err := os.Rename(filepath.Join(s.dir, file), filepath.Join(imported, file)); err != nil {
			return fmt.Errorf("import legacy vault: %w", err)
		}
	}
	return nil
}

func readLegacy(path string, identity *age.X25519Identity) (map[string]entry, error) {
	data, err := os.ReadFile(path) //nolint:gosec // The caller lists vault files.
	if err != nil {
		return nil, err
	}
	plain, err := age.Decrypt(bytes.NewReader(data), identity)
	if err != nil {
		return nil, fmt.Errorf("decrypt vault: %w", err)
	}
	entries := map[string]entry{}
	if err := json.UnmarshalRead(plain, &entries); err != nil {
		return nil, errors.New("invalid encrypted vault data")
	}
	for name, e := range entries {
		if e.UpdatedAt.IsZero() {
			e.UpdatedAt = time.Now().UTC()
			entries[name] = e
		}
	}
	return entries, nil
}
