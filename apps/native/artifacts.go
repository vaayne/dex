package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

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
	action := newViewAction(cx, s)
	all := core.NewSignal(cx, false)
	editing := core.NewSignal(cx, "")
	versionsOf := core.NewSignal(cx, "")
	name := core.NewSignal(cx, "")
	dismiss := func() {
		if editing.GetUntracked() != "" || versionsOf.GetUntracked() != "" {
			editing.Set("")
			versionsOf.Set("")
			action.problem.Set("")
			return
		}
		s.artifactsBot.Set("")
	}
	// Each scope and each Artifact gets its own Dynamic, so each has its own watchView.
	list := func(cx *core.Scope, allBots bool) core.Node {
		path := "/api/artifacts"
		if !allBots {
			path += "?botId=" + url.QueryEscape(botID)
		}
		data := watchView(cx, s, "", func(ctx context.Context) (api.ListArtifacts200JSONResponse, error) {
			return loadJSON[api.ListArtifacts200JSONResponse](ctx, s.client, path)
		})
		mutate := func(method, id string, body any) {
			action.run(func(ctx context.Context) error {
				return s.client.doJSON(ctx, method, "/api/artifacts/"+id, body, nil)
			}, func(err error) {
				if err == nil {
					editing.Set("")
					data.refresh()
				}
			})
		}
		return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{data.feedback(cx), core.Dynamic(func(cx *core.Scope) core.Node {
			if id := editing.Get(); id != "" {
				return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
					ui.Input{Label: locales.ArtifactName(cx), Value: name.Get, OnChange: name.Set, AutoFocus: true, Disabled: action.busy.Get},
					ui.Button{Text: locales.SaveArtifact(cx), Disabled: func() bool { return action.busy.Get() || strings.TrimSpace(name.Get()) == "" }, OnPress: func() {
						mutate(http.MethodPatch, id, api.RenameArtifactJSONRequestBody{Name: name.GetUntracked()})
					}},
				}}
			}
			list := data.value.Get()
			if list == nil {
				return nil
			}
			var rows []core.Node
			for _, file := range list.Artifacts {
				tools := []core.Node{ui.Button{Text: locales.SaveArtifact(cx), Variant: ui.ButtonSecondary,
					OnPress: func() { s.saveArtifact(botID, file.Id, file.Version, "") }, Disabled: s.artifactAction.busy.Get}}
				items := []core.Node{
					ui.MenuItem{Text: locales.ArtifactVersions(cx), OnSelect: func() { versionsOf.Set(file.Id) }},
					ui.MenuItem{Text: locales.RenameArtifact(cx), OnSelect: func() {
						name.Set(file.Name)
						editing.Set(file.Id)
					}},
					ui.MenuItem{Text: locales.DeleteArtifact(cx), OnSelect: func() {
						cx.ShowAlert(core.AlertConfig{Title: locales.DeleteArtifact(cx), Message: locales.DeleteArtifactConfirm(cx), Cancelable: true,
							Actions: []core.AlertAction{{Label: locales.NavCancel(cx)}, {Label: locales.DeleteArtifact(cx)}}}, func(i int) {
							if i == 1 {
								mutate(http.MethodDelete, file.Id, nil)
							}
						})
					}},
				}
				items = append(items, s.localArtifactItems(cx, file.Id, file.Version)...)
				tools = append(tools, ui.Menu{Trigger: ui.Button{Icon: lucide.Ellipsis, Label: file.Name, Variant: ui.ButtonGhost, Disabled: action.busy.Get}, Children: items})
				detail := fmt.Sprintf("v%d · %s", file.Version, file.ModifiedAt.Local().Format("2006-01-02 15:04"))
				if allBots {
					detail += " · " + s.botName(cx, file.BotId)
				}
				rows = append(rows, ui.FormRow{Title: file.Name, Detail: detail, Control: core.View{Style: core.Style{Direction: core.Row, Gap: 4}, Children: tools}})
			}
			if len(rows) == 0 {
				return core.Text{Content: locales.NoItems(cx), Style: ui.TypeBody}
			}
			return ui.FormSection{Children: rows}
		})}}
	}
	return ui.Dialog{Title: locales.Artifacts(cx), Open: func() bool { return s.artifactsBot.Get() == botID },
		OnOpenChange: func(next bool, _ base.Reason) {
			if !next && s.artifactsBot.GetUntracked() == botID && !action.busy.GetUntracked() {
				dismiss()
			}
		}, Footer: []core.Node{ui.Button{Text: locales.NavCancel(cx), Variant: ui.ButtonGhost, Disabled: action.busy.Get, OnPress: dismiss}},
		Children: []core.Node{action.feedback(),
			core.Show{When: func() bool { return editing.Get() == "" && versionsOf.Get() == "" }, Then: func(*core.Scope) core.Node {
				return ui.Switch{Label: locales.AllBots(cx), Checked: all.Get, OnChange: all.Set}
			}},
			core.Scroll{Style: core.Style{MaxHeight: core.Pt(340)}, Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node {
					if id := versionsOf.Get(); id != "" {
						return s.artifactVersions(cx, botID, id)
					}
					return list(cx, all.Get())
				}),
			}}}}
}

// artifactVersions lists the Versions of one Artifact, newest first.
func (s *workspaceShell) artifactVersions(cx *core.Scope, botID, id string) core.Node {
	data := watchView(cx, s, "", func(ctx context.Context) (api.ListArtifactVersions200JSONResponse, error) {
		return loadJSON[api.ListArtifactVersions200JSONResponse](ctx, s.client, "/api/artifacts/"+url.PathEscape(id)+"/versions")
	})
	return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{data.feedback(cx), core.Dynamic(func(cx *core.Scope) core.Node {
		history := data.value.Get()
		if history == nil {
			return nil
		}
		var rows []core.Node
		// The API lists Versions oldest first.
		for _, v := range slices.Backward(history.Versions) {
			tools := []core.Node{ui.Button{Text: locales.SaveArtifact(cx), Variant: ui.ButtonSecondary,
				OnPress: func() { s.saveArtifact(botID, id, v.Version, "") }, Disabled: s.artifactAction.busy.Get}}
			if items := s.localArtifactItems(cx, id, v.Version); len(items) > 0 {
				tools = append(tools, ui.Menu{Trigger: ui.Button{Icon: lucide.Ellipsis, Label: history.Artifact.Name, Variant: ui.ButtonGhost}, Children: items})
			}
			rows = append(rows, ui.FormRow{Title: history.Artifact.Name,
				Detail:  fmt.Sprintf("v%d · %s · %s", v.Version, v.CreatedAt.Local().Format("2006-01-02 15:04"), s.botName(cx, v.BotId)),
				Control: core.View{Style: core.Style{Direction: core.Row, Gap: 4}, Children: tools}})
		}
		return ui.FormSection{Children: rows}
	})}}
}

// localArtifactItems returns the Quick Look and Reveal items. Only a local macOS workspace has them.
func (s *workspaceShell) localArtifactItems(cx *core.Scope, id string, version int) []core.Node {
	if s.client.local == nil || cx.Env().OS() != core.OSMacOS {
		return nil
	}
	call := func(op string) {
		openDesktopArtifact(cx, localWorkspaceTarget, s.local, hostMessage{Op: op, ArtifactID: id, Version: version})
	}
	return []core.Node{ui.MenuItem{Text: locales.QuickLook(cx), OnSelect: func() { call("quickLookArtifact") }},
		ui.MenuItem{Text: locales.RevealFile(cx), OnSelect: func() { call("revealArtifact") }}}
}

// saveArtifact saves a fixed Version. A legacy link names an upgraded file and has no ID.
func (s *workspaceShell) saveArtifact(botID, artifactID string, version int, legacyName string) {
	action := s.artifactAction
	report := func(err error) {
		if err != nil {
			action.cx.ShowAlert(core.AlertConfig{Title: locales.ArtifactSaveFailed(action.cx), Message: viewError(err),
				Actions: []core.AlertAction{{Label: locales.NavCancel(action.cx)}}}, nil)
		}
	}
	var data []byte
	var mimeType, name string
	action.run(func(ctx context.Context) error {
		var err error
		data, mimeType, name, err = s.client.DownloadArtifact(ctx, botID, artifactID, version, legacyName)
		return err
	}, func(err error) {
		if err != nil {
			report(err)
			return
		}
		action.cx.SaveFile(core.SaveOptions{Name: name, MIME: mimeType, Data: data}, func(_ bool, _ string, err error) { report(err) })
	})
}
