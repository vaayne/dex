package server

import (
	"context"
	"encoding/json/v2"
	"errors"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	tasksvc "github.com/vaayne/dex/internal/task"
)

func (h *handler) taskRecords(ctx context.Context) *tasksvc.Service {
	return h.Tasks.ForUser(accountID(ctx))
}

func (h *handler) ListTasks(ctx context.Context, req api.ListTasksRequestObject) (api.ListTasksResponseObject, error) {
	p := req.Params
	rows, err := h.taskRecords(ctx).ListTasks(ctx, tasksvc.Filter{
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
	var ephemeral *tasksvc.EphemeralRunnerConfig
	if config := b.EphemeralRunner; config != nil {
		if err := h.requireEphemeralRunnerAdmin(ctx); err != nil {
			return nil, taskError(err)
		}
		if config.Enabled {
			if config.Workdir != nil && *config.Workdir == "" {
				return nil, errInvalid
			}
			ephemeral = &tasksvc.EphemeralRunnerConfig{Workdir: deref(config.Workdir)}
			if config.CollaboratorBotIds != nil {
				ephemeral.CollaboratorBotIDs = *config.CollaboratorBotIds
			}
		} else if config.Workdir != nil || config.CollaboratorBotIds != nil {
			return nil, errInvalid
		}
	}
	row, err := h.taskRecords(ctx).CreateTask(ctx, tasksvc.Owner, db.SourceUser, tasksvc.CreateTaskParams{
		AssigneeBotID: b.AssigneeBotId, Title: b.Title, Status: stringValue(b.Status), Note: deref(b.Note),
		AcceptanceCriteria: deref(b.AcceptanceCriteria), EphemeralRunner: ephemeral,
	})
	if err != nil {
		return nil, taskError(err)
	}
	detail, err := h.taskRecords(ctx).Detail(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	return api.CreateTask201JSONResponse(taskSummary(detail.Summary)), nil
}

func (h *handler) requireEphemeralRunnerAdmin(ctx context.Context) error {
	if user := accountID(ctx); user != "" {
		if h.AccountDB == nil {
			return tasksvc.ErrForbidden
		}
		if _, err := sqlc.New(h.AccountDB).AccountAdminEpoch(ctx, user); err != nil {
			return tasksvc.ErrForbidden
		}
		return nil
	}
	if h.Token == "" {
		return tasksvc.ErrForbidden
	}
	return nil
}

func (h *handler) GetTaskEphemeralRunner(ctx context.Context, req api.GetTaskEphemeralRunnerRequestObject) (api.GetTaskEphemeralRunnerResponseObject, error) {
	if err := h.requireEphemeralRunnerAdmin(ctx); err != nil {
		return nil, taskError(err)
	}
	workspace, err := h.taskRecords(ctx).RunnerWorkspace(ctx, req.TaskKey)
	if err != nil {
		return nil, taskError(err)
	}
	out := api.GetTaskEphemeralRunner200JSONResponse{CollaboratorBotIds: append([]string{}, workspace.Collaborators...)}
	if workspace.Config.TaskID != "" {
		out.Enabled, out.Workdir = true, new(workspace.Config.Workdir)
	}
	if workspace.Lease.RunnerID != "" {
		item := workspace.Instance
		out.Lease = &api.TaskRunnerLease{RunnerId: item.RunnerID, HostId: item.HostID,
			Phase: api.TaskRunnerLeasePhase(item.Phase), State: item.State, Online: item.Online,
			ReviewDeadline: nonzero(workspace.Lease.ReviewDeadline.Int64),
		}
	}
	return out, nil
}

func (h *handler) DestroyTaskEphemeralRunner(ctx context.Context, req api.DestroyTaskEphemeralRunnerRequestObject) (api.DestroyTaskEphemeralRunnerResponseObject, error) {
	if err := h.requireEphemeralRunnerAdmin(ctx); err != nil {
		return nil, taskError(err)
	}
	if err := h.taskRecords(ctx).DestroyRunner(ctx, req.TaskKey); err != nil {
		return nil, taskError(err)
	}
	return api.DestroyTaskEphemeralRunner204Response{}, nil
}

func (h *handler) RemoveTaskRunnerCollaborator(ctx context.Context, req api.RemoveTaskRunnerCollaboratorRequestObject) (api.RemoveTaskRunnerCollaboratorResponseObject, error) {
	if err := h.requireEphemeralRunnerAdmin(ctx); err != nil {
		return nil, taskError(err)
	}
	if err := h.taskRecords(ctx).RemoveRunnerCollaborator(ctx, req.TaskKey, req.BotId); err != nil {
		return nil, taskError(err)
	}
	return api.RemoveTaskRunnerCollaborator204Response{}, nil
}

func (h *handler) GetTask(ctx context.Context, req api.GetTaskRequestObject) (api.GetTaskResponseObject, error) {
	detail, err := h.taskRecords(ctx).Detail(ctx, req.TaskKey)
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

func (h *handler) UpdateTask(ctx context.Context, req api.UpdateTaskRequestObject) (api.UpdateTaskResponseObject, error) {
	b, rev := req.Body, req.Params.IfMatch
	if b == nil || rev != nil && *rev < 0 {
		return nil, errInvalid
	}
	row, err := h.taskRecords(ctx).UpdateTask(ctx, req.TaskKey, tasksvc.UpdateParams{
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
	tasks := h.taskRecords(ctx)
	p := tasksvc.PostEntryParams{Kind: stringValue(b.Kind), Content: deref(b.Content), AnswersQuestionID: b.AnswersQuestionId}
	if b.ReviewEntryId != nil || b.Items != nil {
		if rev == nil || b.ReviewEntryId == nil || *b.ReviewEntryId <= 0 || b.Items == nil || b.Attachments != nil {
			return nil, errInvalid
		}
		p.ReviewEntryID = *b.ReviewEntryId
		p.Items = *b.Items
	}
	if ids := derefSlice(b.Attachments); len(ids) > 0 {
		assignee, err := tasks.Assignee(ctx, req.TaskKey)
		if err != nil {
			return nil, taskError(err)
		}
		if h.AccountChat == nil {
			return nil, errInvalid
		}
		chat, err := h.AccountChat(accountID(ctx))
		if err != nil {
			return nil, err
		}
		store, err := chat.Uploads(ctx, assignee, true)
		if err != nil {
			return nil, err
		}
		files, err := resolveAttachments(store, ids)
		if err != nil {
			return nil, err
		}
		p.EntryAttachments = tasksvc.EntryAttachments{AttachmentBotID: assignee, Attachments: files}
	}
	entry, err := tasks.PostEntry(ctx, tasksvc.Owner, db.SourceUser, req.TaskKey, p, rev)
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
