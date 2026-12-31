package bot

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

func (s *Service) RunConversions(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if err := s.ResumeConversions(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "resume project conversions", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) ResumeConversions(ctx context.Context) error {
	jobs, err := s.q.PendingConversions(ctx)
	if err != nil {
		return err
	}
	var result error
	for _, job := range jobs {
		if err := s.convert(ctx, job); err != nil {
			result = errors.Join(result, fmt.Errorf("conversion %s: %w", job.RequestID, err))
		}
	}
	return result
}

func (s *Service) convert(ctx context.Context, job sqlc.ProjectConversion) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.HoldIdle != nil {
		release, err := s.HoldIdle(ctx, job.SourceID)
		if errors.Is(err, engine.ErrBusy) {
			return nil
		}
		if err != nil {
			return err
		}
		defer release()
	}
	var coordinator Bot
	exists, err := s.q.HasProjects(ctx)
	if err != nil {
		return err
	}
	if !exists {
		defaults, err := s.withDefaults(ctx, Patch{})
		if err != nil {
			return err
		}
		applyPatch(&coordinator, defaults)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if err := q.LockBotWriter(ctx); err != nil {
		return err
	}
	job, err = q.GetConversion(ctx, job.RequestID)
	if err != nil || job.Phase == "complete" {
		return err
	}
	source := job.SourceID
	busy, err := q.ConversionBusy(ctx, source)
	if err != nil || busy {
		return err
	}
	p, err := conversionPreview(ctx, q, source)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	if !exists {
		if err := createCoordinator(ctx, q, coordinator, now); err != nil {
			return err
		}
	}
	project := sql.NullString{String: job.ProjectID, Valid: true}
	if err := q.MoveConversionDescendants(ctx, sqlc.MoveConversionDescendantsParams{Source: source, Project: project}); err != nil {
		return err
	}
	if p.MainSessionID == 0 {
		p.MainSessionID, err = q.CreateProjectMain(ctx, sqlc.CreateProjectMainParams{ProjectID: project, CreatedAt: now})
		if err != nil {
			return err
		}
	} else {
		n, err := q.TransferProjectMain(ctx, sqlc.TransferProjectMainParams{Project: project, Main: p.MainSessionID, Source: source})
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrProjectConflict
		}
	}
	hash := sha256.Sum256([]byte("conversion/" + job.RequestID))
	row, err := q.CreateProject(ctx, sqlc.CreateProjectParams{ID: job.ProjectID, Name: p.ProjectName, MainSessionID: p.MainSessionID, CreationHash: hash[:], Now: now})
	if err != nil {
		return err
	}
	if _, err := projectView(ctx, q, row); err != nil {
		return err
	}
	if n, err := q.TransferExecutionProfile(ctx, source); err != nil {
		return err
	} else if n != 1 {
		return ErrProjectConflict
	}
	if err := q.RegisterProjectStorage(ctx, sqlc.RegisterProjectStorageParams{StorageKey: source, ProjectID: row.ID}); err != nil {
		return err
	}
	if err := q.BindConversionSessions(ctx, sqlc.BindConversionSessionsParams{Source: source, Project: row.ID, Main: p.MainSessionID}); err != nil {
		return err
	}
	if err := q.TransferProjectSessions(ctx, sqlc.TransferProjectSessionsParams{Source: sql.NullString{String: source, Valid: true}, Project: project}); err != nil {
		return err
	}
	if err := q.TransferSessionQuestions(ctx, source); err != nil {
		return err
	}
	if err := q.BindConversionTasks(ctx, sqlc.BindConversionTasksParams{Source: source, Project: row.ID}); err != nil {
		return err
	}
	if err := q.TransferProjectTasks(ctx, sqlc.TransferProjectTasksParams{Source: source, Project: project}); err != nil {
		return err
	}
	if err := q.TransferProjectAutomations(ctx, sqlc.TransferProjectAutomationsParams{Source: source, Project: project}); err != nil {
		return err
	}
	if err := q.CreateProjectRuntimes(ctx, sqlc.CreateProjectRuntimesParams{Source: source, Project: row.ID}); err != nil {
		return err
	}
	if err := q.PartitionProjectRecords(ctx, source); err != nil {
		return err
	}
	preview, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := q.FinishConversion(ctx, sqlc.FinishConversionParams{Request: job.RequestID, Name: p.ProjectName, Preview: string(preview)}); err != nil {
		return err
	}
	n, err := q.RetireConvertedIdentity(ctx, sqlc.RetireConvertedIdentityParams{Source: source, Project: row.ID})
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%w: incomplete session transfer", ErrProjectConflict)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if s.WakeConvertedInputs != nil {
		s.WakeConvertedInputs()
	}
	s.Changes.Publish(change.TopicBots, change.TopicBoard, change.TopicProjects)
	return nil
}
