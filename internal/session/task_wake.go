package session

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/recally-io/dex/internal/db/sqlc"
	tasksvc "github.com/recally-io/dex/internal/task"
)

// snapshotTaskWake runs only before a new native admission. A replay must keep
// the snapshot of the first successful native commit, even after a restart.
func (s *Service) snapshotTaskWake(ctx context.Context, id, botID string) (string, error) {
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	current, err := q.GetSubmission(ctx, id)
	if err != nil {
		return "", err
	}
	if current.Status != "pending" {
		return "", errInputSettled
	}
	if current.StopRequested != 0 {
		return "", errStopPending
	}
	if current.Kind != "task_wake" || current.AdmittedAt.Valid {
		return "", fmt.Errorf("pending Task wake has no admission snapshot: %w", sql.ErrNoRows)
	}
	payload, filtered, err := tasksvc.FilterUnattendedWake(ctx, q, current, botID)
	if err != nil {
		return "", err
	}
	if filtered {
		content, err := json.Marshal(payload)
		if err != nil {
			return "", err
		}
		if err := q.UpdateUnadmittedTaskWake(ctx, sqlc.UpdateUnadmittedTaskWakeParams{ID: id, Content: string(content)}); err != nil {
			return "", err
		}
	}
	if len(payload.Items) == 0 {
		// An earlier admission attempt may have persisted a snapshot without a
		// native commit. Clear it along with the now-empty wake association.
		if _, err := q.TakeTaskWakeAdmissionSnapshot(ctx, id); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if err := q.ClearTaskWakeAssociation(ctx, id); err != nil {
			return "", err
		}
		// It never reached native admission, so there is no result or question to deliver.
		if _, err := q.SettleSubmission(ctx, sqlc.SettleSubmissionParams{
			ID: id, Status: "unanswered", Reason: sql.NullString{String: "withdrawn", Valid: true},
			SettledAt: sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true},
		}); err != nil {
			return "", err
		}
		if err := tx.Commit(); err != nil {
			return "", err
		}
		s.WakeSession(current.SessionID)
		return "", errInputSettled
	}
	content, err := q.SnapshotTaskWakeAdmission(ctx, id)
	if err != nil {
		return "", err
	}
	return content, tx.Commit()
}

// markTaskWakeAdmitted frees the pending slot and retains any update that arrived
// after the snapshot. It does not hold the control writer across a native call.
func (s *Service) markTaskWakeAdmitted(ctx context.Context, id string) error {
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	latest, err := q.GetSubmission(ctx, id)
	if err != nil || latest.Status != "pending" || latest.AdmittedAt.Valid {
		return err
	}
	snapshot, err := q.TakeTaskWakeAdmissionSnapshot(ctx, id)
	if err != nil {
		return fmt.Errorf("read Task wake admission snapshot: %w", err)
	}
	now := s.now().UnixMilli()
	if err := q.MarkTaskWakeAdmitted(ctx, sqlc.MarkTaskWakeAdmittedParams{
		ID: id, AdmittedAt: sql.NullInt64{Int64: now, Valid: true}, Content: snapshot.Content,
	}); err != nil {
		return err
	}
	changed := latest.Content != snapshot.Content
	if changed {
		// The later cursor can include more events for an existing key and reason.
		// Requeue the full pointer set so no reason is lost at the boundary.
		if err := tasksvc.RequeueTaskWake(ctx, q, latest, now); err != nil {
			return err
		}
		if err := q.ClearTaskWakeAssociation(ctx, id); err != nil {
			return err
		}
		if snapshot.TaskID.Valid {
			if err := q.AssociateTaskInput(ctx, sqlc.AssociateTaskInputParams{
				SubmissionID: id, TaskID: snapshot.TaskID.String,
			}); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if changed {
		s.activityChanged()
		s.Wake()
	}
	return nil
}
