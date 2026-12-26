package main

import (
	"cmp"
	"context"
	"strings"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/vaayne/dex/internal/apitypes"
)

type botCreateDialogProps struct {
	Open      func() bool
	OnClose   func()
	Client    *workspaceClient
	AppCtx    context.Context
	Models    func() []apitypes.Model
	Default   func() *apitypes.Bot
	OnCreated func(bot *apitypes.Bot)
}

func encodeModelChoice(provider, modelID string) string {
	if modelID == "" {
		return ""
	}
	return provider + "\x00" + modelID
}

func decodeModelChoice(raw string) (provider, modelID string) {
	if raw == "" {
		return "", ""
	}
	p, m, ok := strings.Cut(raw, "\x00")
	if !ok {
		return "", raw
	}
	return p, m
}

func modelOptions(models []apitypes.Model) []ui.Option[string] {
	opts := make([]ui.Option[string], 0, len(models))
	for _, m := range models {
		label := cmp.Or(m.Name, m.Id)
		opts = append(opts, ui.Option[string]{
			Value: encodeModelChoice(m.Provider, m.Id),
			Label: label,
			Group: m.Provider,
		})
	}
	return opts
}

func botCreateDialog(cx *core.Scope, props botCreateDialogProps) core.Node {
	colors := ui.ColorsOf(cx)
	sizes := shellSizes(cx)

	name := core.NewSignal(cx, "")
	primaryChoice := core.NewSignal(cx, "")
	fallbackChoice := core.NewSignal(cx, "")
	thinking := core.NewSignal(cx, apitypes.ThinkingLevelEmpty)
	submitting := core.NewSignal(cx, false)
	submitErr := core.NewSignal(cx, "")
	initialized := core.NewSignal(cx, false)

	cx.Effect(func() {
		if !props.Open() {
			initialized.Set(false)
			return
		}
		if initialized.GetUntracked() {
			return
		}
		initialized.Set(true)
		name.Set("")
		submitErr.Set("")
		submitting.Set(false)
		if def := props.Default(); def != nil {
			primaryChoice.Set(encodeModelChoice(def.Provider, def.ModelId))
			fallbackChoice.Set(encodeModelChoice(def.FallbackProvider, def.FallbackModelId))
			thinking.Set(def.ThinkingLevel)
		} else {
			primaryChoice.Set("")
			fallbackChoice.Set("")
			thinking.Set(apitypes.ThinkingLevelEmpty)
		}
	})

	submit := func() {
		trimmed := strings.TrimSpace(name.GetUntracked())
		if trimmed == "" || utf8.RuneCountInString(trimmed) > 40 || submitting.GetUntracked() || props.Client == nil {
			return
		}
		pProv, pID := decodeModelChoice(primaryChoice.GetUntracked())
		fProv, fID := decodeModelChoice(fallbackChoice.GetUntracked())
		tl := thinking.GetUntracked()

		input := apitypes.CreateBotInput{
			Name:             trimmed,
			Provider:         &pProv,
			ModelId:          &pID,
			ThinkingLevel:    &tl,
			FallbackProvider: &fProv,
			FallbackModelId:  &fID,
		}
		submitting.Set(true)
		submitErr.Set("")
		go func() {
			created, err := props.Client.CreateBot(props.AppCtx, input)
			postCurrent(props.AppCtx, cx, func() {
				submitting.Set(false)
				if err != nil {
					submitErr.Set(err.Error())
					return
				}
				if props.OnClose != nil {
					props.OnClose()
				}
				if props.OnCreated != nil {
					props.OnCreated(created)
				}
			})
		}()
	}

	canSubmit := func() bool {
		trimmed := strings.TrimSpace(name.Get())
		return trimmed != "" && utf8.RuneCountInString(trimmed) <= 40 && !submitting.Get()
	}

	fieldBlock := func(label string, control core.Node) core.Node {
		return core.View{
			Style: core.Style{Gap: 6},
			Children: []core.Node{
				core.Text{
					Content:   label,
					Style:     core.Style{FontSize: sizes.Caption, FontWeight: ui.Medium},
					StyleFunc: ui.Colored(colors.Text),
				},
				control,
			},
		}
	}

	return ui.Dialog{
		Open: props.Open,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open && !submitting.GetUntracked() && props.OnClose != nil {
				props.OnClose()
			}
		},
		Title:  "Create bot",
		TestID: "bot-create-dialog",
		Footer: []core.Node{
			ui.Button{
				Text:     "Cancel",
				Variant:  ui.ButtonSecondary,
				Disabled: submitting.Get,
				TestID:   "bot-create-cancel",
				OnPress: func() {
					if props.OnClose != nil {
						props.OnClose()
					}
				},
			},
			ui.Button{
				TextFunc: func() string {
					if submitting.Get() {
						return "Creating…"
					}
					return "Create bot"
				},
				Variant:  ui.ButtonPrimary,
				Disabled: func() bool { return !canSubmit() },
				TestID:   "bot-create-submit",
				OnPress:  submit,
			},
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Gap: 16, Width: core.Pct(100)},
				Children: []core.Node{
					fieldBlock("Name", ui.Input{
						Value:       name.Get,
						OnChange:    name.Set,
						Placeholder: "Bot name",
						Label:       "Name",
						AutoFocus:   true,
						TestID:      "bot-create-name",
						OnSubmit:    func(string) { submit() },
					}),
					fieldBlock("Model", ui.Select[string]{
						OptionsFunc:       func() []ui.Option[string] { return modelOptions(props.Models()) },
						Value:             primaryChoice.Get,
						OnChange:          primaryChoice.Set,
						OnClear:           func() { primaryChoice.Set(""); thinking.Set(apitypes.ThinkingLevelEmpty) },
						Placeholder:       "Choose model",
						Searchable:        true,
						SearchPlaceholder: "Filter models…",
						Empty:             "No matching models",
						Label:             "Model",
						TestID:            "bot-create-model",
						Style:             core.Style{Width: core.Pct(100)},
					}),
					fieldBlock("Fallback model", ui.Select[string]{
						OptionsFunc:       func() []ui.Option[string] { return modelOptions(props.Models()) },
						Value:             fallbackChoice.Get,
						OnChange:          fallbackChoice.Set,
						OnClear:           func() { fallbackChoice.Set("") },
						Placeholder:       "None",
						Searchable:        true,
						SearchPlaceholder: "Filter models…",
						Empty:             "No matching models",
						Label:             "Fallback model",
						TestID:            "bot-create-fallback",
						Style:             core.Style{Width: core.Pct(100)},
					}),
					core.Show{
						When: func() bool { return submitErr.Get() != "" },
						Then: func(_ *core.Scope) core.Node {
							return core.Text{
								ContentFunc: submitErr.Get,
								Style:       core.Style{FontSize: sizes.Caption},
								StyleFunc:   ui.Colored(colors.Danger),
							}
						},
					},
				},
			},
		},
	}
}
