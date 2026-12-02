package vault

import (
	"bytes"
	"context"
	"encoding/hex"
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

// legacyFiles lists the age files of the file-based vault that an older build wrote. Other files are ignored.
func (s *Store) legacyFiles() ([]string, error) {
	files, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var known []string
	for _, file := range files {
		if _, _, ok := classifyLegacy(file.Name()); ok && !file.IsDir() {
			known = append(known, file.Name())
		}
	}
	return known, nil
}

// classifyLegacy maps a legacy file name to its entry kind and owner.
func classifyLegacy(file string) (kind, owner string, ok bool) {
	base, ok := strings.CutSuffix(file, ".age")
	if !ok {
		return "", "", false
	}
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

// ImportLegacy copies the age files of the file-based vault into control.sqlite. It runs once, in
// one transaction, and only while the vault revision is 0. The same transaction bumps the revision,
// so a crash rolls back and retries, and a secret that a user deletes later never returns.
// Files stay in place. They decrypt with the live identity, so users delete them after the upgrade.
func (s *Store) ImportLegacy(ctx context.Context) error {
	return s.inTx(ctx, func(q *sqlc.Queries) error {
		rev, err := q.VaultRevision(ctx)
		if err != nil {
			return err
		}
		if rev != 0 {
			return nil
		}
		names, err := s.legacyFiles()
		if err != nil {
			return fmt.Errorf("import legacy vault: %w", err)
		}
		for _, file := range names {
			if s.identity == nil {
				return fmt.Errorf("import legacy vault %s: %w", file, s.errIdentityMissing())
			}
			entries, err := readLegacy(filepath.Join(s.dir, file), s.identity)
			if err != nil {
				return fmt.Errorf("import legacy vault %s: %w; restore the identity.txt that matches this file", file, err)
			}
			kind, owner, _ := classifyLegacy(file)
			for name, e := range entries {
				if kind == kindMCP {
					// The file name carries the key. The value sits under "grant".
					if name != "grant" {
						continue
					}
					name = strings.TrimSuffix(strings.TrimPrefix(file, "mcp-"), ".age")
				}
				// Encrypt each value again: the legacy files were whole-file ciphertext.
				ciphertext, err := s.encrypt(e.Value)
				if err != nil {
					return err
				}
				err = q.VaultImportEntry(ctx, sqlc.VaultImportEntryParams{Kind: kind, Owner: owner, Name: name, Ciphertext: ciphertext, UpdatedAt: e.UpdatedAt.UnixMilli()})
				if err != nil {
					return err
				}
			}
		}
		return q.VaultBumpRevision(ctx)
	})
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
