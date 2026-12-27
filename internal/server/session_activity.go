package server

import (
	"context"
	"time"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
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
		status := h.Sessions.Status(s.Session)
		view.State = api.SessionActivityState(status.State)
		if view.State == "" {
			view.State = api.SessionActivityStateIdle
		}
		if view.State == api.SessionActivityStateQueued && h.Envs != nil && h.Envs.Status(ctx, s.owner, s.EffectiveRunnerID()) == "offline" {
			view.State = api.SessionActivityStateOffline
		}
		if s.ExecutionID != 0 && (view.State == api.SessionActivityStateRunning || view.State == api.SessionActivityStateIdle) {
			refs = append(refs, s.ref())
		}
		if status.Since != 0 {
			view.Since = new(status.Since)
		}
	}
	var activity map[engine.Ref]engine.Activity
	if user := accountID(ctx); user != "" && len(refs) > 0 {
		if chat, err := h.AccountChat(user); err == nil {
			activity = chat.Activity(ctx, refs)
		}
	} else if h.Engine != nil {
		activity = h.Engine.Activity(refs)
	}
	for i, s := range sources {
		view := &views[i]
		native, active := activity[s.ref()]
		// Continue can start a native turn without a Session receipt. The cache contains
		// only observed live runs; it does not provide a receipt start time.
		if view.State == api.SessionActivityStateIdle && active {
			view.State = api.SessionActivityStateRunning
		}
		if view.State != api.SessionActivityStateRunning {
			continue
		}
		view.Activity = native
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
	s.Busy = s.Busy || v.State == api.SessionActivityStateRunning
	s.LastActivityAt, s.ToolStartedAt = v.LastActivityAt, v.ToolStartedAt
}
