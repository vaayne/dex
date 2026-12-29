// Package task records Tasks independently of execution sessions.
package task

import (
	"context"
	"database/sql"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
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
	user              string
	db                *sql.DB
	q                 *sqlc.Queries
	wake              func(sessionID int64)
	onChange          func(user string)
	authorizeDelivery func(context.Context, *sqlc.Queries, sqlc.Session) (string, error)
	docker            *runner.DockerRunners
}

// New opens a Task service on the existing control database. wake can be nil.
func New(conn *sql.DB, wake func(sessionID int64)) *Service {
	return &Service{user: "owner", db: conn, q: sqlc.New(conn), wake: wake}
}

// ForUser binds Task operations to the authenticated user.
func (s *Service) ForUser(user string) *Service {
	scoped := *s
	scoped.user = user
	return &scoped
}

// SetDeliveryAuthorization binds the account admission check before serving requests.
func (s *Service) SetDeliveryAuthorization(check func(context.Context, *sqlc.Queries, sqlc.Session) (string, error)) {
	s.authorizeDelivery = check
}

// Ledger binds Task mutations to the service's delivery authorization.
func (s *Service) Ledger(q *sqlc.Queries) *Ledger {
	l := NewLedger(q)
	if s != nil {
		l.authorizeDelivery = s.authorizeDelivery
	}
	return l
}

// SetOnChange sets a Board invalidation callback. Set it before serving requests.
func (s *Service) SetOnChange(onChange func(user string)) { s.onChange = onChange }

// Notify invalidates the Board and signals Sessions after the Ledger commits.
func (s *Service) Notify(l *Ledger) {
	if s == nil || l == nil {
		return
	}
	if s.onChange != nil {
		for user := range l.affectedUsers {
			s.onChange(user)
		}
	}
	if s.wake != nil {
		for _, id := range l.wakeSessions {
			s.wake(id)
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
	ledger := s.Ledger(q)
	if err := change(ledger, time.Now().UnixMilli()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.Notify(ledger)
	return s.CompleteDelivery(ctx, ledger)
}

// CompleteDelivery finishes a committed start or rework outside the SQLite writer.
func (s *Service) CompleteDelivery(ctx context.Context, ledger *Ledger) error {
	task := ledger.pendingDelivery
	if task.ID == "" {
		return nil
	}
	row, err := s.EnsureTaskRunner(ctx, task)
	if err != nil {
		return err
	}
	return s.write(ctx, func(l *Ledger, now int64) error {
		current, err := l.q.GetTask(ctx, task.ID)
		if err != nil {
			return err
		}
		if current.Generation != task.Generation || current.Status != StatusInProgress {
			return ErrConflict
		}
		l.preparedRunner = row.RunnerID
		// The Timeline entry and status change were committed before provisioning.
		l.lastEntryID = ledger.lastEntryID
		_, err = l.startDelivery(ctx, current, now)
		return err
	})
}

func (s *Service) CreateTask(ctx context.Context, actor Actor, source string, p CreateTaskParams) (task sqlc.Task, err error) {
	err = s.write(ctx, func(l *Ledger, now int64) error {
		task, err = l.CreateTask(ctx, s.user, actor, source, p, now)
		return err
	})
	if err == nil && p.EphemeralRunner != nil {
		task, err = s.q.GetTask(ctx, task.ID)
	}
	return task, err
}

// Detail holds a Task and its related records from one snapshot.
type Detail struct {
	Summary
	Entries   []sqlc.TaskEntry
	Questions []sqlc.Question
	Objects   []sqlc.TaskObject
}

// Detail reads the Owner's full timeline by Task key or UUID.
func (s *Service) Detail(ctx context.Context, key string) (Detail, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Detail{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	task, err := Lookup(ctx, q, s.user, key)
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
	out := Detail{Entries: entries, Questions: questions, Objects: objects}
	if out.Summary, err = ReadTaskSummary(ctx, q, task, true); err != nil {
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

// Assignee returns the Bot whose upload store the Owner can use for a Timeline entry.
func (s *Service) Assignee(ctx context.Context, key string) (string, error) {
	task, err := Lookup(ctx, s.q, s.user, key)
	return task.AssigneeBotID, err
}

func (s *Service) PostEntry(ctx context.Context, actor Actor, source string, key string, p PostEntryParams, revision *int64) (entry sqlc.TaskEntry, err error) {
	err = s.write(ctx, func(l *Ledger, now int64) error {
		task, err := Lookup(ctx, l.q, s.user, key)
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
