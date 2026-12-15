package task

import (
	"context"
	"encoding/json/v2"
	"strings"

	"github.com/recally-io/dex/internal/db/sqlc"
)

// Submit applies a delivery Session's closeout decision (Rule B): submit for
// review, complete when no Reviewer is set, or cancel the delivery.
func (l *Ledger) Submit(ctx context.Context, actor Actor, source string, t sqlc.Task, status, result string, now int64) (sqlc.Task, error) {
	allowed, err := CanDeliver(ctx, l.q, actor, source, t)
	if err != nil {
		return t, err
	}
	if !allowed {
		return t, ErrForbidden
	}
	switch status {
	case StatusInReview, StatusDone:
		if status == StatusDone && t.ReviewerKind != "" {
			return t, ErrInvalid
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
		t, entry, err := l.append(ctx, actor, t, t.Status, t.Title, sqlc.InsertTaskEntryParams{
			Kind: KindNote, Tag: TagDecision, Content: body, CreatedAt: now,
		})
		if err != nil {
			return t, err
		}
		t, err = l.changeStatus(ctx, actor, t, status, now)
		if err != nil {
			return t, err
		}
		if err := l.enqueueTaskNotice(ctx, t, entry.ID, "decision", body, now); err != nil {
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
				Kind: KindNote, Tag: TagDecision, Content: body, CreatedAt: now,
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
	default:
		return t, ErrInvalid
	}
}

// Decide applies a management decision (Rule A): close, request_changes,
// cancel, or reopen.
func (l *Ledger) Decide(ctx context.Context, actor Actor, source string, t sqlc.Task, decision, note string, now int64) (sqlc.Task, error) {
	if !CanManage(actor, source, t) {
		return t, ErrForbidden
	}
	if actor.scoped {
		bound, err := actor.bound(ctx, l.q, t.ID)
		if err != nil {
			return t, err
		}
		if !bound {
			return t, ErrForbidden
		}
	}
	origStatus := t.Status
	switch decision {
	case DecisionClose:
		if !IsOpenStatus(origStatus) {
			return t, ErrConflict
		}
		trimmed := strings.TrimSpace(note)
		if trimmed != "" {
			var err error
			trimmed, err = Content(trimmed)
			if err != nil {
				return t, ErrInvalid
			}
		} else if actor.kind != ActorOwner && (origStatus != StatusInReview || t.AcceptanceResult == "") {
			return t, ErrInvalid
		}
		priorResult := t.AcceptanceResult
		if t.ResponsibleSessionID.Valid {
			var err error
			t, err = l.fenceDelivery(ctx, t, now)
			if err != nil {
				return t, err
			}
		}
		body := trimmed
		if body == "" || (actor.kind == ActorOwner && origStatus == StatusInReview && priorResult != "") {
			body = priorResult
		}
		var err error
		if body != "" {
			t, err = l.q.SetTaskAcceptance(ctx, sqlc.SetTaskAcceptanceParams{ID: t.ID, Generation: t.Generation, At: now, Result: body})
			if err != nil {
				return t, err
			}
		}
		if actor.kind == ActorOwner && origStatus == StatusInReview {
			meta, err := json.Marshal(struct {
				Decision string `json:"decision"`
				Status   string `json:"status"`
			}{ReviewApprove, StatusDone})
			if err != nil {
				return t, err
			}
			var entry sqlc.TaskEntry
			t, entry, err = l.append(ctx, actor, t, StatusDone, t.Title, sqlc.InsertTaskEntryParams{
				Kind: KindReview, Content: trimmed, MetaJson: string(meta), CreatedAt: now,
			})
			if err != nil {
				return t, err
			}
			if err := l.clearProgress(ctx, t); err != nil {
				return t, err
			}
			if err := l.notifyDependents(ctx, sqlc.Task{ParentTaskID: t.ParentTaskID, Status: origStatus}, t, now); err != nil {
				return t, err
			}
			if err := l.enqueueTaskNotice(ctx, t, entry.ID, "accepted", "Review approved. "+t.AcceptanceResult, now); err != nil {
				return t, err
			}
			return l.q.GetTask(ctx, t.ID)
		}
		if body != "" {
			t, _, err = l.append(ctx, actor, t, t.Status, t.Title, sqlc.InsertTaskEntryParams{
				Kind: KindNote, Tag: TagDecision, Content: body, CreatedAt: now,
			})
			if err != nil {
				return t, err
			}
		}
		t, err = l.changeStatus(ctx, actor, t, StatusDone, now)
		if err != nil {
			return t, err
		}
		return l.q.GetTask(ctx, t.ID)
	case DecisionRequestChanges:
		if origStatus != StatusInReview {
			return t, ErrConflict
		}
		feedback, err := Content(note)
		if err != nil {
			return t, ErrInvalid
		}
		meta, err := json.Marshal(struct {
			Decision string `json:"decision"`
			Status   string `json:"status"`
		}{ReviewRequestChanges, StatusInProgress})
		if err != nil {
			return t, err
		}
		t, err = l.fenceDelivery(ctx, t, now)
		if err != nil {
			return t, err
		}
		t, _, err = l.append(ctx, actor, t, StatusInProgress, t.Title, sqlc.InsertTaskEntryParams{
			Kind: KindReview, Content: feedback, MetaJson: string(meta), CreatedAt: now,
		})
		if err != nil {
			return t, err
		}
		return l.startDelivery(ctx, t, now)
	case DecisionCancel:
		if !IsOpenStatus(origStatus) {
			return t, ErrConflict
		}
		t, err := l.fenceDelivery(ctx, t, now)
		if err != nil {
			return t, err
		}
		return l.changeStatus(ctx, actor, t, StatusCancelled, now)
	case DecisionReopen:
		if IsOpenStatus(origStatus) {
			return t, ErrConflict
		}
		t, err := l.fenceDelivery(ctx, t, now)
		if err != nil {
			return t, err
		}
		return l.changeStatus(ctx, actor, t, StatusReady, now)
	default:
		return t, ErrInvalid
	}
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
