// Package tools implements the task_* tools for non-Dream Sessions.
package tools

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
	tasksvc "github.com/vaayne/dex/internal/task"
)

// ErrInvalid means the tool call cannot change this Task. The message tells the model why.
var ErrInvalid = errors.New("invalid task tool call")

// Service checks the caller and applies each change with its replay record in one transaction.
type Service struct {
	Artifacts         *artifact.Service
	db                *sql.DB
	q                 *sqlc.Queries
	now               func() time.Time
	tasks             *tasksvc.Service
	channelUserOrigin func(string) bool
	copyAttachment    func(context.Context, engine.TaskContext, string, string) (string, error)
}

func New(conn *sql.DB) *Service {
	return &Service{db: conn, q: sqlc.New(conn), now: time.Now}
}

// ConfigureTasks binds Task entry notifications before the tools start.
func (s *Service) ConfigureTasks(tasks *tasksvc.Service) {
	s.tasks = tasks
}

// ConfigureChannelOrigins binds the owner of channel origin rules before the tools start.
func (s *Service) ConfigureChannelOrigins(userOrigin func(string) bool) {
	s.channelUserOrigin = userOrigin
}

// ConfigureAttachmentCopy binds the upload transfer to the caller's Runner.
func (s *Service) ConfigureAttachmentCopy(transfer func(context.Context, engine.TaskContext, string, string) (string, error)) {
	s.copyAttachment = transfer
}

// Handlers binds the engine tools to this service.
func (s *Service) Handlers() TaskTools {
	return TaskTools{List: s.List, Read: s.Read, New: s.New, Update: s.Update, Post: s.Post}
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

// caller returns the writable conversation and its authenticated source input.
func caller(ctx context.Context, q *sqlc.Queries, c engine.TaskContext) (sqlc.Session, sqlc.Submission, error) {
	conv, source, err := session.ToolSource(ctx, q, c)
	if err != nil {
		return conv, source, err
	}
	if dreaming, err := session.InDream(ctx, q, conv); err != nil || dreaming {
		return conv, source, cmp.Or(err, invalid("Tasks cannot run in dream sessions"))
	}
	return conv, source, nil
}

// lookupTask resolves a Task by UUID or Board key.
func lookupTask(ctx context.Context, q *sqlc.Queries, id string) (sqlc.Task, error) {
	task, err := tasksvc.Lookup(ctx, q, id)
	if errors.Is(err, sql.ErrNoRows) {
		err = invalid("no Task has this ID or key; call task_list")
	}
	return task, err
}

// Use the same identity checks before probing a Runner and after taking the writer.
func replay[R any](ctx context.Context, q *sqlc.Queries, c engine.TaskContext, sessionID int64, action string) (R, bool, error) {
	var out R
	prior, err := q.GetOperation(ctx, c.Key)
	if errors.Is(err, sql.ErrNoRows) {
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	if !strings.HasPrefix(c.Key, c.BotID+"/") || prior.BotID != c.BotID || prior.SessionID != sessionID || prior.SourceRequestID != c.SourceRequestID || prior.Action != action {
		return out, false, invalid("the tool key belongs to another operation")
	}
	err = json.Unmarshal([]byte(prior.Result), &out)
	return out, true, err
}

// mutate commits the change, its wake pointers, and its replay result together.
func mutate[R any](ctx context.Context, s *Service, c engine.TaskContext, action string, change func(*sqlc.Queries, *tasksvc.Ledger, tasksvc.Actor, string, int64) (R, error)) (R, error) {
	var zero R
	if c.Key == "" || !strings.HasPrefix(c.Key, c.BotID+"/") {
		return zero, invalid("a durable tool key is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if err := q.LockTaskWriter(ctx); err != nil {
		return zero, err
	}
	conv, source, err := caller(ctx, q, c)
	if err != nil {
		return zero, err
	}
	if prior, ok, err := replay[R](ctx, q, c, conv.ID, action); ok || err != nil {
		return prior, err
	}
	if conv.AbortPending != 0 {
		return zero, fmt.Errorf("%w: the source Session is stopping", tasksvc.ErrForbidden)
	}
	if err := session.CheckWorkWrite(ctx, q, conv, source); err != nil {
		return zero, errors.Join(tasksvc.ErrForbidden, err)
	}
	actor, err := tasksvc.BotForInput(ctx, q, conv, source, c.RunInputIDs...)
	if err != nil {
		return zero, err
	}
	ledger := tasksvc.NewLedger(q)
	ledger.Artifacts = s.Artifacts
	result, err := change(q, ledger, actor, session.ToolInput(source, s.channelUserOrigin), s.now().UnixMilli())
	if err != nil {
		return zero, err
	}
	data, err := json.Marshal(result)
	if err != nil {
		return zero, err
	}
	if _, err := q.CreateOperation(ctx, sqlc.CreateOperationParams{Key: c.Key, BotID: c.BotID, SessionID: conv.ID, SourceRequestID: source.ID, Action: action, Result: string(data)}); err != nil {
		return zero, err
	}
	if err := tx.Commit(); err != nil {
		return zero, err
	}
	s.tasks.Notify(ledger)
	return result, nil
}

func (s *Service) New(ctx context.Context, c engine.TaskContext, a TaskNewArgs) (TaskInfo, error) {
	assignee := c.BotID
	if a.AssigneeBotID != nil {
		assignee = *a.AssigneeBotID
	}
	var prepared *tasksvc.WorkdirChange
	if a.Workdir != nil {
		conv, src, err := caller(ctx, s.q, c)
		if err != nil {
			return TaskInfo{}, err
		}
		if info, ok, err := replay[TaskInfo](ctx, s.q, c, conv.ID, "new"); ok || err != nil {
			return info, err
		}
		if err := session.CheckWorkWrite(ctx, s.q, conv, src); err != nil {
			return TaskInfo{}, errors.Join(tasksvc.ErrForbidden, err)
		}
		if !a.Project.Matches(conv.ProjectID) {
			return TaskInfo{}, tasksvc.ErrForbidden
		}
		probeBot := assignee
		if a.AssigneeBotID == nil {
			probeBot = conv.BotID
		}
		prepared, err = s.tasks.PrepareWorkdir(ctx, probeBot, *a.Workdir, nil)
		if err != nil {
			return TaskInfo{}, err
		}
	}
	return mutate(ctx, s, c, "new", func(_ *sqlc.Queries, l *tasksvc.Ledger, actor tasksvc.Actor, source string, now int64) (TaskInfo, error) {
		task, err := l.CreateTask(ctx, actor, source, tasksvc.CreateTaskParams{
			Prepared: prepared, Selection: a.Project, AssigneeBotID: assignee, Title: a.Title, Note: strings.TrimSpace(a.Note), Status: a.Status, AcceptanceCriteria: a.AcceptanceCriteria,
		}, now)
		if errors.Is(err, sql.ErrNoRows) {
			return TaskInfo{}, invalid("assigneeBotId must identify an active Bot")
		}
		info := summary(task)
		info.Goal = strings.TrimSpace(a.Note)
		return info, err
	})
}

func (s *Service) Post(ctx context.Context, c engine.TaskContext, a TaskPostArgs) (TaskEntryInfo, error) {
	return mutate(ctx, s, c, "post", func(q *sqlc.Queries, l *tasksvc.Ledger, actor tasksvc.Actor, source string, now int64) (TaskEntryInfo, error) {
		task, err := lookupTask(ctx, q, a.ID)
		if err != nil {
			return TaskEntryInfo{}, err
		}
		if err := actor.CheckProject(task); err != nil {
			return TaskEntryInfo{}, err
		}
		entry, err := l.PostEntry(ctx, actor, source, task, tasksvc.PostEntryParams{Review: a.Review, Kind: a.Kind, Content: a.Content, AnswersQuestionID: a.AnswersQuestionID}, now)
		return TaskEntryInfo{ID: entry.ID, Seq: entry.Seq, Kind: entry.Kind, Trust: entry.Trust, CreatedAt: entry.CreatedAt}, err
	})
}

func (s *Service) Update(ctx context.Context, c engine.TaskContext, a TaskUpdateArgs) (TaskInfo, error) {
	var conv sqlc.Session
	var src sqlc.Submission
	if a.Workdir != nil {
		var err error
		conv, src, err = caller(ctx, s.q, c)
		if err != nil {
			return TaskInfo{}, err
		}
		if prior, ok, err := replay[TaskInfo](ctx, s.q, c, conv.ID, "update"); ok || err != nil {
			return prior.forSession(conv.ID), err
		}
		if err := session.CheckWorkWrite(ctx, s.q, conv, src); err != nil {
			return TaskInfo{}, errors.Join(tasksvc.ErrForbidden, err)
		}
	}
	p := tasksvc.UpdateParams{Review: a.Review, AssigneeBotID: a.AssigneeBotID}
	if a.Title != "" {
		title, err := tasksvc.Title(a.Title)
		if err != nil {
			return TaskInfo{}, invalid("the title has 1 to 160 characters")
		}
		p.Title = new(title)
	}
	if a.Status != "" {
		p.Status = new(a.Status)
	}
	if a.Workdir != nil {
		if p.Status != nil || p.AssigneeBotID != nil {
			return TaskInfo{}, tasksvc.ErrInvalid
		}
		t, err := lookupTask(ctx, s.q, a.ID)
		if err != nil {
			return TaskInfo{}, err
		}
		actor, err := tasksvc.BotForInput(ctx, s.q, conv, src, c.RunInputIDs...)
		if err != nil {
			return TaskInfo{}, err
		}
		if _, err := actor.WorkdirAccess(ctx, s.q, session.ToolInput(src, s.channelUserOrigin), t); err != nil {
			return TaskInfo{}, err
		}
		p.Prepared, err = s.tasks.PrepareWorkdir(ctx, t.AssigneeBotID, *a.Workdir, &t)
		if err != nil {
			return TaskInfo{}, err
		}
	}
	if p.Prepared == nil && p.Title == nil && p.Status == nil && p.AssigneeBotID == nil {
		return TaskInfo{}, invalid("give at least one field to change")
	}
	info, err := mutate(ctx, s, c, "update", func(q *sqlc.Queries, l *tasksvc.Ledger, actor tasksvc.Actor, source string, now int64) (TaskInfo, error) {
		task, err := lookupTask(ctx, q, a.ID)
		if err != nil {
			return TaskInfo{}, err
		}
		if err := actor.CheckProject(task); err != nil {
			return TaskInfo{}, err
		}
		task, err = l.UpdateFromBot(ctx, actor, source, task, p, a.Result, now)
		if errors.Is(err, sql.ErrNoRows) {
			return TaskInfo{}, invalid("assigneeBotId must identify an active Bot")
		}
		if err != nil {
			return TaskInfo{}, err
		}
		return taskInfo(ctx, q, task)
	})
	if a.Workdir != nil {
		info = info.forSession(conv.ID)
	}
	return info, err
}

func (info TaskInfo) forSession(id int64) TaskInfo {
	if info.Workdir != nil && info.ResponsibleSessionID == id {
		info.nativeCwd = &info.Workdir.Path
	}
	return info
}
