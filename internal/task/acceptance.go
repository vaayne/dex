package task

import (
	"context"
	"strings"

	"github.com/recally-io/dex/internal/db/sqlc"
)

// VerifyAcceptance records the Bot's stated result, not a deduction from command
// exit status or a report. The Bot owns verification; a Reviewer can check it.
func (l *Ledger) VerifyAcceptance(ctx context.Context, actor Actor, source string, t sqlc.Task, status, result string, now int64) (sqlc.Task, error) {
	action, valid := transition(t, status)
	if !valid || action != ActionDeliver {
		return t, ErrInvalid
	}
	if err := authorize(ctx, l.q, actor, source, t, action); err != nil {
		return t, err
	}
	if t.Stopped != 0 {
		return t, ErrConflict
	}
	body, err := Content(result)
	if err != nil {
		return t, ErrInvalid
	}
	work, err := InspectWork(ctx, l.q, t, actor.sourceID)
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
	t, entry, err := l.append(ctx, actor, t, t.Status, t.Title, t.ReviewSeq, sqlc.InsertTaskEntryParams{
		Kind: KindNote, Tag: TagDecision, Content: body, CreatedAt: now,
	})
	if err != nil {
		return t, err
	}
	t, err = l.TransitionStatus(ctx, actor, source, t, status, now)
	if err != nil {
		return t, err
	}
	if err := l.clearProgress(ctx, t); err != nil {
		return t, err
	}
	if err := l.enqueueTaskNotice(ctx, t, entry.ID, "decision", body, now); err != nil {
		return t, err
	}
	return l.q.GetTask(ctx, t.ID)
}

// CloseForOwner closes an in_progress or in_review Task on a direct Owner-origin
// user turn from a non-delivery top-level Session, fencing any active delivery.
func (l *Ledger) CloseForOwner(ctx context.Context, actor Actor, source string, t sqlc.Task, result string, now int64) (sqlc.Task, error) {
	if err := authorize(ctx, l.q, actor, source, t, ActionClose); err != nil {
		return t, err
	}
	var body string
	if strings.TrimSpace(result) == "" && t.Status == StatusInReview && t.AcceptanceResult != "" {
		body = t.AcceptanceResult
	} else {
		var err error
		body, err = Content(result)
		if err != nil {
			return t, ErrInvalid
		}
	}
	if t.ResponsibleSessionID.Valid {
		var err error
		t, err = l.fenceDelivery(ctx, t, false, now)
		if err != nil {
			return t, err
		}
	}
	var err error
	t, err = l.q.SetTaskAcceptance(ctx, sqlc.SetTaskAcceptanceParams{ID: t.ID, Generation: t.Generation, At: now, Result: body})
	if err != nil {
		return t, err
	}
	t, _, err = l.append(ctx, actor, t, t.Status, t.Title, t.ReviewSeq, sqlc.InsertTaskEntryParams{
		Kind: KindNote, Tag: TagDecision, Content: body, CreatedAt: now,
	})
	if err != nil {
		return t, err
	}
	t, err = l.changeStatus(ctx, actor, t, StatusDone, now)
	if err != nil {
		return t, err
	}
	return l.q.GetTask(ctx, t.ID)
}

func (l *Ledger) clearProgress(ctx context.Context, t sqlc.Task) error {
	return l.q.SupersedeTaskProgress(ctx, "task-progress:"+t.ID)
}

func (l *Ledger) verifiedMilestone(ctx context.Context, t sqlc.Task, now int64) (sqlc.Task, error) {
	if err := l.clearProgress(ctx, t); err != nil {
		return t, err
	}
	return l.q.TouchTaskMilestone(ctx, sqlc.TouchTaskMilestoneParams{ID: t.ID, Generation: t.Generation,
		At: now, NextCheckAt: now + checkDelay.Milliseconds()})
}
