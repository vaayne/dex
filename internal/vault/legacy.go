package vault

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"

	"github.com/recally-io/dex/internal/db/sqlc"
)

// legacyFiles lists the age files of the file-based vault that an older build wrote. It returns the
// known files and the other .age files, which an import leaves in place.
func (s *Store) legacyFiles() (known, unknown []string, err error) {
	files, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".age") {
			continue
		}
		if _, _, ok := classifyLegacy(file.Name()); ok {
			known = append(known, file.Name())
		} else {
			unknown = append(unknown, file.Name())
		}
	}
	return known, unknown, nil
}

// classifyLegacy maps a legacy file name to its entry kind and owner.
func classifyLegacy(file string) (kind, owner string, ok bool) {
	base := strings.TrimSuffix(file, ".age")
	switch {
	case base == "dex":
		return kindDex, "", true
	case base == "credentials":
		return kindCredential, "", true
	case strings.HasPrefix(base, "agent-") && len(base) > len("agent-"):
		return kindAgent, strings.TrimPrefix(base, "agent-"), true
	case strings.HasPrefix(base, "mcp-"):
		key := strings.TrimPrefix(base, "mcp-")
		if raw, err := hex.DecodeString(key); err == nil && len(raw) > 0 {
			return kindMCP, "", true
		}
	}
	return "", "", false
}

// ImportLegacy moves the age files of the file-based vault into control.sqlite in one transaction,
// then moves the files to <data dir>/vault/imported/<UTC timestamp>/. It is safe to run again after
// a crash between the commit and the move, because existing rows win. Other .age files stay in place.
func (s *Store) ImportLegacy(ctx context.Context) error {
	names, unknown, err := s.legacyFiles()
	if err != nil {
		return err
	}
	for _, file := range unknown {
		slog.Warn("vault import skips an unknown .age file and leaves it in place", "file", filepath.Join(s.dir, file))
	}
	if len(names) == 0 {
		return nil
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
			return fmt.Errorf("import legacy vault %s: %w; restore the identity.txt that matches this file", file, err)
		}
		kind, owner, _ := classifyLegacy(file)
		switch kind {
		case kindMCP:
			if e, ok := entries["grant"]; ok {
				rows = append(rows, row{kind, "", strings.TrimSuffix(strings.TrimPrefix(file, "mcp-"), ".age"), e})
			}
		default:
			for name, e := range entries {
				rows = append(rows, row{kind, owner, name, e})
			}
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
	// A new directory per import keeps an earlier import's files, even when two imports share a second.
	root := filepath.Join(s.dir, "imported")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return fmt.Errorf("import legacy vault: %w", err)
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	imported := filepath.Join(root, stamp)
	for n := 1; ; n++ {
		err := os.Mkdir(imported, 0o700)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("import legacy vault: %w", err)
		}
		imported = filepath.Join(root, fmt.Sprintf("%s-%d", stamp, n))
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
