package harness

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/vaayne/dex/harness/durable"
)

func (h *harness) Resume() {
	h.mu.Lock()
	if h.closing {
		h.mu.Unlock()
		return
	}
	if h.resumed {
		h.mu.Unlock()
		h.publish()
		return
	}
	h.resumed = true
	h.workers.Go(h.schedule)
	h.mu.Unlock()
}

func (h *harness) schedule() {
	for h.ctx.Err() == nil {
		changed := h.change()
		state, err := h.Inspect(h.ctx)
		if err != nil {
			if h.ctx.Err() == nil {
				h.shutdown(h.ctx, err)
			}
			return
		}
		currentNow := h.now()
		var nextWake *float64
		owners := make(map[durable.TaskID]bool)
		for _, item := range state.Tasks {
			if item.Record.Owner != nil {
				owners[*item.Record.Owner] = true
			}
		}
		for _, item := range state.Tasks {
			task := item.Record
			if item.Blocked != "" {
				continue
			}
			switch task.State.Status {
			case durable.TaskPending, durable.TaskRunning:
				h.launch(task.ID)
			case durable.TaskSleeping:
				if task.AbortRequested || durable.SleepDue(task.State, task.Memos, currentNow) {
					h.launch(task.ID)
				} else if task.State.Until != nil && (nextWake == nil || *task.State.Until < *nextWake) {
					until := *task.State.Until
					nextWake = &until
				}
			case durable.TaskWaiting:
				if task.AbortRequested {
					h.launch(task.ID)
				} else if _, ready, err := h.waitReadyStore(h.ctx, task); err == nil && ready {
					h.launch(task.ID)
				}
			case durable.TaskCompleting:
				if task.AbortRequested || !owners[task.ID] {
					h.launch(task.ID)
				}
			case durable.TaskTerminal:
			}
		}
		if nextWake != nil {
			delay := time.Duration(*nextWake-h.now()) * time.Millisecond
			if delay <= 0 {
				continue
			}
			timer := time.NewTimer(delay)
			select {
			case <-h.ctx.Done():
				timer.Stop()
				return
			case <-changed:
				timer.Stop()
			case <-timer.C:
			}
			continue
		}
		if err := h.wait(h.ctx, changed); err != nil {
			return
		}
	}
}

func (h *harness) waitReadyStore(ctx context.Context, task durable.RawTask) ([]durable.TaskID, bool, error) {
	return checkWaitReady(task, func(id durable.TaskID) (*durable.RawTask, error) {
		return h.store.Task(ctx, id)
	})
}

func (h *harness) waitReadyTx(tx durable.Tx, task durable.RawTask) ([]durable.TaskID, bool, error) {
	return checkWaitReady(task, tx.Task)
}

func checkWaitReady(task durable.RawTask, load func(durable.TaskID) (*durable.RawTask, error)) ([]durable.TaskID, bool, error) {
	if len(task.State.On) == 0 {
		return nil, false, nil
	}
	var ended []durable.TaskID
	anyFailed := false
	for _, id := range task.State.On {
		child, err := load(id)
		if err != nil {
			return nil, false, err
		}
		if child == nil || child.State.Status != durable.TaskTerminal {
			continue
		}
		ended = append(ended, id)
		if child.State.Outcome == nil || child.State.Outcome.Status != durable.OutcomeCompleted {
			anyFailed = true
		}
	}
	switch task.State.Policy {
	case durable.JoinAny:
		return ended, len(ended) > 0, nil
	case durable.JoinAllSettled:
		return ended, len(ended) == len(task.State.On), nil
	case durable.JoinFailFast:
		return ended, anyFailed || len(ended) == len(task.State.On), nil
	default:
		return nil, false, nil
	}
}

func (h *harness) launch(id durable.TaskID) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closing || h.running[id] != nil {
		return
	}
	ctx, cancel := context.WithCancel(h.ctx)
	h.running[id] = cancel
	h.workers.Go(func() {
		defer cancel()
		err := h.executeTask(ctx, id)
		h.mu.Lock()
		delete(h.running, id)
		h.mu.Unlock()
		if err == nil {
			h.publish()
		}
		if err != nil && h.ctx.Err() == nil && h.options.OnReport != nil {
			h.options.OnReport(durable.Report{Kind: "task", Error: err})
		}
		if _, ok := errors.AsType[*durable.SessionFailedError](err); ok {
			h.shutdown(ctx, err)
		}
	})
}

func (h *harness) executeTask(ctx context.Context, id durable.TaskID) error {
	var previous durable.TaskStatus
	var custom *TaskDefinition
	commitCtx := context.WithoutCancel(ctx)
	result, err := h.commit(commitCtx, func(tx durable.Tx) (any, error) {
		task, err := tx.Task(id)
		if err != nil || task == nil || task.State.Status == durable.TaskTerminal {
			return (*durable.RawTask)(nil), err
		}
		previous = task.State.Status
		definition := h.options.Registry.Snapshot().Task(task.Kind)
		if h.blockedBy(*task, definition) != "" {
			return (*durable.RawTask)(nil), nil
		}
		custom, _ = definition.(*TaskDefinition)
		if custom != nil && task.Version < custom.Revision && !task.AbortRequested {
			if err := migrateTask(custom, task); err != nil {
				h.failedMigration.Store(id, custom)
				return nil, err
			}
			h.failedMigration.Delete(id)
		}
		switch previous {
		case durable.TaskCompleting:
			if !task.AbortRequested {
				if task.State.Outcome == nil {
					return nil, fmt.Errorf("missing outcome for completing task %d", id)
				}
				return (*durable.RawTask)(nil), finishTask(tx, task, *task.State.Outcome)
			}
		case durable.TaskSleeping:
			if !task.AbortRequested {
				wake, memos, ok := durable.SleepWake(task.State, task.Memos, h.now())
				if !ok {
					return (*durable.RawTask)(nil), nil
				}
				if len(memos) > 0 {
					if task.Memos == nil {
						task.Memos = make(durable.JSONObject, len(memos))
					}
					maps.Copy(task.Memos, memos)
				}
				task.State.Status = durable.TaskRunning
				task.State.Wake = wake
				task.State.Until = nil
				task.State.Signals = nil
				return task, tx.SaveTask(*task)
			}
		case durable.TaskWaiting:
			if !task.AbortRequested {
				ended, ready, err := h.waitReadyTx(tx, *task)
				if err != nil || !ready {
					return (*durable.RawTask)(nil), err
				}
				task.State.Status = durable.TaskRunning
				task.State.Wake = &durable.WakeReason{Reason: durable.WakeTasks, Ended: ended}
				task.State.On = nil
				task.State.Policy = ""
				return task, tx.SaveTask(*task)
			}
		case durable.TaskPending, durable.TaskRunning, durable.TaskTerminal:
		}
		task.State.Status = durable.TaskRunning
		if task.StartedAt == nil {
			task.StartedAt = new(h.now())
		} else if previous == durable.TaskRunning && !task.AbortRequested {
			task.Restarts++
		}
		return task, tx.SaveTask(*task)
	})
	if err != nil {
		return err
	}
	task, _ := result.(*durable.RawTask)
	if task == nil {
		return nil
	}
	if task.AbortRequested {
		return h.abortTask(*task)
	}
	if previous == durable.TaskRunning && task.AbandonOnRestart {
		return h.settleTask(commitCtx, task.ID, durable.TaskOutcome[durable.JSONValue]{Status: durable.OutcomeAborted, Reason: new("restart")})
	}
	if custom != nil && task.Restarts > 0 {
		limit := h.settings().RestartLimit
		if limit <= 0 {
			limit = 5
		}
		if float64(task.Restarts) >= limit {
			return h.settleTask(commitCtx, id, durable.TaskOutcome[any]{Status: durable.OutcomeFaulted, Error: &durable.TaskOutcomeError{Message: "task restart limit reached", Detail: durable.JSONObject{"reason": "restart_limit"}}})
		}
	}
	switch task.Kind {
	case GenerationTask.Kind():
		err = h.generate(ctx, *task)
	case ToolTask.Kind():
		err = h.runTool(ctx, *task, previous == durable.TaskRunning)
	case CompactionTask.Kind():
		err = h.compact(ctx, *task)
	default:
		if custom == nil {
			return nil
		}
		err = h.runCustom(ctx, *task, custom)
	}
	if err == nil || h.ctx.Err() != nil {
		return err
	}
	if current, readErr := h.GetTask(commitCtx, id); readErr == nil && current != nil && current.AbortRequested {
		return h.abortTask(*current)
	}
	if task.Kind == GenerationTask.Kind() {
		return errors.Join(err, h.endGeneration(commitCtx, *task, 0, RunFaulted, err.Error()))
	}
	return errors.Join(err, h.settleTask(commitCtx, id, durable.TaskOutcome[durable.JSONValue]{
		Status: durable.OutcomeFaulted, Error: &durable.TaskOutcomeError{Message: err.Error()},
	}))
}

func (h *harness) abortOwnedChildren(task durable.RawTask) error {
	children, err := scanAll(func(cursor durable.Cursor) (durable.Page[durable.RawTask, durable.Cursor], error) {
		return h.store.ScanTasks(h.ctx, durable.TaskQuery{ConversationID: &task.ConversationID}, 128, cursor)
	})
	if err != nil {
		return err
	}
	for _, child := range children {
		if child.Owner != nil && *child.Owner == task.ID && child.State.Status != durable.TaskTerminal {
			if _, err := h.AbortTask(h.ctx, child.ID); err != nil {
				return err
			}
		}
	}
	for _, child := range children {
		if child.Owner != nil && *child.Owner == task.ID && child.State.Status != durable.TaskTerminal {
			if _, err := h.WaitForTask(h.ctx, child.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h *harness) settleTask(ctx context.Context, id durable.TaskID, outcome durable.TaskOutcome[durable.JSONValue]) error {
	_, err := h.commit(ctx, func(tx durable.Tx) (any, error) {
		task, err := tx.Task(id)
		if err != nil || task == nil || task.State.Status == durable.TaskTerminal {
			return nil, err
		}
		return nil, finishTask(tx, task, outcome)
	})
	return err
}

func finishTask(tx durable.Tx, task *durable.RawTask, outcome durable.TaskOutcome[durable.JSONValue]) error {
	task.State = durable.TaskState[durable.JSONValue, durable.JSONValue]{Status: durable.TaskTerminal, Outcome: &outcome}
	task.EndedAt = new(now())
	return tx.SaveTask(*task)
}
func (h *harness) abortTask(task durable.RawTask) error {
	if err := h.abortOwnedChildren(task); err != nil {
		return err
	}
	switch task.Kind {
	case GenerationTask.Kind():
		return h.endGeneration(h.ctx, task, 0, RunAborted, "")
	case ToolTask.Kind():
		return h.abortTool(task)
	}
	def := h.options.Registry.Snapshot().Task(task.Kind)
	if def == nil || def.Version() != task.Version {
		return h.settleTask(h.ctx, task.ID, durable.TaskOutcome[any]{Status: durable.OutcomeOrphaned, Reason: new("unavailable task definition")})
	}
	if d, ok := def.(*TaskDefinition); ok && d.Abort != nil {
		if err := h.abortCustom(task, d); err != nil {
			if h.ctx.Err() != nil {
				return err
			}
			return errors.Join(err, h.settleTask(h.ctx, task.ID, durable.TaskOutcome[any]{Status: durable.OutcomeFaulted, Error: &durable.TaskOutcomeError{Message: err.Error()}}))
		}
	}
	return h.settleTask(h.ctx, task.ID, durable.TaskOutcome[any]{Status: durable.OutcomeAborted})
}
