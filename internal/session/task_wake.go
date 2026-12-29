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

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

var errTaskWakeFilesChanged = errors.New("task wake attachments changed during preparation")

// freezeTaskWake runs inside the native admission commit. One control write
// fixes the content and attachments and records the admission, so a later Task change queues a
// new wake. A retry after a failed native commit reuses the frozen content.
func (s *Service) freezeTaskWake(ctx context.Context, id string, prepared []engine.Attachment) (string, error) {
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
	if s.accountTasks != nil {
		conv, err := q.GetSession(ctx, current.SessionID)
		if err != nil {
			return "", err
		}
		if _, err := s.accountTasks.Check(ctx, q, conv, id); err != nil {
			return "", err
		}
	}
	if current.AdmittedAt.Valid {
		return current.Content, nil
	}
	payload, filtered, files, err := s.taskWakeSnapshot(ctx, q, current)
	if err != nil {
		return "", err
	}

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
	// The Runner already prepared the old list. Leave this receipt pending so
	// the next attempt prepares the current list under the same request ID.
	if !slices.Equal(prepared, files) {
		return "", errTaskWakeFilesChanged
	}
	attachments, err := json.Marshal(files)
	if err != nil {
		return "", err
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
		ID: id, Content: content, Attachments: string(attachments), AdmittedAt: sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true},
	}); err != nil {
		return "", err
	}
	return content, tx.Commit()
}

// taskWakeSnapshot applies the same scope and cause checks before staging
// files and again inside the admission writer.
func (s *Service) taskWakeSnapshot(ctx context.Context, q *sqlc.Queries, current sqlc.Submission) (tasksvc.WakePayload, bool, []engine.Attachment, error) {
	payload, filtered, err := tasksvc.FilterDecision(ctx, q, current)
	if err != nil {
		return payload, false, nil, err
	}
	var files []engine.Attachment
	valid := payload.Items[:0]
	for _, item := range payload.Items {
		if item.CauseID == "" {
			valid = append(valid, item)
			continue
		}
		attachments, err := s.taskWakeCauseFiles(ctx, q, current, item)
		if errors.Is(err, errMonitorTarget) || errors.Is(err, sql.ErrNoRows) {
			filtered = true
			continue
		}
		if err != nil {
			return payload, false, nil, err
		}
		valid = append(valid, item)
		for _, file := range attachments {
			if !slices.Contains(files, file) {
				files = append(files, file)
			}
		}
	}
	payload.Items = valid

	return payload, filtered, files, nil
}

func (s *Service) taskWakeCauseFiles(ctx context.Context, q *sqlc.Queries, wake sqlc.Submission, item tasksvc.WakeItem) ([]engine.Attachment, error) {
	if item.Reason != tasksvc.WakeTimelineEntry {
		_, _, err := s.taskCause(ctx, q, wake, item, 0)
		return nil, err
	}
	task, err := q.TaskForScopedReceipt(ctx, wake.ID)
	if err != nil {
		return nil, err
	}
	entry, err := taskCauseEntry(ctx, q, task.ID, item.CauseID)
	if err != nil {
		return nil, err
	}
	files, err := tasksvc.ReadEntryAttachments(entry.MetaJson)
	if err != nil {
		return nil, err
	}
	if len(files.Attachments) > 0 && files.AttachmentBotID != task.AssigneeBotID {
		return nil, errors.New("task wake attachments belong to a different Bot")
	}
	return files.Attachments, nil
}

func taskCauseEntry(ctx context.Context, q *sqlc.Queries, taskID, causeID string) (sqlc.TaskEntry, error) {
	raw, ok := strings.CutPrefix(causeID, "entry:")
	if !ok {
		return sqlc.TaskEntry{}, errMonitorTarget
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return sqlc.TaskEntry{}, errMonitorTarget
	}
	entry, err := q.GetTaskEntryByID(ctx, sqlc.GetTaskEntryByIDParams{ID: id, TaskID: taskID})
	if err != nil {
		return sqlc.TaskEntry{}, err
	}
	if entry.Kind == tasksvc.KindExternal || entry.Trust == tasksvc.TrustExternal {
		return sqlc.TaskEntry{}, errMonitorTarget
	}
	return entry, nil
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
	if strings.HasPrefix(item.CauseID, "entry:") {
		if _, err := taskCauseEntry(ctx, q, t.ID, item.CauseID); err != nil {
			return "", 0, err
		}
		return wake.ID, 0, nil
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
	owner, err := q.TaskForScopedReceipt(ctx, command.SourceSubmissionID)
	if err != nil {
		return "", 0, err
	}
	if owner.ID != t.ID || owner.Generation != t.Generation {
		return "", 0, errMonitorTarget
	}
	source, err := q.GetSubmission(ctx, command.SourceSubmissionID)
	if err != nil {
		return "", 0, err
	}
	if source.SessionID != command.SessionID {
		return "", 0, errMonitorTarget
	}
	root, depth, err := s.monitorChainFrom(ctx, q, source, hop+1)
	return root, depth + 1, err
}
