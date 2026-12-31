package session

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

// Resolve from the control row. The caller must never save inherited values as overrides.
func projectContext(ctx context.Context, q *sqlc.Queries, c sqlc.Session) (sqlc.Project, error) {
	if !c.ProjectID.Valid {
		return sqlc.Project{}, nil
	}
	p, err := q.GetProject(ctx, c.ProjectID.String)
	if err != nil {
		return p, err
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
		return engine.MemoryContext{ProjectID: p.ID}, nil
	}
	dream, err := InDream(ctx, s.q, c)
	return engine.MemoryContext{Dream: dream}, err
}
