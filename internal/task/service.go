// Package task records Tasks independently of execution sessions.
package task

import (
	"context"
	"database/sql"
	"errors"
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
	db       *sql.DB
	q        *sqlc.Queries
	wake     func(sessionID int64)
	onChange func()
	runners  *runner.Manager
}

// New opens a Task service on the existing control database. wake can be nil.
func New(conn *sql.DB, wake func(sessionID int64)) *Service {
	return &Service{db: conn, q: sqlc.New(conn), wake: wake}
}

// SetOnChange sets a Board invalidation callback. Set it before serving requests.
func (s *Service) SetOnChange(onChange func()) { s.onChange = onChange }

// ConfigureRunners installs Task workspace support before serving requests.
func (s *Service) ConfigureRunners(m *runner.Manager) { s.runners = m }

// Notify invalidates the Board and signals Sessions after the Ledger commits.
func (s *Service) Notify(l *Ledger) {
	if s == nil || l == nil {
		return
	}
	if l.lastEntryID != 0 && s.onChange != nil {
		s.onChange()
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

// CreateTask returns a saved Task with the start error if immediate Docker
// delivery fails after the Ready Task has been committed.
func (s *Service) CreateTask(ctx context.Context, actor Actor, source string, p CreateTaskParams) (task sqlc.Task, err error) {
	startDocker := p.RunnerConfig != nil && p.RunnerConfig.Mode == "create_docker" && p.Status == StatusInProgress
	if p.RunnerConfig != nil {
		if actor.kind != ActorOwner || s.runners == nil {
			return task, ErrForbidden
		}
		if err := s.validateRunnerConfig(ctx, p.AssigneeBotID, p.RunnerConfig); err != nil {
			return task, err
		}
		if startDocker {
			p.Status = StatusReady
		}
	}
	err = s.write(ctx, func(l *Ledger, now int64) error {
		task, err = l.CreateTask(ctx, actor, source, p, now)
		return err
	})
	if err != nil {
		return sqlc.Task{}, err
	}
	if startDocker {
		started, err := s.UpdateTask(ctx, task.ID, UpdateParams{Status: new(StatusInProgress), Revision: new(task.Revision)})
		if err != nil {
			return task, err
		}
		task = started.Task
	}
	return task, err
}

type RunnerConfig struct {
	sqlc.CreateTaskDockerProvisionParams
	CollaboratorBotIDs []string
}

func (s *Service) validateRunnerConfig(ctx context.Context, botID string, config *RunnerConfig) error {
	switch config.Mode {
	case "existing":
		if !config.RunnerID.Valid || strings.TrimSpace(config.RunnerID.String) == "" {
			return ErrInvalid
		}
		target, err := s.runners.ResolveForBot(ctx, botID, config.RunnerID.String)
		if err != nil {
			return err
		}
		config.RunnerID.String = target.ID
		if config.Workdir != "" {
			h, err := s.runners.Open(ctx, botID, target.ID)
			if err != nil {
				return err
			}
			defer h.Close(context.WithoutCancel(ctx))
			config.Workdir, err = runner.ResolveProjectPath(ctx, h, config.Workdir)
			if err != nil {
				return errors.Join(ErrInvalid, err)
			}
		}
	case "create_docker":
		if err := s.checkDockerAssignee(ctx, botID); err != nil {
			return err
		}
		config.RunnerID = sql.NullString{}
		if err := runner.ValidateTaskDockerConfig(config.CreateTaskDockerProvisionParams); err != nil {
			return errors.Join(ErrInvalid, err)
		}
		if _, err := s.q.GetDockerHost(ctx, config.HostID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errors.Join(ErrInvalid, errors.New("select a configured Docker host"))
			}
			return err
		}
	default:
		return ErrInvalid
	}
	return nil
}

func (s *Service) checkDockerAssignee(ctx context.Context, botID string) error {
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return err
	}
	if runner.ReservedDockerRunnerID(bot.RunnerID) {
		return runner.ErrRunnerDenied
	}
	return nil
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
	task, err := Lookup(ctx, s.q, key)
	return task.AssigneeBotID, err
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
