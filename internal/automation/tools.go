package automation

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
)

// ToolService owns source authority and atomic receipts for durable tool replay.
type ToolService struct {
	db         *sql.DB
	service    *Service
	wake       func(int64)
	userOrigin func(string) bool
	source     func(context.Context, *sqlc.Queries, engine.TaskContext) (sqlc.Session, sqlc.Submission, error)
}

func NewToolService(db *sql.DB, service *Service, wake func(int64)) *ToolService {
	return &ToolService{db: db, service: service, wake: wake}
}

// ForAccount binds the tool service to one runtime account and its source checks.
func (s *ToolService) ForAccount(user string, source func(context.Context, *sqlc.Queries, engine.TaskContext) (sqlc.Session, sqlc.Submission, error)) *ToolService {
	scoped := *s
	scoped.service, scoped.source = s.service.ForUser(user), source
	return &scoped
}

// ConfigureChannelOrigins binds the same user-route checks as the Task tools.
func (s *ToolService) ConfigureChannelOrigins(userOrigin func(string) bool) {
	s.userOrigin = userOrigin
}

func (s *ToolService) toolCaller(ctx context.Context, q *sqlc.Queries, c engine.TaskContext) (sqlc.Session, sqlc.Submission, error) {
	resolve := s.source
	if resolve == nil {
		resolve = session.ToolSource
	}
	conv, source, err := resolve(ctx, q, c)
	if err != nil {
		return conv, source, err
	}
	if s.source != nil && (conv.UserID != s.service.owner() || source.UserID != conv.UserID) {
		return conv, source, s.service.account.Denied
	}
	dreaming, err := session.InDream(ctx, q, conv)
	if err != nil {
		return conv, source, err
	}
	if dreaming || session.ToolInput(source, s.userOrigin) != db.SourceUser {
		return conv, source, fmt.Errorf("%w: automation tools require a user input in a non-dream session", ErrInvalid)
	}
	return conv, source, nil
}

func toolRun(r Run) ToolRun {
	return ToolRun{Outcome: r.Outcome, Summary: r.Summary, ChangeKey: r.ChangeKey, Duplicate: r.Duplicate, ID: r.ID, DueAt: r.DueAt, CreatedAt: r.CreatedAt, Status: r.Status, Reason: r.Reason, SessionID: r.SessionID}
}

func toolView(a Automation) ToolInfo {
	out := ToolInfo{Notification: a.Notification, ID: a.ID, Name: a.Name, Prompt: a.Prompt, Schedule: ToolSchedule(a.Schedule), TimeZone: a.TimeZone, Session: a.Session, TargetSessionID: a.TargetSessionID, Enabled: a.Enabled, Cwd: a.Cwd, RunnerID: a.RunnerID, NextRuns: a.NextRuns, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt}
	if a.LastRun != nil {
		out.LastRun = new(toolRun(*a.LastRun))
	}
	return out
}

func (s *ToolService) List(ctx context.Context, c engine.TaskContext) ([]ToolInfo, error) {
	conv, _, err := s.toolCaller(ctx, s.service.q, c)
	if err != nil {
		return nil, err
	}
	rows, err := s.service.List(ctx, conv.BotID)
	if err != nil {
		return nil, err
	}
	out := make([]ToolInfo, len(rows))
	for i, a := range rows {
		out[i] = toolView(a)
		out[i].Prompt = ""
	}
	return out, nil
}

func (s *ToolService) Get(ctx context.Context, c engine.TaskContext, id string) (ToolInfo, error) {
	conv, _, err := s.toolCaller(ctx, s.service.q, c)
	if err != nil {
		return ToolInfo{}, err
	}
	a, err := s.service.Get(ctx, conv.BotID, id)
	if err != nil {
		return ToolInfo{}, err
	}
	runs, err := s.service.Runs(ctx, conv.BotID, id, 10)
	if err != nil {
		return ToolInfo{}, err
	}
	out := toolView(a)
	out.Runs = make([]ToolRun, len(runs))
	for i, r := range runs {
		out.Runs[i] = toolRun(r)
	}
	return out, nil
}

// operation returns a committed result before checking liveness. Run uses it
// before network I/O as well as under the writer, where the final check belongs.
func (s *ToolService) operation(ctx context.Context, q *sqlc.Queries, c engine.TaskContext, action string, out any) (sqlc.Session, string, bool, error) {
	if c.Key == "" || !strings.HasPrefix(c.Key, c.BotID+"/") {
		return sqlc.Session{}, "", false, invalid("a durable tool key is required")
	}
	conv, source, err := s.toolCaller(ctx, q, c)
	if err != nil {
		return conv, source.ID, false, err
	}
	prior, err := q.GetOperation(ctx, sqlc.GetOperationParams{UserID: conv.UserID, Key: c.Key})
	if err == nil {
		if prior.BotID != conv.BotID || prior.SessionID != conv.ID || prior.SourceRequestID != source.ID || prior.Action != action {
			return conv, source.ID, false, invalid("tool key belongs to another operation")
		}
		return conv, source.ID, true, json.Unmarshal([]byte(prior.Result), out)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return conv, source.ID, false, err
	}
	if err := session.CheckToolWrite(ctx, q, conv, source); err != nil {
		return conv, source.ID, false, errors.Join(ErrInvalid, err)
	}
	return conv, source.ID, false, nil
}

// mutate returns the committed result even when replay occurs after input settlement.
// A new mutation must still have an active source; the writer lock orders it with Stop.
func (s *ToolService) mutate(ctx context.Context, c engine.TaskContext, action string, invoke func(*Service, sqlc.Session) (any, error), out any) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.service.q.WithTx(tx)
	if err = q.LockOperations(ctx); err != nil {
		return err
	}
	conv, sourceID, replay, err := s.operation(ctx, q, c, action, out)
	if err != nil || replay {
		return err
	}
	local := *s.service.ForUser(conv.UserID)
	local.q, local.Changes = q, nil
	local.enqueue = func(ctx context.Context, in session.AutomationInput) (session.AutomationInputResult, error) {
		return session.StoreAutomationInput(ctx, q, in, local.account)
	}
	result, err := invoke(&local, conv)
	if err != nil {
		return err
	}
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if _, err = q.CreateOperation(ctx, sqlc.CreateOperationParams{UserID: conv.UserID, Key: c.Key, BotID: conv.BotID, SessionID: conv.ID, SourceRequestID: sourceID, Action: action, Result: string(data)}); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.service.ForUser(conv.UserID).changed()
	if run, ok := result.(ToolRun); ok {
		if run.SessionID != 0 {
			s.wake(run.SessionID)
		} else if s.service.wakeOutbox != nil {
			s.service.wakeOutbox(ctx, run.ID)
		}
	}
	return json.Unmarshal(data, out)
}

func applyPatch(in *Input, p ToolPatch) {
	if p.Notification != nil {
		in.Notification = p.Notification
	}
	if p.Name != nil {
		in.Name = *p.Name
	}
	if p.Prompt != nil {
		in.Prompt = *p.Prompt
	}
	if p.Schedule != nil {
		in.Schedule = Schedule(*p.Schedule)
	}
	if p.TimeZone != nil {
		in.TimeZone = *p.TimeZone
	}
	if p.Session != nil {
		in.Session = *p.Session
		if in.Session != "session" {
			in.TargetSessionID = 0
		}
	}
	if p.TargetSessionID != nil {
		in.TargetSessionID = *p.TargetSessionID
	}
	if p.Enabled != nil {
		in.Enabled = *p.Enabled
	}
	// A change of Runner clears the working directory.
	if p.RunnerID != nil {
		if *p.RunnerID != in.RunnerID {
			in.Cwd = ""
		}
		in.RunnerID = *p.RunnerID
	}
	if p.Cwd != nil {
		in.Cwd = *p.Cwd
	}
}

func (s *ToolService) Create(ctx context.Context, c engine.TaskContext, p ToolPatch) (ToolInfo, error) {
	var out ToolInfo
	// The Automation uses the Session's Runner and working directory.
	input := func(svc *Service, conv sqlc.Session) Input {
		patch := p
		if patch.RunnerID != nil {
			if resolved, err := svc.checkRunner(ctx, *patch.RunnerID, ""); err == nil {
				patch.RunnerID = &resolved
			}
		}
		in := Input{Enabled: true, Session: "new", Notification: &Notification{Mode: "none"}}
		if svc.account == nil || svc.account.Host(ctx, svc.q, conv.UserID, conv.BotID) == nil {
			in.Cwd, in.RunnerID, in.Notification.Mode = conv.Cwd, conv.RunnerID, "default"
		}
		applyPatch(&in, patch)
		return in
	}
	conv, _, replay, err := s.operation(ctx, s.service.q, c, "create", &out)
	if err != nil || replay {
		return out, err
	}
	resolve := s.prepareProject(ctx, conv.BotID, input(s.service, conv), sqlc.Automation{Cwd: conv.Cwd, RunnerID: conv.RunnerID})
	err = s.mutate(ctx, c, "create", func(local *Service, conv sqlc.Session) (any, error) {
		if p.ID != "" || p.Name == nil || p.Prompt == nil || p.Schedule == nil || p.TimeZone == nil {
			return nil, invalid("name, prompt, schedule and explicit timeZone are required")
		}
		local.resolveProject = resolve
		a, err := local.create(ctx, conv.BotID, input(local, conv))
		return toolView(a), err
	}, &out)
	return out, err
}

func (s *ToolService) Update(ctx context.Context, c engine.TaskContext, p ToolPatch) (ToolInfo, error) {
	var out ToolInfo
	conv, _, replay, err := s.operation(ctx, s.service.q, c, "update", &out)
	if err != nil || replay {
		return out, err
	}
	saved, err := s.service.Get(ctx, conv.BotID, p.ID)
	if err != nil {
		return out, err
	}
	apply := func(svc *Service, base Input, currentRunner string) Input {
		patch := p
		if patch.RunnerID != nil {
			if resolved, err := svc.checkRunner(ctx, *patch.RunnerID, currentRunner); err == nil {
				patch.RunnerID = &resolved
			}
		}
		applyPatch(&base, patch)
		return base
	}
	in := apply(s.service, saved.Input, saved.RunnerID)
	resolve := s.prepareProject(ctx, conv.BotID, in, sqlc.Automation{Cwd: saved.Cwd, RunnerID: saved.RunnerID})
	err = s.mutate(ctx, c, "update", func(local *Service, conv sqlc.Session) (any, error) {
		a, err := local.Get(ctx, conv.BotID, p.ID)
		if err != nil {
			return nil, err
		}
		in := apply(local, a.Input, a.RunnerID)
		local.resolveProject = resolve
		a, err = local.update(ctx, conv.BotID, p.ID, in)
		return toolView(a), err
	}, &out)
	return out, err
}

// prepareProject checks a changed cwd before the transaction, because the check can open a
// remote Runner and the transaction holds the writer lock. The transaction gets the result
// only for the same Runner and path, so a concurrent change cannot save an unchecked path.
func (s *ToolService) prepareProject(ctx context.Context, botID string, in Input, saved sqlc.Automation) func(context.Context, string, string, string) (string, error) {
	if err := s.service.checkInput(ctx, botID, in); err != nil {
		return func(context.Context, string, string, string) (string, error) { return "", err }
	}
	resolved, checkErr := s.service.checkRunner(ctx, in.RunnerID, saved.RunnerID)
	if checkErr != nil {
		return func(_ context.Context, _, _, _ string) (string, error) {
			return "", checkErr
		}
	}
	in.RunnerID = resolved
	in.Cwd = strings.TrimSpace(in.Cwd)
	cwd, err := s.service.project(ctx, botID, in, saved)
	return func(_ context.Context, _, runnerID, path string) (string, error) {
		if runnerID != in.RunnerID || path != in.Cwd {
			return "", invalid("the Runner or project changed during the call; try again")
		}
		return cwd, err
	}
}

func (s *ToolService) Run(ctx context.Context, c engine.TaskContext, id string) (ToolRun, error) {
	var out ToolRun
	conv, _, replay, err := s.operation(ctx, s.service.q, c, "run", &out)
	if err != nil || replay {
		return out, err
	}
	// The Runner check does network I/O. The tool does it before the transaction
	// and the input transaction compares the Runner again. The transaction checks
	// if the Automation exists so a retry of a stored call can still replay.
	row, preErr := s.service.get(ctx, conv.BotID, id)
	var input session.AutomationInput
	if preErr == nil {
		input, preErr = s.service.preflight(ctx, row, false)
	}
	err = s.mutate(ctx, c, "run", func(local *Service, _ sqlc.Session) (any, error) {
		if preErr != nil {
			return nil, preErr
		}
		r, err := local.admit(ctx, input, sql.NullInt64{})
		return toolRun(r), err
	}, &out)
	return out, err
}
