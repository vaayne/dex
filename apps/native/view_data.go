package main

import (
	"context"
	"encoding/json/v2"
	"errors"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/vaayne/dex/internal/apitypes"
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
		var body apitypes.Error
		if json.Unmarshal(conflict.Body, &body) == nil && body.Error != "" {
			return body.Error
		}
	}
	return err.Error()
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
