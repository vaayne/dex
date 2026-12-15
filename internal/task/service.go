// Package task records Tasks independently of execution sessions.
package task

import (
	"context"
	"database/sql"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/recally-io/dex/internal/db/sqlc"
)

// Title returns the trimmed title, or ErrInvalid when it is empty or longer than 160 characters.
func Title(title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > 160 {
		return "", ErrInvalid
	}
	return title, nil
}

// Content returns the trimmed entry text, or ErrInvalid when it is empty or longer than 32000 characters.
func Content(content string) (string, error) {
	content = strings.TrimSpace(content)
	if content == "" || utf8.RuneCountInString(content) > 32000 {
		return "", ErrInvalid
	}
	return content, nil
}

// Service stores Tasks in the control database.
type Service struct {
	db      *sql.DB
	q       *sqlc.Queries
	wake    func(sessionID int64)
	onEntry func(entryID int64)
	onPeer  func(string)
}

// New opens a Task service on the existing control database. wake can be nil.
func New(conn *sql.DB, wake func(sessionID int64)) *Service {
	return &Service{db: conn, q: sqlc.New(conn), wake: wake}
}

// SetOnEntry sets the optional post-commit hook. Set it before serving requests.
func (s *Service) SetOnEntry(onEntry func(entryID int64)) { s.onEntry = onEntry }

// SetOnPeer binds the existing Outbox sender. It runs only after commit.
func (s *Service) SetOnPeer(onPeer func(string)) { s.onPeer = onPeer }

// Notify publishes entries and signals Sessions after the Ledger commits. Entries can
// publish out of order; subscribers must read by the durable entry cursor.
func (s *Service) Notify(l *Ledger) {
	if s == nil || l == nil {
		return
	}
	if s.onEntry != nil {
		for _, id := range l.entryIDs {
			s.onEntry(id)
		}
	}
	if s.wake != nil {
		for _, id := range l.wakeSessions {
			s.wake(id)
		}
	}
	if s.onPeer != nil {
		for _, peer := range l.noticePeers {
			s.onPeer(peer)
		}
	}
}

func (s *Service) write(ctx context.Context, change func(*Ledger, int64) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if err := q.LockTaskWriter(ctx); err != nil {
		return err
	}
	ledger := NewLedger(q)
	if err := change(ledger, time.Now().UnixMilli()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.Notify(ledger)
	return nil
}

func (s *Service) CreateTask(ctx context.Context, actor Actor, source string, p CreateTaskParams) (task sqlc.Task, err error) {
	err = s.write(ctx, func(l *Ledger, now int64) error {
		task, err = l.CreateTask(ctx, actor, source, p, now)
		return err
	})
	return task, err
}

// Detail holds a Task and its related records from one snapshot.
type Detail struct {
	Summary
	ParentTask             *sqlc.Task
	Subtasks, Dependencies []sqlc.Task
	Entries                []sqlc.TaskEntry
	Questions              []sqlc.Question
	Objects                []sqlc.TaskObject
	Waits                  []sqlc.TaskWait
}

// Detail reads the Owner's full timeline by Task key or UUID.
func (s *Service) Detail(ctx context.Context, key string) (Detail, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Detail{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	task, err := Lookup(ctx, q, key)
	if err != nil {
		return Detail{}, err
	}
	entries, err := q.ListTaskEntries(ctx, task.ID)
	if err != nil {
		return Detail{}, err
	}
	questions, err := q.ListTaskQuestions(ctx, task.ID)
	if err != nil {
		return Detail{}, err
	}
	objects, err := q.ListTaskObjects(ctx, task.ID)
	if err != nil {
		return Detail{}, err
	}
	waits, err := q.ListTaskWaits(ctx, task.ID)
	if err != nil {
		return Detail{}, err
	}
	out := Detail{Entries: entries, Questions: questions, Objects: objects, Waits: waits}
	if out.Summary, err = ReadTaskSummary(ctx, q, task, true); err != nil {
		return Detail{}, err
	}
	out.ParentTask, out.Dependencies, err = UpstreamTasks(ctx, q, task)
	if err != nil {
		return Detail{}, err
	}
	out.Subtasks, err = q.ListSubtasks(ctx, sql.NullString{String: task.ID, Valid: true})
	if err != nil {
		return Detail{}, err
	}
	return out, tx.Commit()
}

// ModelTitle keeps source-provided titles out of model context. An explicit
// rename records a new title separately from the source event.
func ModelTitle(ctx context.Context, q *sqlc.Queries, task sqlc.Task) (string, error) {
	if task.CreatorKind != CreatorSource {
		return task.Title, nil
	}
	renamed, err := q.HasTaskTitleEntry(ctx, sqlc.HasTaskTitleEntryParams{TaskID: task.ID, Title: task.Title})
	if renamed {
		return task.Title, err
	}
	return "Source Task " + FormatKey(task.Number), err
}

func (s *Service) PostEntry(ctx context.Context, actor Actor, source string, key string, p PostEntryParams, revision *int64) (entry sqlc.TaskEntry, err error) {
	err = s.write(ctx, func(l *Ledger, now int64) error {
		task, err := Lookup(ctx, l.q, key)
		if err != nil {
			return err
		}
		if err := checkRevision(task, revision); err != nil {
			return err
		}
		entry, err = l.PostEntry(ctx, actor, source, task, p, now)
		return err
	})
	return entry, err
}

// TransitionStatus applies a Task status transition using the simplified ACL.
func (l *Ledger) TransitionStatus(ctx context.Context, actor Actor, source string, task sqlc.Task, status string, now int64) (sqlc.Task, error) {
	switch {
	case status == StatusCancelled:
		if CanManage(actor, source, task) {
			return l.Decide(ctx, actor, source, task, DecisionCancel, "", now)
		}
		return l.Submit(ctx, actor, source, task, StatusCancelled, "", now)
	case !IsOpenStatus(task.Status) && status == StatusReady:
		return l.Decide(ctx, actor, source, task, DecisionReopen, "", now)
	case !IsOpenStatus(task.Status) && status == StatusInProgress:
		if actor.kind != ActorOwner || !CanManage(actor, source, task) {
			return sqlc.Task{}, ErrForbidden
		}
		var err error
		task, err = l.fenceDelivery(ctx, task, now)
		if err != nil {
			return task, err
		}
		result, err := l.changeStatus(ctx, actor, task, StatusInProgress, now)
		if err != nil {
			return result, err
		}
		return l.startDelivery(ctx, result, now)
	case status == StatusDone:
		if CanManage(actor, source, task) {
			return l.Decide(ctx, actor, source, task, DecisionClose, "", now)
		}
		return sqlc.Task{}, ErrForbidden
	case status == StatusInReview:
		if task.Status != StatusInProgress {
			return sqlc.Task{}, ErrInvalid
		}
		if actor.kind != ActorOwner || !CanManage(actor, source, task) {
			return sqlc.Task{}, ErrForbidden
		}
		return l.changeStatus(ctx, actor, task, StatusInReview, now)
	case status == StatusReady || status == StatusInProgress:
		allowed, err := CanWrite(ctx, l.q, actor, source, task)
		if err != nil {
			return sqlc.Task{}, err
		}
		if !allowed {
			return sqlc.Task{}, ErrForbidden
		}
		if task.Status == status || task.Status == StatusInReview || !IsOpenStatus(task.Status) {
			return sqlc.Task{}, ErrInvalid
		}
		if status == StatusReady {
			task, err = l.fenceDelivery(ctx, task, now)
			if err != nil {
				return task, err
			}
		}
		result, err := l.changeStatus(ctx, actor, task, status, now)
		if err == nil && status == StatusInProgress {
			result, err = l.startDelivery(ctx, result, now)
		}
		return result, err
	default:
		return sqlc.Task{}, ErrInvalid
	}
}
