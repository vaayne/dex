package tools

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func (s *Service) readAttachment(ctx context.Context, c engine.TaskContext, key string, attachment TaskAttachmentRequest) (TaskDetail, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return TaskDetail{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	conv, source, err := caller(ctx, q, c)
	if err != nil {
		return TaskDetail{}, err
	}
	if err := session.CheckWorkWrite(ctx, q, conv, source); err != nil {
		return TaskDetail{}, err
	}
	task, err := tasksvc.Lookup(ctx, q, key)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskDetail{}, invalid("copying an attachment requires the current Delivery Session of this Task")
	}
	if err != nil {
		return TaskDetail{}, err
	}
	bound, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: source.ID, SessionID: conv.ID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return TaskDetail{}, err
	}
	if conv.ProjectID != task.ProjectID || bound.ID != task.ID || conv.ID != task.ResponsibleSessionID.Int64 || conv.BotID != task.AssigneeBotID {
		return TaskDetail{}, invalid("copying an attachment requires the current Delivery Session of this Task")
	}
	entry, err := q.GetTaskEntryByID(ctx, sqlc.GetTaskEntryByIDParams{ID: attachment.EntryID, TaskID: task.ID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return TaskDetail{}, err
	}
	if entry.Trust != tasksvc.TrustOwner {
		return TaskDetail{}, invalid("attachment is not on this Owner entry")
	}
	files, err := tasksvc.ReadEntryAttachments(entry.MetaJson)
	if err != nil {
		return TaskDetail{}, err
	}
	if !slices.ContainsFunc(files.Attachments, func(file engine.Attachment) bool { return file.ID == attachment.ID }) {
		return TaskDetail{}, invalid("attachment is not on this Owner entry")
	}
	if err := tx.Commit(); err != nil {
		return TaskDetail{}, err
	}
	if s.copyAttachment == nil {
		return TaskDetail{}, errors.New("task attachment transfer is unavailable")
	}
	path, err := s.copyAttachment(ctx, c, files.AttachmentBotID, attachment.ID)
	return TaskDetail{AttachmentPath: path}, err
}
