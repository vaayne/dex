package vault

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"filippo.io/age"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// Workspace rows use a control-only scope disjoint from legacy and plugin credentials.
func workspaceOwner(runtime string) string { return "account-workspace:" + runtime }

const workspaceIdentityName = "key/v1"

func (s *Store) workspaceKey(ctx context.Context, q *sqlc.Queries, owner string) (*age.HybridIdentity, error) {
	row, err := q.VaultGetEntry(ctx, sqlc.VaultGetEntryParams{Kind: kindCredential, Owner: owner, Name: workspaceIdentityName})
	if err != nil {
		return nil, err
	}
	value, err := s.decrypt(row.Ciphertext)
	if err != nil {
		return nil, err
	}
	identity, err := age.ParseHybridIdentity(value)
	if err != nil {
		return nil, errors.New("invalid workspace Vault identity")
	}
	return identity, nil
}

// EditWorkspace writes a Bot workspace entry through the caller's authorized transaction.
func (s *Store) EditWorkspace(ctx context.Context, q *sqlc.Queries, runtime, name string, value *string) error {
	if !namePattern.MatchString(name) || (value != nil && strings.ContainsRune(*value, 0)) {
		return ErrInvalid
	}
	owner := workspaceOwner(runtime)
	if value == nil {
		rows, err := q.VaultDeleteEntry(ctx, sqlc.VaultDeleteEntryParams{Kind: kindCredential, Owner: owner, Name: name})
		if err == nil && rows == 0 {
			return sql.ErrNoRows
		}
		return err
	}
	identity, err := s.workspaceKey(ctx, q, owner)
	if errors.Is(err, sql.ErrNoRows) {
		identity, err = age.GenerateHybridIdentity()
		if err != nil {
			return err
		}
		wrapped, err := s.encrypt(identity.String())
		if err != nil {
			return err
		}
		if err := q.VaultUpsertEntry(ctx, sqlc.VaultUpsertEntryParams{
			Kind: kindCredential, Owner: owner, Name: workspaceIdentityName, Ciphertext: wrapped, UpdatedAt: time.Now().UnixMilli(),
		}); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	ciphertext, err := encryptFor(identity.Recipient(), *value)
	if err != nil {
		return err
	}
	return q.VaultUpsertEntry(ctx, sqlc.VaultUpsertEntryParams{
		Kind: kindCredential, Owner: owner, Name: name, Ciphertext: ciphertext, UpdatedAt: time.Now().UnixMilli(),
	})
}

func (s *Store) ListDex(ctx context.Context) ([]Metadata, error) {
	rows, err := s.q.VaultListEntries(ctx, sqlc.VaultListEntriesParams{Kind: kindDex, Owner: ""})
	if err != nil {
		return nil, err
	}
	out := make([]Metadata, 0, len(rows))
	for _, row := range rows {
		out = append(out, Metadata{Name: row.Name, Scope: kindDex, UpdatedAt: time.UnixMilli(row.UpdatedAt).UTC()})
	}
	return out, nil
}

func (s *Store) ListWorkspace(ctx context.Context, runtime string) ([]Metadata, error) {
	rows, err := s.q.VaultListEntries(ctx, sqlc.VaultListEntriesParams{Kind: kindCredential, Owner: workspaceOwner(runtime)})
	if err != nil {
		return nil, err
	}
	out := make([]Metadata, 0, len(rows))
	for _, row := range rows {
		if row.Name != workspaceIdentityName {
			out = append(out, Metadata{Name: row.Name, Scope: kindAgent, UpdatedAt: time.UnixMilli(row.UpdatedAt).UTC()})
		}
	}
	return out, nil
}

// LoadWorkspaceWithDex loads dex-level secrets overlaid with the workspace's own secrets.
func (s *Store) LoadWorkspaceWithDex(ctx context.Context, runtime string) (Snapshot, error) {
	wide, err := s.read(ctx, s.q, kindDex, "")
	if err != nil {
		return Snapshot{}, err
	}
	owner := workspaceOwner(runtime)
	rows, err := s.q.VaultListEntries(ctx, sqlc.VaultListEntriesParams{Kind: kindCredential, Owner: owner})
	if err != nil {
		return Snapshot{}, err
	}
	values := make(map[string]entry)
	if len(rows) > 0 {
		identity, err := s.workspaceKey(ctx, s.q, owner)
		if err != nil {
			return Snapshot{}, err
		}
		for _, row := range rows {
			if row.Name == workspaceIdentityName {
				continue
			}
			value, err := decryptWith(identity, row.Ciphertext)
			if err != nil {
				return Snapshot{}, err
			}
			values[row.Name] = entry{Value: value, UpdatedAt: time.UnixMilli(row.UpdatedAt).UTC()}
		}
	}
	return snapshot(wide, values), nil
}

// LoadWorkspace loads only the secrets of one authorized execution workspace.
func (s *Store) LoadWorkspace(ctx context.Context, runtime string) (Snapshot, error) {
	owner := workspaceOwner(runtime)
	rows, err := s.q.VaultListEntries(ctx, sqlc.VaultListEntriesParams{Kind: kindCredential, Owner: owner})
	if err != nil || len(rows) == 0 {
		return Snapshot{}, err
	}
	identity, err := s.workspaceKey(ctx, s.q, owner)
	if err != nil {
		return Snapshot{}, err
	}
	values := make(map[string]entry)
	for _, row := range rows {
		if row.Name == workspaceIdentityName {
			continue
		}
		value, err := decryptWith(identity, row.Ciphertext)
		if err != nil {
			return Snapshot{}, err
		}
		values[row.Name] = entry{Value: value, UpdatedAt: time.UnixMilli(row.UpdatedAt).UTC()}
	}
	return snapshot(map[string]entry{}, values), nil
}

// ExactWorkspace resolves a reference only in the selected workspace.
func (s *Store) ExactWorkspace(ctx context.Context, runtime, name string) (string, error) {
	if !namePattern.MatchString(name) {
		return "", ErrInvalid
	}
	owner := workspaceOwner(runtime)
	row, err := s.q.VaultGetEntry(ctx, sqlc.VaultGetEntryParams{Kind: kindCredential, Owner: owner, Name: name})
	if errors.Is(err, sql.ErrNoRows) {
		return "", &MissingError{Name: name}
	}
	if err != nil {
		return "", err
	}
	identity, err := s.workspaceKey(ctx, s.q, owner)
	if err != nil {
		return "", err
	}
	return decryptWith(identity, row.Ciphertext)
}
