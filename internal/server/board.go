package server

import (
	"context"
	"errors"
	"time"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/automation"
	"github.com/recally-io/dex/internal/bot"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/session"
	"github.com/recally-io/dex/internal/settings"
	"github.com/recally-io/dex/internal/task"
)

const idleSidebarAge = 7 * 24 * time.Hour

func (h *handler) GetBoardAttention(ctx context.Context, _ api.GetBoardAttentionRequestObject) (api.GetBoardAttentionResponseObject, error) {
	bots, err := h.Bots.ListBots(ctx)
	if err != nil {
		return nil, err
	}
	results, err := h.Automations.Results(ctx, false)
	if err != nil {
		return nil, err
	}
	reviews, err := h.Tasks.ListOwnerReviews(ctx)
	if err != nil {
		return nil, err
	}
	tasks, err := h.Tasks.ListTasks(ctx, task.Filter{Status: task.StatusInProgress})
	if err != nil {
		return nil, err
	}
	taskAttention := make([]api.BoardAttentionTaskReview, 0)
	for _, t := range tasks {
		if t.Task.Status == task.StatusInProgress && t.State(t.Task) == "needs_attention" {
			taskAttention = append(taskAttention, api.BoardAttentionTaskReview{
				Key: task.FormatKey(t.Task.Number), Title: t.Task.Title, AssigneeBotId: t.Task.AssigneeBotID,
			})
		}
	}
	out := api.BoardAttention{
		Sessions: []api.BoardAttentionSession{}, Recent: []api.BoardRecentSession{}, Automations: []api.BoardAttentionAutomation{},
		Results: make([]api.AutomationResultSummary, 0, len(results)), TaskReviews: make([]api.BoardAttentionTaskReview, 0, len(reviews)),
		TaskAttention: &taskAttention,
	}
	for _, r := range results {
		out.Results = append(out.Results, api.AutomationResultSummary{
			RunId: r.RunID, BotId: r.BotID, AutomationId: r.AutomationID, AutomationName: r.AutomationName,
			SessionId: r.SessionID, Outcome: api.AutomationResultSummaryOutcome(r.Outcome), Summary: r.Summary,
			CreatedAt: r.CreatedAt, Read: r.Read, RunnerId: r.RunnerID, Cwd: r.Cwd,
		})
	}
	for _, r := range reviews {
		out.TaskReviews = append(out.TaskReviews, api.BoardAttentionTaskReview{
			Key: task.FormatKey(r.Number), Title: r.Title, AssigneeBotId: r.AssigneeBotID,
		})
	}
	modelChecks := make(map[engine.ModelRef]bool)
	var sources []sessionActivitySource
	for _, bot := range bots {
		main, err := h.Sessions.ExistingMain(ctx, bot.ID)
		if err != nil {
			return nil, err
		}
		if main != nil {
			sources = append(sources, sessionActivitySource{owner: bot.ID, Session: *main})
		}
		sessions, err := h.Sessions.List(ctx, bot.ID)
		if err != nil {
			return nil, err
		}
		for _, session := range sessions {
			// Cross-Bot child sessions appear in both lists. Count them for their own Bot.
			if session.BotID == "" && (session.AutomationID == "" || session.HasOwnerMessage) {
				sources = append(sources, sessionActivitySource{owner: bot.ID, Session: session})
			}
		}
		list, err := h.Automations.List(ctx, bot.ID)
		if err != nil {
			return nil, err
		}
		for _, a := range list {
			item := api.BoardAttentionAutomation{Id: a.ID, BotId: bot.ID, Name: a.Name}
			if a.Enabled {
				item.Setup, err = h.automationNeedsModel(ctx, bot, a, modelChecks)
				if err != nil {
					return nil, err
				}
			}
			if item.Setup && a.Session == "session" && a.TargetSessionID != 0 {
				item.TargetSessionId = new(a.TargetSessionID)
			}
			out.Automations = append(out.Automations, item)
		}
	}
	activeMonitors, err := h.Sessions.ListActiveMonitorCounts(ctx)
	if err != nil {
		return nil, err
	}
	sessionTitles := make(map[int64]string, len(sources))
	for _, c := range sources {
		if c.ChannelKey == session.MainKey {
			sessionTitles[c.ID] = "Main"
		} else {
			sessionTitles[c.ID] = c.Title
		}
	}
	cutoff := time.Now().Add(-idleSidebarAge).UnixMilli()
	for i, activity := range h.sessionActivities(ctx, sources) {
		c := sources[i]
		monitors := activeMonitors[c.ID]
		if sidebarCandidate(c.Session, activity.State, cutoff) {
			out.Recent = append(out.Recent, api.BoardRecentSession{Id: c.ID, BotId: c.owner, Title: c.Title, UpdatedAt: c.UpdatedAt})
		}
		state := activity.State
		if state == api.SessionActivityStateIdle && monitors == 0 {
			continue
		}
		if state == api.SessionActivityStateIdle && monitors > 0 {
			state = api.SessionActivityStateRunning
		}
		item := api.BoardAttentionSession{
			Id: c.ID, BotId: c.owner, Title: c.Title, Main: c.ChannelKey == session.MainKey, Busy: c.Busy || activity.State == api.SessionActivityStateRunning,
			State: api.BoardAttentionSessionState(state), Since: activity.Since, StalledAt: activity.StalledAt,
			LastActivityAt: activity.LastActivityAt, ToolStartedAt: activity.ToolStartedAt,
		}
		if monitors > 0 {
			item.ActiveMonitors = new(monitors)
		}
		if c.ParentID != 0 {
			item.ParentId = new(c.ParentID)
			if pt := sessionTitles[c.ParentID]; pt != "" {
				item.ParentTitle = new(pt)
			}
		}
		if q := c.Question; q != nil && q.Status == "open" {
			item.Question = &api.BoardAttentionQuestion{Id: q.ID, Text: q.Text, Options: q.Options}
			if delivery, ok, taskErr := h.Sessions.DeliveryTask(ctx, c.ID); taskErr != nil {
				return nil, taskErr
			} else if ok {
				item.TaskKey = new(task.FormatKey(delivery.Number))
				item.TaskTitle = &delivery.Title
			}
		}
		out.Sessions = append(out.Sessions, item)
	}
	return api.GetBoardAttention200JSONResponse(out), nil
}

// sidebarCandidate runs on the same sources as Board, but does not decide which states appear on Board.
func sidebarCandidate(c session.Session, state api.SessionActivityState, cutoff int64) bool {
	if c.ChannelKey == session.MainKey {
		return false
	}
	if c.ParentID != 0 {
		if !c.HasOwnerMessage {
			return false
		}
	} else if c.AutomationID != "" && !c.HasOwnerMessage {
		return false
	}
	return state != api.SessionActivityStateIdle || c.EndedAt > 0 && c.UpdatedAt >= cutoff
}

func (h *handler) automationNeedsModel(ctx context.Context, bot bot.Bot, a automation.Automation, checked map[engine.ModelRef]bool) (bool, error) {
	primary := engine.ModelRef{Provider: bot.Provider, ModelID: bot.ModelID}
	if a.Session == "session" && a.TargetSessionID != 0 {
		target, err := h.Sessions.Get(ctx, bot.ID, a.TargetSessionID)
		if errors.Is(err, session.ErrNotFound) {
			// A missing target needs a new binding, not a model.
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if target.Settings.ModelID != "" {
			primary = engine.ModelRef{Provider: target.Settings.Provider, ModelID: target.Settings.ModelID}
		}
	}
	fallback := engine.ModelRef{Provider: bot.FallbackProvider, ModelID: bot.FallbackModelID}
	for _, model := range [...]engine.ModelRef{primary, fallback} {
		if model.ModelID == "" {
			continue
		}
		usable, ok := checked[model]
		if !ok {
			err := h.Settings.CheckModel(ctx, model.Provider, model.ModelID)
			usable = err == nil || errors.Is(err, engine.ErrModelsPending)
			if !usable && !errors.Is(err, settings.ErrInvalid) {
				return false, err
			}
			checked[model] = usable
		}
		if usable {
			return false, nil
		}
	}
	return true, nil
}
