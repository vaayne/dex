// Package tools implements the task_* tools of Main and writable Sessions.
package tools

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/session"
	tasksvc "github.com/recally-io/dex/internal/task"
)

// ErrInvalid means the tool call cannot change this Task. The message tells the model why.
var ErrInvalid = errors.New("invalid task tool call")

// Service checks the caller and applies each change with its replay record in one transaction.
type Service struct {
	db                 *sql.DB
	q                  *sqlc.Queries
	now                func() time.Time
	tasks              *tasksvc.Service
	channelUserOrigin  func(string) bool
	channelOwnerOrigin func(string) bool
}

func New(conn *sql.DB) *Service {
	return &Service{db: conn, q: sqlc.New(conn), now: time.Now}
}

// ConfigureTasks binds Task entry notifications before the tools start.
func (s *Service) ConfigureTasks(tasks *tasksvc.Service) {
	s.tasks = tasks
}

// ConfigureChannelOrigins binds the owner of channel origin rules before the tools start.
func (s *Service) ConfigureChannelOrigins(userOrigin, ownerOrigin func(string) bool) {
	s.channelUserOrigin = userOrigin
	s.channelOwnerOrigin = ownerOrigin
}

// Handlers binds the engine tools to this service.
func (s *Service) Handlers() TaskTools {
	return TaskTools{List: s.List, Read: s.Read, New: s.New, Update: s.Update, Post: s.Post, Split: s.Split}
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

// readableTask resolves public keys before applying the central ACL. An unknown
// key and an inaccessible Task produce the same response.
func readableTask(ctx context.Context, q *sqlc.Queries, actor tasksvc.Actor, id string) (sqlc.Task, error) {
	task, err := tasksvc.Lookup(ctx, q, id)
	if err == nil {
		var allowed bool
		allowed, err = tasksvc.CanRead(ctx, q, actor, task)
		if err == nil && !allowed {
			err = sql.ErrNoRows
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = invalid("no Task visible to this Bot has this ID or key; call task_list")
	}
	return task, err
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
	if err := session.CheckToolWrite(ctx, q, conv, source); err != nil {
		return zero, errors.Join(tasksvc.ErrForbidden, err)
	}
	owner := session.ToolInput(source, s.channelOwnerOrigin) == db.SourceUser
	actor, err := tasksvc.BotForInput(ctx, q, conv, source, owner)
	if err != nil {
		return zero, err
	}
	ledger := tasksvc.NewLedger(q)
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
	return mutate(ctx, s, c, "new", func(_ *sqlc.Queries, l *tasksvc.Ledger, actor tasksvc.Actor, source string, now int64) (TaskInfo, error) {
		task, err := l.CreateTask(ctx, actor, source, tasksvc.CreateTaskParams{
			AssigneeBotID: c.BotID, Title: a.Title, Note: strings.TrimSpace(a.Note), Status: a.Status, AcceptanceCriteria: a.AcceptanceCriteria,
		}, now)
		if errors.Is(err, tasksvc.ErrForbidden) {
			return TaskInfo{}, fmt.Errorf("%w: ask to create the Task in a user message in Main or a top-level Session; if a reply is running, use Queue instead of Steer", err)
		}
		info := summary(task)
		info.Goal = strings.TrimSpace(a.Note)
		return info, err
	})
}

func (s *Service) Post(ctx context.Context, c engine.TaskContext, a TaskPostArgs) (TaskEntryInfo, error) {
	return mutate(ctx, s, c, "post", func(q *sqlc.Queries, l *tasksvc.Ledger, actor tasksvc.Actor, source string, now int64) (TaskEntryInfo, error) {
		task, err := readableTask(ctx, q, actor, a.ID)
		if err != nil {
			return TaskEntryInfo{}, err
		}
		entry, err := l.PostEntry(ctx, actor, source, task, tasksvc.PostEntryParams{Kind: a.Kind, Tag: a.Tag, Content: a.Content}, now)
		return TaskEntryInfo{ID: entry.ID, Seq: entry.Seq, Kind: entry.Kind, Tag: entry.Tag, Trust: entry.Trust, CreatedAt: entry.CreatedAt}, err
	})
}

func (s *Service) Update(ctx context.Context, c engine.TaskContext, a TaskUpdateArgs) (TaskInfo, error) {
	var title string
	if a.Title != "" {
		var err error
		if title, err = tasksvc.Title(a.Title); err != nil {
			return TaskInfo{}, invalid("the title has 1 to 160 characters")
		}
	}
	if a.Action != "" {
		if a.Action != "resume" {
			return TaskInfo{}, invalid("action must be resume")
		}
		if title != "" || a.Status != "" || a.Session != "" {
			return TaskInfo{}, invalid("resume cannot be combined with title, status, or session")
		}
	}
	if title == "" && a.Status == "" && a.Session == "" && a.Action == "" {
		return TaskInfo{}, invalid("give at least one field to change")
	}
	return mutate(ctx, s, c, "update", func(q *sqlc.Queries, l *tasksvc.Ledger, actor tasksvc.Actor, source string, now int64) (TaskInfo, error) {
		task, err := readableTask(ctx, q, actor, a.ID)
		if err != nil {
			return TaskInfo{}, err
		}
		if a.Action == "resume" {
			note := a.Note
			if strings.TrimSpace(note) == "" {
				note = a.Result
			}
			task, err = l.ResumeFromAttention(ctx, actor, source, task, note, now)
			if err != nil {
				return TaskInfo{}, err
			}
			return taskInfo(ctx, q, task)
		}
		if a.Status == tasksvc.StatusDone && !actor.Scoped() {
			if title != "" || a.Session != "" {
				return TaskInfo{}, invalid("acceptance is a separate decision")
			}
			task, err = l.CloseForOwner(ctx, actor, source, task, a.Result, now)
			if err != nil {
				return TaskInfo{}, err
			}
			return taskInfo(ctx, q, task)
		}
		if a.Status == tasksvc.StatusDone || a.Status == tasksvc.StatusInReview {
			if title != "" || a.Session != "" {
				return TaskInfo{}, invalid("acceptance is a separate decision")
			}
			task, err = l.VerifyAcceptance(ctx, actor, source, task, a.Status, a.Result, now)
			if err != nil {
				return TaskInfo{}, err
			}
			return taskInfo(ctx, q, task)
		}

		if a.Status != "" && a.Status != task.Status {
			closing := a.Status == tasksvc.StatusCancelled || !tasksvc.IsOpenStatus(task.Status) && a.Status == tasksvc.StatusReady
			task, err = l.TransitionStatus(ctx, actor, source, task, a.Status, now)
			if closing && errors.Is(err, tasksvc.ErrForbidden) {
				return TaskInfo{}, fmt.Errorf("%w: only the Assignee Bot can cancel or reopen its Task, in a direct user turn of Main or a top-level Session; cancelling a held Task requires an Owner-origin direct user turn or the delivery Session; the Owner must resume a stopped Task", err)
			}
			if err != nil {
				return TaskInfo{}, err
			}
		}
		if title != "" && title != task.Title {
			if task, err = l.Rename(ctx, actor, source, task, title, now); err != nil {
				return TaskInfo{}, err
			}
		}
		if a.Session != "" {
			childID, err := strconv.ParseInt(a.Session, 10, 64)
			if err != nil {
				return TaskInfo{}, invalid("session is the ID of a child session of this conversation")
			}
			if err := tasksvc.AuthorizeSessionLink(ctx, q, actor, source, task, childID); err != nil {
				return TaskInfo{}, err
			}
			if err := l.LinkSession(ctx, actor, task, childID, now); err != nil {
				return TaskInfo{}, err
			}
			if task, err = q.GetTask(ctx, task.ID); err != nil {
				return TaskInfo{}, err
			}
		}
		return taskInfo(ctx, q, task)
	})
}

// linkObject links one external object to a Task under the link authorization and returns the changed Task.
func linkObject(ctx context.Context, q *sqlc.Queries, ledger *tasksvc.Ledger, actor tasksvc.Actor, source string, now int64, taskID string, l tasksvc.Link) (sqlc.Task, error) {
	task, err := readableTask(ctx, q, actor, taskID)
	if err != nil {
		return task, err
	}
	allowed, err := tasksvc.CanWrite(ctx, q, actor, source, task, tasksvc.ActionLinkObject)
	if err != nil {
		return task, err
	}
	if !allowed {
		return task, tasksvc.ErrForbidden
	}
	n, err := q.LinkTaskObject(ctx, sqlc.LinkTaskObjectParams{BotID: task.AssigneeBotID, TaskID: task.ID, Namespace: l.Namespace, ObjectType: l.Object.Type, ObjectKey: l.Object.Key})
	if err != nil {
		return task, err
	}
	if n == 0 {
		return task, invalid("%s is linked to another Task", l.Name)
	}
	if l.WaitEvent != "" {
		if !tasksvc.IsOpenStatus(task.Status) {
			return task, invalid("a closed Task cannot wait for %s", l.Name)
		}
		var alert int64
		if l.Alert {
			alert = 1
		}
		if _, err := q.AddTaskWait(ctx, sqlc.AddTaskWaitParams{BotID: task.AssigneeBotID, TaskID: task.ID, Namespace: l.Namespace, ObjectType: l.Object.Type, ObjectKey: l.Object.Key, EventType: l.WaitEvent, Revision: l.WaitRevision, AfterAt: now, Alert: alert}); err != nil {
			return task, err
		}
	}
	if err := ledger.RecordAssociation(ctx, actor, task, "Linked "+l.Name, now); err != nil {
		return task, err
	}
	return q.GetTask(ctx, task.ID)
}
