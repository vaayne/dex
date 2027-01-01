package bot

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"slices"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
)

func conversionWorkdir(ctx context.Context, q *sqlc.Queries, main int64) (sql.NullString, error) {
	if main == 0 {
		return sql.NullString{}, nil
	}
	m, err := q.GetSession(ctx, main)
	if err != nil {
		return sql.NullString{}, err
	}
	data, err := json.Marshal(ProjectWorkdir{RunnerID: cmp.Or(m.RunnerID, runner.LocalID), Path: m.Cwd})
	return sql.NullString{String: string(data), Valid: true}, err
}

// Startup runs this after release recovery and before Session admission.
func (s *Service) restoreConversionDefaults(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if err := q.LockBotWriter(ctx); err != nil {
		return err
	}
	jobs, err := q.UncheckedConversions(ctx)
	if err != nil {
		return err
	}
	for _, job := range jobs {
		owned, result, err := restoreDefaults(ctx, q, job)
		if err != nil {
			return err
		}
		flag := sql.NullInt64{Valid: true}
		if owned {
			flag.Int64 = 1
		}
		if err = q.RecordConversionDefaults(ctx, sqlc.RecordConversionDefaultsParams{Request: job.RequestID, Owned: flag, Result: result}); err != nil {
			return err
		}
		if !owned || result == "unverified" || result == "edited" {
			slog.WarnContext(ctx, "conversion defaults preserved", "request", job.RequestID, "instructions_owned", owned, "workdir", result)
		}
	}
	return tx.Commit()
}

func restoreDefaults(ctx context.Context, q *sqlc.Queries, job sqlc.ProjectConversion) (bool, string, error) {
	hash := sha256.Sum256([]byte("conversion/" + job.RequestID))
	p, err := q.VerifiedConversionProject(ctx, sqlc.VerifiedConversionProjectParams{Project: job.ProjectID, Source: job.SourceID, Hash: hash[:]})
	if errors.Is(err, sql.ErrNoRows) {
		return false, "unverified", nil
	}
	if err != nil {
		return false, "", err
	}
	var preview ConversionPreview
	// Invalid historical previews are per-receipt conflicts. Other Projects can still recover.
	matches := json.Unmarshal([]byte(job.CurrentPreview), &preview) == nil &&
		preview.SourceID == job.SourceID && preview.MainSessionID == p.MainSessionID &&
		preview.ProjectName == job.ProjectName && preview.Digest == job.PreviewDigest
	if !matches {
		return false, "unverified", nil
	}
	profile, err := q.GetExecutionProfile(ctx, job.SourceID)
	if err != nil {
		return false, "", err
	}
	// Legacy rows have millisecond timestamps and no per-field edit history.
	pristine := p.CreatedAt == p.UpdatedAt && p.Name == job.ProjectName && p.Icon == "" && p.Description == "" && !p.Workdir.Valid
	owned := p.Instructions != "" && p.Instructions == profile.Instructions
	if pristine && p.Instructions == "" {
		owned = true
	}
	update := sqlc.RestoreConversionDefaultsParams{Project: p.ID, Instructions: p.Instructions, Workdir: p.Workdir}
	if owned {
		update.Instructions = profile.Instructions
	}
	result := "edited"
	if pristine && (p.Instructions == "" || owned) {
		result = "unverified"
		if preview.SessionsToMove == 0 {
			result = "no_main"
		} else {
			verified, err := verifyMainLocation(ctx, q, preview, sqlc.Bot(profile))
			if err != nil {
				return false, "", err
			}
			if verified {
				update.Workdir, err = conversionWorkdir(ctx, q, p.MainSessionID)
				if err != nil {
					return false, "", err
				}
				if err = q.PinConvertedLocations(ctx, sql.NullString{String: p.ID, Valid: true}); err != nil {
					return false, "", err
				}
				result = "restored"
			}
		}
	}
	if update.Instructions != p.Instructions || update.Workdir != p.Workdir {
		if err = q.RestoreConversionDefaults(ctx, update); err != nil {
			return false, "", err
		}
	}
	return owned, result, nil
}

// Old receipts retain a digest, not a location snapshot. Try the original
// Main identity with its current settings. If any other binding changed or
// moved too, the digest cannot prove this location and we leave it alone.
func verifyMainLocation(ctx context.Context, q *sqlc.Queries, p ConversionPreview, source sqlc.Bot) (bool, error) {
	main, err := q.OriginalMainBinding(ctx, p.MainSessionID)
	if err != nil {
		return false, err
	}
	bindings, err := q.ConversionBindings(ctx, p.SourceID)
	if err != nil {
		return false, err
	}
	bindings = append(bindings, main)
	slices.Sort(bindings)
	candidate, err := digestConversion(p, source, bindings)
	return candidate.Digest == p.Digest, err
}
