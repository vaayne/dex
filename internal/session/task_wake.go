package session

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/recally-io/dex/internal/db/sqlc"
	tasksvc "github.com/recally-io/dex/internal/task"
)

// snapshotTaskWake runs only before a new native admission. A replay must keep
// the snapshot of the first successful native commit, even after a restart.
func (s *Service) snapshotTaskWake(ctx context.Context, id string) (string, error) {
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
	payload, filtered, err := tasksvc.FilterDecision(ctx, q, current, s.now().UnixMilli())
	if err != nil {
		return "", err
	}
	valid := payload.Items[:0]
	for _, item := range payload.Items {
		if item.CauseID == "" {
			valid = append(valid, item)
			continue
		}
		_, _, err := s.taskCause(ctx, q, current, item, 0)
		if errors.Is(err, errMonitorTarget) || errors.Is(err, sql.ErrNoRows) {
			filtered = true
			continue
		}
		if err != nil {
			return "", err
		}
		valid = append(valid, item)
	}
	payload.Items = valid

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
	changed := false
	if latest.Content != snapshot.Content && latest.StopRequested == 0 {
		var submitted, current tasksvc.WakePayload
		if err := json.Unmarshal([]byte(snapshot.Content), &submitted); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(latest.Content), &current); err != nil {
			return err
		}
		current.Items = slices.DeleteFunc(current.Items, func(item tasksvc.WakeItem) bool {
			return slices.ContainsFunc(submitted.Items, func(prior tasksvc.WakeItem) bool {
				return item.TaskKey == prior.TaskKey && item.Reason == prior.Reason && item.CauseID == prior.CauseID
			})
		})
		if len(current.Items) > 0 {
			content, err := json.Marshal(current)
			if err != nil {
				return err
			}
			latest.Content = string(content)
			if err := tasksvc.RequeueTaskWake(ctx, q, latest, now); err != nil {
				return err
			}
			changed = true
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

// taskCause verifies the producer rather than accepting a pointer from the
// model. A decision inherits the strictest source depth and adds one hop.
func (s *Service) taskCause(ctx context.Context, q *sqlc.Queries, wake sqlc.Submission, item tasksvc.WakeItem, hop int64) (string, int64, error) {
	if hop > maxMonitorChainDepth {
		return "", 0, errMonitorTarget
	}
	t, err := q.TaskForScopedReceipt(ctx, wake.ID)
	if err != nil {
		return "", 0, err
	}
	if id, ok := strings.CutPrefix(item.CauseID, "source:"); ok {
		e, err := q.GetEvent(ctx, id)
		if err != nil {
			return "", 0, err
		}
		if e.TaskID.String != t.ID || e.TaskGate == 0 {
			return "", 0, errMonitorTarget
		}
		return wake.ID, 1, nil
	}

	if key, ok := strings.CutPrefix(item.CauseID, "external:"); ok {
		entryID, err := strconv.ParseInt(key, 10, 64)
		if err != nil {
			return "", 0, errMonitorTarget
		}
		ok, err := q.HasExternalDecisionFact(ctx, sqlc.HasExternalDecisionFactParams{TaskID: t.ID, Generation: t.Generation, EntryID: entryID})
		if !ok || err != nil {
			return "", 0, errors.Join(errMonitorTarget, err)
		}
		return wake.ID, 1, nil
	}

	if key, ok := strings.CutPrefix(item.CauseID, "monitor:"); ok {
		row, err := monitorForEvent(ctx, q, item.CauseID)
		if err != nil {
			return "", 0, err
		}
		if !strings.HasPrefix(key, row.ID+":") || row.FireSubmissionID.String != item.CauseID ||
			(row.State == "cancelled" && !strings.HasPrefix(row.Outcome, "check failed:")) {
			return "", 0, errMonitorTarget
		}
		if _, err := monitorTarget(ctx, q, row); err != nil {
			return "", 0, err
		}
		root, err := q.TaskForScopedReceipt(ctx, row.RootRequestID)
		if err != nil {
			return "", 0, err
		}
		if root.ID != t.ID || root.Generation != t.Generation || row.ChainDepth+1+hop > maxMonitorChainDepth {
			return "", 0, errMonitorTarget
		}
		return row.RootRequestID, row.ChainDepth + 1, nil
	}
	key, ok := strings.CutPrefix(item.CauseID, "background:")
	if !ok {
		return "", 0, errMonitorTarget
	}
	key, ok = strings.CutSuffix(key, ":end")
	if !ok {
		return "", 0, errMonitorTarget
	}
	command, err := q.GetBackgroundCommand(ctx, key)
	if err != nil {
		return "", 0, err
	}
	if command.State == "starting" || command.State == "running" || command.Reason == "stop" {
		return "", 0, errMonitorTarget
	}
	claim, err := q.TaskApprovalForCall(ctx, command.CallKey)
	if err != nil {
		return "", 0, err
	}
	approval, err := approvalOf(claim)
	if err != nil || approval.Scope == nil || approval.Scope.TaskID != t.ID || approval.Scope.Generation != t.Generation || approval.Scope.SessionID != command.SessionID {
		return "", 0, errMonitorTarget
	}
	conv, err := q.GetSession(ctx, command.SessionID)
	if err != nil {
		return "", 0, err
	}
	id, rev, err := monitorRunner(ctx, q, conv)
	if err != nil {
		return "", 0, err
	}
	enrollment, err := q.GetRunnerCredential(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", 0, err
	}
	if approval.Scope.Runner != id || approval.Scope.RunnerRevision != rev || approval.Scope.Selection != conv.Cwd || approval.Scope.Project != command.Cwd || approval.Scope.Enrollment != enrollment {
		return "", 0, errMonitorTarget
	}
	source, err := q.GetSubmission(ctx, command.SourceRequestID)
	if err != nil {
		return "", 0, err
	}
	root, depth, err := s.monitorChainFrom(ctx, q, source, hop+1)
	return root, depth + 1, err
}
