package session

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
)

// Resolve from the control row. Admission pins the location separately.
func projectContext(ctx context.Context, q *sqlc.Queries, c sqlc.Session) (sqlc.Project, error) {
	if !c.ProjectID.Valid {
		return sqlc.Project{}, nil
	}
	p, err := q.GetProject(ctx, c.ProjectID.String)
	if err != nil {
		return p, err
	}
	if turn, ok := strings.CutPrefix(c.ChannelKey, eventResearchPrefix); ok {
		parent, err := q.GetSession(ctx, c.ParentID.Int64)
		if err != nil {
			return p, err
		}
		sub, err := q.GetSubmission(ctx, turn)
		if err != nil {
			return p, err
		}
		if !eventParent(parent, c) || p.MainSessionID != parent.ID || sub.SessionID != c.ID || sub.Source != "parent" {
			return p, errProjectExecution
		}
		return p, nil
	}
	if id, ok := eventSubscriptionID(c.ChannelKey); ok {
		src, err := q.GetEventSessionEventSubscription(ctx, id)
		if err != nil {
			return p, err
		}
		valid, err := eventSessionMatches(ctx, q, c, src)
		if err != nil {
			return p, err
		}
		if !valid {
			return p, errProjectExecution
		}
		return p, nil
	}
	if p.MainSessionID != c.ID && strings.HasPrefix(c.ChannelKey, sessionPrefix) {
		return p, nil
	}
	if p.MainSessionID != c.ID {
		return p, errProjectExecution
	}
	ok, err := q.ValidProjectMain(ctx, sqlc.ValidProjectMainParams{SessionID: c.ID, ProjectID: c.ProjectID})
	if err != nil {
		return p, err
	}
	if !ok {
		return p, errProjectExecution
	}
	return p, nil
}

func isProjectMain(c sqlc.Session) bool {
	return c.ProjectID.Valid && c.ChannelKey == "project:"+c.ProjectID.String
}

func inheritLocation(c *sqlc.Session, p sqlc.Project) error {
	if c.RunnerID != "" || !p.Workdir.Valid {
		return nil
	}
	var w struct {
		RunnerID string `json:"runnerId"`
		Path     string `json:"path"`
	}
	if err := json.Unmarshal([]byte(p.Workdir.String), &w); err != nil {
		return err
	}
	if w.RunnerID == "" {
		return fmt.Errorf("%w: invalid project workdir", ErrRunnerInvalid)
	}
	c.RunnerID = w.RunnerID
	if c.Cwd == "" {
		c.Cwd = w.Path
	}
	return nil
}

func (s *Service) MemoryContext(ctx context.Context, ref engine.Ref) (engine.MemoryContext, error) {
	c, err := s.q.GetSessionByExecution(ctx, sqlc.GetSessionByExecutionParams{BotID: ref.BotID, ExecutionID: sql.NullInt64{Int64: ref.ID, Valid: true}})
	if errors.Is(err, sql.ErrNoRows) {
		return engine.MemoryContext{}, errProjectExecution
	}
	if err != nil {
		return engine.MemoryContext{}, err
	}
	if c.ProjectID.Valid {
		p, err := projectContext(ctx, s.q, c)
		if err != nil {
			return engine.MemoryContext{}, err
		}
		if p.ID == "" {
			return engine.MemoryContext{}, errProjectExecution
		}
		access := engine.MemoryContext{ProjectID: p.ID}
		if c.BotID == "coordinator" {
			binding, err := s.q.SessionStorage(ctx, c.ID)
			if errors.Is(err, sql.ErrNoRows) {
				return access, nil
			}
			if err != nil {
				return access, err
			}
			owner, err := s.q.ConvertedProject(ctx, binding.StorageKey)
			if err != nil {
				return access, err
			}
			if owner.ID == p.ID {
				access.PrivateOwner = binding.StorageKey
			}
		}
		return access, nil
	}
	shared, err := db.IsCoordinator(ctx, s.q, c.BotID)
	return engine.MemoryContext{BotReadOnly: shared}, err
}

// Re-read under the writer because a concurrent Project edit can freeze the previous default.
func (s *Service) pinLocation(ctx context.Context, c sqlc.Session) (sqlc.Session, error) {
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return c, err
	}
	defer func() { _ = tx.Rollback() }()
	c, err = botSession(ctx, q, c.BotID, c.ID)
	if err != nil {
		return c, err
	}
	if c.RunnerID == "" {
		n, err := q.PinProjectLocations(ctx, sqlc.PinProjectLocationsParams{Project: c.ProjectID.String, Session: c.ID})
		if err != nil {
			return c, err
		}
		if n != 1 {
			return c, errLocationChanged
		}
		c, err = botSession(ctx, q, c.BotID, c.ID)
		if err != nil {
			return c, err
		}
	}
	return c, tx.Commit()
}
