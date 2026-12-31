package harness

import (
	"context"
	"fmt"

	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/env"
)

// TaskDefinition is registered globally by name. Checkpoints contain a string phase.
type TaskDefinition struct {
	Name     string
	Revision int
	Start    func(input any) (durable.JSONObject, error)
	Phases   map[string]TaskPhase
	Migrate  func(input any, checkpoint durable.JSONObject, from int) (any, durable.JSONObject, error)
	Abort    func(context.Context, durable.RawTask, TaskRuntime) error
}

// A phase runs outside storage locks. Its returned change and the next state commit together.
type TaskPhase func(context.Context, durable.RawTask, TaskRuntime) (TaskChange, error)
type TaskChange func(durable.Tx) (durable.TaskState[any, any], error)
type TaskRuntime interface {
	HookAPI
	GetTask(context.Context, durable.TaskID) (*durable.RawTask, error)
	WaitForTask(context.Context, durable.TaskID) (durable.SettledTask[any], error)
	Memo(context.Context, string) (any, bool, error)
	MemoCandidate(context.Context, string, any) (any, error)
	ReadSignalErased(context.Context, durable.AnySignalSource, string) (*durable.ErasedSignalState, error)
	Agent(context.Context) (durable.Agent, error)
	Env(context.Context) (env.ExecutionEnv, error)
	Models() durable.Models
	Now() float64
	SetTimer() durable.SetTimer
	OwnedTasks(context.Context) ([]durable.RawTask, error)
	AbortOwned(context.Context, durable.TaskID) error
}

func (d *TaskDefinition) Kind() string { return d.Name }
func (d *TaskDefinition) Version() int { return d.Revision }
func (d *TaskDefinition) Initial(input any) (any, error) {
	cp, err := d.Start(input)
	if err != nil {
		return nil, err
	}
	_, err = d.phase(cp)
	return cp, err
}
func (d *TaskDefinition) phase(value any) (TaskPhase, error) {
	cp, _ := value.(durable.JSONObject)
	name, _ := cp["phase"].(string)
	fn := d.Phases[name]
	if fn == nil {
		return nil, fmt.Errorf("unknown phase %q for %s", name, d.Name)
	}
	return fn, nil
}
func (a hookAPI) Agent(ctx context.Context) (durable.Agent, error) {
	agent, _, err := a.agent(ctx, a.ConversationID())
	return agent, err
}
func (a hookAPI) Models() durable.Models {
	deps, err := a.preparedDependencies(a.ConversationID())
	if err != nil {
		return nil
	}
	return deps.Models
}
func (a hookAPI) Now() float64 { return a.now() }
func (a hookAPI) Env(ctx context.Context) (env.ExecutionEnv, error) {
	if a.options.Env == nil {
		return nil, nil
	}
	agent, err := a.Agent(ctx)
	if err != nil {
		return nil, err
	}
	return a.options.Env(ctx, EnvTarget{ConversationID: a.ConversationID(), Cwd: agent.Cwd, Read: a})
}
func (a hookAPI) OwnedTasks(ctx context.Context) ([]durable.RawTask, error) {
	tasks, err := scanAll(func(cursor durable.Cursor) (durable.Page[durable.RawTask, durable.Cursor], error) {
		return a.store.ScanTasks(ctx, durable.TaskQuery{ConversationID: &a.task.ConversationID}, 128, cursor)
	})
	var owned []durable.RawTask
	for _, t := range tasks {
		if t.Owner != nil && *t.Owner == a.TaskID() {
			owned = append(owned, t)
		}
	}
	return owned, err
}
func (a hookAPI) AbortOwned(ctx context.Context, id durable.TaskID) error {
	t, err := a.GetTask(ctx, id)
	if err != nil {
		return err
	}
	if t == nil || t.Owner == nil || *t.Owner != a.TaskID() {
		return fmt.Errorf("task %d is not owned by %d", id, a.TaskID())
	}
	_, err = a.AbortTask(ctx, id)
	return err
}
func (h *harness) blockedBy(task durable.RawTask, def durable.AnyTask) string {
	if task.AbortRequested || task.State.Status == durable.TaskCompleting || task.State.Status == durable.TaskTerminal {
		return ""
	}
	return h.definitionBlock(task, def)
}

func (h *harness) definitionBlock(task durable.RawTask, def durable.AnyTask) string {
	if def == nil {
		return "missing_task"
	}
	d, custom := def.(*TaskDefinition)
	if !custom {
		return ""
	}
	if task.Version > d.Revision {
		return "task_too_old"
	}
	if task.Version < d.Revision {
		failed, _ := h.failedMigration.Load(task.ID)
		if d.Migrate == nil || failed == d {
			return "migration_failed"
		}
	}
	return ""
}
func (h *harness) runCustom(ctx context.Context, task durable.RawTask, d *TaskDefinition) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("task %s panicked: %v", task.Kind, v)
		}
	}()
	if task.State.Checkpoint == nil {
		return fmt.Errorf("missing checkpoint for %s", task.Kind)
	}
	phase, err := d.phase(*task.State.Checkpoint)
	if err != nil {
		return err
	}
	change, err := phase(ctx, task, hookAPI{h, task})
	if err != nil {
		return err
	}
	if change == nil {
		return fmt.Errorf("task %s returned no change", task.Kind)
	}
	_, err = h.commit(ctx, func(tx durable.Tx) (any, error) {
		current, err := tx.Task(task.ID)
		if err != nil {
			return nil, err
		}
		if current == nil || current.AbortRequested || current.State.Status != durable.TaskRunning {
			return nil, context.Canceled
		}
		next, err := change(tx)
		if err != nil {
			return nil, err
		}
		switch next.Status {
		case durable.TaskRunning, durable.TaskCompleting:
			return nil, fmt.Errorf("state %q is reserved for the scheduler", next.Status)
		case durable.TaskTerminal:
			if next.Outcome == nil {
				return nil, fmt.Errorf("missing task outcome")
			}
			next.Status = durable.TaskCompleting
		case durable.TaskPending, durable.TaskWaiting, durable.TaskSleeping:
			if next.Checkpoint == nil {
				return nil, fmt.Errorf("missing checkpoint")
			}
			if _, err := d.phase(*next.Checkpoint); err != nil {
				return nil, err
			}
			if next.Status == durable.TaskWaiting && len(next.On) == 0 {
				return nil, fmt.Errorf("empty wait set")
			}
			if next.Status == durable.TaskSleeping && next.Until == nil && len(next.Signals) == 0 {
				return nil, fmt.Errorf("missing wake condition")
			}
		default:
			return nil, fmt.Errorf("invalid task transition %q", next.Status)
		}
		current.State = next
		current.Restarts = 0
		return nil, tx.SaveTask(*current)
	})
	return err
}

func migrateTask(d *TaskDefinition, t *durable.RawTask) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("migration of %s panicked: %v", t.Kind, v)
		}
	}()
	cp, _ := (*t.State.Checkpoint).(durable.JSONObject)
	input, next, err := d.Migrate(t.Input, cp, t.Version)
	if err != nil {
		return err
	}
	if _, err = d.phase(next); err != nil {
		return err
	}
	t.Input, t.Version, t.State.Checkpoint = input, d.Revision, new(any(next))
	return nil
}

func (h *harness) abortCustom(t durable.RawTask, d *TaskDefinition) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("abort of %s panicked: %v", t.Kind, v)
		}
	}()
	return d.Abort(h.ctx, t, hookAPI{h, t})
}
func (a hookAPI) SetTimer() durable.SetTimer { return a.options.SetTimer }
