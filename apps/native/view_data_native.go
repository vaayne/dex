//go:build !js

package main

import (
	"context"
	"errors"

	"github.com/nsgo-dev/nsgo/core"
)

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
