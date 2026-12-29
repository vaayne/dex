package server

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strings"
	"unicode/utf8"
	"uuid"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/background"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/upload"
)

// The longest message in characters, as in the contract.
const maxMessage = 32000

func sessionView(c session.Session) api.Session {
	out := api.Session{
		Id: c.ID, Channel: api.SessionChannelWeb, Title: c.Title, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt, Busy: c.Busy,
		Cwd: c.Cwd, RunnerId: optional(c.RunnerID), Settings: c.Settings, Main: c.ChannelKey == session.MainKey, RunnerEditable: c.RunnerEditable,
	}
	if strings.HasPrefix(c.ChannelKey, "telegram:") {
		out.Channel = api.SessionChannelTelegram
	}
	if strings.HasPrefix(c.ChannelKey, "wechat:") {
		out.Channel = api.SessionChannelWechat
	}
	if strings.HasPrefix(c.ChannelKey, "feishu:") {
		out.Channel = api.SessionChannelFeishu
	}
	if c.SubscriptionID != "" {
		out.SubscriptionId, out.ReadOnly = &c.SubscriptionID, &c.ReadOnly
	}
	if c.AutomationID != "" {
		id := c.AutomationID
		out.Channel, out.AutomationId = api.SessionChannelAutomation, &id
	}
	if c.ParentID != 0 {
		out.ParentId = &c.ParentID
	}
	if c.BotID != "" {
		out.BotId, out.BotName = &c.BotID, &c.BotName
	}
	if c.ParentBotID != "" {
		out.ParentBotId, out.ParentBotName = &c.ParentBotID, &c.ParentBotName
	}
	if o := c.ForkedFrom; o != nil {
		out.ForkedFrom = &api.SessionOrigin{Id: o.ID, Title: o.Title, Main: o.Main}
	}
	out.TaskKey = optional(c.TaskKey)
	out.TaskTitle = optional(c.TaskTitle)
	if q := c.Question; q != nil {
		out.Question = &api.SessionQuestion{Id: q.ID, Text: q.Text, Options: q.Options, Status: api.SessionQuestionStatus(q.Status)}
		if q.Answer != "" {
			out.Question.Answer = &q.Answer
		}
		if q.Action != "" {
			action := api.SessionQuestionAction(q.Action)
			out.Question.Action = &action
		}
		if q.Outcome != "" {
			out.Question.Outcome = &q.Outcome
		}
	}
	return out
}

func (h *handler) ListSessions(ctx context.Context, req api.ListSessionsRequestObject) (api.ListSessionsResponseObject, error) {
	return h.listSessions(ctx, req.BotId)
}

func (h *handler) listSessions(ctx context.Context, botID string) (api.ListSessions200JSONResponse, error) {
	user := accountID(ctx)
	q := sqlc.New(h.AccountDB)
	if user != "" {
		if _, err := q.HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: user, BotID: botID}); err != nil {
			return api.ListSessions200JSONResponse{}, err
		}
	}
	sessions, err := h.Sessions.ListForUser(ctx, cmp.Or(user, "owner"), botID)
	if err != nil {
		return api.ListSessions200JSONResponse{}, err
	}
	out, err := h.sessionList(ctx, botID, sessions)
	return api.ListSessions200JSONResponse(out), err
}

func (h *handler) sessionList(ctx context.Context, botID string, sessions []session.Session) (api.SessionList, error) {
	user := accountID(ctx)
	q := sqlc.New(h.AccountDB)
	out := api.SessionList{Sessions: make([]api.Session, len(sessions))}
	sources := make([]sessionActivitySource, len(sessions))
	for i, c := range sessions {
		out.Sessions[i] = sessionView(c)
		sources[i] = sessionActivitySource{owner: cmp.Or(c.BotID, botID), Session: c}
		if user != "" {
			row, err := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{UserID: user, BotID: sources[i].owner, SessionID: c.ID})
			if err != nil {
				return api.SessionList{}, err
			}
			readOnly, err := h.accountRowReadOnly(ctx, row)
			if err != nil {
				return api.SessionList{}, err
			}
			binding, err := q.AccountSessionRunnerEnrollment(ctx, row.ID)
			if err != nil {
				return api.SessionList{}, err
			}
			item := &out.Sessions[i]
			item.ReadOnly = new(readOnly)
			accountSessionLocation(ctx, item, row, binding, !readOnly && c.RunnerEditable)
		}
	}
	for i, activity := range h.sessionActivities(ctx, sources) {
		activity.apply(&out.Sessions[i])
	}
	return out, nil
}

func (h *handler) accountSessionReadOnly(ctx context.Context, bot string, id int64) (bool, error) {
	user := accountID(ctx)
	q := sqlc.New(h.AccountDB)
	row, err := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{UserID: user, BotID: bot, SessionID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return h.accountRowReadOnly(ctx, row)
}

func (h *handler) accountRowReadOnly(ctx context.Context, row sqlc.Session) (bool, error) {
	chat, err := h.AccountChat(row.UserID)
	if err != nil {
		return false, err
	}
	writable, err := chat.SessionWritable(ctx, row)
	return !writable, err
}

func (h *handler) GetSession(ctx context.Context, req api.GetSessionRequestObject) (api.GetSessionResponseObject, error) {
	c, err := h.Sessions.Get(ctx, botID(ctx), req.SessionId)
	if err != nil {
		return nil, err
	}
	out := sessionView(c)
	h.sessionActivities(ctx, []sessionActivitySource{{owner: botID(ctx), Session: c}})[0].apply(&out)
	report, handoff, provider := h.Sessions.CLIDetails(ctx, c, botID(ctx))
	if handoff {
		out.CliHandoff = new(true)
	}
	out.CliUsage = report
	out.CliProviderId = optional(provider)
	return api.GetSession200JSONResponse(out), nil
}

// message validates a message from the client. The text can be empty when the message has an
// attachment.
func parseMessage(store *upload.Store, in api.MessageInput) (session.Message, error) {
	message, err := parseMessageInput(in)
	if err != nil {
		return message, err
	}
	message.Attachments, err = resolveAttachments(store, derefSlice(in.Attachments))
	return message, err
}

func parseMessageInput(in api.MessageInput) (session.Message, error) {
	id, err := uuid.Parse(in.Id)
	if err != nil {
		return session.Message{}, errors.Join(errInvalid, errors.New("the message ID must be a UUID"))
	}
	ids := derefSlice(in.Attachments)
	m := session.Message{ID: id.String(), Content: session.NormalizeText(in.Text)}
	if in.AnswersQuestionId != nil {
		m.AnswersQuestion = *in.AnswersQuestionId
	}
	if in.Mode != nil {
		if !in.Mode.Valid() {
			return session.Message{}, errors.Join(errInvalid, errors.New("the mode must be followUp, steer or reject"))
		}
		m.WhenBusy = string(*in.Mode)
	}
	if (m.Content == "" && len(ids) == 0) || utf8.RuneCountInString(m.Content) > maxMessage {
		return session.Message{}, errors.Join(errInvalid, errors.New("the message must have 1 to 32000 characters"))
	}
	return m, nil
}

func (h *handler) CreateBotSession(ctx context.Context, req api.CreateBotSessionRequestObject) (api.CreateBotSessionResponseObject, error) {
	if user := accountID(ctx); user != "" {
		if _, err := sqlc.New(h.AccountDB).HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: user, BotID: req.BotId}); err != nil {
			return nil, err
		}
		chat, err := h.AccountChat(user)
		if err != nil {
			return nil, err
		}
		row, err := chat.CreateSession(ctx, req.BotId)
		if err != nil {
			return nil, err
		}
		h.Changes.PublishFor(user, change.TopicSessions)
		return api.CreateBotSession201JSONResponse(sessionView(session.Session{
			ID: row.ID, ChannelKey: row.ChannelKey, CreatedAt: row.CreatedAt, UpdatedAt: row.CreatedAt, Title: row.Title, RunnerEditable: true,
		})), nil
	}
	c, err := h.Sessions.Create(ctx, botID(ctx))
	if err != nil {
		return nil, err
	}
	return api.CreateBotSession201JSONResponse(sessionView(c)), nil
}

func (h *handler) SendMessage(ctx context.Context, req api.SendMessageRequestObject) (api.SendMessageResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	m, err := parseMessage(h.uploads(ctx), *req.Body)
	if err != nil {
		return nil, err
	}
	c, err := h.Sessions.Get(ctx, botID(ctx), req.SessionId)
	if err != nil {
		return nil, err
	}
	if _, err := h.Sessions.Send(ctx, botID(ctx), c.ChannelKey, m); err != nil {
		return nil, err
	}
	return api.SendMessage202JSONResponse{SubmissionId: m.ID}, nil
}

func (h *handler) WithdrawMessage(ctx context.Context, req api.WithdrawMessageRequestObject) (api.WithdrawMessageResponseObject, error) {
	var m session.WithdrawnMessage
	var err error
	if user := accountID(ctx); user != "" {
		q := sqlc.New(h.AccountDB)
		conv, aErr := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{
			UserID: user, BotID: req.BotId, SessionID: req.SessionId,
		})
		if aErr != nil {
			if errors.Is(aErr, sql.ErrNoRows) {
				return nil, sql.ErrNoRows
			}
			return nil, aErr
		}
		if _, wErr := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: user, BotID: req.BotId}); errors.Is(wErr, sql.ErrNoRows) {
			return nil, account.ErrDenied
		} else if wErr != nil {
			return nil, wErr
		}
		receiptID := session.AccountWebReceiptID(user, req.SessionId, req.MessageId)
		if binding, bErr := q.AccountWebInput(ctx, sqlc.AccountWebInputParams{ID: receiptID, SessionID: req.SessionId, UserID: user}); bErr == nil {
			var pinned session.AccountWebGrant
			if json.Unmarshal([]byte(binding.Grant), &pinned) != nil {
				return nil, account.ErrDenied
			}
			if cErr := account.CheckWeb(ctx, q, conv, receiptID, pinned); cErr != nil {
				return nil, cErr
			}
		} else if !errors.Is(bErr, sql.ErrNoRows) {
			return nil, bErr
		}
		m, err = h.Sessions.Withdraw(ctx, req.BotId, req.SessionId, receiptID)
		if errors.Is(err, session.ErrNotFound) && receiptID != req.MessageId {
			m, err = h.Sessions.Withdraw(ctx, req.BotId, req.SessionId, req.MessageId)
		}
		if errors.Is(err, session.ErrNotFound) {
			chat, cErr := h.AccountChat(user)
			if cErr != nil {
				return nil, cErr
			}
			m, err = chat.WithdrawSessionInput(ctx, req.BotId, req.SessionId, req.MessageId)
		}
		if err != nil {
			return nil, err
		}
		if m.ID == receiptID {
			m.ID = req.MessageId
		}
		h.Changes.PublishFor(user, change.TopicSessions, change.TopicBoard)
	} else {
		m, err = h.Sessions.Withdraw(ctx, botID(ctx), req.SessionId, req.MessageId)
	}
	if err != nil {
		return nil, err
	}
	out := api.WithdrawMessage200JSONResponse{Id: m.ID, Text: m.Content, Attachments: m.Attachments}
	if out.Attachments == nil {
		out.Attachments = []api.Attachment{}
	}
	return out, nil
}

func (h *handler) SetSessionProject(ctx context.Context, req api.SetSessionProjectRequestObject) (api.SetSessionProjectResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	if _, err := h.Sessions.SetProjectOnRunner(ctx, botID(ctx), req.SessionId, req.Body.Cwd, req.Body.ExpectedRunnerId, req.Body.ExpectedEffectiveRunnerId); err != nil {
		return nil, err
	}
	c, err := h.Sessions.Get(ctx, botID(ctx), req.SessionId)
	if err != nil {
		return nil, err
	}
	return api.SetSessionProject200JSONResponse(sessionView(c)), nil
}

func (h *handler) SetSessionRunner(ctx context.Context, req api.SetSessionRunnerRequestObject) (api.SetSessionRunnerResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	var cwd string
	if req.Body.Cwd != nil {
		cwd = *req.Body.Cwd
	}
	c, err := h.Sessions.SetRunnerProject(ctx, botID(ctx), req.SessionId, strings.TrimSpace(req.Body.RunnerId), cwd, req.Body.ExpectedEffectiveRunnerId)
	if err != nil {
		return nil, err
	}
	return api.SetSessionRunner200JSONResponse(sessionView(c)), nil
}

func (h *handler) SetSessionSettings(ctx context.Context, req api.SetSessionSettingsRequestObject) (api.SetSessionSettingsResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	if err := h.Sessions.SetSession(ctx, botID(ctx), req.SessionId, *req.Body); err != nil {
		return nil, err
	}
	c, err := h.Sessions.Get(ctx, botID(ctx), req.SessionId)
	if err != nil {
		return nil, err
	}
	return api.SetSessionSettings200JSONResponse(sessionView(c)), nil
}

func (h *handler) PatchSessionSettings(ctx context.Context, req api.PatchSessionSettingsRequestObject) (api.PatchSessionSettingsResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	if err := h.Sessions.PatchSession(ctx, botID(ctx), req.SessionId, *req.Body); err != nil {
		return nil, err
	}
	c, err := h.Sessions.Get(ctx, botID(ctx), req.SessionId)
	if err != nil {
		return nil, err
	}
	return api.PatchSessionSettings200JSONResponse(sessionView(c)), nil
}

func (h *handler) AbortSession(ctx context.Context, req api.AbortSessionRequestObject) (api.AbortSessionResponseObject, error) {
	if err := h.Sessions.Stop(ctx, botID(ctx), req.SessionId, req.Params.RunTarget); err != nil {
		return nil, err
	}
	return api.AbortSession200JSONResponse{Status: api.OkStatusOk}, nil
}

func (h *handler) GetSessionCliRuntime(ctx context.Context, req api.GetSessionCliRuntimeRequestObject) (api.GetSessionCliRuntimeResponseObject, error) {
	var info engine.CLIRuntimeInfo
	var err error
	if user := accountID(ctx); user != "" {
		chat, chatErr := h.AccountChat(user)
		if chatErr != nil {
			return nil, chatErr
		}
		info, err = chat.SessionCLIRuntime(ctx, req.BotId, req.SessionId)
	} else {
		info, err = h.Sessions.CLIRuntime(ctx, botID(ctx), req.SessionId)
	}
	if err != nil {
		return nil, err
	}
	out := api.GetSessionCliRuntime200JSONResponse{
		Active:              info.Active,
		Running:             info.Running,
		Phase:               optional(info.Phase),
		Tool:                optional(info.Tool),
		CanStopTask:         optionalBool(info.CanStopTask),
		CanContextBreakdown: optionalBool(info.CanContextBreakdown),
		CanResources:        optionalBool(info.CanResources),
	}
	if len(info.Tasks) > 0 {
		tasks := make([]api.CLITask, len(info.Tasks))
		for i, t := range info.Tasks {
			tasks[i] = api.CLITask{
				Id:          t.ID,
				Type:        t.Type,
				Status:      t.Status,
				Description: optional(t.Description),
				Background:  optionalBool(t.Background),
			}
		}
		out.Tasks = &tasks
	}
	out.Resources = cliResources(info.Resources)
	if b := info.ContextBreakdown; b != nil {
		out.ContextBreakdown = &api.CLIContextBreakdown{
			Tokens: b.Tokens, ContextWindow: b.ContextWindow, Categories: contextCategories(b.Categories),
		}
	}
	return out, nil
}

func cliResources(r *dexoar.SessionResources) *api.CLIResources {
	if r == nil {
		return nil
	}
	return &api.CLIResources{Scope: optional(r.Scope), Rss: r.RSS, Processes: r.Processes}
}

func contextCategories(categories []dexoar.ContextCategory) []api.CLIContextCategory {
	cats := make([]api.CLIContextCategory, len(categories))
	for i, c := range categories {
		cat := api.CLIContextCategory{
			Name:   c.Name,
			Tokens: c.Tokens,
			Kind:   c.Kind,
		}
		if len(c.Items) > 0 {
			items := make([]api.CLIContextItem, len(c.Items))
			for j, item := range c.Items {
				items[j] = api.CLIContextItem{Name: item.Name, Tokens: item.Tokens}
			}
			cat.Items = &items
		}
		cats[i] = cat
	}
	return cats
}

func (h *handler) GetSessionContext(ctx context.Context, req api.GetSessionContextRequestObject) (api.GetSessionContextResponseObject, error) {
	var r engine.ContextReport
	var err error
	if user := accountID(ctx); user != "" {
		chat, chatErr := h.AccountChat(user)
		if chatErr != nil {
			return nil, chatErr
		}
		r, err = chat.SessionContext(ctx, req.BotId, req.SessionId)
	} else {
		r, err = h.Sessions.SessionContext(ctx, botID(ctx), req.SessionId)
	}
	if err != nil {
		return nil, err
	}
	t := r.SessionTotals
	out := api.GetSessionContext200JSONResponse{
		Tokens: r.Tokens, ContextWindow: r.ContextWindow, Estimated: r.Estimated,
		Categories: contextCategories(r.Categories), Resources: cliResources(r.Resources),
		SessionTotals: api.SessionTotals{
			Input: t.Input, Output: t.Output, CacheRead: t.CacheRead, CacheWrite: t.CacheWrite,
			CacheHitRate: t.CacheHitRate, Turns: t.Turns, Compactions: t.Compactions,
		},
	}
	if u := r.LatestTurn; u != nil {
		out.LatestTurn = &api.TurnUsage{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, CacheHitRate: u.CacheHitRate}
	}
	return out, nil
}

func (h *handler) StopSessionCliTask(ctx context.Context, req api.StopSessionCliTaskRequestObject) (api.StopSessionCliTaskResponseObject, error) {
	var err error
	if user := accountID(ctx); user != "" {
		chat, chatErr := h.AccountChat(user)
		if chatErr != nil {
			return nil, chatErr
		}
		err = chat.StopCLITask(ctx, req.BotId, req.SessionId, req.TaskId)
		if err == nil {
			h.Changes.PublishFor(user, change.TopicSessions)
		}
	} else {
		err = h.Sessions.StopCLITask(ctx, botID(ctx), req.SessionId, req.TaskId)
	}
	if err != nil {
		return nil, err
	}
	return api.StopSessionCliTask200JSONResponse{Status: api.OkStatusOk}, nil
}

func optionalBool(v bool) *bool {
	if !v {
		return nil
	}
	return &v
}

func (h *handler) MarkSessionSeen(ctx context.Context, req api.MarkSessionSeenRequestObject) (api.MarkSessionSeenResponseObject, error) {
	if user := accountID(ctx); user != "" {
		chat, err := h.AccountChat(user)
		if err != nil {
			return nil, err
		}
		if err := chat.MarkSessionSeen(ctx, req.BotId, req.SessionId); err != nil {
			return nil, err
		}
		h.Changes.PublishFor(user, change.TopicSessions, change.TopicBoard)
		return api.MarkSessionSeen204Response{}, nil
	}
	if err := h.Sessions.MarkSeen(ctx, botID(ctx), req.SessionId); err != nil {
		return nil, err
	}
	return api.MarkSessionSeen204Response{}, nil
}

func (h *handler) monitorSession(ctx context.Context, bot string, id int64) (string, error) {
	if user := accountID(ctx); user != "" {
		_, err := sqlc.New(h.AccountDB).AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{
			UserID: user, BotID: bot, SessionID: id,
		})
		return bot, err
	}
	return botID(ctx), nil
}

func (h *handler) ListSessionMonitors(ctx context.Context, req api.ListSessionMonitorsRequestObject) (api.ListSessionMonitorsResponseObject, error) {
	bot, err := h.monitorSession(ctx, req.BotId, req.SessionId)
	if err != nil {
		return nil, err
	}
	monitors, err := h.Sessions.ListMonitors(ctx, bot, req.SessionId)
	if err != nil {
		return nil, err
	}
	out := make([]api.Monitor, len(monitors))
	for i, t := range monitors {
		out[i] = monitorResponse(t)
	}
	return api.ListSessionMonitors200JSONResponse{Monitors: out}, nil
}

func (h *handler) CreateSessionMonitor(ctx context.Context, req api.CreateSessionMonitorRequestObject) (api.CreateSessionMonitorResponseObject, error) {
	bot, err := h.monitorSession(ctx, req.BotId, req.SessionId)
	if err != nil {
		return nil, err
	}
	if accountID(ctx) == "" {
		if _, err := h.Sessions.Get(ctx, bot, req.SessionId); err != nil {
			return nil, err
		}
	}
	b := req.Body
	if b == nil {
		return nil, errInvalid
	}
	a := session.MonitorSetArgs{TaskID: b.TaskId, Wait: b.Wait, Prompt: b.Prompt}
	user := cmp.Or(accountID(ctx), "owner")
	m, err := h.Sessions.CreateUserMonitor(ctx, user, bot, req.SessionId, a)
	if err != nil {
		return nil, taskError(err)
	}
	return api.CreateSessionMonitor201JSONResponse(monitorResponse(m)), nil
}

func (h *handler) UpdateSessionMonitor(ctx context.Context, req api.UpdateSessionMonitorRequestObject) (api.UpdateSessionMonitorResponseObject, error) {
	bot, err := h.monitorSession(ctx, req.BotId, req.SessionId)
	if err != nil {
		return nil, err
	}
	if accountID(ctx) == "" {
		if _, err := h.Sessions.Get(ctx, bot, req.SessionId); err != nil {
			return nil, err
		}
	}
	if req.Body == nil {
		return nil, errInvalid
	}
	m, err := h.Sessions.UpdateUserWaitMonitor(ctx, accountID(ctx), bot, req.SessionId, req.MonitorId, string(req.Body.Action), req.Body.IntervalSeconds)
	if err != nil {
		return nil, taskError(err)
	}
	return api.UpdateSessionMonitor200JSONResponse(monitorResponse(m)), nil
}

func (h *handler) StopSessionMonitor(ctx context.Context, req api.StopSessionMonitorRequestObject) (api.StopSessionMonitorResponseObject, error) {
	bot, err := h.monitorSession(ctx, req.BotId, req.SessionId)
	if err != nil {
		return nil, err
	}
	if accountID(ctx) == "" {
		if _, err := h.Sessions.Get(ctx, bot, req.SessionId); err != nil {
			return nil, err
		}
	}
	var row session.MonitorInfo
	if user := accountID(ctx); user != "" {
		if strings.HasPrefix(req.MonitorId, "command-") && requester(ctx).role == "admin" {
			row, err = h.Sessions.StopMonitor(ctx, bot, req.SessionId, req.MonitorId)
		} else {
			row, err = h.Sessions.StopUserMonitor(ctx, user, bot, req.SessionId, req.MonitorId)
		}
	} else {
		row, err = h.Sessions.StopMonitor(ctx, bot, req.SessionId, req.MonitorId)
	}
	if err != nil {
		return nil, err
	}
	return api.StopSessionMonitor200JSONResponse(monitorResponse(row)), nil
}

func (h *handler) GetSessionMonitorCommand(ctx context.Context, req api.GetSessionMonitorCommandRequestObject) (api.GetSessionMonitorCommandResponseObject, error) {
	bot, err := h.monitorSession(ctx, req.BotId, req.SessionId)
	if err != nil {
		return nil, err
	}
	command, output, err := h.Sessions.MonitorCommandDetail(ctx, bot, req.SessionId, req.MonitorId)
	if err != nil {
		return nil, err
	}
	body := api.MonitorCommand{Command: command}
	if output != "" {
		body.Output = &output
	}
	return api.GetSessionMonitorCommand200JSONResponse{
		Body:    body,
		Headers: api.GetSessionMonitorCommand200ResponseHeaders{CacheControl: "no-store"},
	}, nil
}

// Project the public summary explicitly. Process labels are included only when explicitly set,
// never when falling back to historical truncated command text.
func monitorResponse(m session.MonitorInfo) api.Monitor {
	out := api.Monitor{Wait: new(m.Wait), Id: m.ID, Type: api.MonitorType(m.Type), State: api.MonitorState(m.State), CreatedAt: m.CreatedAt, EndedAt: m.EndedAt, ExitStatus: m.ExitStatus}
	if m.Type == "process" {
		if m.Label != "" && m.Label != background.CutLabel(m.Command) {
			if folded := foldMonitorLabel(m.Label); folded != "" {
				out.Label = &folded
			}
		}
	} else {
		if m.DueAt > 0 {
			out.DueAt = &m.DueAt
		}
		out.Prompt = &m.Prompt
		out.IntervalSeconds = &m.IntervalSeconds
		out.MaxRuns = &m.MaxRuns
		out.Runs = &m.Runs
		out.ExpiresAt = &m.ExpiresAt
		out.Outcome = &m.Outcome
	}
	return out
}

func foldMonitorLabel(label string) string {
	folded := strings.Join(strings.Fields(label), " ")
	if utf8.RuneCountInString(folded) <= 60 {
		return folded
	}
	return string([]rune(folded)[:60])
}

func (h *handler) GetMainSession(ctx context.Context, _ api.GetMainSessionRequestObject) (api.GetMainSessionResponseObject, error) {
	c, err := h.Sessions.Main(ctx, botID(ctx))
	if err != nil {
		return nil, err
	}
	out := sessionView(c)
	h.sessionActivities(ctx, []sessionActivitySource{{owner: botID(ctx), Session: c}})[0].apply(&out)
	return api.GetMainSession200JSONResponse(out), nil
}

func (h *handler) ClearContext(ctx context.Context, req api.ClearContextRequestObject) (api.ClearContextResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	id, err := uuid.Parse(req.Body.Id)
	if err != nil {
		return nil, errors.Join(errInvalid, err)
	}
	handoff := strings.TrimSpace(deref(req.Body.Handoff))
	if utf8.RuneCountInString(handoff) > maxMessage {
		return nil, errors.Join(errInvalid, errors.New("the handoff must have at most 32000 characters"))
	}
	if user := accountID(ctx); user != "" {
		if _, err := sqlc.New(h.AccountDB).AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{
			UserID: user, BotID: req.BotId, SessionID: req.SessionId,
		}); err != nil {
			return nil, err
		}
		if err := h.Sessions.Clear(ctx, req.BotId, req.SessionId, id.String(), "web", handoff); err != nil {
			return nil, err
		}
		h.Changes.PublishFor(user, change.TopicSessions, change.TopicBoard)
		return api.ClearContext202JSONResponse{SubmissionId: id.String()}, nil
	}
	if err := h.Sessions.Clear(ctx, botID(ctx), req.SessionId, id.String(), "web", handoff); err != nil {
		return nil, err
	}
	return api.ClearContext202JSONResponse{SubmissionId: id.String()}, nil
}

func (h *handler) CompactSession(ctx context.Context, req api.CompactSessionRequestObject) (api.CompactSessionResponseObject, error) {
	instructions, requestID := "", ""
	if req.Body != nil {
		instructions = strings.TrimSpace(deref(req.Body.Instructions))
		if req.Body.Id != nil {
			id, err := uuid.Parse(*req.Body.Id)
			if err != nil {
				return nil, errors.Join(errInvalid, err)
			}
			requestID = id.String()
		}
	}
	if utf8.RuneCountInString(instructions) > maxMessage {
		return nil, errors.Join(errInvalid, errors.New("the instructions must have at most 32000 characters"))
	}
	if user := accountID(ctx); user != "" {
		chat, err := h.AccountChat(user)
		if err != nil {
			return nil, err
		}
		if err := chat.CompactSession(ctx, req.BotId, req.SessionId, instructions, requestID); err != nil {
			return nil, err
		}
		h.Changes.PublishFor(user, change.TopicSessions, change.TopicBoard)
		return api.CompactSession202Response{}, nil
	}
	if err := h.Sessions.Compact(ctx, botID(ctx), req.SessionId, instructions, requestID); err != nil {
		return nil, err
	}
	return api.CompactSession202Response{}, nil
}

func (h *handler) ForkSession(ctx context.Context, req api.ForkSessionRequestObject) (api.ForkSessionResponseObject, error) {
	if req.Body == nil || req.Body.EntryId <= 0 {
		return nil, errInvalid
	}
	requestID := ""
	if req.Body.Id != nil {
		id, err := uuid.Parse(*req.Body.Id)
		if err != nil {
			return nil, errors.Join(errInvalid, err)
		}
		requestID = id.String()
	}
	runnerID := ""
	if req.Body.RunnerId != nil {
		runnerID = *req.Body.RunnerId
	}
	before := req.Body.Before != nil && *req.Body.Before
	if user := accountID(ctx); user != "" {
		chat, err := h.AccountChat(user)
		if err != nil {
			return nil, err
		}
		id, err := chat.ForkSession(ctx, req.BotId, req.SessionId, req.Body.EntryId, before, requestID, runnerID)
		if err != nil {
			return nil, err
		}
		h.Changes.PublishFor(user, change.TopicSessions, change.TopicBoard)
		return api.ForkSession201JSONResponse{SessionId: id}, nil
	}
	fork, err := h.Sessions.Fork(ctx, botID(ctx), req.SessionId, req.Body.EntryId, before, requestID, runnerID)
	if err != nil {
		return nil, err
	}
	return api.ForkSession201JSONResponse{SessionId: fork.ID}, nil
}

func (h *handler) ContinueSession(ctx context.Context, req api.ContinueSessionRequestObject) (api.ContinueSessionResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	id, err := uuid.Parse(req.Body.Id)
	if err != nil {
		return nil, errors.Join(errInvalid, err)
	}
	if user := accountID(ctx); user != "" {
		chat, err := h.AccountChat(user)
		if err != nil {
			return nil, err
		}
		changed := func() { h.Changes.PublishFor(user, change.TopicSessions, change.TopicBoard) }
		if err := chat.ContinueSession(ctx, req.BotId, req.SessionId, id.String(), changed); err != nil {
			return nil, err
		}
		return api.ContinueSession202JSONResponse{SubmissionId: id.String()}, nil
	}
	if err := h.Sessions.Continue(ctx, botID(ctx), req.SessionId, id.String()); err != nil {
		return nil, err
	}
	return api.ContinueSession202JSONResponse{SubmissionId: id.String()}, nil
}
