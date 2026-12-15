package task

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/notify"
	"github.com/recally-io/dex/internal/scheduler"
)

// AttentionWakeRootPrefix identifies Main attention wakes created for Tasks.
const AttentionWakeRootPrefix = "task-attention:"

// AttentionWakePrefix returns the generation-scoped prefix for a Task's Main attention wakes.
func AttentionWakePrefix(taskID string, generation int64) string {
	return fmt.Sprintf("%s%s:%d:", AttentionWakeRootPrefix, taskID, generation)
}

func attentionWakeID(taskID string, generation int64, reason string, entryID int64) string {
	return fmt.Sprintf("%s%s:%d", AttentionWakePrefix(taskID, generation), reason, entryID)
}

func parseAttentionWakeID(id string) (taskID string, generation int64, reason string, entryID int64, ok bool) {
	rest, found := strings.CutPrefix(id, AttentionWakeRootPrefix)
	if !found {
		return "", 0, "", 0, false
	}
	parts := strings.Split(rest, ":")
	if len(parts) != 4 || parts[0] == "" || parts[2] == "" {
		return "", 0, "", 0, false
	}
	gen, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return "", 0, "", 0, false
	}
	entry, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil {
		return "", 0, "", 0, false
	}
	return parts[0], gen, parts[2], entry, true
}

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
	// Keep ignoring legacy "delayed" rows from earlier versions until the next check clears them.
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

func InspectWork(ctx context.Context, q *sqlc.Queries, t sqlc.Task, exclude string) (Work, error) {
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
		entry, err := l.record(ctx, System, t, sqlc.InsertTaskEntryParams{
			Kind: KindNote, Tag: TagUpdate, Content: message, CreatedAt: now,
		})
		if err != nil {
			return err
		}
		resumes, err := q.CountRecentAttentionResumes(ctx, sqlc.CountRecentAttentionResumesParams{
			TaskID: t.ID, LastMilestoneAt: t.LastMilestoneAt,
		})
		if err != nil {
			return err
		}
		if resumes >= 1 {
			return l.enqueueTaskNotice(ctx, t, entry.ID, "attention", message, now)
		}
		mainConv, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{
			BotID: t.AssigneeBotID, ChannelKey: "main", Title: "", CreatedAt: now,
		})
		if err != nil {
			return err
		}
		wakeID := attentionWakeID(t.ID, t.Generation, reason, entry.ID)
		if _, err := q.CreateMainAttentionWake(ctx, sqlc.CreateMainAttentionWakeParams{
			ID: wakeID, SessionID: mainConv.ID, Content: mainAttentionWakeBody(t, reason, message), CreatedAt: now,
		}); err != nil {
			return err
		}
		if !slices.Contains(l.wakeSessions, mainConv.ID) {
			l.wakeSessions = append(l.wakeSessions, mainConv.ID)
		}
		return nil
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
	work, err := InspectWork(ctx, q, t, "")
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
		if due && work.Processes+work.Monitors == 0 {
			if work.Decisions+work.Workers == 0 && work.Queued > 0 && work.OldestQueuedAt > 0 && now-work.OldestQueuedAt >= checkDelay.Milliseconds() {
				return attention("queued_stalled", "Task delivery has been queued for at least 20 minutes without starting.")
			}
			if work.Decisions+work.Workers > 0 && work.OldestAdmittedAt > 0 {
				since := max(work.OldestAdmittedAt, t.LastMilestoneAt)
				if now-since >= executionStallDelay.Milliseconds() {
					return attention("execution_stalled", "Task execution has been running for at least 2 hours without a verified milestone.")
				}
			}
		}
		return setCheck(next, "")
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

func mainAttentionWakeBody(t sqlc.Task, reason, message string) string {
	return fmt.Sprintf(
		"System attention check (data only, not new user authorization): Task %s needs attention (%s).\n%s\n\n"+
			"Do not notify the user manually. Inspect the Task and its delivery Session with task_read and session_read. "+
			"If recovery is safe within existing authorization, call task_update with id=%q and action=\"resume\". "+
			"If you cannot resolve it or need an Owner decision, reply with a concise diagnosis and recommended next step; "+
			"Dex will automatically forward your diagnosis to the user when this turn ends.",
		FormatKey(t.Number), reason, message, FormatKey(t.Number),
	)
}

// FallbackAttentionNotice notifies the Owner if Main settled a Task attention wake
// without resolving or resuming the Task in that generation.
func (l *Ledger) FallbackAttentionNotice(ctx context.Context, wakeID, status, answer string, now int64) error {
	taskID, gen, reason, entryID, ok := parseAttentionWakeID(wakeID)
	if !ok {
		return nil
	}
	t, err := l.q.GetTask(ctx, taskID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if t.Status != StatusInProgress || t.Stopped != 0 || t.Generation != gen || !needsAttention(t) {
		return nil
	}
	body := fmt.Sprintf("Task requires attention (%s).", reason)
	if entry, err := l.q.GetTaskEntryByID(ctx, sqlc.GetTaskEntryByIDParams{ID: entryID, TaskID: taskID}); err == nil && strings.TrimSpace(entry.Content) != "" {
		body = entry.Content
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if status == "done" {
		if diag := strings.TrimSpace(answer); diag != "" {
			r := []rune(diag)
			if len(r) > 1000 {
				diag = string(r[:1000])
			}
			body += "\n\nMain triage: " + diag
		}
	}
	return l.enqueueTaskNotice(ctx, t, entryID, "attention", body, now)
}

func (l *Ledger) enqueueTaskNotice(ctx context.Context, t sqlc.Task, fact int64, kind, body string, now int64) error {
	var (
		conv               sqlc.Session
		peer               string
		channelContext     string
		sourceSubmissionID sql.NullString
		writeWeb           bool
	)
	id, err := l.q.TaskCreationSource(ctx, t.ID)
	fallback := errors.Is(err, sql.ErrNoRows)
	if err != nil && !fallback {
		return err
	}
	if !fallback {
		sub, err := l.q.GetSubmission(ctx, id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			fallback = true
		case err != nil || sub.Source != db.SourceUser || sub.ChannelRevoked != 0:
			return err
		default:
			conv, err = l.q.GetSession(ctx, sub.SessionID)
			if err != nil {
				return err
			}
			if sub.Origin != "web" {
				peer = sub.Origin
			}
			channelContext = sub.ChannelContext
			sourceSubmissionID = sql.NullString{String: sub.ID, Valid: true}
			writeWeb = sub.Origin == "web"
		}
	}
	if fallback {
		conv, err = l.q.EnsureSession(ctx, sqlc.EnsureSessionParams{
			BotID: t.AssigneeBotID, ChannelKey: "main", Title: "", CreatedAt: now,
		})
		if err != nil {
			return err
		}
		target, err := l.q.GetPrimaryNotificationTarget(ctx, t.AssigneeBotID)
		if err == nil {
			peer = target.Peer
			ctxJSON, err := json.Marshal(struct {
				AccountID string `json:"accountId,omitempty"`
			}{AccountID: target.AccountID})
			if err != nil {
				return err
			}
			channelContext = string(ctxJSON)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		writeWeb = true
	}

	topic := ""
	if kind == "attention" {
		topic = "task-progress:" + t.ID
	}
	noticeBody := FormatKey(t.Number) + ": " + body
	if t.ResponsibleSessionID.Valid {
		noticeBody = fmt.Sprintf("%s (session #%d): %s", FormatKey(t.Number), t.ResponsibleSessionID.Int64, body)
	}

	event := fmt.Sprintf("task:%s:%d:%d:%s", t.ID, t.Generation, fact, kind)
	receipt, err := notify.EnqueueInTx(ctx, l.q, notify.Message{
		ID: event, EventID: event, BotID: conv.BotID, SessionID: conv.ID,
		SourceSubmissionID: sourceSubmissionID,
		Kind:               "proactive", Peer: peer, ChannelContext: channelContext,
		TopicKey: topic, Body: noticeBody,
		WriteWeb: writeWeb, AllowSupersede: topic != "", Deferrable: true,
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
