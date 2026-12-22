package main

import (
	"context"
	"encoding/json/v2"
	"errors"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/vaayne/dex/internal/api"
)

func postCurrent(ctx context.Context, cx *core.Scope, apply func()) {
	cx.Post(func() {
		if ctx.Err() == nil {
			apply()
		}
	})
}

func viewError(err error) string {
	if conflict, ok := errors.AsType[*workspaceConflictError](err); ok {
		var body api.Error
		if json.Unmarshal(conflict.Body, &body) == nil && body.Error != "" {
			return body.Error
		}
	}
	return err.Error()
}

type viewAction struct {
	cx    *core.Scope
	ctx   context.Context
	shell *workspaceShell
	busy  *core.Signal[bool]
}

func newViewAction(cx *core.Scope, s *workspaceShell) viewAction {
	return viewAction{cx, cx.Context(), s, core.NewSignal(cx, false)}
}

func (a viewAction) run(work func(context.Context) error, done func(error)) {
	if a.busy.GetUntracked() {
		return
	}
	ctx := a.ctx
	a.busy.Set(true)
	go func() {
		err := work(ctx)
		postCurrent(ctx, a.cx, func() {
			a.busy.Set(false)
			if errors.Is(err, errDexAuthRequired) {
				a.shell.authExpired()
				return
			}
			if done != nil {
				done(err)
			}
		})
	}()
}

// Keep menus as popups. Only dialogs use the sheet form on touch platforms.
type nativeDialog ui.Dialog

func (d nativeDialog) Render(cx *core.Scope) core.Node {
	if touchPlatform(cx) {
		a := ui.AdaptOf(cx)
		a.Compact = ui.CompactOn
		ui.SetAdapt(cx, a)
	}
	return ui.Dialog(d)
}
