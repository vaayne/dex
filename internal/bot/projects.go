package bot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
)

var ErrProjectConflict = errors.New("project conflict")

// An explicit Local Runner must survive a Project round trip.
type ProjectWorkdir Workdir

func (w *ProjectWorkdir) UnmarshalJSON(data []byte) error {
	var pair struct {
		RunnerID *string `json:"runnerId"`
		Path     *string `json:"path"`
	}
	if err := json.Unmarshal(data, &pair, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	if pair.RunnerID == nil || pair.Path == nil {
		return errors.New("project workdir requires runnerId and path")
	}
	w.RunnerID, w.Path = *pair.RunnerID, *pair.Path
	return nil
}

func (s *Service) projectWorkdir(ctx context.Context, w ProjectWorkdir) (*ProjectWorkdir, error) {
	if w == (ProjectWorkdir{}) {
		return nil, nil
	}
	if w.RunnerID == "" {
		return nil, fmt.Errorf("%w: select a Runner for the working directory", ErrInvalid)
	}
	r, err := runner.ResolveID(ctx, s.q, w.RunnerID)
	if err != nil {
		return nil, err
	}
	if r.ID != runner.LocalID && !runner.IsRegisteredKind(r.Kind) {
		return nil, fmt.Errorf("%w: unsupported project Runner kind %s", ErrInvalid, r.Kind)
	}
	w.Path, err = s.ResolveWorkdirPath.check(ctx, "coordinator", r.ID, strings.TrimSpace(w.Path))
	if err != nil {
		return nil, err
	}
	return &w, nil
}

type Project struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Icon          string          `json:"icon"`
	Description   string          `json:"description"`
	Instructions  string          `json:"instructions"`
	Workdir       *ProjectWorkdir `json:"workdir,omitzero"`
	MainSessionID int64           `json:"mainSessionId"`
	CreatedAt     int64           `json:"createdAt"`
	UpdatedAt     int64           `json:"updatedAt"`
}

type ProjectPatch struct {
	Name, Icon, Description, Instructions *string
	Workdir                               *ProjectWorkdir
}

func projectView(ctx context.Context, q *sqlc.Queries, row sqlc.Project) (Project, error) {
	valid, err := q.ValidProjectMain(ctx, sqlc.ValidProjectMainParams{SessionID: row.MainSessionID, ProjectID: sql.NullString{String: row.ID, Valid: true}})
	if err != nil {
		return Project{}, err
	}
	if !valid {
		return Project{}, fmt.Errorf("%w: invalid project main", ErrProjectConflict)
	}
	p := Project{ID: row.ID, Name: row.Name, Icon: row.Icon, Description: row.Description, Instructions: row.Instructions, MainSessionID: row.MainSessionID, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
	if row.Workdir.Valid {
		if err := json.Unmarshal([]byte(row.Workdir.String), &p.Workdir); err != nil {
			return Project{}, err
		}
	}
	return p, nil
}

func (s *Service) Project(ctx context.Context, id string) (Project, error) {
	row, err := s.q.GetProject(ctx, id)
	if err != nil {
		return Project{}, err
	}
	return projectView(ctx, s.q, row)
}

func (s *Service) ListProjects(ctx context.Context) ([]Project, error) {
	rows, err := s.q.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Project, 0, len(rows))
	for _, row := range rows {
		p, err := projectView(ctx, s.q, row)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *Service) patchProject(ctx context.Context, p *Project, patch ProjectPatch) (sql.NullString, error) {
	if patch.Name != nil {
		p.Name = strings.TrimSpace(*patch.Name)
	}
	if p.Name == "" {
		return sql.NullString{}, fmt.Errorf("%w: project name is required", ErrInvalid)
	}
	if patch.Icon != nil {
		p.Icon = *patch.Icon
	}
	if patch.Description != nil {
		p.Description = *patch.Description
	}
	if patch.Instructions != nil {
		p.Instructions = *patch.Instructions
	}
	if patch.Workdir != nil {
		w, err := s.projectWorkdir(ctx, *patch.Workdir)
		if err != nil {
			return sql.NullString{}, err
		}
		p.Workdir = w
	}
	if p.Workdir == nil {
		return sql.NullString{}, nil
	}
	data, err := json.Marshal(p.Workdir)
	return sql.NullString{String: string(data), Valid: true}, err
}

func (s *Service) UpdateProject(ctx context.Context, id string, patch ProjectPatch) (Project, error) {
	return s.updateProject(ctx, id, patch, nil)
}

func (s *Service) updateProject(ctx context.Context, id string, patch ProjectPatch, check func(context.Context, *sqlc.Queries) error) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.Project(ctx, id)
	if err != nil {
		return Project{}, err
	}
	w, err := s.patchProject(ctx, &p, patch)
	if err != nil {
		return Project{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Project{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if check != nil {
		// Take the SQLite writer before re-checking caller authority so Stop or channel
		// revocation cannot commit between the check and the Project update.
		if err = q.LockBotWriter(ctx); err != nil {
			return Project{}, err
		}
		if err = check(ctx, q); err != nil {
			return Project{}, err
		}
	}
	if patch.Workdir != nil {
		if _, err = q.PinProjectLocations(ctx, sqlc.PinProjectLocationsParams{Project: id}); err != nil {
			return Project{}, err
		}
	}
	row, err := q.UpdateProject(ctx, sqlc.UpdateProjectParams{ID: id, Name: p.Name, Icon: p.Icon, Description: p.Description, Instructions: p.Instructions, Workdir: w, UpdatedAt: time.Now().UnixMilli()})
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, fmt.Errorf("%w: project workdir is in use or the Runner is locked", ErrProjectConflict)
	}
	if err != nil {
		return Project{}, err
	}
	if err = tx.Commit(); err != nil {
		return Project{}, err
	}
	s.Changes.Publish(change.TopicProjects, change.TopicSessions, change.TopicBoard)
	return projectView(ctx, s.q, row)
}

func (s *Service) CreateProject(ctx context.Context, requestID *string, patch ProjectPatch) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := uuid.NewV7().String()
	if requestID != nil {
		u, err := uuid.Parse(*requestID)
		if err != nil || u[6]>>4 != 7 || u[8]>>6 != 2 || u.String() != *requestID {
			return Project{}, fmt.Errorf("%w: requestId must be a canonical UUIDv7", ErrInvalid)
		}
		id = *requestID
	}
	// Keep the original input fingerprint across renames and Runner changes.
	data, err := json.Marshal(patch)
	if err != nil {
		return Project{}, err
	}
	hash := sha256.Sum256(data)
	old, err := s.q.GetProject(ctx, id)
	if err == nil {
		if !bytes.Equal(old.CreationHash, hash[:]) {
			return Project{}, fmt.Errorf("%w: requestId already used", ErrProjectConflict)
		}
		return projectView(ctx, s.q, old)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Project{}, err
	}
	exists, err := s.q.HasProjects(ctx)
	if err != nil {
		return Project{}, err
	}
	var coordinator Bot
	if !exists {
		taken, err := s.q.BotExists(ctx, "coordinator")
		if err != nil {
			return Project{}, err
		}
		if taken {
			return Project{}, fmt.Errorf("%w: coordinator ID is in use", ErrProjectConflict)
		}
		defaults, err := s.withDefaults(ctx, Patch{})
		if err != nil {
			return Project{}, err
		}
		applyPatch(&coordinator, defaults)
	}
	p := Project{ID: id}
	w, err := s.patchProject(ctx, &p, patch)
	if err != nil {
		return Project{}, err
	}
	now := time.Now().UnixMilli()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Project{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if !exists {
		err = createCoordinator(ctx, q, coordinator, now)
		if err != nil {
			return Project{}, err
		}
	}
	main, err := q.CreateProjectMain(ctx, sqlc.CreateProjectMainParams{ProjectID: sql.NullString{String: id, Valid: true}, CreatedAt: now})
	if err != nil {
		return Project{}, err
	}
	row, err := q.CreateProject(ctx, sqlc.CreateProjectParams{ID: id, Name: p.Name, Icon: p.Icon, Description: p.Description, Instructions: p.Instructions, Workdir: w, MainSessionID: main, CreationHash: hash[:], Now: now})
	if err != nil {
		return Project{}, err
	}
	p, err = projectView(ctx, q, row)
	if err != nil {
		return Project{}, err
	}
	if err := tx.Commit(); err != nil {
		return Project{}, err
	}
	if !exists {
		s.Changes.Publish(change.TopicBots, change.TopicBoard)
	}
	s.Changes.Publish(change.TopicProjects)
	return p, nil
}

func createCoordinator(ctx context.Context, q *sqlc.Queries, coordinator Bot, now int64) error {
	_, err := q.CreateBot(ctx, sqlc.CreateBotParams{ID: "coordinator", Name: "Coordinator", ModelProvider: coordinator.Provider, ModelID: coordinator.ModelID, ThinkingLevel: coordinator.ThinkingLevel, FallbackProvider: coordinator.FallbackProvider, FallbackModelID: coordinator.FallbackModelID, CreatedAt: now})
	return err
}
