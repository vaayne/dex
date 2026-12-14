package tools

import (
	"context"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func (s *Service) Split(ctx context.Context, c engine.TaskContext, a TaskSplitArgs) (TaskInfo, error) {
	return mutate(ctx, s, c, "split", func(q *sqlc.Queries, l *tasksvc.Ledger, actor tasksvc.Actor, source string, now int64) (TaskInfo, error) {
		parent, err := readableTask(ctx, q, actor, a.ParentID)
		if err != nil {
			return TaskInfo{}, err
		}
		child, err := l.SplitTask(ctx, actor, source, parent, tasksvc.SplitTaskParams{
			Title: a.Title, AssigneeBotID: a.AssigneeBotID, Note: a.Note, AcceptanceCriteria: a.AcceptanceCriteria,
			Status: a.Status, Reviewer: a.Reviewer, DependsOn: a.DependsOn,
		}, now)
		if err != nil {
			return TaskInfo{}, err
		}
		return taskInfo(ctx, q, child)
	})
}
