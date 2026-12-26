//go:build darwin && !ios

package main

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/chat"
	"github.com/vaayne/dex/apps/native/internal/webview"
	"github.com/vaayne/dex/internal/api"
)

func labMenu(cx *core.Scope, search, create, settings func()) {
	desktop.SetApplicationMenu(cx, []core.MenuItem{
		{Label: "Dex Lab", Items: []core.MenuItem{{Label: "Settings…", Shortcut: "mod+,", OnSelect: settings}, {Role: core.MenuQuit}}},
		{Label: "File", Items: []core.MenuItem{{Label: "New session", Shortcut: "mod+n", OnSelect: create}, {Label: "Find session…", Shortcut: "mod+k", OnSelect: search}, {Role: core.MenuClose}}},
		{Label: "Edit", Items: []core.MenuItem{{Role: core.MenuUndo}, {Role: core.MenuRedo}, {Role: core.MenuCut}, {Role: core.MenuCopy}, {Role: core.MenuPaste}, {Role: core.MenuSelectAll}}},
	})
}

func labView(cx *core.Scope, c *workspaceClient, root string) core.Node {
	// A selection can originate in a short-lived search dialog.
	ctx := cx.Context()
	cx.SetTheme(dexTheme())
	ui.SetAdapt(cx, ui.Adapt{Compact: ui.CompactOff})
	colors := ui.ColorsOf(cx)
	left, right, search := core.NewSignal(cx, true), core.NewSignal(cx, true), core.NewSignal(cx, false)
	index := core.NewSignalFunc(cx, labIndex{}, nil)
	selected := core.NewSignal(cx, labRow{})
	editor := new(core.Ref)
	drafts := map[labTarget]*core.Signal[labDraft]{}
	host := new(webview.HostController)
	reader := &labReader{ctx: ctx, cx: cx, client: c, pane: host, status: core.NewSignal(cx, "Loading…")}
	host.OnReset = func() { reader.ready = false }
	host.OnMessage = func(raw string) {
		if labReady(raw) {
			reader.ready = true
			reader.publish()
		}
	}
	failed := func() { reader.status.Set("Cannot open transcript") }
	pane := webview.View(cx, webview.Config{Origin: localWorkspaceTarget, InitialPath: labTranscriptPath, Ephemeral: true}, labResources(c.local), failed, func() {}, host)
	choose := func(row labRow) {
		if drafts[row.labTarget] == nil {
			drafts[row.labTarget] = core.NewSignalFunc(cx, labDraft{}, nil)
		}
		selected.Set(row)
		reader.selectTarget(row.labTarget)
		search.Set(false)
		cx.Post(editor.Focus)
	}
	refresh := workspaceFeed(ctx, cx.Post, func(ctx context.Context) (labIndex, error) {
		return labSessions(ctx, c, root)
	}, func(next labIndex) {
		// The API omits new Sessions until their first message.
		for _, previous := range index.GetUntracked().rows {
			if previous.unsent && !slices.ContainsFunc(next.rows, func(row labRow) bool { return row.labTarget == previous.labTarget }) {
				next.rows = append(next.rows, previous)
			}
		}
		index.Set(next)
		if selected.GetUntracked().id == 0 && len(next.rows) > 0 {
			choose(next.rows[0])
			return
		}
		for _, row := range next.rows {
			if row.labTarget == selected.GetUntracked().labTarget && row.source == selected.GetUntracked().source {
				selected.Set(row)
				break
			}
		}
	}, failed)
	refresh()
	create := func() {
		target, generation := reader.target, reader.generation
		if target.id == 0 {
			return
		}
		go func() {
			var session api.Session
			err := c.doJSON(ctx, http.MethodPost, botPath(target.bot)+"/sessions", nil, &session)
			cx.Post(func() {
				active := generation == reader.generation
				if err != nil {
					if active {
						reader.status.Set(err.Error())
					}
					return
				}
				row := labSession(root, target.bot, session)
				list := index.GetUntracked()
				// A reused empty session can get its first message before this response arrives.
				key := row.key()
				if i := slices.IndexFunc(list.rows, func(r labRow) bool { return r.key() == key }); i >= 0 {
					row = list.rows[i]
				} else {
					row.unsent = true
					list.rows = append(list.rows, row)
					index.Set(list)
				}
				// Keep the empty session reachable, but do not steal a later selection.
				if active {
					choose(row)
				}
			})
		}()
	}
	settings, dialog := labSettings(ctx, cx, c, func() {
		refresh()
		if row := selected.GetUntracked(); row.id != 0 {
			reader.selectTarget(row.labTarget)
		}
	})
	open := func() { search.Set(true) }
	labMenu(cx, open, create, func() { settings("") })
	commands := func() []base.CommandItem {
		list := index.Get()
		items := make([]base.CommandItem, 0, len(list.rows))
		names := make(map[string]string, len(list.bots))
		for _, bot := range list.bots {
			names[bot.ID] = bot.Name
		}
		// A parent and the execution Bot can both list the same child.
		positions := make(map[labTarget]int, len(list.rows))
		for _, row := range list.rows {
			if i, ok := positions[row.labTarget]; ok {
				item := &items[i]
				item.Keywords = append(item.Keywords, names[row.source])
				if row.source == row.bot {
					item.ID, item.Label = row.key(), row.title
				}
				continue
			}
			positions[row.labTarget] = len(items)
			items = append(items, base.CommandItem{
				ID: row.key(), Label: row.title, Group: names[row.bot],
				Keywords: []string{names[row.source], names[row.bot]}, Checked: row.labTarget == selected.Get().labTarget,
			})
		}
		return items
	}
	palette := ui.CommandDialog{Open: search.Get, OnOpenChange: func(v bool, _ base.Reason) { search.Set(v) }, OnClose: editor.Focus,
		Command: ui.Command{TestID: "lab-search", Label: "Sessions", Placeholder: "Find a session", Items: commands, KeepInputSource: true, OnSelect: func(id string) {
			for _, row := range index.GetUntracked().rows {
				if id == row.key() {
					choose(row)
					return
				}
			}
		}}}
	icon := func(label string, glyph func() *core.SVG, action func()) core.Node {
		return ui.Button{Icon: glyph, Label: label, Variant: ui.ButtonGhost, OnPress: action}
	}
	bar := core.View{
		Style: core.Style{Direction: core.Row, Height: core.Pt(macTitleBarHeight), Gap: 8, AlignItems: core.AlignCenter},
		StyleFunc: func() core.Style {
			bar := desktop.TitleBar(cx)
			return core.Style{Padding: core.Edges{Left: bar.Left + 12, Right: bar.Right + 12}}
		}, Children: []core.Node{
			icon("Toggle sidebar", lucide.PanelLeft, func() { left.Set(!left.GetUntracked()) }),
			icon("Find session", lucide.Search, open),
			icon("New session", lucide.SquarePen, create),
			core.View{Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOn}, Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), FlexShrink: core.Shrink(1), Height: core.Pt(macTitleBarHeight), JustifyContent: core.JustifyCenter}, Children: []core.Node{
				core.Text{ContentFunc: func() string { return selected.Get().title }, MaxLines: 1, Style: core.Style{FontSize: shellSizes(cx).Body, FontWeight: ui.Medium}},
			}},
			ui.Textf(reader.status.Get, 12, ui.Medium, colors.Muted),
			icon("Settings", lucide.Settings, func() { settings("") }),
			icon("Toggle details", lucide.PanelRight, func() { right.Set(!right.GetUntracked()) }),
		}}
	side := func(width core.Points, children ...core.Node) core.Node {
		return core.Scroll{Style: core.Style{Width: core.Pt(width), FlexShrink: core.NoShrink}, Children: []core.Node{core.View{Style: core.Style{Padding: core.All(12), Gap: 8}, Children: children}}}
	}
	sidebar := core.Show{When: left.Get, Then: func(*core.Scope) core.Node {
		return core.Dynamic(func(*core.Scope) core.Node {
			var nodes []core.Node
			list, current := index.Get(), selected.Get()
			for _, bot := range list.bots {
				nodes = append(nodes, ui.Textf(func() string { return bot.Name }, 13, ui.Medium, colors.Muted))
				for _, row := range list.rows {
					if row.source != bot.ID {
						continue
					}
					variant := ui.ButtonGhost
					if row.labTarget == current.labTarget && row.source == current.source {
						variant = ui.ButtonSecondary
					}
					nodes = append(nodes, ui.Button{TestID: row.key(), Text: row.title, Variant: variant, Style: core.Style{JustifyContent: core.JustifyStart}, OnPress: func() { choose(row) }})
				}
			}
			return side(228, nodes...)
		})
	}}
	details := core.Show{When: right.Get, Then: func(*core.Scope) core.Node {
		return core.Dynamic(func(*core.Scope) core.Node {
			row := selected.Get()
			for _, bot := range index.Get().bots {
				if row.bot == bot.ID {
					return side(208,
						ui.Textf(func() string { return fmt.Sprintf("Session %d", row.id) }, 12, ui.Medium, colors.Muted),
						core.Text{Content: bot.Name, Style: ui.TypeHeading},
						core.Text{Content: bot.Provider + " / " + bot.ModelID},
						ui.Button{Text: "Edit bot", Variant: ui.ButtonSecondary, OnPress: func() { settings(bot.ID) }},
					)
				}
			}
			return nil
		})
	}}
	composer := core.Dynamic(func(*core.Scope) core.Node {
		row := selected.Get()
		if row.id == 0 || row.readOnly {
			return nil
		}
		return labComposer(ctx, cx, c, row.labTarget, drafts[row.labTarget], editor, refresh)
	})
	center := core.View{Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0), Padding: core.All(12), Gap: 8}), StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Background} }, Children: []core.Node{pane, composer}}
	return core.View{Style: ui.FillRest, StyleFunc: func() core.Style { p := cx.Palette(); bg, _ := p.Color("sidebar"); return core.Style{Background: bg} }, Children: []core.Node{
		bar, core.View{Style: ui.FillRest.Merge(core.Style{Direction: core.Row}), Children: []core.Node{sidebar, center, details}}, palette, dialog,
	}}
}

func labComposer(ctx context.Context, cx *core.Scope, c *workspaceClient, target labTarget, draft *core.Signal[labDraft], editor *core.Ref, refresh func()) core.Node {
	send := func() {
		d := draft.GetUntracked()
		if d.busy {
			return
		}
		input := d.message()
		d.busy, d.problem = true, ""
		draft.Set(d)
		go func() {
			err := c.SendMessage(ctx, target.bot, target.id, input)
			cx.Post(func() {
				next := draft.GetUntracked()
				next.settle(input.Id, d.revision, err)
				draft.Set(next)
				if err == nil {
					refresh()
				}
			})
		}()
	}
	drop := func(uris []string) {
		d := draft.GetUntracked()
		if d.busy {
			return
		}
		if len(uris)+len(d.files) > 10 {
			d.problem = "Attach up to 10 files."
			draft.Set(d)
			return
		}
		d.busy, d.problem = true, ""
		draft.Set(d)
		go func() {
			var files []api.Attachment
			var problem string
			for _, uri := range uris {
				file, err := target.upload(ctx, c, uri)
				if err != nil {
					problem = "Cannot attach file. Use a lab file up to 20 MiB."
					break
				}
				files = append(files, file)
			}
			cx.Post(func() {
				next := draft.GetUntracked()
				next.files = append(next.files, files...)
				next.busy, next.problem = false, problem
				next.revision++
				draft.Set(next)
			})
		}()
	}
	return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
		ui.Textf(func() string { return draft.Get().problem }, 12, ui.Medium, ui.ColorsOf(cx).Danger),
		chat.Composer{Ref: editor, AutoFocus: true, Label: "Message", Placeholder: "Message or drop a lab file", SendLabel: "Send", OnSend: send, OnDropFiles: drop,
			Draft: func() string { return draft.Get().text }, OnDraftChange: func(value string) { d := draft.GetUntracked(); d.text = value; d.revision++; draft.Set(d) },
			SendDisabled:   func() bool { return draft.Get().busy },
			HasAttachments: func() bool { return len(draft.Get().files) > 0 },
			Attachments: func(*core.Scope) core.Node {
				return ui.Button{Variant: ui.ButtonSecondary, Disabled: func() bool { return draft.Get().busy },
					TextFunc: func() string {
						var names []string
						for _, file := range draft.Get().files {
							names = append(names, file.Name)
						}
						return "Remove: " + strings.Join(names, ", ")
					},
					OnPress: func() { d := draft.GetUntracked(); d.files = nil; d.revision++; draft.Set(d) },
				}
			},
		},
	}}
}

func labSettings(ctx context.Context, cx *core.Scope, c *workspaceClient, saved func()) (func(string), core.Node) {
	open, busy := core.NewSignal(cx, false), core.NewSignal(cx, false)
	title, value, problem := core.NewSignal(cx, ""), core.NewSignal(cx, ""), core.NewSignal(cx, "")
	var botID string
	change := func(write bool) {
		if busy.GetUntracked() {
			return
		}
		busy.Set(true)
		problem.Set("")
		id, text := botID, strings.TrimSpace(value.GetUntracked())
		go func() {
			result, err := labPreference(ctx, c, id, text, write)
			cx.Post(func() {
				busy.Set(false)
				if err != nil {
					problem.Set(err.Error())
					return
				}
				value.Set(result)
				if write {
					open.Set(false)
					saved()
				}
			})
		}()
	}
	show := func(id string) {
		if open.GetUntracked() {
			return
		}
		botID = id
		title.Set("Quiet hours (UTC, HH:MM-HH:MM)")
		if id != "" {
			title.Set("Bot name")
		}
		value.Set("")
		open.Set(true)
		change(false)
	}
	return show, ui.Dialog{Open: open.Get, OnOpenChange: func(v bool, _ base.Reason) {
		if !busy.GetUntracked() {
			open.Set(v)
		}
	}, TitleFunc: title.Get,
		Children: []core.Node{ui.Input{TestID: "lab-setting", LabelFunc: title.Get, Value: value.Get, OnChange: value.Set, Disabled: busy.Get}, ui.Textf(problem.Get, 12, ui.Medium, ui.ColorsOf(cx).Danger)},
		Footer:   []core.Node{ui.Button{Text: "Cancel", Variant: ui.ButtonGhost, Disabled: busy.Get, OnPress: func() { open.Set(false) }}, ui.Button{Text: "Save", Disabled: busy.Get, OnPress: func() { change(true) }}}}
}

func labPreference(ctx context.Context, c *workspaceClient, id, text string, write bool) (string, error) {
	if id != "" {
		var bot api.Bot
		path := botPath(id)
		if write {
			if err := c.doJSON(ctx, http.MethodGet, path, nil, &bot); err != nil {
				return "", err
			}
			if err := c.doJSON(ctx, http.MethodPut, path, map[string]string{"provider": bot.Provider, "modelId": bot.ModelID, "name": text, "instructions": bot.Instructions, "fallbackProvider": bot.FallbackProvider, "fallbackModelId": bot.FallbackModelID}, nil); err != nil {
				return "", err
			}
		}
		err := c.doJSON(ctx, http.MethodGet, path, nil, &bot)
		return bot.Name, err
	}
	if write {
		var hours api.QuietHours
		if text != "" {
			start, end, ok := strings.Cut(text, "-")
			if !ok {
				return "", fmt.Errorf("use HH:MM-HH:MM")
			}
			hours = api.QuietHours{Start: start, End: end, Timezone: "UTC"}
		}
		if err := c.doJSON(ctx, http.MethodPut, "/api/settings/quiet-hours", hours, nil); err != nil {
			return "", err
		}
	}
	var settings api.Settings
	if err := c.doJSON(ctx, http.MethodGet, "/api/settings", nil, &settings); err != nil {
		return "", err
	}
	hours := settings.QuietHours
	if hours.Start == "" {
		return "", nil
	}
	return hours.Start + "-" + hours.End, nil
}
