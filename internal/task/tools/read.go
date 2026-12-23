package tools

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"html"
	"slices"
	"strconv"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

const bootstrapBudget = 16 * 1024

func (s *Service) List(ctx context.Context, c engine.TaskContext, a TaskListArgs) ([]TaskInfo, error) {
	status := cmp.Or(a.Status, "open")
	if status != "open" && status != "all" && status != tasksvc.StatusDone && status != tasksvc.StatusCancelled && !tasksvc.IsOpenStatus(status) {
		return nil, invalid("unknown Task status %q", status)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	conv, source, err := caller(ctx, q, c)
	if err != nil {
		return nil, err
	}
	if conv.ParentID.Valid {
		return []TaskInfo{}, tx.Commit()
	}
	params := sqlc.ListBotTasksParams{BotID: conv.BotID, StatusFilter: status}
	if _, scoped, err := tasksvc.ActiveDeliveryTask(ctx, q, conv.ID); err != nil {
		return nil, err
	} else if scoped {
		bound, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: source.ID, SessionID: conv.ID})
		if errors.Is(err, sql.ErrNoRows) {
			return []TaskInfo{}, tx.Commit()
		}
		if err != nil {
			return nil, err
		}
		params.ScopedTaskID = bound.ID
	}
	rows, err := q.ListBotTasks(ctx, params)
	if err != nil {
		return nil, err
	}
	out := make([]TaskInfo, 0, len(rows))
	for _, task := range rows {
		info, _, err := taskInfoAndBlockers(ctx, q, task, false)
		if err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	return out, tx.Commit()
}

func (s *Service) Read(ctx context.Context, c engine.TaskContext, a TaskReadArgs) (TaskDetail, error) {
	if a.Attachment != nil {
		return s.readAttachment(ctx, c, a.ID, *a.Attachment)
	}
	var afterSeq int64
	if a.AfterSeq != nil {
		afterSeq = *a.AfterSeq
	}
	if afterSeq < 0 || a.Limit < 0 {
		return TaskDetail{}, invalid("afterSeq and limit cannot be negative")
	}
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
	actor, err := tasksvc.BotForInput(ctx, q, conv, source, c.RunInputIDs...)
	if err != nil {
		return TaskDetail{}, err
	}
	task, err := readableTask(ctx, q, actor, a.ID)
	if err != nil {
		return TaskDetail{}, err
	}
	info, blockers, err := taskInfoAndBlockers(ctx, q, task, true)
	if err != nil {
		return TaskDetail{}, err
	}
	if info.Sessions == nil {
		info.Sessions = []TaskSession{}
	}
	detail := TaskDetail{TaskInfo: info, Blockers: blockers, NextCursor: afterSeq}
	if err := readTimeline(ctx, q, task.ID, a, &detail, new(bootstrapBudget-2)); err != nil {
		return TaskDetail{}, err
	}
	questions, err := q.ListTaskQuestions(ctx, task.ID)
	if err != nil {
		return TaskDetail{}, err
	}
	for _, question := range questions {
		detail.Questions = append(detail.Questions, TaskQuestionInfo{ID: question.ID, Text: question.Text})
	}
	objects, err := q.ListTaskObjects(ctx, task.ID)
	if err != nil {
		return TaskDetail{}, err
	}
	for _, object := range objects {
		detail.Links = append(detail.Links, TaskLinkInfo{Namespace: object.Namespace, Type: object.ObjectType, Key: object.ObjectKey})
	}
	return detail, tx.Commit()
}

func readTimeline(ctx context.Context, q *sqlc.Queries, taskID string, a TaskReadArgs, detail *TaskDetail, remaining *int) error {
	limit := min(cmp.Or(a.Limit, 20), 100)
	bootstrap := a.AfterSeq == nil && len(a.Kinds) == 0
	kinds, err := json.Marshal(a.Kinds)
	if err != nil {
		return err
	}
	params := sqlc.ListTaskTimelineParams{TaskID: taskID, AfterSeq: detail.NextCursor, Kinds: string(kinds), MaxRows: limit + 1}
	if bootstrap {
		params.Bootstrap = 1
	}
	entries, err := q.ListTaskTimeline(ctx, params)
	if err != nil {
		return err
	}
	for _, row := range entries[:min(int(limit), len(entries))] {
		entry, err := entryInfo(row)
		if err != nil {
			return err
		}
		if bootstrap {
			encoded, err := json.Marshal(entry)
			if err != nil {
				return err
			}
			size := len(encoded) + 1 // Include space for a separator.
			if size > *remaining {
				continue
			}
			*remaining -= size
		}
		detail.NextCursor = max(detail.NextCursor, entry.Seq)
		detail.Entries = append(detail.Entries, entry)
	}
	if bootstrap {
		slices.SortFunc(detail.Entries, func(a, b TaskEntryInfo) int { return cmp.Compare(a.Seq, b.Seq) })
	}
	detail.HasMore = len(entries) > len(detail.Entries)
	return nil
}

func entryInfo(e sqlc.ListTaskTimelineRow) (TaskEntryInfo, error) {
	info := TaskEntryInfo{Seq: e.Seq, Trust: e.Trust, CreatedAt: e.CreatedAt}
	if e.Trust == tasksvc.TrustExternal {
		info.Kind = tasksvc.KindExternal
		info.EventType, info.SourceURL, info.AuthorClass = e.EventType, e.SourceUrl, e.AuthorAssociation
		return info, nil
	}
	info.ID, info.Kind = e.ID, e.Kind
	if e.Trust == tasksvc.TrustOwner {
		info.Content = new(e.Content)
		files, err := tasksvc.ReadEntryAttachments(e.MetaJson)
		info.EntryAttachments = files
		return info, err
	}
	actor := e.ActorKind
	if id := cmp.Or(e.ActorBotID, e.ActorExecutionID); id != "" {
		actor += ":" + id
	}
	info.Content = new(fmt.Sprintf(`<task-entry seq="%d" actor="%s" trust="agent">%s</task-entry>`, e.Seq, html.EscapeString(actor), html.EscapeString(e.Content)))
	return info, nil
}

func summary(task sqlc.Task) TaskInfo {
	return TaskInfo{Revision: task.Revision, ResponsibleSessionID: task.ResponsibleSessionID.Int64, AcceptanceCriteria: task.AcceptanceCriteria, AcceptanceResult: task.AcceptanceResult, ID: task.ID, Key: tasksvc.FormatKey(task.Number), Title: task.Title, Status: task.Status, UpdatedAt: task.UpdatedAt,
		AssigneeBotID: task.AssigneeBotID}
}

func taskInfo(ctx context.Context, q *sqlc.Queries, task sqlc.Task) (TaskInfo, error) {
	info, _, err := taskInfoAndBlockers(ctx, q, task, true)
	return info, err
}

func taskInfoAndBlockers(ctx context.Context, q *sqlc.Queries, task sqlc.Task, includeSessions bool) (TaskInfo, []tasksvc.Blocker, error) {
	info := summary(task)
	view, err := tasksvc.ReadTaskSummary(ctx, q, task, includeSessions)
	if err != nil {
		return info, nil, err
	}
	info.Title, err = tasksvc.ModelTitle(ctx, q, task)
	if err != nil {
		return info, nil, err
	}
	info.Goal, info.WorkState, info.Blocked = view.Goal, view.State(task), len(view.Blockers) > 0
	for _, s := range view.Sessions {
		info.Sessions = append(info.Sessions, TaskSession{ID: strconv.FormatInt(s.SessionID, 10), Title: s.Title, BotID: s.BotID, BotName: s.BotName, LinkedAt: s.LinkedAt})
	}
	return info, view.Blockers, nil
}
