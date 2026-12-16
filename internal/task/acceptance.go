package task

import (
	"context"
	"strconv"
	"strings"

	"github.com/recally-io/dex/internal/db/sqlc"
)

// Submit applies a Task Session's closeout decision: submit for review
// (in_review with verified evidence) or cancel its own delivery.
// Setting done or ready is forbidden for a Task Session.
func (l *Ledger) Submit(ctx context.Context, actor Actor, source string, t sqlc.Task, status, result string, now int64) (sqlc.Task, error) {
	role, err := CanAct(ctx, l.q, actor, source, t)
	if err != nil {
		return t, err
	}
	if role != RoleDelivery {
		return t, ErrForbidden
	}
	switch status {
	case StatusInReview:
		body, err := Content(result)
		if err != nil {
			return t, ErrInvalid
		}
		work, err := InspectWork(ctx, l.q, t, actor.runInputs...)
		if err != nil {
			return t, err
		}
		if len(work.Blockers) > 0 || work.live() {
			return t, ErrConflict
		}
		t, err = l.q.SetTaskAcceptance(ctx, sqlc.SetTaskAcceptanceParams{ID: t.ID, Generation: t.Generation, At: now, Result: body})
		if err != nil {
			return t, err
		}
		t, _, err = l.append(ctx, actor, t, t.Status, t.Title, sqlc.InsertTaskEntryParams{
			Kind: KindDecision, Content: body, CreatedAt: now,
		})
		if err != nil {
			return t, err
		}
		var statusEntry sqlc.TaskEntry
		t, statusEntry, err = l.changeStatusEntry(ctx, actor, t, StatusInReview, now)
		if err != nil {
			return t, err
		}
		if err := l.wakeMain(ctx, t, "review", strconv.FormatInt(statusEntry.ID, 10), mainWakeBody(t, "review", body), now); err != nil {
			return t, err
		}
		return l.q.GetTask(ctx, t.ID)
	case StatusCancelled:
		var body string
		if strings.TrimSpace(result) != "" {
			body, err = Content(result)
			if err != nil {
				return t, ErrInvalid
			}
		}
		t, err = l.fenceDelivery(ctx, t, now)
		if err != nil {
			return t, err
		}
		if body != "" {
			t, _, err = l.append(ctx, actor, t, t.Status, t.Title, sqlc.InsertTaskEntryParams{
				Kind: KindDecision, Content: body, CreatedAt: now,
			})
			if err != nil {
				return t, err
			}
		}
		t, err = l.changeStatus(ctx, actor, t, StatusCancelled, now)
		if err != nil {
			return t, err
		}
		return l.q.GetTask(ctx, t.ID)
	case StatusDone, StatusReady:
		return t, ErrForbidden
	default:
		return t, ErrInvalid
	}
}

// Close accepts or closes an open Task as a Manager (Owner HTTP or Main/top-level user turn).
// When closing an in_review Task without a new result, the prior AcceptanceResult is preserved.
func (l *Ledger) Close(ctx context.Context, actor Actor, source string, t sqlc.Task, result string, now int64) (sqlc.Task, error) {
	role, err := CanAct(ctx, l.q, actor, source, t)
	if err != nil {
		return t, err
	}
	if role != RoleManager {
		return t, ErrForbidden
	}
	origStatus := t.Status
	if !IsOpenStatus(origStatus) {
		return t, ErrConflict
	}
	var body string
	if strings.TrimSpace(result) != "" {
		body, err = Content(result)
		if err != nil {
			return t, ErrInvalid
		}
	}
	priorResult := t.AcceptanceResult
	if t.ResponsibleSessionID.Valid {
		t, err = l.fenceDelivery(ctx, t, now)
		if err != nil {
			return t, err
		}
	}
	accepted := body
	if accepted == "" && origStatus == StatusInReview {
		accepted = priorResult
	}
	if accepted != "" {
		t, err = l.q.SetTaskAcceptance(ctx, sqlc.SetTaskAcceptanceParams{ID: t.ID, Generation: t.Generation, At: now, Result: accepted})
		if err != nil {
			return t, err
		}
	}
	t, _, err = l.append(ctx, actor, t, StatusDone, t.Title, sqlc.InsertTaskEntryParams{
		Kind: KindStatus, MetaJson: statusMeta(StatusDone), Content: accepted, CreatedAt: now,
	})
	if err != nil {
		return t, err
	}
	return l.q.GetTask(ctx, t.ID)
}

// Cancel cancels an open Task as a Manager, fencing any active delivery.
func (l *Ledger) Cancel(ctx context.Context, actor Actor, source string, t sqlc.Task, result string, now int64) (sqlc.Task, error) {
	role, err := CanAct(ctx, l.q, actor, source, t)
	if err != nil {
		return t, err
	}
	if role != RoleManager {
		return t, ErrForbidden
	}
	if !IsOpenStatus(t.Status) {
		return t, ErrConflict
	}
	var body string
	if strings.TrimSpace(result) != "" {
		body, err = Content(result)
		if err != nil {
			return t, ErrInvalid
		}
	}
	t, err = l.fenceDelivery(ctx, t, now)
	if err != nil {
		return t, err
	}
	if body != "" {
		t, _, err = l.append(ctx, actor, t, t.Status, t.Title, sqlc.InsertTaskEntryParams{
			Kind: KindDecision, Content: body, CreatedAt: now,
		})
		if err != nil {
			return t, err
		}
	}
	return l.changeStatus(ctx, actor, t, StatusCancelled, now)
}

// Reopen reopens a closed Task to ready as a Manager.
func (l *Ledger) Reopen(ctx context.Context, actor Actor, source string, t sqlc.Task, now int64) (sqlc.Task, error) {
	role, err := CanAct(ctx, l.q, actor, source, t)
	if err != nil {
		return t, err
	}
	if role != RoleManager {
		return t, ErrForbidden
	}
	if IsOpenStatus(t.Status) {
		return t, ErrConflict
	}
	t, err = l.fenceDelivery(ctx, t, now)
	if err != nil {
		return t, err
	}
	return l.changeStatus(ctx, actor, t, StatusReady, now)
}
