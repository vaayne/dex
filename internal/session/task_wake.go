package session

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	tasksvc "github.com/recally-io/dex/internal/task"
)

// freezeTaskWake runs inside the native admission commit. One control write
// fixes the content and records the admission, so a later Task change queues a
// new wake. A retry after a failed native commit reuses the frozen content.
func (s *Service) freezeTaskWake(ctx context.Context, id string) (string, error) {
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	current, err := pendingInput(ctx, q, id)
	if err != nil {
		return "", err
	}
	if current.Source != db.SourceTask {
		return "", fmt.Errorf("pending input is not a Task wake: %w", sql.ErrNoRows)
	}
	if current.AdmittedAt.Valid {
		return current.Content, nil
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

	if len(payload.Items) == 0 {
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
	content := current.Content
	if filtered {
		data, err := json.Marshal(payload)
		if err != nil {
			return "", err
		}
		content = string(data)
	}
	if err := q.FreezeTaskWake(ctx, sqlc.FreezeTaskWakeParams{
		ID: id, Content: content, AdmittedAt: sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true},
	}); err != nil {
		return "", err
	}
	return content, tx.Commit()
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
		if e.TaskID.String != t.ID || !e.TrustedBotID.Valid {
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
		if err != nil {
			return "", 0, err
		}
		if !ok {
			return "", 0, errMonitorTarget
		}
		return wake.ID, 1, nil
	}

	if isMonitorEvent(item.CauseID) {
		row, err := monitorForEvent(ctx, q, item.CauseID)
		if err != nil {
			return "", 0, err
		}
		if item.Reason != tasksvc.WakeMonitorEnded || row.FireSubmissionID.String != item.CauseID ||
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
	if item.Reason != tasksvc.WakeProcessEnded || !strings.HasSuffix(item.CauseID, ":end") {
		return "", 0, errMonitorTarget
	}
	command, err := processForWake(ctx, q, item.CauseID)
	if err != nil {
		return "", 0, err
	}
	owner, err := q.TaskForScopedReceipt(ctx, command.SourceRequestID)
	if err != nil {
		return "", 0, err
	}
	if owner.ID != t.ID || owner.Generation != t.Generation {
		return "", 0, errMonitorTarget
	}
	source, err := q.GetSubmission(ctx, command.SourceRequestID)
	if err != nil {
		return "", 0, err
	}
	if source.SessionID != command.SessionID {
		return "", 0, errMonitorTarget
	}
	root, depth, err := s.monitorChainFrom(ctx, q, source, hop+1)
	return root, depth + 1, err
}
