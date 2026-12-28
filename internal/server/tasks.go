package server

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strings"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
	tasksvc "github.com/vaayne/dex/internal/task"
	"github.com/vaayne/dex/internal/upload"
)

func (h *handler) ListTasks(ctx context.Context, req api.ListTasksRequestObject) (api.ListTasksResponseObject, error) {
	p := req.Params
	rows, err := h.Tasks.ListTasks(ctx, tasksvc.Filter{
		Keys: deref(p.Keys), BotID: deref(p.BotId), Status: stringValue(p.Status), Source: deref(p.Source),
		IncludeClosed: p.IncludeClosed != nil && *p.IncludeClosed, Blocked: p.Blocked, InReview: p.InReview,
	})
	if err != nil {
		return nil, taskError(err)
	}
	out := api.ListTasks200JSONResponse{Tasks: make([]api.TaskSummary, len(rows))}
	for i, row := range rows {
		out.Tasks[i] = taskSummary(row)
	}
	return out, nil
}

func (h *handler) CreateTask(ctx context.Context, req api.CreateTaskRequestObject) (api.CreateTaskResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, errInvalid
	}
	var config *tasksvc.RunnerConfig
	if input := b.RunnerConfig; input != nil {
		if input.Mode == "create_docker" && h.Token == "" {
			return nil, runner.ErrRunnerDenied
		}
		id := deref(input.RunnerId)
		params := sqlc.CreateTaskDockerProvisionParams{
			Mode: string(input.Mode), RunnerID: sql.NullString{String: id, Valid: id != ""},
			Workdir: cmp.Or(deref(input.Workdir), deref(input.Cwd)), HostID: deref(input.HostId),
			Name: deref(input.Name), ImageID: deref(input.ImageId), RepoUrl: deref(input.RepoUrl),
			Branch: deref(input.Branch), IdleStopMinutes: 30, Cpus: valueOrZero(input.Cpus), MemoryMb: valueOrZero(input.MemoryMb),
		}
		if input.IdleStopMinutes != nil {
			params.IdleStopMinutes = *input.IdleStopMinutes
		}
		config = &tasksvc.RunnerConfig{
			CreateTaskDockerProvisionParams: params,
			CollaboratorBotIDs:              derefSlice(input.CollaboratorBotIds),
		}
	}
	row, startErr := h.Tasks.CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: b.AssigneeBotId, Title: b.Title, Status: stringValue(b.Status), Note: deref(b.Note),
		AcceptanceCriteria: deref(b.AcceptanceCriteria), RunnerConfig: config,
	})
	if startErr != nil {
		if row.ID == "" {
			return nil, taskError(startErr)
		}
		out := taskSummary(tasksvc.Summary{Task: row, Goal: strings.TrimSpace(deref(b.Note))})
		out.StartError = new(startErr.Error())
		return api.CreateTask201JSONResponse(out), nil
	}
	detail, err := h.Tasks.Detail(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	return api.CreateTask201JSONResponse(taskSummary(detail.Summary)), nil
}

func (h *handler) GetTask(ctx context.Context, req api.GetTaskRequestObject) (api.GetTaskResponseObject, error) {
	detail, err := h.Tasks.Detail(ctx, req.TaskKey)
	if err != nil {
		return nil, err
	}
	out := api.GetTask200JSONResponse{
		Task:      taskSummary(detail.Summary),
		Entries:   make([]api.TaskEntry, len(detail.Entries)),
		Sessions:  make([]api.TaskSession, len(detail.Sessions)),
		Questions: make([]api.TaskQuestion, len(detail.Questions)),
		Blockers:  taskBlockers(detail.Blockers), Links: taskLinks(detail),
	}
	if h.Token != "" {
		workspace, err := h.Tasks.RunnerWorkspace(ctx, detail.Task)
		if err != nil {
			return nil, err
		}
		if workspace.Provision.Mode == "create_docker" {
			out.Runner = &api.TaskRunnerWorkspace{
				RunnerId: optional(workspace.Provision.RunnerID.String), Workdir: workspace.Provision.Workdir,
				State: cmp.Or(workspace.Instance.State, "pending"), StopReason: optional(workspace.Instance.StopReason),
				CollaboratorBotIds: workspace.Collaborators, Sessions: make([]api.TaskRunnerSessionGrant, len(workspace.Sessions)),
			}
			for i, grant := range workspace.Sessions {
				out.Runner.Sessions[i] = api.TaskRunnerSessionGrant{
					BotId: grant.BotID, SessionId: grant.SessionID, RevokedAt: nonzero(grant.RevokedAt.Int64),
				}
			}
		}
	}
	for i, e := range detail.Entries {
		entry, err := taskEntry(e)
		if err != nil {
			return nil, err
		}
		out.Entries[i] = entry
	}
	for i, s := range detail.Sessions {
		out.Sessions[i] = taskSession(s)
	}
	for i, q := range detail.Questions {
		var options []string
		if err := json.Unmarshal([]byte(q.OptionsJson), &options); err != nil {
			return nil, err
		}
		if options == nil {
			options = []string{}
		}
		out.Questions[i] = api.TaskQuestion{
			Id: q.ID, Text: q.Text, Options: options, BotId: q.BotID, SessionId: q.SessionID,
			Action: optional(q.Action.String),
		}
	}
	return out, nil
}

func (h *handler) RevokeTaskRunnerSession(ctx context.Context, req api.RevokeTaskRunnerSessionRequestObject) (api.RevokeTaskRunnerSessionResponseObject, error) {
	if h.Token == "" {
		return nil, runner.ErrRunnerDenied
	}
	if err := h.Tasks.RevokeRunnerSession(ctx, req.TaskKey, req.SessionId); err != nil {
		return nil, taskError(err)
	}
	return api.RevokeTaskRunnerSession204Response{}, nil
}

func (h *handler) RemoveTaskRunnerCollaborator(ctx context.Context, req api.RemoveTaskRunnerCollaboratorRequestObject) (api.RemoveTaskRunnerCollaboratorResponseObject, error) {
	if h.Token == "" {
		return nil, runner.ErrRunnerDenied
	}
	if err := h.Tasks.RemoveRunnerCollaborator(ctx, req.TaskKey, req.BotId); err != nil {
		return nil, taskError(err)
	}
	return api.RemoveTaskRunnerCollaborator204Response{}, nil
}

func (h *handler) UpdateTask(ctx context.Context, req api.UpdateTaskRequestObject) (api.UpdateTaskResponseObject, error) {
	b, rev := req.Body, req.Params.IfMatch
	if b == nil || rev != nil && *rev < 0 {
		return nil, errInvalid
	}
	row, err := h.Tasks.UpdateTask(ctx, req.TaskKey, tasksvc.UpdateParams{
		Title: b.Title, Status: (*string)(b.Status), AssigneeBotID: b.AssigneeBotId,
		Revision:       rev,
		DeliveryAction: stringValue(b.DeliveryAction),
	})
	if err != nil {
		return nil, taskError(err)
	}
	return api.UpdateTask200JSONResponse(taskSummary(row)), nil
}

func (h *handler) CreateTaskEntry(ctx context.Context, req api.CreateTaskEntryRequestObject) (api.CreateTaskEntryResponseObject, error) {
	b, rev := req.Body, req.Params.IfMatch
	if b == nil || rev != nil && *rev < 0 {
		return nil, errInvalid
	}
	p := tasksvc.PostEntryParams{Kind: stringValue(b.Kind), Content: deref(b.Content), AnswersQuestionID: b.AnswersQuestionId}
	if b.ReviewEntryId != nil || b.Items != nil {
		if rev == nil || b.ReviewEntryId == nil || *b.ReviewEntryId <= 0 || b.Items == nil || b.Attachments != nil {
			return nil, errInvalid
		}
		p.ReviewEntryID = *b.ReviewEntryId
		p.Items = *b.Items
	}
	if ids := derefSlice(b.Attachments); len(ids) > 0 {
		assignee, err := h.Tasks.Assignee(ctx, req.TaskKey)
		if err != nil {
			return nil, taskError(err)
		}
		files, err := resolveAttachments(upload.New(bot.Home(h.DataDir, assignee)), ids)
		if err != nil {
			return nil, err
		}
		p.EntryAttachments = tasksvc.EntryAttachments{AttachmentBotID: assignee, Attachments: files}
	}
	entry, err := h.Tasks.PostEntry(ctx, tasksvc.Owner, db.SourceUser, req.TaskKey, p, rev)
	if err != nil {
		return nil, taskError(err)
	}
	out, err := taskEntry(entry)
	return api.CreateTaskEntry201JSONResponse(out), err
}

func taskSummary(row tasksvc.Summary) api.TaskSummary {
	t := row.Task
	out := api.TaskSummary{
		Id: t.ID, Key: tasksvc.FormatKey(t.Number), Number: t.Number, Title: t.Title, Status: api.TaskStatus(t.Status),
		AssigneeBotId: t.AssigneeBotID,
		Revision:      t.Revision, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
		Blockers: new(taskBlockers(row.Blockers)), Blocked: len(row.Blockers) > 0, BlockerCount: int64(len(row.Blockers)),
	}
	out.ResponsibleSessionId = nonzero(t.ResponsibleSessionID.Int64)
	out.NextCheckAt = nonzero(t.NextCheckAt.Int64)
	out.LastMilestoneAt = nonzero(t.LastMilestoneAt)
	out.Goal, out.AcceptanceCriteria = new(row.Goal), new(t.AcceptanceCriteria)
	out.AttentionReason = new(t.AttentionReason)
	out.AcceptanceResult = new(t.AcceptanceResult)
	out.Review, out.ReviewEntryId = row.Review, nonzero(row.ReviewEntryID)

	if state := row.State(t); state != "" {
		out.WorkState = new(api.TaskWorkState(state))
		out.Work = &api.TaskWork{Decisions: row.Decisions, Workers: row.Workers, Queued: row.Queued,
			Processes: row.Processes, Monitors: row.Monitors}
	}
	return out
}

func taskSession(s sqlc.ListTaskSessionsRow) api.TaskSession {
	return api.TaskSession{
		SessionId: s.SessionID, BotId: s.BotID, BotName: s.BotName, Title: s.Title,
		LinkedAt: s.LinkedAt, State: api.TaskSessionState(s.State),
	}
}

func taskEntry(e sqlc.TaskEntry) (api.TaskEntry, error) {
	out := api.TaskEntry{
		Id: e.ID, Seq: e.Seq, Kind: api.TaskEntryKind(e.Kind), ActorKind: e.ActorKind,
		ActorBotId: e.ActorBotID, Trust: api.TaskEntryTrust(e.Trust), Content: e.Content, CreatedAt: e.CreatedAt,
	}
	if e.Trust != tasksvc.TrustExternal {
		m, err := tasksvc.ReadReview(e.MetaJson)
		if err != nil {
			return out, err
		}
		out.Review = m.Review
		out.ReviewEntryId = nonzero(m.ReviewEntryID)
		if len(m.Items) > 0 {
			out.Items = new(m.Items)
		}
	}
	if e.EventID.Valid {
		out.EventId = new(e.EventID.String)
	}
	if e.Kind == tasksvc.KindStatus {
		var meta struct {
			Status   *api.TaskStatus        `json:"status"`
			Decision *api.TaskEntryDecision `json:"decision"`
		}
		if err := json.Unmarshal([]byte(e.MetaJson), &meta); err != nil {
			return out, err
		}
		out.Status, out.Decision = meta.Status, meta.Decision
	}
	if e.Trust == tasksvc.TrustOwner {
		files, err := tasksvc.ReadEntryAttachments(e.MetaJson)
		if err != nil {
			return out, err
		}
		if len(files.Attachments) > 0 {
			out.AttachmentBotId, out.Attachments = new(files.AttachmentBotID), new(files.Attachments)
		}
	}
	return out, nil
}

func nonzero(n int64) *int64 {
	if n == 0 {
		return nil
	}
	return new(n)
}

func valueOrZero[T ~int64 | ~float64](p *T) T {
	if p == nil {
		return 0
	}
	return *p
}

func stringValue[S ~string](s *S) string {
	if s == nil {
		return ""
	}
	return string(*s)
}

func taskError(err error) error {
	if errors.Is(err, tasksvc.ErrInvalid) {
		return errors.Join(errInvalid, err)
	}
	return err
}

// taskLinks projects the external objects linked to a Task.
func taskLinks(detail tasksvc.Detail) []api.TaskLink {
	links := make([]api.TaskLink, 0, len(detail.Objects))
	for _, o := range detail.Objects {
		links = append(links, api.TaskLink{Namespace: o.Namespace, Type: o.ObjectType, Key: o.ObjectKey})
	}
	return links
}

func taskBlockers(blocks []tasksvc.Blocker) []api.TaskBlocker {
	out := make([]api.TaskBlocker, len(blocks))
	for i, b := range blocks {
		out[i] = api.TaskBlocker{
			ExpiresAt: nonzero(b.ExpiresAt), Reason: optional(b.Reason), SessionId: nonzero(b.SessionID),
			NextCheckAt: nonzero(b.NextCheckAt), CheckError: optional(b.CheckError),
			Kind: api.TaskBlockerKind(b.Kind), MonitorId: optional(b.MonitorID),
			Namespace: optional(b.Namespace), ObjectType: optional(b.ObjectType),
			ObjectKey: optional(b.ObjectKey), EventType: optional(b.EventType),
			QuestionId: optional(b.QuestionID), Question: optional(b.Question),
		}
		if b.Check {
			out[i].Check = new(true)
			out[i].IntervalSeconds = new(b.IntervalSeconds)
		}
	}
	return out
}
