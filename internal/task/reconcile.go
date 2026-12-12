package task

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/notify"
)

// Work is the projection of durable work in one Task generation. Blockers
// remain separate so a blocked card does not appear to be running.
type Work struct {
	Decisions, Workers, Queued, Processes, Monitors, External int64
	Blockers                                                  []Blocker
}

func (w Work) live() bool {
	return w.Decisions+w.Workers+w.Queued+w.Processes+w.Monitors+w.External > 0
}

func (w Work) State(t sqlc.Task) string {
	switch {
	case t.Stopped != 0:
		return "stopped"
	case t.Status != StatusInProgress && t.Status != StatusInReview:
		return ""
	case t.AttentionReason != "" && t.AttentionReason != "delayed":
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
	case w.Workers+w.Processes+w.External > 0:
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
	p, err := q.CountTaskPendingWork(ctx, sqlc.CountTaskPendingWorkParams{TaskID: t.ID, Generation: t.Generation, ExcludeID: exclude})
	if err != nil {
		return w, err
	}
	w.Decisions, w.Workers, w.Queued = p.Decisions, p.Workers, p.Queued
	w.Processes, err = q.CountTaskProcesses(ctx, sqlc.CountTaskProcessesParams{TaskID: t.ID, Generation: t.Generation})
	if err != nil {
		return w, err
	}
	w.Monitors, err = q.CountTaskMonitors(ctx, sqlc.CountTaskMonitorsParams{TaskID: t.ID, Generation: t.Generation})
	if err != nil {
		return w, err
	}
	w.External, err = q.CountScopedExternalRuns(ctx, sqlc.CountScopedExternalRunsParams{TaskID: t.ID, Generation: t.Generation, At: externalTime(now)})
	return w, err
}

func recoveryID(t sqlc.Task) string {
	return fmt.Sprintf("task-recovery:%s:%d:%d", t.ID, t.Generation, t.LastMilestoneAt)
}

func (l *Ledger) ReconcileReceipt(ctx context.Context, id string, now int64) error {
	t, err := l.q.TaskForScopedReceipt(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return l.reconcile(ctx, t, now, false)
}

// ReconcileDue checks only indexed due work, not every open Task or Session.
func (s *Service) ReconcileDue(ctx context.Context, now time.Time) error {
	return s.write(ctx, func(l *Ledger, _ int64) error {
		tasks, err := l.q.ListDueTasks(ctx, externalTime(now.UnixMilli()))
		if err != nil {
			return err
		}
		for _, t := range tasks {
			if err := l.reconcile(ctx, t, now.UnixMilli(), true); err != nil {
				return err
			}
		}
		return nil
	})
}

func (l *Ledger) reconcile(ctx context.Context, t sqlc.Task, now int64, due bool) error {
	if t.Status != StatusInProgress || t.Stopped != 0 || !t.ResponsibleSessionID.Valid ||
		t.AttentionReason != "" && t.AttentionReason != "delayed" {
		return nil
	}
	q := l.q
	setCheck := func(at sql.NullInt64, reason string) error {
		return q.SetTaskCheck(ctx, sqlc.SetTaskCheckParams{ID: t.ID, Generation: t.Generation, NextCheckAt: at, Reason: reason})
	}
	next := externalTime(now + checkDelay.Milliseconds())
	if due {
		n, err := q.ExpiredTaskWaits(ctx, sqlc.ExpiredTaskWaitsParams{ID: t.ID, Generation: t.Generation, At: externalTime(now)})
		if err != nil {
			return err
		}
		if n > 0 {
			if err := setCheck(sql.NullInt64{}, "wait_expired"); err != nil {
				return err
			}
			return l.taskFact(ctx, t, "attention", "A Task wait expired without the required evidence.", now)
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
	prior, err := q.TaskRecoveryReceipt(ctx, sqlc.TaskRecoveryReceiptParams{ID: recoveryID(t), SessionID: t.ResponsibleSessionID.Int64})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	soleRecoveryDue := due && prior.Status == "pending" && work.Queued+work.Decisions == 1 && work.Workers+work.Processes+work.Monitors+work.External == 0
	if work.live() && !soleRecoveryDue {
		if due {
			if err := setCheck(next, "delayed"); err != nil {
				return err
			}
			if t.AttentionReason != "delayed" {
				return l.taskFact(ctx, t, "delay", fmt.Sprintf("No verified change in %d minutes. Last milestone: %s. Next check: %s.",
					max(0, now-t.LastMilestoneAt)/60_000, time.UnixMilli(t.LastMilestoneAt).UTC().Format(time.RFC3339), time.UnixMilli(next.Int64).UTC().Format(time.RFC3339)), now)
			}
		}
		return nil
	}
	if prior.ID != "" {
		if err := setCheck(sql.NullInt64{}, "recovery_exhausted"); err != nil {
			return err
		}
		return l.taskFact(ctx, t, "attention", "The recovery check did not establish a next step. Owner review is needed.", now)
	}
	body, err := json.Marshal(WakePayload{Items: []WakeItem{{TaskKey: FormatKey(t.Number), Reason: WakeUnattended}}})
	if err != nil {
		return err
	}
	id := recoveryID(t)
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
	id, ok := strings.CutPrefix(t.OwnerGrantRef, "submission:")
	if !ok {
		return nil // A source-free fact stays on Board.
	}
	sub, err := l.q.GetSubmission(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || sub.Producer != "user" || sub.ChannelRevoked != 0 {
		return err
	}
	conv, err := l.q.GetSession(ctx, sub.SessionID)
	if err != nil {
		return err
	}
	peer, topic := "", ""
	if sub.ReplyChannel != "" && sub.ReplyPeer != "" {
		peer = sub.ReplyChannel + ":" + sub.ReplyPeer
	}
	if kind == "delay" || kind == "progress" || kind == "attention" {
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
	return l.q.SetTaskNoticeID(ctx, sqlc.SetTaskNoticeIDParams{ID: t.ID, Generation: t.Generation, NoticeID: receipt.ID})
}

func noticeState(ctx context.Context, q *sqlc.Queries, t sqlc.Task) (string, error) {
	if t.NoticeID == "" {
		return "", nil
	}
	state, err := q.TaskNoticeState(ctx, t.NoticeID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return state, err
}
