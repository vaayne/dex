package main

import (
	"context"
	"errors"
	"net/http"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

func (s *workspaceShell) botMenu(cx *core.Scope, botID string) core.Node {
	path := "/b/" + botID
	openPage := func(page string) func() {
		return func() {
			if r, ok := parseNativeRoute(path + "/" + page); ok {
				s.open(r)
			}
		}
	}
	return ui.Menu{
		Trigger: ui.Button{Label: locales.BotSettings(cx), Icon: lucide.Ellipsis, Variant: ui.ButtonGhost, Side: 32, IconSize: 16, Style: core.Style{CornerRadius: 8}},
		Children: []core.Node{
			ui.MenuItem{Text: locales.Automations(cx), Icon: lucide.CalendarClock, OnSelect: openPage("automations")},
			ui.MenuItem{Text: locales.BotSettings(cx), Icon: lucide.Settings, OnSelect: openPage("bot")},
			ui.MenuSeparator{},
			ui.MenuItem{Text: locales.NewIsolatedSession(cx), Icon: lucide.Plus, OnSelect: func() { s.newIsolatedSession(cx, botID) }},
		},
	}
}

func (s *workspaceShell) newIsolatedSession(cx *core.Scope, botID string) {
	ctx := cx.Context()
	go func() {
		var created api.Session
		err := s.client.doJSON(ctx, http.MethodPost, botPath(botID)+"/sessions", nil, &created)
		cx.Post(func() {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, errDexAuthRequired) {
				s.authExpired()
				return
			}
			if err != nil {
				cx.ShowAlert(core.AlertConfig{Title: locales.NewIsolatedSession(cx), Message: viewError(err),
					Actions: []core.AlertAction{{Label: locales.NavCancel(cx)}}}, nil)
				return
			}
			if created.Id > 0 {
				s.open(nativeRoute{kind: routeChat, botID: botID, sessionID: created.Id})
			}
		})
	}()
}

func (s *workspaceShell) artifactDialog() core.Node {
	return core.Show{When: func() bool { return s.artifactsBot.Get() != "" }, Then: func(*core.Scope) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node { return s.artifactsForBot(cx, s.artifactsBot.Get()) })
	}}
}

func (s *workspaceShell) artifactsForBot(cx *core.Scope, botID string) core.Node {
	data := watchView(cx, s, "", func(ctx context.Context) (api.ListArtifacts200JSONResponse, error) {
		return loadJSON[api.ListArtifacts200JSONResponse](ctx, s.client, botPath(botID)+"/artifacts")
	})
	dismiss := func() { s.artifactsBot.Set("") }
	return ui.Dialog{Title: locales.Artifacts(cx), Open: func() bool { return s.artifactsBot.Get() == botID },
		OnOpenChange: func(next bool, _ base.Reason) {
			if !next && s.artifactsBot.GetUntracked() == botID {
				dismiss()
			}
		}, Footer: []core.Node{ui.Button{Text: locales.NavCancel(cx), Variant: ui.ButtonGhost, OnPress: dismiss}},
		Children: []core.Node{data.feedback(cx), core.Scroll{Style: core.Style{MaxHeight: core.Pt(340)}, Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				list := data.value.Get()
				if list == nil {
					return nil
				}
				var rows []core.Node
				for _, file := range list.Artifacts {
					tools := []core.Node{ui.Button{Text: locales.SaveArtifact(cx), Variant: ui.ButtonSecondary,
						OnPress: func() { s.saveArtifact(botID, file.Name) }, Disabled: s.artifactAction.busy.Get}}
					if s.client.local != nil && cx.Env().OS() == core.OSMacOS {
						call := func(op string) {
							openDesktopArtifact(cx, localWorkspaceTarget, s.local, hostMessage{Op: op, BotID: botID, Name: file.Name})
						}
						tools = append(tools, ui.Menu{Trigger: ui.Button{Icon: lucide.Ellipsis, Label: file.Name, Variant: ui.ButtonGhost}, Children: []core.Node{
							ui.MenuItem{Text: locales.QuickLook(cx), OnSelect: func() { call("quickLookArtifact") }}, ui.MenuItem{Text: locales.RevealFile(cx), OnSelect: func() { call("revealArtifact") }},
						}})
					}
					rows = append(rows, ui.FormRow{Title: file.Name, Detail: file.ModifiedAt, Control: core.View{Style: core.Style{Direction: core.Row, Gap: 4}, Children: tools}})
				}
				if len(rows) == 0 {
					return core.Text{Content: locales.NoItems(cx), Style: ui.TypeBody}
				}
				return ui.FormSection{Children: rows}
			}),
		}}}}
}

func (s *workspaceShell) saveArtifact(botID, name string) {
	action := s.artifactAction
	report := func(err error) {
		if err != nil {
			action.cx.ShowAlert(core.AlertConfig{Title: locales.ArtifactSaveFailed(action.cx), Message: viewError(err),
				Actions: []core.AlertAction{{Label: locales.NavCancel(action.cx)}}}, nil)
		}
	}
	var data []byte
	var mimeType string
	action.run(func(ctx context.Context) error {
		var err error
		data, mimeType, err = s.client.DownloadArtifact(ctx, botID, name)
		return err
	}, func(err error) {
		if err != nil {
			report(err)
			return
		}
		action.cx.SaveFile(core.SaveOptions{Name: name, MIME: mimeType, Data: data}, func(_ bool, _ string, err error) { report(err) })
	})
}
