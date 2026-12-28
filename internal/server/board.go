package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/settings"
	"github.com/vaayne/dex/internal/task"
)

const idleSidebarAge = 7 * 24 * time.Hour

func (h *handler) GetBoardAttention(ctx context.Context, _ api.GetBoardAttentionRequestObject) (api.GetBoardAttentionResponseObject, error) {
	out, err := h.boardAttention(ctx)
	if err != nil {
		return nil, err
	}
	return api.GetBoardAttention200JSONResponse(*out), nil
}

func (h *handler) boardAttention(ctx context.Context) (*api.BoardAttention, error) {
	user := cmp.Or(requestUserID(ctx), "owner")
	sessions, err := h.Sessions.BoardSessions(ctx, user)
	if err != nil {
		return nil, err
	}
	results, err := h.Automations.ResultsForUser(ctx, user, false)
	if err != nil {
		return nil, err
	}
	tasks, err := h.taskRecords(ctx).WorkTasks(ctx, "", false)
	if err != nil {
		return nil, err
	}
	// Keep this in step with the Board "Needs you" section: every Task in review, and in-progress
	// Tasks that need attention. The Board, the sidebar badge, and the Activity pill share this count.
	taskAttention := make([]api.BoardAttentionTaskReview, 0)
	delivery := deliveryTasks(tasks)
	needs := make(map[string]bool)
	for _, t := range tasks {
		if t.Status == task.StatusInReview || t.NeedsAttention != 0 {
			needs[task.FormatKey(t.Number)] = true
			taskAttention = append(taskAttention, api.BoardAttentionTaskReview{
				Key: task.FormatKey(t.Number), Title: t.Title, AssigneeBotId: t.AssigneeBotID,
			})
		}
	}
	out := api.BoardAttention{
		Sessions: []api.BoardAttentionSession{}, Recent: []api.BoardRecentSession{}, Automations: []api.BoardAttentionAutomation{},
		Results:       make([]api.AutomationResultSummary, 0, len(results)),
		TaskAttention: &taskAttention,
	}
	for _, r := range results {
		key := ""
		if r.TaskNumber != 0 {
			key = task.FormatKey(r.TaskNumber)
		} else if index, ok := delivery[r.SessionID]; ok && tasks[index].AssigneeBotID == r.BotID {
			key = task.FormatKey(tasks[index].Number)
		}
		if r.Outcome == "failed" {
			needs[cmp.Or(key, "run:"+r.RunID)] = true
		}
		out.Results = append(out.Results, api.AutomationResultSummary{
			TaskKey: optional(key), EndedAt: new(r.EndedAt), RunId: r.RunID, BotId: r.BotID, AutomationId: r.AutomationID, AutomationName: r.AutomationName,
			SessionId: r.SessionID, Outcome: api.AutomationResultSummaryOutcome(r.Outcome), Summary: r.Summary,
			CreatedAt: r.CreatedAt, Read: r.Read, RunnerId: r.RunnerID, Cwd: r.Cwd,
		})
	}
	modelChecks := make(map[boardModel]bool)
	sources := make([]sessionActivitySource, len(sessions))
	for i, c := range sessions {
		sources[i] = sessionActivitySource{owner: c.BotID, Session: c}
	}
	list, err := h.Automations.BoardSettings(ctx, user)
	if err != nil {
		return nil, err
	}
	for _, a := range list {
		item := api.BoardAttentionAutomation{Id: a.ID, BotId: a.BotID, Name: a.Name}
		if a.Enabled != 0 {
			item.Setup, err = h.automationNeedsModel(ctx, a, modelChecks)
			if err != nil {
				return nil, err
			}
		}
		if item.Setup && a.Session == "session" && a.TargetSessionID.Int64 != 0 {
			item.TargetSessionId = new(a.TargetSessionID.Int64)
		}
		if item.Setup {
			needs["setup:"+item.Id] = true
		}
		out.Automations = append(out.Automations, item)
	}
	activeMonitors, err := h.Sessions.ListActiveMonitorCounts(ctx, user)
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
			item.TaskKey, item.TaskTitle = optional(c.TaskKey), optional(c.TaskTitle)
			if index, ok := delivery[c.ID]; ok && tasks[index].AssigneeBotID == c.BotID {
				needs[task.FormatKey(tasks[index].Number)] = true
			} else {
				needs[fmt.Sprintf("session:%d", c.ID)] = true
			}
		}
		out.Sessions = append(out.Sessions, item)
	}
	held, err := h.Events.ListUserHeld(ctx, user)
	if err != nil {
		return nil, err
	}
	count := len(needs)
	if len(held) > 0 {
		count += int(held[0].Total)
	}
	out.AttentionCount = new(count)
	return &out, nil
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

type boardModel struct {
	bot   string
	model engine.ModelRef
}

func (h *handler) automationNeedsModel(ctx context.Context, a sqlc.ListBoardAutomationsRow, checked map[boardModel]bool) (bool, error) {
	primary := engine.ModelRef{Provider: a.ModelProvider, ModelID: a.ModelID}
	if a.Session == "session" && a.TargetSessionID.Int64 != 0 {
		if !a.TargetID.Valid {
			return false, nil
		}
		if a.TargetModel.String != "" {
			primary = engine.ModelRef{Provider: a.TargetProvider.String, ModelID: a.TargetModel.String}
		}
	}
	fallback := engine.ModelRef{Provider: a.FallbackProvider, ModelID: a.FallbackModelID}
	for _, model := range [...]engine.ModelRef{primary, fallback} {
		if model.ModelID == "" {
			continue
		}
		key := boardModel{model: model, bot: a.BotID}
		usable, ok := checked[key]
		if !ok {
			err := account.CheckModel(ctx, sqlc.New(h.AccountDB), accountID(ctx), key.bot, model)
			usable = err == nil || errors.Is(err, engine.ErrModelsPending)
			if !usable && !errors.Is(err, settings.ErrInvalid) && !errors.Is(err, account.ErrDenied) {
				return false, err
			}
			checked[key] = usable
		}
		if usable {
			return false, nil
		}
	}
	return true, nil
}
