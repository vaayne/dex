package task

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/notify"
	"github.com/recally-io/dex/internal/scheduler"
)

// Work is the projection of durable work in one Task generation. Blockers
// remain separate so a blocked card does not appear to be running.
type Work struct {
	sqlc.CountTaskWorkRow
	Blockers []Blocker
}

func (w Work) live() bool {
	return w.Decisions+w.Workers+w.Queued+w.Processes+w.Monitors > 0
}

func needsAttention(t sqlc.Task) bool {
	return t.AttentionReason != "" && t.AttentionReason != "delayed"
}

func (w Work) State(t sqlc.Task) string {
	switch {
	case t.Stopped != 0:
		return "stopped"
	case t.Status != StatusInProgress && t.Status != StatusInReview:
		return ""
	case needsAttention(t):
		return "needs_attention"
	case t.Status == StatusInReview:
		return "review"
	}
	for _, b := range w.Blockers {
		if b.Kind == "question" {
			return "needs_input"
		}
	}
	switch {
	case len(w.Blockers) > 0 || w.Monitors > 0:
		return "waiting"
	case w.Decisions > 0:
		return "deciding"
	case w.Workers+w.Processes > 0:
		return "working"
	case w.Queued > 0:
		return "queued"
	default:
		return "needs_attention"
	}
}

func InspectWork(ctx context.Context, q *sqlc.Queries, t sqlc.Task, exclude string, now int64) (Work, error) {
	var w Work
	blocks, err := ComputeBlockers(ctx, q, t)
	if err != nil {
		return w, err
	}
	w.Blockers = blocks
	if t.Stopped != 0 || !t.ResponsibleSessionID.Valid || t.Status != StatusInProgress {
		return w, nil
	}
	w.CountTaskWorkRow, err = q.CountTaskWork(ctx, sqlc.CountTaskWorkParams{TaskID: t.ID, Generation: t.Generation, ExcludeID: exclude})
	return w, err
}

func nullableTime(ms int64) sql.NullInt64 { return sql.NullInt64{Int64: ms, Valid: true} }

func recoveryID(t sqlc.Task) string {
	return fmt.Sprintf("task-recovery:%s:%d:%d", t.ID, t.Generation, t.LastMilestoneAt)
}

// ReconcileReceipt returns the responsible Session to signal after commit.
func (l *Ledger) ReconcileReceipt(ctx context.Context, id string, now int64) (int64, error) {
	t, err := l.q.TaskForScopedReceipt(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return t.ResponsibleSessionID.Int64, l.reconcile(ctx, t, now, false)
}

// ReconcileDue checks only indexed due work, not every open Task or Session.
func (s *Service) ReconcileDue(ctx context.Context, now time.Time) error {
	at := now.UnixMilli()
	tasks, err := s.q.ListDueTasks(ctx, nullableTime(at))
	if err != nil {
		return err
	}
	return scheduler.DispatchDue(ctx, tasks, func(ctx context.Context, snapshot sqlc.Task) error {
		// Commit each Task and its notices independently. A new generation or
		// milestone can move the check between the indexed scan and this writer.
		err := s.write(ctx, func(l *Ledger, _ int64) error {
			current, err := l.q.GetTask(ctx, snapshot.ID)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if current.Generation != snapshot.Generation || !current.NextCheckAt.Valid || current.NextCheckAt.Int64 > at {
				return nil
			}
			return l.reconcile(ctx, current, at, true)
		})
		if err != nil {
			return fmt.Errorf("task %s: %w", snapshot.ID, err)
		}
		return nil
	})
}

func (l *Ledger) reconcile(ctx context.Context, t sqlc.Task, now int64, due bool) error {
	if t.Status != StatusInProgress || t.Stopped != 0 || !t.ResponsibleSessionID.Valid ||
		needsAttention(t) {
		return nil
	}
	q := l.q
	setCheck := func(at sql.NullInt64, reason string) error {
		return q.SetTaskCheck(ctx, sqlc.SetTaskCheckParams{ID: t.ID, Generation: t.Generation, NextCheckAt: at, Reason: reason})
	}
	attention := func(reason, message string) error {
		if err := setCheck(sql.NullInt64{}, reason); err != nil {
			return err
		}
		return l.taskFact(ctx, t, "attention", message, now)
	}
	next := nullableTime(now + checkDelay.Milliseconds())
	if due {
		n, err := q.ExpiredTaskWaits(ctx, sqlc.ExpiredTaskWaitsParams{ID: t.ID, Generation: t.Generation, At: nullableTime(now)})
		if err != nil {
			return err
		}
		if n > 0 {
			return attention("wait_expired", "A Task wait expired without the required evidence.")
		}
	}
	work, err := InspectWork(ctx, q, t, "", now)
	if err != nil {
		return err
	}
	if len(work.Blockers) > 0 {
		if due {
			return setCheck(next, t.AttentionReason)
		}
		return nil
	}
	if !due && work.live() {
		return nil // A completion with other active work cannot spend the recovery slot.
	}
	id := recoveryID(t)
	prior, err := q.TaskRecoveryStatus(ctx, sqlc.TaskRecoveryStatusParams{ID: id, SessionID: t.ResponsibleSessionID.Int64})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	soleRecoveryDue := due && prior == "pending" && work.Queued+work.Decisions == 1 && work.Workers+work.Processes+work.Monitors == 0
	if work.live() && !soleRecoveryDue {
		if err := setCheck(next, "delayed"); err != nil || t.AttentionReason == "delayed" {
			return err
		}
		return l.taskFact(ctx, t, "delay", fmt.Sprintf("No verified change in %d minutes. Last milestone: %s. Next check: %s.",
			max(0, now-t.LastMilestoneAt)/60_000, time.UnixMilli(t.LastMilestoneAt).UTC().Format(time.RFC3339), time.UnixMilli(next.Int64).UTC().Format(time.RFC3339)), now)
	}
	if prior != "" {
		return attention("recovery_exhausted", "The recovery check did not establish a next step. Owner review is needed.")
	}
	body, err := json.Marshal(WakePayload{Items: []WakeItem{{TaskKey: FormatKey(t.Number), Reason: WakeUnattended}}})
	if err != nil {
		return err
	}
	if err := q.CreateTaskWake(ctx, sqlc.CreateTaskWakeParams{ID: id, SessionID: t.ResponsibleSessionID.Int64, Content: string(body), CreatedAt: now}); err != nil {
		return err
	}
	if err := BindInput(ctx, q, id); err != nil {
		return err
	}
	l.wakeSessions = append(l.wakeSessions, t.ResponsibleSessionID.Int64)
	return setCheck(next, "")
}

func (l *Ledger) taskFact(ctx context.Context, t sqlc.Task, kind, body string, now int64) error {
	entry, err := l.record(ctx, System, t, sqlc.InsertTaskEntryParams{
		Kind: KindNote, Tag: TagUpdate, Content: body, CreatedAt: now,
	})
	if err != nil {
		return err
	}
	return l.enqueueTaskNotice(ctx, t, entry.ID, kind, body, now)
}

func (l *Ledger) enqueueTaskNotice(ctx context.Context, t sqlc.Task, fact int64, kind, body string, now int64) error {
	id, err := l.q.TaskCreationSource(ctx, t.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // A source-free fact stays on Board.
	}
	if err != nil {
		return err
	}
	sub, err := l.q.GetSubmission(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || sub.Source != db.SourceUser || sub.ChannelRevoked != 0 {
		return err
	}
	conv, err := l.q.GetSession(ctx, sub.SessionID)
	if err != nil {
		return err
	}
	peer, topic := "", ""
	if sub.Origin != "web" {
		peer = sub.Origin
	}
	if kind == "delay" || kind == "attention" {
		topic = "task-progress:" + t.ID
	}

	event := fmt.Sprintf("task:%s:%d:%d:%s", t.ID, t.Generation, fact, kind)
	receipt, err := notify.EnqueueInTx(ctx, l.q, notify.Message{
		ID: event, EventID: event, BotID: conv.BotID, SessionID: conv.ID,
		SourceSubmissionID: sql.NullString{String: sub.ID, Valid: true},
		Kind:               "proactive", Peer: peer, ChannelContext: sub.ChannelContext,
		TopicKey: topic, Body: FormatKey(t.Number) + ": " + body,
		WriteWeb: sub.Origin == "web", AllowSupersede: topic != "", Deferrable: true,
		Now: time.UnixMilli(now),
	})
	if err != nil || receipt.ID == "" {
		return err
	}
	if peer != "" && !slices.Contains(l.noticePeers, peer) {
		l.noticePeers = append(l.noticePeers, peer)
	}
	if !slices.Contains(l.wakeSessions, conv.ID) {
		l.wakeSessions = append(l.wakeSessions, conv.ID)
	}
	return nil
}
