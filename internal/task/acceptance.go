package task

import (
	"context"
	"strconv"
	"strings"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// TransitionStatus authorizes and applies a status change in the current transaction.
func (l *Ledger) TransitionStatus(ctx context.Context, actor Actor, source string, t sqlc.Task, status, result string, now int64) (sqlc.Task, error) {
	return l.transitionStatus(ctx, actor, source, t, status, result, now, nil)
}

func (l *Ledger) transitionStatus(ctx context.Context, actor Actor, source string, t sqlc.Task, status, result string, now int64, review *Review) (sqlc.Task, error) {
	if !actor.canWriteTask(source) {
		return t, ErrForbidden
	}
	switch status {
	case StatusInReview:
		allowed, err := actor.canSubmitReview(ctx, l.q, t)
		if err != nil {
			return t, err
		}
		if !allowed {
			return t, ErrForbidden
		}
		return l.submitReview(ctx, actor, t, result, now, review)
	case StatusDone:
		if actor.kind != ActorOwner && (!actor.isMainInput() || !actor.isAssignee(t)) {
			return t, ErrForbidden
		}
		return l.closeTask(ctx, actor, t, result, now)
	case "":
		return t, nil
	case StatusCancelled:
		if t.Status == status {
			return t, nil
		}
		return l.cancelTask(ctx, actor, t, result, now)
	case StatusReady, StatusInProgress:
		if t.Status == status {
			return t, nil
		}
		if actor.kind == ActorOwner && t.Status == StatusInReview {
			return t, ErrInvalid
		}
		var err error
		if status == StatusReady || t.Status == StatusInReview || !IsOpenStatus(t.Status) {
			t, err = l.fenceDelivery(ctx, t, now)
			if err != nil {
				return t, err
			}
		}
		t, err = l.changeStatus(ctx, actor, t, status, now)
		if err == nil && status == StatusInProgress {
			return l.startDelivery(ctx, t, now)
		}
		return t, err
	default:
		return t, ErrInvalid
	}
}

func (l *Ledger) submitReview(ctx context.Context, actor Actor, t sqlc.Task, result string, now int64, review *Review) (sqlc.Task, error) {
	meta, err := l.reviewMeta(ctx, t, review, false)
	if err != nil {
		return t, err
	}
	body, err := Content(result)
	if err != nil {
		return t, ErrInvalid
	}
	work, err := InspectWork(ctx, l.q, t, actor.runInputs...)
	if err != nil {
		return t, err
	}
	if len(work.Blockers) > 0 || work.live() || work.Monitors > 0 {
		return t, ErrConflict
	}
	t, err = l.q.SetTaskAcceptance(ctx, sqlc.SetTaskAcceptanceParams{ID: t.ID, Generation: t.Generation, At: now, Result: body})
	if err != nil {
		return t, err
	}
	t, _, err = l.append(ctx, actor, t, t.Status, t.Title, sqlc.InsertTaskEntryParams{
		Kind: KindDecision, Content: body, CreatedAt: now, MetaJson: meta,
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
}

// closeTask preserves an in_review Task's acceptance result when no new result is given.
func (l *Ledger) closeTask(ctx context.Context, actor Actor, t sqlc.Task, result string, now int64) (sqlc.Task, error) {
	origStatus := t.Status
	if !IsOpenStatus(origStatus) {
		return t, ErrConflict
	}
	var body string
	var err error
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
	} else if err := l.q.SetTaskRunnerPendingWake(ctx, sqlc.SetTaskRunnerPendingWakeParams{TaskID: t.ID}); err != nil {
		return t, err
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

// cancelTask fences the active delivery.
func (l *Ledger) cancelTask(ctx context.Context, actor Actor, t sqlc.Task, result string, now int64) (sqlc.Task, error) {
	if !IsOpenStatus(t.Status) {
		return t, ErrConflict
	}
	var body string
	var err error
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
