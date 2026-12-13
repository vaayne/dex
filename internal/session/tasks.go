package session

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strings"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
	tasksvc "github.com/recally-io/dex/internal/task"
)

// ErrTaskConflict means the selected Task does not match the question.
var ErrTaskConflict = errors.New("the question belongs to different work; select the matching Task or send a note")

func taskForInput(ctx context.Context, q *sqlc.Queries, id string) (string, error) {
	taskID, err := q.TaskForInput(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return taskID, err
}

// bindTaskChild uses the dispatch receipt, never a late link, as the source of scope.
func bindTaskChild(ctx context.Context, q *sqlc.Queries, l *tasksvc.Ledger, parent, child sqlc.Session, sourceID, turn string, now int64) error {
	parent, err := q.GetSession(ctx, parent.ID)
	if err != nil {
		return err
	}

	if parent.ScopeRole == "" {
		if child.ScopeRole != "" {
			return ErrTaskConflict
		}
		return nil
	}
	if parent.ScopeRole != tasksvc.RoleDelivery && parent.ScopeRole != tasksvc.RoleWorker {
		return ErrTaskConflict
	}
	t, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: sourceID, SessionID: parent.ID})
	if err != nil {
		return err
	}
	if child.ScopeRole == "" {
		if err := tasksvc.ScopeSession(ctx, q, child.ID, t, tasksvc.RoleWorker); err != nil {
			return err
		}
	} else if child.ScopeRole != tasksvc.RoleWorker || child.ScopeTaskID.String != t.ID || child.ScopeGeneration != t.Generation {
		return ErrTaskConflict
	}
	if err := tasksvc.BindInput(ctx, q, turn); err != nil {
		return err
	}
	return l.LinkSession(ctx, tasksvc.System, t, child.ID, false, now)
}

func taskForMessage(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, m Message) (string, error) {
	selected := m.TaskID
	if _, ok := tasksvc.ParseKey(selected); ok {
		task, err := tasksvc.Lookup(ctx, q, selected)
		if err != nil {
			return "", err
		}
		selected = task.ID
	}
	if conv.ScopeRole != "" {
		if !conv.ScopeTaskID.Valid || selected != "" && selected != conv.ScopeTaskID.String {
			return "", ErrTaskConflict
		}
		selected = conv.ScopeTaskID.String
	}
	if m.AnswersQuestion == "" {
		return selected, nil
	}
	linked, err := q.TaskForQuestion(ctx, sqlc.TaskForQuestionParams{QuestionID: m.AnswersQuestion, SessionID: conv.ID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if selected != "" && selected != linked {
		return "", ErrTaskConflict
	}
	return linked, nil
}

// promoteTaskQuestion opens the oldest settled Task question and queues its delivery in the same transaction.
func promoteTaskQuestion(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, now int64) error {
	question, err := q.PromoteQueuedQuestion(ctx, conv.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	source, err := q.GetSubmission(ctx, question.SourceSubmissionID)
	if err != nil {
		return err
	}
	_, err = writeOutboxOnSettle(ctx, q, source, conv, engine.Outcome{Status: "done", Answer: source.Answer.String}, now)
	return err
}

// ConfigureTasks binds Task entry notifications before the session service starts.
func (s *Service) ConfigureTasks(tasks *tasksvc.Service) {
	s.tasks = tasks
}

func recordTaskMessage(ctx context.Context, q *sqlc.Queries, l *tasksvc.Ledger, conv sqlc.Session, taskID string, m Message, now int64) error {
	t, err := q.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	switch {
	case conv.ScopeRole != "":
		if err := tasksvc.BindInput(ctx, q, m.ID); err != nil {
			if errors.Is(err, tasksvc.ErrConflict) {
				return ErrTaskConflict
			}
			return err
		}
	case m.AnswersQuestion != "":
		// Legacy questions remain answerable in their original context. No Task authority follows.
		if err := q.AssociateTaskInput(ctx, sqlc.AssociateTaskInputParams{SubmissionID: m.ID, TaskID: taskID}); err != nil {
			return err
		}
	default:
		return ErrTaskConflict
	}
	return l.RecordOwnerMessage(ctx, t, m.Content, now)
}

// TaskToolScope binds the Owner's exact approval to the persisted Task and to
// the effective execution target, including the enrollment fingerprint.
type TaskToolScope struct {
	TaskID         string `json:"taskId"`
	TaskKey        string `json:"taskKey"`
	Generation     int64  `json:"generation"`
	SessionID      int64  `json:"sessionId"`
	Runner         string `json:"runner"`
	RunnerRevision int64  `json:"runnerRevision"`
	Enrollment     string `json:"enrollment"`
	Project        string `json:"project"`
	Selection      string `json:"selection"`
	Workspace      string `json:"workspace"`
	Arguments      string `json:"arguments"`
	Effect         string `json:"effect"`
}

func taskToolScope(ctx context.Context, q *sqlc.Queries, r engine.TaskContext, arguments, effect string) (TaskToolScope, error) {
	conv, source, err := liveToolSource(ctx, q, r)
	if err != nil {
		return TaskToolScope{}, err
	}
	t, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: source.ID, SessionID: conv.ID})
	if err != nil || conv.ScopeRole != tasksvc.RoleDelivery {
		return TaskToolScope{}, errors.Join(ErrTaskConflict, err)
	}
	id, rev, err := monitorRunner(ctx, q, conv)
	if err != nil {
		return TaskToolScope{}, err
	}
	enrollment, err := q.GetRunnerCredential(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return TaskToolScope{TaskID: t.ID, TaskKey: tasksvc.FormatKey(t.Number), Generation: t.Generation,
		SessionID: conv.ID, Runner: id, RunnerRevision: rev, Enrollment: enrollment, Selection: conv.Cwd,
		Arguments: arguments, Effect: effect}, err
}

// Resolve the effective target without a control write transaction. At claim
// time the writer rechecks the selection and enrollment from this snapshot.
func (s *Service) resolveTaskToolScope(ctx context.Context, r engine.TaskContext, args, effect string) (TaskToolScope, runner.Kind, error) {
	scope, err := taskToolScope(ctx, s.q, r, args, effect)
	if err != nil {
		return scope, "", err
	}
	if scope.Enrollment != "" {
		ctx = runner.RequireEnrollment(ctx, scope.Enrollment)
	}
	exec, workspace, kind, release, err := s.engine.ExecEnv(ctx, r.BotID, scope.Runner, scope.Selection, nil)
	if err != nil {
		return scope, kind, err
	}
	defer release()
	scope.Project, scope.Workspace = exec.Cwd(), workspace
	if !runner.IsAbsPath(scope.Project) || !runner.IsAbsPath(scope.Workspace) {
		return scope, kind, errMonitorTarget
	}
	if project, ok := engine.AcpProjectForTool(ctx); ok && (project.RunnerID != scope.Runner || project.Cwd != scope.Project) {
		return scope, kind, errors.New("task command target does not match this ACP turn; select the exact project and try in the next turn")
	}
	return scope, kind, nil
}

func checkTaskToolScope(ctx context.Context, q *sqlc.Queries, r engine.TaskContext, bound TaskToolScope) error {
	actual, err := taskToolScope(ctx, q, r, bound.Arguments, bound.Effect)
	actual.Project, actual.Workspace = bound.Project, bound.Workspace
	if err != nil || actual != bound {
		return errors.Join(errMonitorTarget, err)
	}
	return nil
}

// taskEffect signs the typed arguments the tool consumes. The gate also binds
// the digest of the full validated call. No vault, env or model-selected path.
func taskEffect(command string, args any) (string, string, error) {
	digest, err := engine.ArgumentsDigest(args)
	if err != nil {
		return "", "", err
	}
	effect, err := engine.ArgumentsDigest(strings.TrimSpace(command))
	return digest, effect, err
}

func checkTaskEffectArgs(args map[string]any) (string, string, error) {
	data, err := json.Marshal(args, json.Deterministic(true))
	if err != nil {
		return "", "", err
	}
	var a createMonitorArgs
	if err := json.Unmarshal(data, &a); err != nil {
		return "", "", err
	}
	if a.Vault || len(a.Env) != 0 || a.Cwd != "" {
		return "", "", tasksvc.ErrForbidden
	}
	switch a.Type {
	case "process":
		if a.Command == "" || a.Wake == "lines" || a.Timeout > 3600 {
			return "", "", tasksvc.ErrForbidden
		}
		return taskEffect(a.Command, ProcessStartArgs{Command: a.Command, Wake: a.Wake, Timeout: a.Timeout, Label: a.Label})
	case "event", "reminder":
		if a.Command != "" {
			return "", "", tasksvc.ErrForbidden
		}
		return "", "", nil
	case "check":
		if a.Command == "" || a.MaxRuns > 1 && a.ExpiresAt == "" {
			return "", "", tasksvc.ErrForbidden
		}
		a.CheckCommand = a.Command
		return taskEffect(a.Command, a.MonitorSetArgs)
	}
	return "", "", tasksvc.ErrForbidden
}

// CheckTaskTool denies unsafe or uninspectable effects. Effects which can be
// bound and checked at use instead return the scope to use in an Owner question.
func (s *Service) CheckTaskTool(ctx context.Context, call engine.GateCall) (*TaskToolScope, string, error) {
	ref := call.Ref()
	conv, err := s.q.GetSessionByExecution(ctx, sqlc.GetSessionByExecutionParams{BotID: ref.BotID, ExecutionID: sql.NullInt64{Int64: ref.ID, Valid: true}})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil // Engine-owned conversations do not have a business Session.
	}
	if err != nil || conv.ScopeRole == "" {
		return nil, "", err
	}
	r, err := call.Context(ctx)
	if err != nil {
		return nil, "", err
	}
	for _, id := range append(r.RunInputIDs, r.SourceRequestID) {
		if _, err := s.q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: id, SessionID: conv.ID}); errors.Is(err, sql.ErrNoRows) {
			return nil, "The Task scope is no longer current. Nothing ran.", nil
		} else if err != nil {
			return nil, "", err
		}
	}
	if !call.Nested {
		switch call.Tool {
		case "task_read", "task_list", "ask_user", "monitor_list", "tool_search":
			return nil, "", nil
		case "task_post", "session_new", "session_fork", "session_send", "session_report":
			if conv.ScopeRole == tasksvc.RoleDelivery || conv.ScopeRole == tasksvc.RoleWorker {
				return nil, "", nil
			}
		case "task_update", "task_split", "monitor_stop":
			if conv.ScopeRole == tasksvc.RoleDelivery {
				return nil, "", nil
			}
		case "task_review":
			if conv.ScopeRole == tasksvc.RoleReview {
				return nil, "", nil
			}
		case "monitor_create":
			if conv.ScopeRole != tasksvc.RoleDelivery {
				break
			}
			args, effect, err := checkTaskEffectArgs(call.Arguments)
			if errors.Is(err, tasksvc.ErrForbidden) {
				return nil, "The Task cannot use vault or environment overrides, change the command project, or request an unbounded effect. Nothing ran.", nil
			}
			if err != nil || effect == "" {
				return nil, "", err
			}
			scope, _, err := s.resolveTaskToolScope(ctx, r, args, effect)
			return &scope, "", err
		}
	}
	return nil, "This tool is not authorized in this Task Session. Nothing ran.", nil
}

// taskEffectApproval reads the durable claim, not the current Owner question.
func taskEffectApproval(ctx context.Context, q *sqlc.Queries, key string) (*TaskToolScope, error) {
	claim, err := q.TaskApprovalForCall(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errMonitorTarget
	}
	if err != nil {
		return nil, err
	}
	a, err := approvalOf(claim)
	if err != nil || a.Scope == nil {
		return nil, errMonitorTarget
	}
	return a.Scope, nil
}

// claimedTaskTarget checks the current persisted target for a previously approved effect.
// Process callbacks additionally check the command's resolved Cwd against Project.
func claimedTaskTarget(ctx context.Context, q *sqlc.Queries, key string, c sqlc.Session, t sqlc.Task, runnerID string, revision int64) (*TaskToolScope, error) {
	a, err := taskEffectApproval(ctx, q, key)
	if err != nil {
		return nil, err
	}
	if a.SessionID != c.ID || a.TaskID != t.ID || a.Generation != t.Generation || a.Runner != runnerID ||
		a.RunnerRevision != revision || a.Selection != c.Cwd || a.Project == "" || a.Workspace == "" {
		return nil, errMonitorTarget
	}
	enrollment, err := q.GetRunnerCredential(ctx, runnerID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if a.Enrollment != enrollment {
		return nil, errMonitorTarget
	}
	return a, nil
}

// claimTaskEffect is called in the actual work registration transaction. A
// gate receipt alone cannot launch work, and a claimed effect is not replayed.
func claimTaskEffect(ctx context.Context, q *sqlc.Queries, r engine.TaskContext, actual TaskToolScope) error {
	if err := checkTaskToolScope(ctx, q, r, actual); err != nil {
		return err
	}
	row, err := q.GetCurrentQuestion(ctx, actual.SessionID)
	if err != nil {
		return err
	}
	stored, err := approvalOf(row)
	if err != nil || stored.Scope == nil || *stored.Scope != actual || stored.Tool != "monitor_create" || stored.UsedBy != r.Key ||
		row.Outcome.String != toolOutcome("monitor_create", true) {
		return tasksvc.ErrForbidden
	}
	prior, err := q.PriorTaskEffect(ctx, sqlc.PriorTaskEffectParams{TaskID: actual.TaskID, Effect: actual.Effect, Key: r.Key})
	if err != nil || prior {
		return errors.Join(tasksvc.ErrForbidden, err)
	}
	n, err := q.ClaimTaskToolUse(ctx, sqlc.ClaimTaskToolUseParams{ID: row.ID, Key: r.Key})
	if err == nil && n != 1 {
		err = tasksvc.ErrForbidden
	}
	return err
}
