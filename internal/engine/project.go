package engine

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/internal/db/sqlc"
)

// Business refs always use the current owner. Only resource lookups use this key.
func (a *Bots) executionKey(ctx context.Context, ref Ref) (string, error) {
	if ref.BotID != "coordinator" || a.config.RuntimeStorage == nil {
		return ref.BotID, nil
	}
	key, err := sqlc.New(a.config.ControlDB).ConversationRuntime(ctx, ref.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errOwnerConflict
	}
	return key, err
}

func (a *Bots) resourceOwner(ctx context.Context, id durable.ConversationID) (string, error) {
	owner, err := a.owner(ctx, id)
	if err != nil {
		return "", err
	}
	return a.executionKey(ctx, Ref{BotID: owner, ID: int64(id)})
}

func (a *Bots) bindCreated(ctx context.Context, id durable.ConversationID, botID string, session, parent int64) error {
	if botID != "coordinator" || a.config.RuntimeStorage == nil {
		return a.bindOwner(ctx, id, botID)
	}
	tx, err := a.control.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	if err := q.BindNewConversation(ctx, sqlc.BindNewConversationParams{ConversationID: int64(id), CreatedAt: time.Now().UnixMilli()}); err != nil {
		return err
	}
	var domain sqlc.NewConversationDomainRow
	if parent != 0 {
		fork, readErr := q.ForkConversationDomain(ctx, parent)
		if readErr != nil {
			return readErr
		}
		domain = sqlc.NewConversationDomainRow(fork)
	} else {
		domain, err = q.NewConversationDomain(ctx, session)
		if err != nil {
			return err
		}
	}
	if domain.StorageKey.Valid {
		if err := q.BindConversationProfile(ctx, sqlc.BindConversationProfileParams{ConversationID: int64(id), StorageKey: domain.StorageKey.String, ProjectID: domain.ProjectID.String}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// HoldIdle prevents a native open, reload or submission from racing a change
// of ownership. Releasing it keeps the live Runner and listeners attached.
func (a *Bots) HoldIdle(ctx context.Context, key string) (func(), error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.paused {
		return nil, ErrBusy
	}
	if a.busy[key] > 0 || a.opening[key] != nil {
		return nil, ErrBusy
	}
	_, cancel := context.WithCancel(ctx)
	slot := &botOpening{done: make(chan struct{}), cancel: cancel, resetting: true}
	a.opening[key] = slot
	a.trackLocked(key)
	return func() {
		a.finishOpening(key, slot)
		a.end(key)
	}, nil
}

// RefreshConverted runs under HoldIdle, including recovery from a crash
// between the owner commit and releasing queued input.
func (a *Bots) RefreshConverted(ctx context.Context, key string, ids []int64) error {
	a.releaseConversations(ids)
	a.evictDexOARConverted(ctx, key, ids)
	a.mu.Lock()
	res := a.resources[key]
	for _, id := range ids {
		ref := Ref{BotID: key, ID: id}
		delete(a.activity, ref)
		delete(a.usageCache, ref)
	}
	delete(a.resources, key)
	a.mu.Unlock()
	if res != nil {
		return res.closeExtras(ctx)
	}
	return nil
}

// Extension callbacks carry a profile ID. Validate it against the conversation,
// without accepting that ID as a public Session owner.
func (a *Bots) checkProfile(ctx context.Context, ref Ref) error {
	if a.config.RuntimeStorage == nil {
		return a.checkRef(ctx, ref)
	}
	if _, _, err := a.ensureShared(ctx); err != nil {
		return err
	}
	key, err := a.resourceOwner(ctx, durable.ConversationID(ref.ID))
	if err != nil {
		return err
	}
	physical, err := a.config.RuntimeStorage(ctx, key)
	if err != nil {
		return err
	}
	if physical != ref.BotID {
		return ErrNotFound
	}
	return nil
}
