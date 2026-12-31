package harness

import (
	"context"
	"fmt"
	"time"

	"github.com/vaayne/dex/harness/durable"
)

// Wake describes work that needs a live process and the earliest future deadline.
type Wake struct {
	Active bool
	At     *float64
}

func (h *harness) Wake(ctx context.Context) (Wake, error) {
	if h.options.ReadOnly {
		return Wake{}, nil
	}
	state, err := h.Inspect(ctx)
	if err != nil {
		return Wake{}, err
	}
	return h.plan(ctx, state, nil)
}

// Use one readiness decision for scheduling and host alarms.
func (h *harness) plan(ctx context.Context, state Inspection, launch func(durable.TaskID)) (Wake, error) {
	var wake Wake
	now := h.now()
	owners := make(map[durable.TaskID]bool)
	for _, item := range state.Tasks {
		if item.Record.Owner != nil {
			owners[*item.Record.Owner] = true
		}
	}
	for _, item := range state.Tasks {
		t := item.Record
		ready := t.AbortRequested
		if item.Blocked != "" && !ready {
			continue
		}
		if !ready {
			switch t.State.Status {
			case durable.TaskPending, durable.TaskRunning:
				ready = true
			case durable.TaskSleeping:
				ready = durable.SleepDue(t.State, t.Memos, now)
				if until := t.State.Until; !ready && until != nil && (wake.At == nil || *until < *wake.At) {
					wake.At = new(*until)
				}
			case durable.TaskWaiting:
				_, ok, err := h.waitReadyStore(ctx, t)
				if err != nil {
					return Wake{}, err
				}
				ready = ok
			case durable.TaskCompleting:
				ready = !owners[t.ID]
			case durable.TaskTerminal:
			}
		}
		if ready {
			wake.Active = true
			if launch != nil {
				launch(t.ID)
			}
		}
	}
	return wake, nil
}

func (h *harness) watchWake() {
	var last *Wake
	for h.ctx.Err() == nil {
		changed := h.change()
		wake, err := h.Wake(h.ctx)
		if err != nil {
			if h.ctx.Err() == nil {
				h.shutdown(h.ctx, err)
			}
			return
		}
		if last == nil || last.Active != wake.Active || (last.At == nil) != (wake.At == nil) || last.At != nil && *last.At != *wake.At {
			last = new(wake)
			if wake.At != nil {
				wake.At = new(*wake.At)
			}
			func() {
				defer func() {
					if v := recover(); v != nil {
						last = nil
						if h.options.OnReport != nil {
							h.options.OnReport(durable.Report{Kind: "wake", Error: fmt.Errorf("wake callback: %v", v)})
						}
					}
				}()
				h.options.OnWake(wake)
			}()
		}
		if h.wait(h.ctx, changed) != nil {
			return
		}
	}
}

func (h *harness) WaitForIdle(ctx context.Context) error {
	if h.options.ReadOnly {
		return &durable.ReadOnlySessionError{}
	}
	h.Resume()
	for {
		changed := h.change()
		idle := true
		err := h.session.ReadView(ctx, func(durable.DocumentReader) error {
			live, err := h.scanLiveTasks(ctx)
			if err != nil || len(live) == 0 {
				return err
			}
			conversations, err := scanAll(func(c durable.Cursor) (durable.Page[durable.ConversationRecord, durable.Cursor], error) {
				return h.store.ScanConversations(ctx, durable.ConversationQuery{}, 128, c)
			})
			if err != nil {
				return err
			}
			for _, record := range conversations {
				if record.Owner != nil {
					continue
				}
				_, tasks, err := h.walkScopeWithLive(ctx, record.ID, false, live)
				if err != nil {
					return err
				}
				if len(tasks) > 0 {
					idle = false
					break
				}
			}
			return nil
		})
		if err != nil || idle {
			return err
		}
		if err = h.wait(ctx, changed); err != nil {
			return err
		}
	}
}

func (h *harness) timer(delay time.Duration) (<-chan struct{}, func()) {
	fired := make(chan struct{})
	stop := h.options.SetTimer(delay, func() { close(fired) })
	return fired, stop
}
