package task

import (
	"context"
	"encoding/json/v2"
	"errors"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
)

type Workdir struct {
	RunnerID string `json:"runnerId"`
	Path     string `json:"path"`
}

type WorkdirChange struct {
	Workdir
	Clear             bool
	ExpectedRevision  *int64
	ExpectedGen       *int64
	ExpectedSession   *int64
	ExpectedRunnerRev *int64
	ExpectedRunnerID  *string
}

func (s *Service) PrepareWorkdir(ctx context.Context, botID string, w Workdir, t *sqlc.Task) (*WorkdirChange, error) {
	c := &WorkdirChange{Workdir: w, Clear: w == (Workdir{})}
	if t != nil {
		c.ExpectedRevision = &t.Revision
		c.ExpectedGen = &t.Generation
		c.ExpectedSession = &t.ResponsibleSessionID.Int64
		c.ExpectedRunnerID = &t.RunnerID
	}
	if c.Clear {
		return c, nil
	}
	if w.RunnerID == "" {
		w.RunnerID = runner.LocalID
	}
	r, err := runner.ResolveRunner(ctx, s.q, w.RunnerID)
	if err != nil {
		return nil, errors.Join(ErrInvalid, err)
	}
	if r.ID == "" || (r.Kind != runner.KindLocal && !runner.IsRegisteredKind(r.Kind)) || s.ResolveWorkdir == nil {
		return nil, ErrInvalid
	}
	c.RunnerID = r.ID
	if r.ID != runner.LocalID {
		c.ExpectedRunnerRev = &r.Row.UpdatedAt
	}
	c.Path, err = s.ResolveWorkdir(ctx, botID, r.ID, w.Path)
	if errors.Is(err, runner.ErrInvalidPath) || errors.Is(err, runner.ErrUnavailable) || errors.Is(err, outbound.ErrOffline) || errors.Is(err, outbound.ErrUnknown) {
		return nil, errors.Join(ErrInvalid, err)
	}
	return c, err
}

func (c WorkdirChange) checkRunner(ctx context.Context, q *sqlc.Queries) error {
	if c.ExpectedRunnerRev != nil && c.RunnerID != runner.LocalID {
		r, err := q.GetRunner(ctx, c.RunnerID)
		if err != nil || r.UpdatedAt != *c.ExpectedRunnerRev {
			return ErrConflict
		}
	}
	return nil
}

func (l *Ledger) setLocation(ctx context.Context, c sqlc.Session, w Workdir) error {
	l.sessionsChanged = true
	return l.q.SetSessionLocation(ctx, sqlc.SetSessionLocationParams{ID: c.ID, BotID: c.BotID, RunnerID: w.RunnerID, Cwd: w.Path})
}

// WorkdirAccess checks authority before probing and again inside the writer.
// Only the responsible Session can exclude its current run from the busy check.
func (actor Actor) WorkdirAccess(ctx context.Context, q *sqlc.Queries, source string, t sqlc.Task) ([]string, error) {
	manager, err := isManager(ctx, q, actor, source, t)
	if err != nil || manager {
		return nil, err
	}
	ok, err := actor.canSubmitReview(ctx, q, t)
	if err != nil {
		return nil, err
	}
	if !ok || t.Status != StatusInProgress {
		return nil, ErrForbidden
	}
	return actor.runInputs, nil
}

func (l *Ledger) SetWorkdir(ctx context.Context, actor Actor, source string, t sqlc.Task, c WorkdirChange, now int64) (sqlc.Task, error) {
	exclude, err := actor.WorkdirAccess(ctx, l.q, source, t)
	if err != nil {
		return t, err
	}
	if !IsOpenStatus(t.Status) {
		return t, ErrConflict
	}
	if err := checkRevision(t, c.ExpectedRevision); err != nil {
		return t, err
	}
	if c.ExpectedGen != nil && *c.ExpectedGen != t.Generation ||
		c.ExpectedSession != nil && *c.ExpectedSession != t.ResponsibleSessionID.Int64 ||
		c.ExpectedRunnerID != nil && *c.ExpectedRunnerID != t.RunnerID {
		return t, ErrConflict
	}
	if err := c.checkRunner(ctx, l.q); err != nil {
		return t, err
	}
	if c.Clear {
		c.Workdir = Workdir{}
	} else if c.RunnerID == "" {
		return t, ErrInvalid
	}
	if t.ResponsibleSessionID.Valid {
		if c.Clear || c.RunnerID != t.RunnerID {
			return t, ErrConflict
		}
		conv, err := l.q.GetSession(ctx, t.ResponsibleSessionID.Int64)
		if err != nil {
			return t, err
		}
		if conv.ProjectID != t.ProjectID || conv.BotID != t.AssigneeBotID {
			return t, ErrConflict
		}
		ids, err := json.Marshal(exclude)
		if err != nil {
			return t, err
		}
		counts, err := l.q.CountTaskWork(ctx, sqlc.CountTaskWorkParams{TaskID: t.ID, Generation: t.Generation, ExcludeIds: string(ids)})
		if err != nil {
			return t, err
		}
		treePending, err := l.q.CountTaskTreePendingWork(ctx, sqlc.CountTaskTreePendingWorkParams{
			SessionID: conv.ID, TaskID: t.ID, Generation: t.Generation, ExcludeIds: string(ids),
		})
		if err != nil {
			return t, err
		}
		if counts.Decisions > 0 || counts.Workers > 0 || counts.Queued > 0 || counts.Processes > 0 || treePending > 0 {
			return t, ErrConflict
		}
		if err := l.setLocation(ctx, conv, c.Workdir); err != nil {
			return t, err
		}
	} else if c.Clear {
		n, err := l.q.CountTaskSessions(ctx, t.ID)
		if err != nil {
			return t, err
		}
		if n > 0 || t.Status != StatusReady {
			return t, ErrConflict
		}
	}
	l.workdirChanged = true
	return l.q.SetTaskWorkdir(ctx, sqlc.SetTaskWorkdirParams{ID: t.ID, Revision: t.Revision, RunnerID: c.RunnerID, Cwd: c.Path, At: now})
}
