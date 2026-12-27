package harness

import (
	"context"
	"errors"
	"fmt"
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
		for _, item := range state.Tasks {
			if status := item.Record.State.Status; status == durable.TaskPending || status == durable.TaskRunning {
				h.launch(item.Record.ID)
			}
		}
		if err := h.wait(h.ctx, changed); err != nil {
			return
		}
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
	commitCtx := context.WithoutCancel(ctx)
	result, err := h.commit(commitCtx, func(tx durable.Tx) (any, error) {
		task, err := tx.Task(id)
		if err != nil || task == nil || task.State.Status == durable.TaskTerminal {
			return (*durable.RawTask)(nil), err
		}
		previous = task.State.Status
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
	switch task.Kind {
	case GenerationTask.Kind():
		err = h.generate(ctx, *task)
	case ToolTask.Kind():
		err = h.runTool(ctx, *task, previous == durable.TaskRunning)
	case CompactionTask.Kind():
		err = h.compact(ctx, *task)
	default:
		err = fmt.Errorf("unavailable task kind %q", task.Kind)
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
	var owned []durable.TaskID
	for _, child := range children {
		if child.Owner != nil && *child.Owner == task.ID && child.State.Status != durable.TaskTerminal {
			owned = append(owned, child.ID)
			if _, err := h.AbortTask(h.ctx, child.ID); err != nil {
				return err
			}
		}
	}
	for _, id := range owned {
		if _, err := h.WaitForTask(h.ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (h *harness) abortTask(task durable.RawTask) error {
	if task.Kind == GenerationTask.Kind() {
		if err := h.abortOwnedChildren(task); err != nil {
			return err
		}
		return h.endGeneration(h.ctx, task, 0, RunAborted, "")
	}
	if task.Kind == ToolTask.Kind() {
		if err := h.abortOwnedChildren(task); err != nil {
			return err
		}
		return h.abortTool(task)
	}
	return h.settleTask(h.ctx, task.ID, durable.TaskOutcome[durable.JSONValue]{Status: durable.OutcomeAborted})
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
	task.EndedAt = new(float64(time.Now().UnixMilli()))
	return tx.SaveTask(*task)
}
