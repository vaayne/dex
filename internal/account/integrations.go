package account

import (
	"context"
	"errors"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/vault"
)

// WithIntegrations selects a runtime from the caller's active Bot workspace.
// Filesystem mutations and runtime reloads hold the same writer as grant changes.
func (c *Chat) WithIntegrations(ctx context.Context, botID string, write bool, run func(*engine.Bots, string) error) error {
	c.integrationMu.Lock()
	defer c.integrationMu.Unlock()
	q := c.q
	if write {
		tx, err := c.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		q = q.WithTx(tx)
		if err := q.LockTaskWriter(ctx); err != nil {
			return err
		}
	}
	runtime, err := c.integrationRuntime(ctx, q, botID)
	if err != nil {
		return err
	}
	if err := c.bots.CheckAccountSkillDirs(runtime); err != nil {
		return ErrDenied
	}
	return run(c.bots, runtime)
}

func (c *Chat) integrationRuntime(ctx context.Context, q *sqlc.Queries, botID string) (string, error) {
	if botID == "" {
		return "", nil
	}
	return q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: c.user, BotID: botID})
}

func (c *Chat) ListIntegrationVault(ctx context.Context, botID string, store *vault.Store) ([]vault.Metadata, error) {
	runtime, err := c.integrationRuntime(ctx, c.q, botID)
	if err != nil {
		return nil, err
	}
	list, err := store.ListWorkspace(ctx, runtime)
	if err != nil {
		return nil, err
	}
	if _, err := accountAdminEpoch(ctx, c.q, c.user); err == nil {
		dexList, err := store.ListDex(ctx)
		if err != nil {
			return nil, err
		}
		list = append(dexList, list...)
	}
	return list, nil
}

func (c *Chat) EditIntegrationVault(ctx context.Context, botID, scope, name string, value *string, store *vault.Store) error {
	if scope == "dex" {
		if _, err := accountAdminEpoch(ctx, c.q, c.user); err != nil {
			return err
		}
		runtime, err := c.integrationRuntime(ctx, c.q, botID)
		if err != nil {
			return err
		}
		if err := store.Edit(ctx, botID, scope, name, value); err != nil {
			if errors.Is(err, vault.ErrInvalid) {
				return errors.Join(engine.ErrInvalidInput, err)
			}
			return err
		}
		c.bots.MarkStale(runtime, "dex Vault write")
		return nil
	}
	if scope != "agent" {
		return ErrDenied
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := c.q.WithTx(tx)
	if err := q.LockTaskWriter(ctx); err != nil {
		return err
	}
	runtime, err := c.integrationRuntime(ctx, q, botID)
	if err != nil {
		return err
	}
	if err := store.EditWorkspace(ctx, q, runtime, name, value); err != nil {
		if errors.Is(err, vault.ErrInvalid) {
			return errors.Join(engine.ErrInvalidInput, err)
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	c.bots.MarkStale(runtime, "workspace Vault write")
	return nil
}
