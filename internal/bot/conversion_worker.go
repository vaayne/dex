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

// RecoverConversions restores committed ownership before scheduling starts.
// Uncommitted requests can drain in the worker without blocking unrelated Bots.
func (s *Service) RecoverConversions(ctx context.Context) error {
	if err := s.resumeConversions(ctx, true); err != nil {
		return err
	}
	return s.restoreConversionDefaults(ctx)
}

func (s *Service) ResumeConversions(ctx context.Context) error {
	return s.resumeConversions(ctx, false)
}

func (s *Service) resumeConversions(ctx context.Context, committedOnly bool) error {
	jobs, err := s.q.PendingConversions(ctx)
	if err != nil {
		return err
	}
	var result error
	for _, job := range jobs {
		if committedOnly && job.Phase != "releasing" {
			continue
		}
		if err := s.convert(ctx, job); err != nil {
			if job.Phase == "draining" && errors.Is(err, ErrProjectConflict) {
				// The transfer rolled back. Retire only the still-draining request,
				// never a committed release or a cancellation that won the race.
				_, stopErr := s.q.StopConversion(ctx, sqlc.StopConversionParams{Request: job.RequestID, Phase: "expired"})
				if stopErr == nil && s.WakeConvertedInputs != nil {
					s.WakeConvertedInputs()
				}
				if stopErr != nil && !errors.Is(stopErr, sql.ErrNoRows) {
					err = errors.Join(err, stopErr)
				}
			}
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
	if job.Phase == "releasing" {
		return s.releaseConversion(ctx, job)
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
	if err != nil || job.Phase != "draining" {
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
	if p.Digest != job.PreviewDigest {
		data, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if _, err = q.StopConversion(ctx, sqlc.StopConversionParams{Request: job.RequestID, Phase: "expired", Preview: sql.NullString{String: string(data), Valid: true}}); err != nil {
			return err
		}
		if err = tx.Commit(); err == nil && s.WakeConvertedInputs != nil {
			s.WakeConvertedInputs()
		}
		return err
	}
	now := time.Now().UnixMilli()
	if !exists {
		if err := createCoordinator(ctx, q, coordinator, now); err != nil {
			return err
		}
	}
	sourceBot, err := q.GetBot(ctx, source)
	if err != nil {
		return err
	}
	workdir, err := conversionWorkdir(ctx, q, p.MainSessionID)
	if err != nil {
		return err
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
	if err := q.PinConvertedLocations(ctx, project); err != nil {
		return err
	}
	hash := sha256.Sum256([]byte("conversion/" + job.RequestID))
	row, err := q.CreateProject(ctx, sqlc.CreateProjectParams{ID: job.ProjectID, Name: p.ProjectName, Instructions: sourceBot.Instructions, Workdir: workdir, MainSessionID: p.MainSessionID, CreationHash: hash[:], Now: now})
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
	if err := q.BindDelegatedSessions(ctx, source); err != nil {
		return err
	}
	if err := q.BindConversionSessions(ctx, sqlc.BindConversionSessionsParams{Source: source, Main: p.MainSessionID}); err != nil {
		return err
	}
	if err := q.TransferProjectSessions(ctx, sql.NullString{String: source, Valid: true}); err != nil {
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
	if err := transferOwners(ctx, q, source, job.ProjectID); err != nil {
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
	return s.releaseConversion(ctx, job)
}
func (s *Service) releaseConversion(ctx context.Context, job sqlc.ProjectConversion) error {
	unmoved, err := s.q.ConversionHasUnmovedTasks(ctx, job.SourceID)
	if err != nil {
		return err
	}
	if unmoved {
		return fmt.Errorf("%w: source still owns or executes Tasks", ErrProjectConflict)
	}
	if s.RefreshConverted != nil {
		ids, err := s.q.ConvertedConversations(ctx, job.SourceID)
		if err != nil {
			return err
		}
		if err = s.RefreshConverted(ctx, job.SourceID, ids); err != nil {
			return err
		}
	}
	if err := s.q.CompleteConversion(ctx, job.RequestID); err != nil {
		return err
	}
	if s.WakeConvertedInputs != nil {
		s.WakeConvertedInputs()
	}
	s.Changes.Publish(change.TopicBots, change.TopicBoard, change.TopicProjects)
	return nil
}

// Resolve both lineage edges before writing. A detached root belongs to the
// source Main. A derived conversation must agree with every ancestor.
func transferOwners(ctx context.Context, q *sqlc.Queries, source, main string) error {
	rows, err := q.ConversionConversations(ctx, source)
	if err != nil {
		return err
	}
	byID := make(map[int64]sqlc.ConversionConversationsRow, len(rows))
	for _, r := range rows {
		byID[r.ConversationID] = r
	}
	projects := make(map[int64]string, len(rows))
	var resolve func(int64) (string, error)
	resolve = func(id int64) (string, error) {
		if project, ok := projects[id]; ok {
			if project == "" {
				return "", ErrProjectConflict
			}
			return project, nil
		}
		r := byID[id]
		if !r.NativeID.Valid {
			return "", ErrProjectConflict
		}
		projects[id] = ""
		domain := r.Project
		for _, edge := range []int64{r.Parent, r.OwnerConversationID.Int64} {
			if edge == 0 {
				continue
			}
			inherited, err := resolve(edge)
			if err != nil || domain != "" && domain != inherited {
				return "", ErrProjectConflict
			}
			domain = inherited
		}
		if domain == "" {
			domain = main
		}
		projects[id] = domain
		return domain, nil
	}
	for _, r := range rows {
		project, err := resolve(r.ConversationID)
		if err != nil {
			return err
		}
		if err = q.BindConversationProfile(ctx, sqlc.BindConversationProfileParams{ConversationID: r.ConversationID, StorageKey: source, ProjectID: project}); err != nil {
			return err
		}
	}
	n, err := q.TransferOwners(ctx, source)
	if err != nil {
		return err
	}
	if n != int64(len(rows)) {
		return ErrProjectConflict
	}
	return nil
}
