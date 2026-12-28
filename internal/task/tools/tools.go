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
	"github.com/vaayne/dex/internal/runner"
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

func mutationActor(ctx context.Context, q *sqlc.Queries, c engine.TaskContext, conv sqlc.Session, source sqlc.Submission) (tasksvc.Actor, error) {
	if conv.AbortPending != 0 {
		return tasksvc.Actor{}, fmt.Errorf("%w: the source Session is stopping", tasksvc.ErrForbidden)
	}
	if err := session.CheckToolWrite(ctx, q, conv, source); err != nil {
		return tasksvc.Actor{}, errors.Join(tasksvc.ErrForbidden, err)
	}
	return tasksvc.BotForInput(ctx, q, conv, source, c.RunInputIDs...)
}

// mutate commits the change, its wake pointers, and its replay result together.
func mutate[R any](ctx context.Context, s *Service, c engine.TaskContext, action string, prepare func(tasksvc.Actor, string) error, change func(*sqlc.Queries, *tasksvc.Ledger, tasksvc.Actor, string, int64) (R, error)) (R, error) {
	var zero R
	if c.Key == "" || !strings.HasPrefix(c.Key, c.BotID+"/") {
		return zero, invalid("a durable tool key is required")
	}
	if prepare != nil {
		if _, err := s.q.GetOperation(ctx, c.Key); errors.Is(err, sql.ErrNoRows) {
			conv, source, err := caller(ctx, s.q, c)
			if err != nil {
				return zero, err
			}
			actor, err := mutationActor(ctx, s.q, c, conv, source)
			if err != nil {
				return zero, err
			}
			if err := prepare(actor, session.ToolInput(source, s.channelUserOrigin)); err != nil {
				return zero, err
			}
		} else if err != nil {
			return zero, err
		}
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
	prior, err := q.GetOperation(ctx, c.Key)
	if err == nil {
		if prior.BotID != c.BotID || prior.SessionID != conv.ID || prior.SourceRequestID != source.ID || prior.Action != action {
			return zero, invalid("the tool key belongs to another operation")
		}
		var out R
		err := json.Unmarshal([]byte(prior.Result), &out)
		return out, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return zero, err
	}
	ctx = runner.WithSession(ctx, conv.ID)
	actor, err := mutationActor(ctx, q, c, conv, source)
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
	if a.RunnerConfig != nil {
		return TaskInfo{}, tasksvc.ErrForbidden
	}
	assignee := c.BotID
	if a.AssigneeBotID != nil {
		assignee = *a.AssigneeBotID
	}
	return mutate(ctx, s, c, "new", nil, func(_ *sqlc.Queries, l *tasksvc.Ledger, actor tasksvc.Actor, source string, now int64) (TaskInfo, error) {
		task, err := l.CreateTask(ctx, actor, source, tasksvc.CreateTaskParams{
			AssigneeBotID: assignee, Title: a.Title, Note: strings.TrimSpace(a.Note), Status: a.Status, AcceptanceCriteria: a.AcceptanceCriteria,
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
	return mutate(ctx, s, c, "post", nil, func(q *sqlc.Queries, l *tasksvc.Ledger, actor tasksvc.Actor, source string, now int64) (TaskEntryInfo, error) {
		task, err := lookupTask(ctx, q, a.ID)
		if err != nil {
			return TaskEntryInfo{}, err
		}
		entry, err := l.PostEntry(ctx, actor, source, task, tasksvc.PostEntryParams{Review: a.Review, Kind: a.Kind, Content: a.Content, AnswersQuestionID: a.AnswersQuestionID}, now)
		return TaskEntryInfo{ID: entry.ID, Seq: entry.Seq, Kind: entry.Kind, Trust: entry.Trust, CreatedAt: entry.CreatedAt}, err
	})
}

func (s *Service) Update(ctx context.Context, c engine.TaskContext, a TaskUpdateArgs) (TaskInfo, error) {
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
	if p.Title == nil && p.Status == nil && p.AssigneeBotID == nil {
		return TaskInfo{}, invalid("give at least one field to change")
	}
	var prepare func(tasksvc.Actor, string) error
	if a.Status == tasksvc.StatusInProgress {
		prepare = func(actor tasksvc.Actor, source string) error {
			row, err := lookupTask(ctx, s.q, a.ID)
			if err != nil {
				return err
			}
			p, err = s.tasks.PrepareBotStart(ctx, actor, source, row, p)
			return err
		}
	}
	return mutate(ctx, s, c, "update", prepare, func(q *sqlc.Queries, l *tasksvc.Ledger, actor tasksvc.Actor, source string, now int64) (TaskInfo, error) {
		task, err := lookupTask(ctx, q, a.ID)
		if err != nil {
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
}
