package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/vaayne/dex/harness/durable"
)

var (
	errOwnerNotFound = errors.New("conversation has no trusted owner")
	errOwnerConflict = errors.New("conversation has conflicting owners")
)

const ownersDDL = `CREATE TABLE IF NOT EXISTS conversation_owners (
    conversation_id INTEGER PRIMARY KEY,
    bot_id TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT 0
) STRICT`

const ownersIndexDDL = `CREATE INDEX IF NOT EXISTS conversation_owners_by_bot ON conversation_owners(bot_id, conversation_id)`

func (a *Bots) ownerRow(ctx context.Context, id durable.ConversationID) (string, bool, error) {
	var botID string
	err := a.control.QueryRowContext(ctx, "SELECT bot_id FROM conversation_owners WHERE conversation_id = ?", int64(id)).Scan(&botID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return botID, true, nil
}

func (a *Bots) owner(ctx context.Context, id durable.ConversationID) (string, error) {
	if id <= 0 {
		return "", fmt.Errorf("%w: conversation ID", ErrInvalidInput)
	}
	for {
		a.ownersMu.RLock()
		epoch := a.ownerEpoch
		cached, ok := a.owners[id]
		a.ownersMu.RUnlock()
		if ok {
			return cached, nil
		}
		// A transfer can split a parent/child read across two ownership states.
		// Recheck the whole chain before reporting even a missing or conflicting owner.
		owner, err := a.resolveOwner(ctx, id, map[durable.ConversationID]bool{}, epoch)
		a.ownersMu.RLock()
		stable := epoch == a.ownerEpoch
		a.ownersMu.RUnlock()
		if stable {
			return owner, err
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
}

func (a *Bots) resolveOwner(ctx context.Context, id durable.ConversationID, seen map[durable.ConversationID]bool, epoch uint64) (string, error) {
	if seen[id] {
		return "", fmt.Errorf("%w: cycle at conversation %d", errOwnerConflict, id)
	}
	if len(seen) > 64 {
		return "", fmt.Errorf("%w: ownership chain too deep", errOwnerConflict)
	}
	if len(seen) != 0 {
		if cached, ok := a.cachedOwner(id); ok {
			return cached, nil
		}
	}
	owner, hasDirect, err := a.ownerRow(ctx, id)
	if err != nil {
		return "", err
	}
	if !hasDirect || owner == "" || !botIDPattern.MatchString(owner) {
		return "", fmt.Errorf("%w: conversation %d", errOwnerNotFound, id)
	}
	store := a.store
	if store == nil {
		return "", harnessDependencyUnavailable()
	}
	record, err := store.Conversation(ctx, id)
	if err != nil {
		return "", err
	}
	if record == nil {
		return "", fmt.Errorf("%w: owner references missing conversation %d", errOwnerConflict, id)
	}
	seen[id] = true
	defer delete(seen, id)
	check := func(edge string, other string, edgeID durable.ConversationID) error {
		if owner == "coordinator" && a.config.RuntimeStorage != nil {
			here, err := a.executionKey(ctx, Ref{BotID: owner, ID: int64(id)})
			if err != nil {
				return err
			}
			there, err := a.executionKey(ctx, Ref{BotID: other, ID: int64(edgeID)})
			if err != nil {
				return err
			}
			if here != there {
				return errOwnerConflict
			}
		}
		if other != owner {
			return fmt.Errorf("%w: %s of conversation %d", errOwnerConflict, edge, id)
		}
		return nil
	}
	if record.Parent != nil {
		parentOwner, err := a.resolveOwner(ctx, record.Parent.ConversationID, seen, epoch)
		if err != nil {
			if errors.Is(err, errOwnerNotFound) {
				return "", fmt.Errorf("%w: parent of conversation %d", errOwnerNotFound, id)
			}
			return "", err
		}
		if err := check("parent", parentOwner, record.Parent.ConversationID); err != nil {
			return "", err
		}
	}
	if record.Owner != nil {
		ownerOwner, err := a.resolveOwner(ctx, record.Owner.ConversationID, seen, epoch)
		if err != nil {
			return "", err
		}
		if err := check("owner", ownerOwner, record.Owner.ConversationID); err != nil {
			return "", err
		}
	}
	a.ownersMu.Lock()
	if a.owners == nil {
		a.owners = map[durable.ConversationID]string{}
	}
	if epoch == a.ownerEpoch {
		a.owners[id] = owner
	}
	a.ownersMu.Unlock()
	return owner, nil
}

func (a *Bots) cachedOwner(id durable.ConversationID) (string, bool) {
	a.ownersMu.RLock()
	owner, ok := a.owners[id]
	a.ownersMu.RUnlock()
	return owner, ok
}

func (a *Bots) bindOwner(ctx context.Context, id durable.ConversationID, botID string) error {
	if id <= 0 || !botIDPattern.MatchString(botID) {
		return fmt.Errorf("%w: conversation owner", ErrInvalidInput)
	}
	if owner, ok, err := a.ownerRow(ctx, id); err != nil {
		return err
	} else if ok {
		if owner != botID {
			return errOwnerConflict
		}
		a.rememberOwner(id, botID)
		return nil
	}
	_, err := a.control.ExecContext(ctx, "INSERT INTO conversation_owners(conversation_id, bot_id, created_at) VALUES (?, ?, ?)", int64(id), botID, time.Now().UnixMilli())
	if err != nil {
		// A concurrent binder may have inserted first. Accept only the same owner.
		if owner, ok, readErr := a.ownerRow(ctx, id); readErr == nil && ok {
			if owner == botID {
				a.rememberOwner(id, botID)
				return nil
			}
			return errOwnerConflict
		}
		return err
	}
	a.rememberOwner(id, botID)
	return nil
}

func (a *Bots) rememberOwner(id durable.ConversationID, botID string) {
	a.ownersMu.Lock()
	if a.owners == nil {
		a.owners = map[durable.ConversationID]string{}
	}
	a.owners[id] = botID
	a.ownersMu.Unlock()
}

// validateRef rejects malformed, closed, or foreign references without loading Bot resources.
func (a *Bots) validateRef(ctx context.Context, ref Ref) error {
	if !botIDPattern.MatchString(ref.BotID) {
		return fmt.Errorf("%w: bot ID", ErrInvalidInput)
	}
	if ref.ID <= 0 {
		return fmt.Errorf("%w: conversation ID", ErrInvalidInput)
	}
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed {
		return ErrClosed
	}
	return a.checkRef(ctx, ref)
}

func (a *Bots) checkRef(ctx context.Context, ref Ref) error {
	if !botIDPattern.MatchString(ref.BotID) {
		return fmt.Errorf("%w: bot ID", ErrInvalidInput)
	}
	if ref.ID <= 0 {
		return fmt.Errorf("%w: conversation ID", ErrInvalidInput)
	}
	if _, _, err := a.ensureShared(ctx); err != nil {
		return err
	}
	owner, err := a.owner(ctx, durable.ConversationID(ref.ID))
	if err != nil {
		if errors.Is(err, errOwnerNotFound) {
			return ErrNotFound
		}
		if errors.Is(err, errOwnerConflict) {
			return fmt.Errorf("%w: conversation ownership", ErrInvalidInput)
		}
		return err
	}
	if owner != ref.BotID {
		return ErrNotFound
	}
	return nil
}

// ForgetConversations drops Dex ownership and Harness caches after a Bot delete transaction.
func (a *Bots) ForgetConversations(botID string, ids []int64) {
	if len(ids) == 0 {
		return
	}
	a.releaseConversations(ids)
	a.ownersMu.Lock()
	if botID != "" {
		rows, err := a.control.QueryContext(context.Background(), "SELECT conversation_id FROM conversation_owners WHERE bot_id = ?", botID)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var id int64
				if rows.Scan(&id) == nil {
					delete(a.owners, durable.ConversationID(id))
				}
			}
			_ = rows.Err()
		}
	}
	a.ownersMu.Unlock()
}

func (a *Bots) releaseConversations(ids []int64) {
	if a.harnessOpen() {
		convs := make([]durable.ConversationID, 0, len(ids))
		for _, id := range ids {
			convs = append(convs, durable.ConversationID(id))
		}
		a.sharedHarness.ReleaseConversations(convs)
	}
	a.ownersMu.Lock()
	a.ownerEpoch++
	for _, id := range ids {
		delete(a.owners, durable.ConversationID(id))
	}
	a.ownersMu.Unlock()
}
