package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/MichaelKinsy/PiG/durable"

	"github.com/recally-io/dex/internal/runner"
)

// RunnerChangeIdle checks the native state of botID before its default Runner changes. It reads
// only the Harness that is open now: it never opens the bot, a Runner, or a remote environment. It
// returns ErrBusy while the bot opens or resets, for native work outside pinned conversations, or
// for any native record of a pending request. A cold bot passes only if the caller has proved it
// has no native conversation that follows the default.
func (a *Bots) RunnerChangeIdle(ctx context.Context, botID string, pinned map[int64]bool, pending map[int64][]string, cold bool) error {
	if !botIDPattern.MatchString(botID) {
		return ErrInvalidInput
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return ErrClosed
	}
	if a.paused {
		a.mu.Unlock()
		return ErrMaintenance
	}
	if a.opening[botID] != nil {
		a.mu.Unlock()
		return fmt.Errorf("%w: the bot opens or resets", ErrBusy)
	}
	res := a.resources[botID]
	if res == nil {
		a.mu.Unlock()
		if cold {
			return nil
		}
		return fmt.Errorf("%w: the bot is not open, so its native queue cannot be checked", ErrBusy)
	}
	// Tracking keeps ResetBot and CloseBot from releasing the resource during the reads.
	a.trackLocked(botID)
	a.mu.Unlock()
	defer a.end(botID)

	return checkRunnerResourcesIdle(ctx, res, pinned, pending)
}

func checkRunnerResourcesIdle(ctx context.Context, res *botResources, pinned map[int64]bool, pending map[int64][]string) error {
	h := res.harness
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

var ErrSandboxLoss = errors.New("settings were not saved because changing the Bot Runner would delete an existing E2B sandbox and its files")

// CommitRunnerChange excludes new opens while the settings writer checks the
// persistent binding. An old runtime can remain open until idle after a change.
func (a *Bots) CommitRunnerChange(ctx context.Context, botID string, commit func() error) error {
	a.mu.Lock()
	if a.closed || a.paused || a.opening[botID] != nil {
		a.mu.Unlock()
		return ErrBusy
	}
	res := a.resources[botID]
	if res == nil && a.busy[botID] != 0 {
		a.mu.Unlock()
		return ErrBusy
	}
	_, cancel := context.WithCancel(ctx)
	slot := &botOpening{done: make(chan struct{}), cancel: cancel, resetting: true}
	a.opening[botID] = slot
	a.trackLocked(botID)
	a.mu.Unlock()
	defer a.end(botID)
	defer a.finishOpening(botID, slot)
	if res == nil || res.envs == nil {
		return commit()
	}
	e := res.envs
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.opening) > 0 || e.retired {
		return ErrBusy
	}
	for _, lease := range e.leases {
		if lease.Handle.Kind() == runner.KindE2B && !runner.LeaseExpired(lease.Handle) {
			return ErrSandboxLoss
		}
	}
	if err := commit(); err != nil {
		return err
	}
	e.retired = true
	return nil
}
