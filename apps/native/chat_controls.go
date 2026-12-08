package main

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/upload"
)

func (s *workspaceShell) botMenu(cx *core.Scope, botID string) core.Node {
	path := "/b/" + botID
	labels := []func(*core.Scope) string{locales.BotSettings, locales.TabIntegrations, locales.Channels, locales.Automations, locales.Vault}
	var items []core.Node
	for i, page := range botWebPages {
		items = append(items, ui.MenuItem{Text: labels[i](cx), OnSelect: func() {
			if r, ok := parseNativeRoute(path + "/" + page); ok {
				s.open(r)
			}
		}})
	}
	return ui.Menu{Trigger: ui.Button{Label: locales.BotSettings(cx), Icon: lucide.Ellipsis, Variant: ui.ButtonGhost}, Children: items}
}

type modelChoice struct{ provider, id string }

func (c *chatScreen) botModel() modelChoice {
	for _, bot := range c.shell.store.bots.Get() {
		if bot.ID == c.route.botID {
			return modelChoice{bot.Provider, bot.ModelID}
		}
	}
	return modelChoice{}
}

func (c *chatScreen) composerActions(cx *core.Scope, uploadBusy, model *core.Signal[bool]) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4}, Children: []core.Node{
		ui.Button{Label: locales.AttachFiles(cx), Icon: lucide.Paperclip, Variant: ui.ButtonGhost,
			OnPress: func() { c.pickFiles(uploadBusy) }, Disabled: func() bool { return uploadBusy.Get() || c.meta.value.Get() == nil }},
		ui.Button{Label: locales.ModelThinking(cx), Icon: lucide.ChevronDown, Variant: ui.ButtonGhost,
			TextStyle: core.Style{MaxWidth: core.Pt(128), NumberOfLines: 1, TextOverflow: core.EllipsizeTail}, TextFunc: func() string {
				if meta := c.meta.value.Get(); meta != nil && meta.Settings.ModelID != "" {
					return meta.Settings.ModelID
				}
				return cmp.Or(c.botModel().id, locales.Model(cx))
			}, OnPress: func() { model.Set(true) }, Disabled: func() bool { meta := c.meta.value.Get(); return meta == nil || meta.ReadOnly }},
	}}
}

func (c *chatScreen) modelDialog(cx *core.Scope, open *core.Signal[bool]) core.Node {
	session := c.meta.value.GetUntracked()
	if session == nil {
		return nil
	}
	data := watchView(cx, c.shell, "", func(ctx context.Context) (api.ModelList, error) {
		return loadJSON[api.ModelList](ctx, c.shell.client, "/api/models")
	})
	choice := core.NewSignal(cx, modelChoice{session.Settings.Provider, session.Settings.ModelID})
	thinking := core.NewSignal(cx, session.Settings.ThinkingLevel)
	action := newViewAction(cx, c.shell)
	models := func() []api.Model {
		if result := data.value.Get(); result != nil {
			return result.Models
		}
		return nil
	}
	effective := func() modelChoice {
		if picked := choice.Get(); picked.id != "" {
			return picked
		}
		return c.botModel()
	}
	apply := func() {
		pick, level := choice.Get(), thinking.Get()
		input := api.SessionSettingsInput{Provider: &pick.provider, ModelID: &pick.id, ThinkingLevel: &level}
		action.run(func(ctx context.Context) error {
			return c.shell.client.doJSON(ctx, http.MethodPatch, sessionPath(c.route.botID, session.Id)+"/settings", input, nil)
		}, func(err error) {
			if err == nil {
				c.meta.refresh()
				open.Set(false)
			}
		})
	}
	return viewDialog(cx, locales.ModelThinking(cx), open, action.busy.Get, []core.Node{
		data.feedback(cx), action.feedback(),
		ui.Select[modelChoice]{TestID: "model-picker", Label: locales.Model(cx), Value: choice.Get, Searchable: true, OptionsFunc: func() []ui.Option[modelChoice] {
			options := []ui.Option[modelChoice]{{Label: locales.BotDefault(cx)}}
			for _, m := range models() {
				options = append(options, ui.Option[modelChoice]{Label: m.Provider + " / " + cmp.Or(m.Name, m.Id), Value: modelChoice{m.Provider, m.Id}})
			}
			return options
		}, OnChange: func(next modelChoice) { choice.Set(next); thinking.Set("") }},
		ui.Select[string]{TestID: "thinking-picker", Label: locales.Thinking(cx), Value: thinking.Get, OptionsFunc: func() []ui.Option[string] {
			options := []ui.Option[string]{{Label: locales.BotDefault(cx)}}
			current := effective()
			for _, m := range models() {
				if (modelChoice{m.Provider, m.Id}) == current {
					for _, level := range m.ThinkingLevels {
						options = append(options, ui.Option[string]{Label: string(level), Value: string(level)})
					}
					break
				}
			}
			return options
		}, OnChange: thinking.Set},
	}, []core.Node{ui.Button{Text: locales.Apply(cx), OnPress: apply, Disabled: func() bool { return action.busy.Get() || data.value.Get() == nil }}})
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

func (c *chatScreen) pickFiles(busy *core.Signal[bool]) {
	c.cx.PickFiles(core.PickFilesOptions{Multiple: true}, func(files []core.File, err error) {
		if c.action.ctx.Err() != nil {
			return
		}
		if err != nil {
			c.report(err)
			return
		}
		if len(files) == 0 {
			return
		}
		c.uploadFiles(busy, len(files), func(i int) (sharedFile, error) {
			f := files[i]
			rd, err := f.Open()
			if err != nil {
				return sharedFile{}, err
			}
			defer rd.Close()
			bytes, err := io.ReadAll(io.LimitReader(rd, upload.MaxSize+1))
			if err != nil {
				return sharedFile{}, err
			}
			if len(bytes) > upload.MaxSize {
				return sharedFile{}, upload.ErrTooLarge
			}
			return sharedFile{Name: f.Name, MIME: f.MIME, Data: bytes}, nil
		}, nil)
	})
}

func (c *chatScreen) attachmentPills(_ *core.Scope) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 4}, Children: []core.Node{
		core.Each(c.draft.attachments.Get, func(a api.Attachment) string { return a.ID }, func(row *core.Scope, read func() api.Attachment, _ func() int) core.Node {
			return ui.Button{TextFunc: func() string { return read().Name }, LabelFunc: func() string { return locales.RemoveAttachment(row, read().Name) }, Icon: lucide.X, Variant: ui.ButtonSecondary, OnPress: func() {
				id := read().ID
				c.draft.attachments.Set(slices.DeleteFunc(slices.Clone(c.draft.attachments.Get()), func(a api.Attachment) bool { return a.ID == id }))
			}}
		}),
	}}
}

func (c *chatScreen) uploadFiles(busy *core.Signal[bool], n int, read func(int) (sharedFile, error), uploaded func([]int)) {
	ctx := c.action.ctx
	if busy.GetUntracked() || ctx.Err() != nil {
		return
	}
	available := maxShareFiles - len(c.draft.attachments.GetUntracked())
	if available <= 0 {
		c.action.problem.Set(locales.AttachmentLimit(c.cx))
		return
	}
	if n > available {
		c.action.problem.Set(locales.AttachmentLimit(c.cx))
		n = available
	}
	busy.Set(true)
	go func() {
		var attached []api.Attachment
		var recovered []int
		var problem error
		for i := range n {
			if ctx.Err() != nil {
				return
			}
			file, err := read(i)
			if err != nil {
				problem = err
				continue
			}
			result, err := c.shell.client.uploadFile(ctx, c.route.botID, file.Name, file.MIME, file.Data)
			if err == nil {
				attached = append(attached, result)
				recovered = append(recovered, i)
			} else {
				problem = err
				if errors.Is(err, errDexAuthRequired) {
					break
				}
			}
		}
		postCurrent(ctx, c.cx, func() {
			c.draft.attachments.Update(func(old []api.Attachment) []api.Attachment { return append(slices.Clone(old), attached...) })
			if uploaded != nil {
				uploaded(recovered)
			}
			c.report(problem)
			busy.Set(false)
		})
	}()
}

func (c *chatScreen) shareEffect(busy *core.Signal[bool]) {
	if c.route.sessionID != 0 {
		return
	}
	s := c.shell
	s.sharedTick.Get()
	m := c.meta.value.Get()
	if busy.Get() || m == nil || m.ReadOnly || s.shareBot != c.route.botID || s.activeRoute() != c.route {
		return
	}
	var files []sharedFile
	var texts []string
	for _, draft := range s.host.shares {
		if draft.Text != "" {
			texts = append(texts, draft.Text)
		}
		files = append(files, draft.Files...)
	}
	s.host.shares = nil
	s.shareBot = ""
	if len(texts) != 0 {
		if current := c.draft.text.GetUntracked(); current != "" {
			texts = append([]string{current}, texts...)
		}
		c.draft.text.Set(strings.Join(texts, "\n\n"))
	}
	if len(files) != 0 {
		pending := c.draft.shared.GetUntracked()
		c.draft.shared.Set(append(slices.Clone(pending), files...))
		c.uploadSharedFiles(busy)
	}
}

func (c *chatScreen) uploadSharedFiles(busy *core.Signal[bool]) {
	files := c.draft.shared.GetUntracked()
	if len(files) == 0 {
		return
	}
	c.uploadFiles(busy, len(files), func(i int) (sharedFile, error) { return files[i], nil }, func(saved []int) {
		// Keep failed and unattempted files in the workspace draft. If the chat
		// closes during upload, the pending files are still available on return.
		var remaining []sharedFile
		for i, f := range files {
			if !slices.Contains(saved, i) {
				remaining = append(remaining, f)
			}
		}
		c.draft.shared.Set(remaining)
	})
}

func (c *chatScreen) pendingSharedFiles(busy *core.Signal[bool]) core.Node {
	return core.Show{When: func() bool { return len(c.draft.shared.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
			core.Text{ContentFunc: func() string {
				if busy.Get() {
					return locales.UploadingSharedFiles(cx)
				}
				files := c.draft.shared.Get()
				names := make([]string, 0, len(files))
				for _, f := range files {
					names = append(names, f.Name)
				}
				return locales.PendingSharedFiles(cx, strings.Join(names, ", "))
			}, Style: ui.TypeCaption},
			core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 4}, Children: []core.Node{
				ui.Button{Text: locales.RetrySharedFiles(cx), Variant: ui.ButtonSecondary, Disabled: busy.Get, OnPress: func() { c.uploadSharedFiles(busy) }},
				ui.Button{Text: locales.DiscardSharedFiles(cx), Variant: ui.ButtonGhost, Disabled: busy.Get, OnPress: func() { c.draft.shared.Set(nil); c.action.problem.Set("") }},
			}},
		}}
	}}
}
