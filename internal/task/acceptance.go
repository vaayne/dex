package task

import (
	"context"
	"encoding/json/v2"
	"slices"

	"github.com/recally-io/dex/internal/db/sqlc"
)

// Acceptance records the Bot's verification, not a deduction from command
// exit status or a report. Evidence references are local Timeline sequences.
type Acceptance struct {
	ExpectedRevision int64
	CheckedRevision  string
	Result           string
	Evidence         []int64
}

func (l *Ledger) VerifyAcceptance(ctx context.Context, actor Actor, origin Origin, t sqlc.Task, status string, a Acceptance, now int64) (sqlc.Task, error) {
	action, valid := transition(t, status)
	if !valid || action != ActionComplete && action != ActionSubmitReview {
		return t, ErrInvalid
	}
	if err := authorize(ctx, l.q, actor, origin, t, action); err != nil {
		return t, err
	}
	if t.Revision != a.ExpectedRevision || t.Stopped != 0 {
		return t, ErrConflict
	}
	body, err := Content(a.Result)
	if err != nil || len(a.Evidence) == 0 || len(a.Evidence) > 20 || len(a.CheckedRevision) > 512 {
		return t, ErrInvalid
	}
	blockers, err := ComputeBlockers(ctx, l.q, t)
	if err != nil {
		return t, err
	}
	if len(blockers) > 0 {
		return t, ErrConflict
	}
	if err := validateTarget(ctx, l.q, t, a.CheckedRevision); err != nil {
		return t, err
	}
	for _, seq := range a.Evidence {
		ok, err := l.q.HasTaskEvidence(ctx, sqlc.HasTaskEvidenceParams{TaskID: t.ID, Seq: seq})
		if err != nil {
			return t, err
		}
		if !ok {
			return t, ErrInvalid
		}
	}
	work, err := InspectWork(ctx, l.q, t, actor.sourceID, now)
	if err != nil {
		return t, err
	}
	if work.live() {
		return t, ErrConflict
	}
	t, err = l.q.SetTaskAcceptance(ctx, sqlc.SetTaskAcceptanceParams{ID: t.ID, Generation: t.Generation, At: now, Result: body, CheckedRevision: a.CheckedRevision})
	if err != nil {
		return t, err
	}
	meta, err := json.Marshal(a)
	if err != nil {
		return t, err
	}
	t, entry, err := l.append(ctx, actor, t, t.Status, t.Title, t.ReviewSeq, sqlc.InsertTaskEntryParams{
		Kind: KindNote, Tag: TagDecision, Content: body, MetaJson: string(meta), CreatedAt: now,
	})
	if err != nil {
		return t, err
	}
	t, err = l.TransitionStatus(ctx, actor, origin, t, status, now)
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

func validateTarget(ctx context.Context, q *sqlc.Queries, t sqlc.Task, checked string) error {
	revs, err := q.CurrentTaskTargetRevision(ctx, sqlc.CurrentTaskTargetRevisionParams{TaskID: t.ID, Generation: t.Generation})
	if err != nil {
		return err
	}
	if slices.ContainsFunc(revs, func(want string) bool { return want != checked }) {
		return ErrConflict
	}
	return nil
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
