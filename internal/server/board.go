package server

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/settings"
	"github.com/vaayne/dex/internal/task"
)

const idleSidebarAge = 7 * 24 * time.Hour

// A request can share only a read that starts after it arrives. Group waiters
// behind the current read so a change event never receives the previous result.
type boardReads struct {
	mu   sync.Mutex
	next atomic.Pointer[boardRead]
}

type boardRead struct {
	result api.GetBoardAttentionResponseObject
}

func (h *handler) GetBoardAttention(ctx context.Context, _ api.GetBoardAttentionRequestObject) (api.GetBoardAttentionResponseObject, error) {
	g := &h.board
	batch := g.next.Load()
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if batch != nil && batch.result != nil {
		return batch.result, nil
	}
	// Only callers already waiting on the mutex can use this result.
	g.next.Store(&boardRead{})
	result, err := h.readBoard(ctx)
	if batch != nil && err == nil {
		batch.result = result
	}
	return result, err
}

func (h *handler) readBoard(ctx context.Context) (api.GetBoardAttentionResponseObject, error) {
	sessions, err := h.Sessions.BoardSessions(ctx)
	if err != nil {
		return nil, err
	}
	results, err := h.Automations.Results(ctx, false)
	if err != nil {
		return nil, err
	}
	tasks, err := h.Tasks.ListTasks(ctx, task.Filter{})
	if err != nil {
		return nil, err
	}
	// Keep this in step with the Board "Needs you" section: every Task in review, and in-progress
	// Tasks that need attention. The Board, the sidebar badge, and the Activity pill share this count.
	taskAttention := make([]api.BoardAttentionTaskReview, 0)
	for _, t := range tasks {
		if t.Task.Status == task.StatusInReview || t.Task.Status == task.StatusInProgress && t.State(t.Task) == "needs_attention" {
			taskAttention = append(taskAttention, api.BoardAttentionTaskReview{
				Key: task.FormatKey(t.Task.Number), Title: t.Task.Title, AssigneeBotId: t.Task.AssigneeBotID,
			})
		}
	}
	out := api.BoardAttention{
		Sessions: []api.BoardAttentionSession{}, Recent: []api.BoardRecentSession{}, Automations: []api.BoardAttentionAutomation{},
		Results:       make([]api.AutomationResultSummary, 0, len(results)),
		TaskAttention: &taskAttention,
	}
	for _, r := range results {
		out.Results = append(out.Results, api.AutomationResultSummary{
			RunId: r.RunID, BotId: r.BotID, AutomationId: r.AutomationID, AutomationName: r.AutomationName,
			SessionId: r.SessionID, Outcome: api.AutomationResultSummaryOutcome(r.Outcome), Summary: r.Summary,
			CreatedAt: r.CreatedAt, Read: r.Read, RunnerId: r.RunnerID, Cwd: r.Cwd,
		})
	}
	modelChecks := make(map[engine.ModelRef]bool)
	sources := make([]sessionActivitySource, len(sessions))
	for i, c := range sessions {
		sources[i] = sessionActivitySource{owner: c.BotID, Session: c}
	}
	list, err := h.Automations.BoardSettings(ctx)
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
		out.Automations = append(out.Automations, item)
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

func (h *handler) automationNeedsModel(ctx context.Context, a sqlc.ListBoardAutomationsRow, checked map[engine.ModelRef]bool) (bool, error) {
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
