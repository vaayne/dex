package task

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

// ErrRevision reports a failed HTTP write precondition separately from a stale review.
var ErrRevision = errors.New("task changed since you opened it")

// Summary contains the projection used in Board cards and mutation responses.
type Summary struct {
	Review        *Review
	ReviewEntryID int64
	Task          sqlc.Task
	Work
	Goal     string
	Sessions []sqlc.ListTaskSessionsRow
}

type Filter struct {
	BotID, Status, Source, Keys string
	IncludeClosed               bool
	Blocked, InReview           *bool
}

func (s *Service) ListTasks(ctx context.Context, f Filter) ([]Summary, error) {
	if f.Status != "" && !IsOpenStatus(f.Status) && f.Status != StatusDone && f.Status != StatusCancelled {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	var keys string
	if f.Keys != "" {
		var numbers []int64
		for key := range strings.SplitSeq(f.Keys, ",") {
			n, ok := ParseKey(key)
			if !ok {
				return nil, ErrInvalid
			}
			numbers = append(numbers, n)
		}
		raw, err := json.Marshal(numbers)
		if err != nil {
			return nil, err
		}
		keys = string(raw)
	}
	tasks, err := q.ListTasks(ctx, sqlc.ListTasksParams{
		Keys:  keys,
		BotID: f.BotID, StatusFilter: f.Status, Source: f.Source, IncludeClosed: f.IncludeClosed, InReview: f.InReview,
	})
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(tasks))
	for _, row := range tasks {
		task := row.Task
		view := Summary{Task: task}
		// All work and blockers join through inputs of the current generation.
		if row.HasInputs != 0 {
			view.Work, err = InspectWork(ctx, q, task)
			if err != nil {
				return nil, err
			}
		}
		if err := view.loadReview(ctx, q); err != nil {
			return nil, err
		}
		view.Goal, err = q.GetTaskGoal(ctx, task.ID)
		if err != nil {
			return nil, err
		}
		if f.Blocked == nil || *f.Blocked == (len(view.Blockers) > 0) {
			out = append(out, view)
		}
	}
	return out, tx.Commit()
}

// WorkTasks omits goals, reviews and timeline details on navigation surfaces.
func (s *Service) WorkTasks(ctx context.Context, botID string, activeOnly bool) ([]sqlc.ListWorkTasksRow, error) {
	params := sqlc.ListWorkTasksParams{BotID: botID}
	if activeOnly {
		params.ActiveOnly = 1
	}
	return s.q.ListWorkTasks(ctx, params)
}

// Lookup reads an active Bot's Task by key or UUID.
func Lookup(ctx context.Context, q *sqlc.Queries, key string) (sqlc.Task, error) {
	if n, ok := ParseKey(key); ok {
		return q.GetTaskByNumber(ctx, n)
	}
	return q.GetTask(ctx, key)
}

// ReadTaskSummary loads the shared facts. The Owner views add the notice state;
// model tools still apply their own title and Timeline trust filters. Only a
// detail view needs the linked Sessions.
func ReadTaskSummary(ctx context.Context, q *sqlc.Queries, task sqlc.Task, sessions bool) (Summary, error) {
	out := Summary{Task: task}
	if err := out.loadReview(ctx, q); err != nil {
		return out, err
	}
	var err error
	if out.Work, err = InspectWork(ctx, q, task); err != nil {
		return out, err
	}
	if out.Goal, err = q.GetTaskGoal(ctx, task.ID); err != nil {
		return out, err
	}
	if sessions {
		out.Sessions, err = q.ListTaskSessions(ctx, task.ID)
	}
	return out, err
}

func readTaskSummary(ctx context.Context, q *sqlc.Queries, task sqlc.Task) (Summary, error) {
	return ReadTaskSummary(ctx, q, task, false)
}

func checkRevision(task sqlc.Task, expected *int64) error {
	if expected != nil && *expected != task.Revision {
		return ErrRevision
	}
	return nil
}

type UpdateParams struct {
	Review                       *Review
	Title, Status, AssigneeBotID *string
	Revision                     *int64
	DeliveryAction               string
}

func (s *Service) UpdateTask(ctx context.Context, key string, p UpdateParams) (out Summary, err error) {
	if p.Status != nil && *p.Status == StatusInProgress || p.AssigneeBotID != nil && p.Status == nil {
		snapshot, err := Lookup(ctx, s.q, key)
		if err != nil {
			return out, err
		}
		if err := checkRevision(snapshot, p.Revision); err != nil {
			return out, err
		}
		p, err = s.prepareUpdateWorkspace(ctx, snapshot, p)
		if err != nil {
			return out, err
		}
	}
	err = s.write(ctx, func(l *Ledger, now int64) error {
		task, err := Lookup(ctx, l.q, key)
		if err != nil {
			return err
		}
		if err := checkRevision(task, p.Revision); err != nil {
			return err
		}
		task, err = l.updateTask(ctx, task, p, now)
		if err != nil {
			return err
		}
		out, err = readTaskSummary(ctx, l.q, task)
		return err
	})
	return out, err
}

// prepareUpdateWorkspace runs Docker RPCs outside the writer. Preparation pins
// the Task revision so the caller can recheck it in the write transaction.
func (s *Service) prepareUpdateWorkspace(ctx context.Context, snapshot sqlc.Task, p UpdateParams) (UpdateParams, error) {
	config, err := s.q.GetTaskDockerProvision(ctx, snapshot.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	start := p.Status != nil && *p.Status == StatusInProgress
	reassign := p.AssigneeBotID != nil && *p.AssigneeBotID != snapshot.AssigneeBotID
	active := snapshot.Status == StatusInProgress || snapshot.Status == StatusInReview
	if config.Mode != "create_docker" || !start && (!reassign || !active) {
		return p, nil
	}
	if s.runners == nil {
		return p, ErrConflict
	}
	assignee := snapshot.AssigneeBotID
	if p.AssigneeBotID != nil {
		assignee = *p.AssigneeBotID
	}
	if err := s.checkDockerAssignee(ctx, assignee); err != nil {
		return p, err
	}
	if err := s.runners.Docker().PrepareTaskWorkspace(ctx, snapshot.ID); err != nil {
		return p, err
	}
	p.Revision = new(snapshot.Revision)
	return p, nil
}

// PrepareBotStart prepares an Owner-configured Ready Task before the tool's
// transaction. UpdateFromBot rechecks the revision and the tool permissions.
func (s *Service) PrepareBotStart(ctx context.Context, actor Actor, source string, snapshot sqlc.Task, p UpdateParams) (UpdateParams, error) {
	if err := checkBotUpdate(actor, source, p); err != nil {
		return p, err
	}
	if snapshot.Status != StatusReady {
		return p, nil
	}
	return s.prepareUpdateWorkspace(ctx, snapshot, p)
}

func (l *Ledger) updateTask(ctx context.Context, task sqlc.Task, p UpdateParams, now int64) (sqlc.Task, error) {
	if p.DeliveryAction != "" {
		if p.Title != nil || p.Status != nil || p.AssigneeBotID != nil {
			return task, ErrInvalid
		}
		return l.deliveryAction(ctx, task, p.DeliveryAction, Owner, now)
	}

	return l.updateFields(ctx, Owner, db.SourceUser, task, p, "", now)
}

// UpdateFromBot applies the tool fields together in the caller's transaction.
func (l *Ledger) UpdateFromBot(ctx context.Context, actor Actor, source string, task sqlc.Task, p UpdateParams, result string, now int64) (sqlc.Task, error) {
	if err := checkBotUpdate(actor, source, p); err != nil {
		return task, err
	}
	if err := checkRevision(task, p.Revision); err != nil {
		return task, err
	}
	return l.updateFields(ctx, actor, source, task, p, result, now)
}

func checkBotUpdate(actor Actor, source string, p UpdateParams) error {
	if p.Review != nil && (p.Status == nil || *p.Status != StatusInReview) {
		return ErrInvalid
	}
	if !actor.isBot() || !actor.canWriteTask(source) {
		return ErrForbidden
	}
	if p.Status != nil && (*p.Status == StatusDone || *p.Status == StatusInReview) &&
		(p.Title != nil || p.AssigneeBotID != nil) {
		return fmt.Errorf("%w: acceptance is a separate decision", ErrInvalid)
	}
	return nil
}

func (l *Ledger) updateFields(ctx context.Context, actor Actor, source string, task sqlc.Task, p UpdateParams, result string, now int64) (sqlc.Task, error) {
	assignee := task.AssigneeBotID
	if p.AssigneeBotID != nil {
		assignee = *p.AssigneeBotID
	}
	if p.Status != nil && *p.Status == "" {
		return task, ErrInvalid
	}
	task, assigned, err := l.changeAssignee(ctx, actor, task, assignee, "", now)
	if err != nil {
		return sqlc.Task{}, err
	}
	if p.Title != nil {
		title, err := Title(*p.Title)
		if err != nil {
			return sqlc.Task{}, err
		}
		if title != task.Title {
			task, err = l.Rename(ctx, actor, source, task, title, now)
			if err != nil {
				return sqlc.Task{}, err
			}
		}
	}
	if p.Status != nil && (actor.isBot() || *p.Status != task.Status || *p.Status == StatusInReview) {
		task, err = l.transitionStatus(ctx, actor, source, task, *p.Status, result, now, p.Review)
		if err != nil {
			return sqlc.Task{}, err
		}
	}
	if assigned && task.Status == StatusInProgress {
		task, err = l.startDelivery(ctx, task, now)
	}
	return task, err
}

func (l *Ledger) changeAssignee(ctx context.Context, actor Actor, task sqlc.Task, assignee, note string, now int64) (sqlc.Task, bool, error) {
	if assignee == task.AssigneeBotID {
		return task, false, nil
	}
	if _, err := l.q.GetActiveTaskAssignee(ctx, assignee); err != nil {
		return sqlc.Task{}, false, err
	}
	meta, err := json.Marshal(struct {
		AssigneeBotID string `json:"assigneeBotId"`
	}{assignee})
	if err != nil {
		return sqlc.Task{}, false, err
	}
	task, err = l.fenceDelivery(ctx, task, now)
	if err != nil {
		return sqlc.Task{}, false, err
	}
	if task.Status == StatusInReview {
		task, err = l.changeStatus(ctx, actor, task, StatusInProgress, now)
		if err != nil {
			return sqlc.Task{}, false, err
		}
	}
	task, err = l.q.UpdateTaskRoles(ctx, sqlc.UpdateTaskRolesParams{ID: task.ID, AssigneeBotID: assignee})
	if err != nil {
		return sqlc.Task{}, false, err
	}
	content := "Assigned to " + assignee
	if note != "" {
		if note, err = Content(note); err != nil {
			return sqlc.Task{}, false, err
		}
		content += "\n" + note
	}
	task, _, err = l.append(ctx, actor, task, task.Status, task.Title, sqlc.InsertTaskEntryParams{
		Kind: KindAssign, MetaJson: string(meta), Content: content, CreatedAt: now,
	})
	if err != nil {
		return sqlc.Task{}, false, err
	}
	return task, true, nil
}
