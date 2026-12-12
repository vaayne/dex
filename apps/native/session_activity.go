package main

import (
	"cmp"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

const sessionStalledState api.SessionActivityState = "stalled"

func sessionOwner(c api.Session, botID string) string {
	if c.BotId != nil {
		return *c.BotId
	}
	return botID
}

func sessionState(c api.Session, now int64) api.SessionActivityState {
	if c.Activity != nil && c.Activity.State.Valid() {
		return runningState(c.Activity.State, c.Activity.StalledAt, now)
	}
	// Older servers do not distinguish queued from running, or idle from a read result.
	switch {
	case c.ArchivedAt != nil:
		return api.SessionActivityStateArchived
	case c.Question != nil && c.Question.Status == api.Open:
		return api.SessionActivityStateAttention
	case c.Busy:
		return runningState(api.SessionActivityStateRunning, legacyStalledAt(c.ToolStartedAt, c.LastActivityAt), now)
	default:
		return api.SessionActivityStateIdle
	}
}

func boardSessionState(c api.BoardAttentionSession, now int64) api.SessionActivityState {
	return runningState(api.SessionActivityState(c.State), cmp.Or(c.StalledAt, legacyStalledAt(c.ToolStartedAt, c.LastActivityAt)), now)
}

func runningState(state api.SessionActivityState, deadline *int64, now int64) api.SessionActivityState {
	if state == api.SessionActivityStateRunning && deadline != nil && now >= *deadline {
		return sessionStalledState
	}
	return state
}

func legacyStalledAt(tool, activity *int64) *int64 {
	if tool != nil {
		return new(*tool + (30 * time.Minute).Milliseconds())
	}
	if activity != nil {
		return new(*activity + (5 * time.Minute).Milliseconds())
	}
	return nil
}

// Match the Web navigation order. Idle does not mean a result is available.
func sessionPriority(state api.SessionActivityState) int {
	switch state {
	case api.SessionActivityStateAttention:
		return 0
	case sessionStalledState:
		return 1
	case api.SessionActivityStateOffline:
		return 2
	case api.SessionActivityStateRunning:
		return 3
	case api.SessionActivityStateQueued:
		return 4
	case api.SessionActivityStateDone, api.SessionActivityStateFailed:
		return 5
	case api.SessionActivityStateArchived:
		return 7
	case api.SessionActivityStateIdle:
		return 6
	}
	return 6
}

// sessionStatus supplies the same icon and label to each native session surface.
func sessionStatus(cx *core.Scope, state api.SessionActivityState) (func() *core.SVG, func() core.Color, string) {
	colors := ui.ColorsOf(cx)
	switch state {
	case api.SessionActivityStateAttention:
		return lucide.MessageCircleQuestionMark, colors.Warn, locales.SessionNeedsYou(cx)
	case sessionStalledState:
		return lucide.TriangleAlert, colors.Warn, locales.Stalled(cx)
	case api.SessionActivityStateRunning:
		return lucide.LoaderCircle, colors.Accent, locales.SessionRunning(cx)
	case api.SessionActivityStateOffline:
		return lucide.Unplug, colors.Muted, locales.SessionOffline(cx)
	case api.SessionActivityStateDone:
		return lucide.CircleCheck, colors.Up, locales.SessionDone(cx)
	case api.SessionActivityStateFailed:
		return lucide.CircleX, colors.Danger, locales.SessionFailed(cx)
	case api.SessionActivityStateQueued:
		return lucide.CircleDashed, colors.Muted, locales.SessionQueued(cx)
	case api.SessionActivityStateArchived:
		return lucide.Archive, colors.Muted, locales.Archived(cx)
	case api.SessionActivityStateIdle:
		return lucide.Circle, colors.Muted, locales.Idle(cx)
	}
	return lucide.Circle, colors.Muted, locales.Idle(cx)
}

// sessionStatusIcon keeps the running indicator in motion unless the Owner reduces motion.
func sessionStatusIcon(cx *core.Scope, state api.SessionActivityState, size core.Points) core.Node {
	if state == "" {
		return ui.Icon(lucide.MessageCircle, size, ui.ColorsOf(cx).Muted)
	}
	icon, tint, _ := sessionStatus(cx, state)
	if state != api.SessionActivityStateRunning {
		return ui.Icon(icon, size, tint)
	}
	return core.Dynamic(func(inner *core.Scope) core.Node {
		style := core.Style{Width: core.Pt(size), Height: core.Pt(size), FlexShrink: core.NoShrink}
		if !ui.ReduceMotion(inner) {
			turn := core.NewAnimatedValue(inner, 0)
			inner.StartAnimation(core.ValueKeyframes(turn, core.KeyframeTiming{
				Duration: time.Second, Iterations: core.Forever, Easing: core.Easing{Bezier: core.Linear},
			}, core.Stops(0, 360)...), nil)
			style.Animated = &core.AnimatedStyle{Rotate: turn}
		}
		return core.View{Style: style, Children: []core.Node{ui.Icon(icon, size, tint)}}
	})
}
