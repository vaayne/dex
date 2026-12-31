package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/durable"
)

// ErrStaleRunTarget means Stop did not cancel the selected foreground task.
var ErrStaleRunTarget = errors.New("the selected task is no longer active in this session")

func runTargetPrefix(ref Ref) string {
	return ref.BotID + "/" + strconv.FormatInt(ref.ID, 10) + "/"
}

func runTargetID(ref Ref, target string) (durable.TaskID, error) {
	raw, ok := strings.CutPrefix(target, runTargetPrefix(ref))
	id, err := strconv.ParseInt(raw, 10, 64)
	if !ok || err != nil || id <= 0 || strconv.FormatInt(id, 10) != raw {
		return 0, ErrStaleRunTarget
	}
	return durable.TaskID(id), nil
}

func liveState(tx durable.Tx, ref durable.ConversationID) (*harness.LiveState, error) {
	doc, err := durable.TxDoc[harness.LiveState](tx, harness.LiveDoc, ref)
	if err != nil {
		return nil, err
	}
	value, err := durable.DecodeDoc[harness.LiveState](doc.Snapshot())
	return &value, err
}

func isCurrentRun(ctx context.Context, c harness.Conversation, id durable.TaskID) (bool, error) {
	var current bool
	_, err := c.Commit(ctx, func(tx durable.Tx) (any, error) {
		live, err := liveState(tx, c.ID())
		if err != nil || live.Run == nil || live.Run.TaskID != id {
			return nil, err
		}
		task, err := tx.Task(id)
		current = err == nil && task != nil && task.ConversationID == c.ID() && task.State.Status != durable.TaskTerminal
		return nil, err
	})
	return current, err
}

// ValidateRunTarget checks the target before the caller records a new stop intent.
func (a *Bots) ValidateRunTarget(ctx context.Context, ref Ref, target string) error {
	id, err := runTargetID(ref, target)
	if err != nil {
		return err
	}
	if err := a.validateRef(ctx, ref); err != nil {
		return err
	}
	c, release, err := a.acquireStopConversation(ctx, ref, false)
	if err != nil {
		return err
	}
	defer release()
	current, err := isCurrentRun(ctx, c, id)
	if err != nil {
		return err
	}
	if !current {
		return ErrStaleRunTarget
	}
	return nil
}

// StopSession cancels the session and withdraws its queued input.
func (a *Bots) StopSession(ctx context.Context, ref Ref) error {
	if !botIDPattern.MatchString(ref.BotID) || ref.ID <= 0 {
		return fmt.Errorf("%w: cancellation reference", ErrInvalidInput)
	}
	checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	if err := a.validateRef(checkCtx, ref); err != nil {
		cancel()
		return err
	}
	if err := a.validateStopScope(checkCtx, ref); err != nil {
		cancel()
		return err
	}
	cancel()
	c, release, err := a.acquireStopConversation(ctx, ref, true)
	if err != nil {
		a.evictDexOARSession(ctx, ref)
		return err
	}
	defer release()
	if err := a.stopSession(ctx, ref, c); err != nil {
		return err
	}
	a.clearSessionStopRecovery(ref)
	return nil
}

// StopTask cancels only the named native foreground task without withdrawing queued input.
func (a *Bots) StopTask(ctx context.Context, ref Ref, target string) (resultErr error) {
	if !botIDPattern.MatchString(ref.BotID) || ref.ID <= 0 {
		return fmt.Errorf("%w: cancellation reference", ErrInvalidInput)
	}
	id, err := runTargetID(ref, target)
	if err != nil {
		return err
	}
	finish := traceTaskStop(ctx, ref, id)
	defer func() { finish(resultErr) }()
	if err := a.validateRef(ctx, ref); err != nil {
		return err
	}
	c, release, err := a.acquireStopConversation(ctx, ref, false)
	if err != nil {
		return err
	}
	defer release()
	if err := a.stopTask(ctx, ref, c, id); err != nil {
		return err
	}
	return a.waitStopOpening(ctx, ref.BotID)
}

func traceTaskStop(ctx context.Context, ref Ref, id durable.TaskID) func(error) {
	trace := slog.With("agent", ref.BotID, "native_conversation_id", ref.ID, "native_task_id", id)
	started := time.Now()
	trace.InfoContext(ctx, "session stop", "phase", "stop_attempt")
	return func(resultErr error) {
		result := "aborted"
		switch {
		case errors.Is(resultErr, context.DeadlineExceeded):
			result = "deadline"
		case errors.Is(resultErr, context.Canceled):
			result = "canceled"
		case errors.Is(resultErr, ErrStaleRunTarget):
			result = "stale_target"
		case resultErr != nil:
			result = "unknown"
		}
		trace.InfoContext(ctx, "session stop", "phase", "stop_attempt_ended", "reason", result,
			"abort_observed", resultErr == nil, "elapsed_ms", time.Since(started).Milliseconds())
	}
}

func (a *Bots) stopTask(ctx context.Context, ref Ref, c harness.Conversation, id durable.TaskID) error {
	_, h, err := a.ensureShared(ctx)
	if err != nil {
		return err
	}
	current, err := isCurrentRun(ctx, c, id)
	if err != nil {
		return err
	}
	marked := false
	if current {
		// Handoff can replace the task after validation. PiG can mark only this ID.
		result, err := h.AbortTask(ctx, id)
		if err != nil {
			return err
		}
		marked = result == "marked"
	}
	task, err := h.GetTask(ctx, id)
	if err != nil {
		return err
	}
	if task == nil || task.ConversationID != c.ID() {
		return ErrStaleRunTarget
	}
	if task.State.Status != durable.TaskTerminal {
		if !marked && !task.AbortRequested {
			return ErrStaleRunTarget
		}
		settled, err := h.WaitForTask(ctx, id)
		if err != nil {
			return err
		}
		task = &settled
	}
	if task.State.Outcome == nil || task.State.Outcome.Status != durable.OutcomeAborted {
		return ErrStaleRunTarget
	}

	// PiG 0.7 ends the generation on task abort without taking a final Inbox boundary.
	// Continue admits that boundary, without another user entry. Check idle + queued in
	// the same transaction, so retry after a crash cannot start a second run.
	// Only prepare dependencies when a queued steer or follow-up needs the boundary.
	needsBoundary := false
	_, err = c.Commit(ctx, func(tx durable.Tx) (any, error) {
		live, err := liveState(tx, c.ID())
		if err != nil || live.Run != nil {
			return nil, err
		}
		if live.RunFailure == nil {
			slog.WarnContext(ctx, "session stop skipped inbox resume: run failure missing after abort",
				"agent", ref.BotID, "native_conversation_id", ref.ID, "native_task_id", id)
			return nil, nil
		}
		if live.RunFailure.TaskID != id {
			return nil, nil
		}
		doc, err := durable.TxDoc[harness.InboxState](tx, harness.InboxDoc, c.ID())
		if err != nil {
			return nil, err
		}
		inbox, err := durable.DecodeDoc[harness.InboxState](doc.Snapshot())
		if err != nil {
			return nil, err
		}
		for _, item := range inbox.Items {
			if item.Mode == harness.InboxFollowUp || item.Mode == harness.InboxSteer {
				needsBoundary = true
				break
			}
		}
		return nil, nil
	})
	if err != nil {
		return err
	}
	if needsBoundary {
		// Continuing queued input needs the Session's dependency snapshot. Stop itself
		// above already succeeded on the shared Harness even if loading fails here.
		if _, err := a.ensureResource(ctx, ref.BotID); err != nil {
			return err
		}
		if err := h.PrepareConversation(ctx, c.ID()); err != nil {
			return err
		}
		_, err = c.Commit(ctx, func(tx durable.Tx) (any, error) {
			live, err := liveState(tx, c.ID())
			if err != nil || live.Run != nil {
				return nil, err
			}
			if live.RunFailure == nil || live.RunFailure.TaskID != id {
				return nil, nil
			}
			doc, err := durable.TxDoc[harness.InboxState](tx, harness.InboxDoc, c.ID())
			if err != nil {
				return nil, err
			}
			inbox, err := durable.DecodeDoc[harness.InboxState](doc.Snapshot())
			if err != nil {
				return nil, err
			}
			for _, item := range inbox.Items {
				if item.Mode == harness.InboxFollowUp || item.Mode == harness.InboxSteer {
					request := stopResumePrefix + strconv.FormatInt(int64(id), 10)
					_, err = c.Admit(tx, durable.SubmissionDraft{Type: durable.SubmissionTypeContinue, RequestID: &request})
					return nil, err
				}
			}
			return nil, nil
		})
		if err != nil {
			return err
		}
	}
	if !marked {
		return ErrStaleRunTarget
	}
	return nil
}
