package server

import (
	"context"
	"time"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/session"
)

type sessionActivitySource struct {
	owner string
	session.Session
}

func (s sessionActivitySource) ref() engine.Ref {
	return engine.Ref{BotID: s.owner, ID: s.ExecutionID}
}

type sessionActivityView struct {
	api.SessionActivity
	engine.Activity
}

// sessionActivities projects navigation state without opening executions or reading transcripts.
func (h *handler) sessionActivities(ctx context.Context, sources []sessionActivitySource) []sessionActivityView {
	views := make([]sessionActivityView, len(sources))
	var refs []engine.Ref
	for i, s := range sources {
		view := &views[i]
		if s.ArchivedAt != 0 {
			view.State = api.SessionActivityStateArchived
			continue
		}
		status := h.Sessions.Status(s.owner, s.Session)
		view.State = api.SessionActivityState(status.State)
		if view.State == "" {
			view.State = api.SessionActivityStateIdle
		}
		if view.State == api.SessionActivityStateQueued && h.Envs.Status(ctx, s.owner, h.Sessions.QueuedRunnerID(ctx, s.Session)) == "offline" {
			view.State = api.SessionActivityStateOffline
		}
		if view.State == api.SessionActivityStateRunning && s.ExecutionID != 0 {
			refs = append(refs, s.ref())
		}
		if status.Since != 0 {
			view.Since = new(status.Since)
		}
	}
	activity := h.Engine.Activity(refs)
	for i, s := range sources {
		view := &views[i]
		if view.State != api.SessionActivityStateRunning {
			continue
		}
		view.Activity = activity[s.ref()]
		if at := view.ToolStartedAt; at != nil {
			view.StalledAt = new(*at + (30 * time.Minute).Milliseconds())
		} else if at := view.LastActivityAt; at != nil {
			view.StalledAt = new(*at + (5 * time.Minute).Milliseconds())
		}
	}
	return views
}

func (v sessionActivityView) apply(s *api.Session) {
	s.Activity = &v.SessionActivity
	s.LastActivityAt, s.ToolStartedAt = v.LastActivityAt, v.ToolStartedAt
}
