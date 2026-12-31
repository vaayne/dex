package engine

import (
	"context"
	"fmt"

	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/internal/db/sqlc"
)

var engineLiveTaskStatuses = []durable.TaskStatus{
	durable.TaskPending,
	durable.TaskRunning,
	durable.TaskWaiting,
	durable.TaskSleeping,
	durable.TaskCompleting,
}

func scanPages[T any](scan func(durable.Cursor) (durable.Page[T, durable.Cursor], error)) ([]T, error) {
	var all []T
	var cursor durable.Cursor
	for {
		page, err := scan(cursor)
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.Next == nil {
			return all, nil
		}
		cursor = *page.Next
	}
}

func (a *Bots) ownerConversations(ctx context.Context, botID string) ([]durable.ConversationID, error) {
	if a.control == nil {
		return nil, fmt.Errorf("control storage is unavailable")
	}
	rows, err := a.control.QueryContext(ctx, "SELECT conversation_id FROM conversation_owners WHERE bot_id = ? ORDER BY conversation_id", botID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []durable.ConversationID
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, durable.ConversationID(id))
	}
	return ids, rows.Err()
}

// nativeBusy reports durable live work. A nil botID checks every Bot; an empty
// non-nil bot has no conversations and is idle.
func (a *Bots) nativeBusy(ctx context.Context, botID *string) (bool, error) {
	store := a.store
	if store == nil {
		return false, fmt.Errorf("execution storage is unavailable")
	}
	if botID != nil && a.config.RuntimeStorage != nil {
		return sqlc.New(a.control).RuntimeBusy(ctx, *botID)
	}
	var allowed map[durable.ConversationID]bool
	if botID != nil {
		ids, err := a.ownerConversations(ctx, *botID)
		if err != nil {
			return false, err
		}
		if len(ids) == 0 {
			return false, nil
		}
		allowed = make(map[durable.ConversationID]bool, len(ids))
		for _, id := range ids {
			allowed[id] = true
		}
	}
	for _, status := range engineLiveTaskStatuses {
		st := status
		tasks, err := scanPages(func(cursor durable.Cursor) (durable.Page[durable.RawTask, durable.Cursor], error) {
			return store.ScanTasks(ctx, durable.TaskQuery{Status: &st}, 128, cursor)
		})
		if err != nil {
			return false, err
		}
		for _, task := range tasks {
			if allowed == nil || allowed[task.ConversationID] {
				return true, nil
			}
		}
	}
	for _, status := range []durable.SubmissionStatus{durable.SubmissionQueued, durable.SubmissionPlaced} {
		st := status
		subs, err := scanPages(func(cursor durable.Cursor) (durable.Page[durable.SubmissionRecord, durable.Cursor], error) {
			return store.ScanSubmissions(ctx, durable.SubmissionQuery{Status: &st}, 128, cursor)
		})
		if err != nil {
			return false, err
		}
		for _, sub := range subs {
			if allowed == nil || allowed[sub.ConversationID] {
				return true, nil
			}
		}
	}
	return false, nil
}
