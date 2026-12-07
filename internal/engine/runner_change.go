package engine

import (
	"context"
	"fmt"

	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
)

// RunnerChangeIdle checks the native state of botID before its default Runner changes. It reads
// only the Harness that is open now: it never opens the bot, a Runner, or a remote environment. It
// returns ErrBusy while the bot opens or resets, for native work outside pinned conversations, or
// for any native record of a pending request. A cold bot passes only if the caller has proved it
// has no native conversation that follows the default.
func (a *Bots) RunnerChangeIdle(ctx context.Context, botID string, pinned map[int64]bool, pending map[int64][]string, cold bool) error {
	h, err := a.runnerChangeHarness(botID, cold)
	if err != nil || h == nil {
		return err
	}
	defer a.end(botID)
	state, err := h.Inspect(ctx)
	if err != nil {
		return fmt.Errorf("%w: the native queue cannot be checked", ErrBusy)
	}
	for _, sub := range state.Submissions {
		if !pinned[int64(sub.ConversationId)] {
			return fmt.Errorf("%w: native input waits or runs", ErrBusy)
		}
	}
	for _, task := range state.Tasks {
		if !pinned[int64(task.Record.ConversationId)] {
			return fmt.Errorf("%w: a native task runs", ErrBusy)
		}
	}
	for id, requests := range pending {
		conversation, err := h.Conversation(ctx, durable.ConversationId(id))
		if err != nil {
			return fmt.Errorf("%w: the native conversation cannot be checked", ErrBusy)
		}
		if conversation == nil {
			return fmt.Errorf("%w: a native conversation is missing", ErrBusy)
		}
		var recorded bool
		if _, err := conversation.Commit(ctx, func(tx durable.Tx) (any, error) {
			for _, request := range requests {
				record, err := tx.SubmissionByRequest(conversation.Id(), request)
				if err != nil {
					return nil, err
				}
				if record != nil {
					recorded = true
					return nil, nil
				}
			}
			return nil, nil
		}); err != nil {
			return fmt.Errorf("%w: native admission cannot be checked", ErrBusy)
		}
		if recorded {
			return fmt.Errorf("%w: native execution has queued input", ErrBusy)
		}
	}
	return ctx.Err()
}

// SessionRunnerChangeIdle checks one conversation without opening a Runner.
func (a *Bots) SessionRunnerChangeIdle(ctx context.Context, ref Ref) error {
	h, err := a.runnerChangeHarness(ref.BotID, false)
	if err != nil {
		return err
	}
	defer a.end(ref.BotID)
	id := durable.ConversationId(ref.ID)
	conversation, err := h.Conversation(ctx, id)
	if err != nil || conversation == nil {
		return fmt.Errorf("%w: Dex could not check the native conversation; open the Session and try again", ErrBusy)
	}
	state, err := h.Inspect(ctx)
	if err != nil {
		return fmt.Errorf("%w: Dex could not check the native queue; try again", ErrBusy)
	}
	for _, task := range state.Tasks {
		if task.Record.ConversationId == id {
			return fmt.Errorf("%w: wait for the native task to end, or stop it, before you change the Runner", ErrBusy)
		}
	}
	for _, sub := range state.Submissions {
		if sub.ConversationId == id {
			return fmt.Errorf("%w: wait for native input to end, or stop it, before you change the Runner", ErrBusy)
		}
	}
	return ctx.Err()
}

// The caller must release a non-nil Harness with end after its reads.
func (a *Bots) runnerChangeHarness(botID string, cold bool) (harness.Harness, error) {
	if !botIDPattern.MatchString(botID) {
		return nil, ErrInvalidInput
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.closed:
		return nil, ErrClosed
	case a.paused:
		return nil, ErrMaintenance
	case a.opening[botID] != nil:
		return nil, fmt.Errorf("%w: the Bot opens or resets", ErrBusy)
	}
	res := a.resources[botID]
	if res == nil {
		if cold {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: Dex could not check the native queue; open the Session and try again", ErrBusy)
	}
	// Tracking keeps ResetBot and CloseBot from releasing the resource during the reads.
	a.trackLocked(botID)
	return res.harness, nil
}
