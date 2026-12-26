package settings

import (
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	tokens "github.com/vaayne/dex/apps/native/internal/theme"
	"github.com/vaayne/dex/apps/native/locales"
	"github.com/vaayne/dex/internal/apitypes"
)

// PromptsProps configures the native /settings/prompts page.
type PromptsProps struct {
	Mobile         func() bool
	ProviderErrors func() int
	OnOpenPath     func(path string)
	Prompts        func() []apitypes.PromptSummary
	Loading        func() bool
	LoadError      func() string
	OnRetry        func()
	OnLoadPrompt   func(id string, done func(*apitypes.Prompt, error))
	OnCreatePrompt func(input apitypes.PromptInput, done func(error))
	OnUpdatePrompt func(id string, input apitypes.PromptUpdate, done func(error))
	OnDeletePrompt func(id string, done func(error))
	IsConflict     func(error) bool
}

// PromptsPage renders the native saved Prompts library and editor dialogs.
func PromptsPage(cx *core.Scope, props PromptsProps) core.Node {
	colors := ui.ColorsOf(cx)
	isMobile := func() bool {
		if props.Mobile != nil {
			return props.Mobile()
		}
		return ui.Touch(cx)
	}
	sizes := tokens.Pointer()
	if core.Untracked(cx, isMobile) {
		sizes = tokens.Touch()
	}
	providerErrors := func() int {
		if props.ProviderErrors == nil {
			return 0
		}
		return props.ProviderErrors()
	}

	editorOpen := core.NewSignal(cx, false)
	editorLoading := core.NewSignal(cx, false)
	editorLoadErr := core.NewSignal(cx, "")
	editingID := core.NewSignal(cx, "")
	savedName := core.NewSignal(cx, "")
	savedBody := core.NewSignal(cx, "")
	draftName := core.NewSignal(cx, "")
	draftBody := core.NewSignal(cx, "")
	savePending := core.NewSignal(cx, false)
	saveErr := core.NewSignal(cx, "")
	saveConflict := core.NewSignal(cx, false)

	deleteTarget := core.NewSignal[*apitypes.PromptSummary](cx, nil)
	deletePending := core.NewSignal(cx, false)
	deleteErr := core.NewSignal(cx, "")

	closeEditor := func() {
		if savePending.GetUntracked() {
			return
		}
		editorOpen.Set(false)
		editorLoading.Set(false)
		editorLoadErr.Set("")
		saveErr.Set("")
		saveConflict.Set(false)
	}

	openCreate := func() {
		editingID.Set("")
		savedName.Set("")
		savedBody.Set("")
		draftName.Set("")
		draftBody.Set("")
		editorLoadErr.Set("")
		editorLoading.Set(false)
		saveErr.Set("")
		saveConflict.Set(false)
		editorOpen.Set(true)
	}

	openEdit := func(id string) {
		editingID.Set(id)
		savedName.Set("")
		savedBody.Set("")
		draftName.Set("")
		draftBody.Set("")
		editorLoadErr.Set("")
		saveErr.Set("")
		saveConflict.Set(false)
		editorOpen.Set(true)
		if props.OnLoadPrompt == nil {
			editorLoadErr.Set("Could not read Prompt.")
			return
		}
		editorLoading.Set(true)
		props.OnLoadPrompt(id, func(prompt *apitypes.Prompt, err error) {
			if editingID.GetUntracked() != id || !editorOpen.GetUntracked() {
				return
			}
			editorLoading.Set(false)
			if err != nil || prompt == nil {
				msg := "Could not read Prompt."
				if err != nil {
					msg = err.Error()
				}
				editorLoadErr.Set(msg)
				return
			}
			savedName.Set(prompt.Name)
			savedBody.Set(prompt.Body)
			draftName.Set(prompt.Name)
			draftBody.Set(prompt.Body)
		})
	}

	reloadSaved := func() {
		id := editingID.GetUntracked()
		if id == "" || props.OnLoadPrompt == nil {
			return
		}
		saveConflict.Set(false)
		saveErr.Set("")
		editorLoading.Set(true)
		props.OnLoadPrompt(id, func(prompt *apitypes.Prompt, err error) {
			if editingID.GetUntracked() != id || !editorOpen.GetUntracked() {
				return
			}
			editorLoading.Set(false)
			if err != nil || prompt == nil {
				msg := "Could not read Prompt."
				if err != nil {
					msg = err.Error()
				}
				editorLoadErr.Set(msg)
				return
			}
			savedName.Set(prompt.Name)
			savedBody.Set(prompt.Body)
			draftName.Set(prompt.Name)
			draftBody.Set(prompt.Body)
		})
	}

	canSave := func() bool {
		return !editorLoading.Get() &&
			!savePending.Get() &&
			!saveConflict.Get() &&
			strings.TrimSpace(draftName.Get()) != "" &&
			strings.TrimSpace(draftBody.Get()) != ""
	}

	submitPrompt := func() {
		if !canSave() {
			return
		}
		id := editingID.GetUntracked()
		name := strings.TrimSpace(draftName.GetUntracked())
		body := draftBody.GetUntracked()
		savePending.Set(true)
		saveErr.Set("")
		saveConflict.Set(false)
		finish := func(err error) {
			savePending.Set(false)
			if err != nil {
				if props.IsConflict != nil && props.IsConflict(err) {
					saveConflict.Set(true)
					return
				}
				saveErr.Set(err.Error())
				return
			}
			editorOpen.Set(false)
		}
		if id == "" {
			if props.OnCreatePrompt == nil {
				finish(nil)
				return
			}
			props.OnCreatePrompt(apitypes.PromptInput{Name: name, Body: body}, finish)
			return
		}
		if props.OnUpdatePrompt == nil {
			finish(nil)
			return
		}
		expected := apitypes.PromptInput{Name: savedName.GetUntracked(), Body: savedBody.GetUntracked()}
		props.OnUpdatePrompt(id, apitypes.PromptUpdate{Name: name, Body: body, Expected: &expected}, finish)
	}

	newButton := ui.Button{
		Text:    "New Prompt",
		Variant: ui.ButtonPrimary,
		TestID:  "settings-prompts-new",
		OnPress: openCreate,
	}

	content := core.Dynamic(func(cx *core.Scope) core.Node {
		var list []apitypes.PromptSummary
		if props.Prompts != nil {
			list = props.Prompts()
		}
		if props.Loading != nil && props.Loading() && len(list) == 0 {
			return core.View{
				Style:    core.Style{Padding: core.All(16), AlignItems: core.AlignCenter},
				Children: []core.Node{ui.Spinner{}},
			}
		}
		if props.LoadError != nil && props.LoadError() != "" && len(list) == 0 {
			return insetCard(cx, sizes, core.View{
				Style: core.Style{Padding: core.All(16), Gap: 8},
				Children: []core.Node{
					core.Text{
						Content:   "Could not load Prompts: " + props.LoadError(),
						Style:     core.Style{FontSize: sizes.Detail},
						StyleFunc: ui.Colored(colors.Danger),
					},
					ui.Button{
						Text:    locales.Retry(cx),
						Variant: ui.ButtonSecondary,
						OnPress: func() {
							if props.OnRetry != nil {
								props.OnRetry()
							}
						},
					},
				},
			})
		}
		if len(list) == 0 {
			return core.Text{
				TestID:    "settings-prompts-empty",
				Content:   "No saved Prompts.",
				Style:     core.Style{FontSize: sizes.Detail},
				StyleFunc: ui.Colored(colors.Muted),
			}
		}
		rows := make([]core.Node, 0, len(list)*2)
		for i, item := range list {
			p := item
			if i > 0 {
				rows = append(rows, hairlineDivider(cx))
			}
			rows = append(rows, core.View{
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Gap:            8,
					Padding:        core.Symmetric(8, 12),
				},
				Children: []core.Node{
					core.View{
						Role:   core.RoleButton,
						TestID: "settings-prompt-edit-" + p.Id,
						Style: core.Style{
							FlexGrow:       1,
							MinWidth:       core.Pt(0),
							MinHeight:      core.Pt(36),
							Padding:        core.Symmetric(6, 8),
							CornerRadius:   sizes.RadiusRow,
							JustifyContent: core.JustifyCenter,
						},
						StyleFunc: func() core.Style {
							return core.Style{Hover: &core.Style{Background: colors.Hover()}}
						},
						OnPress: func(core.PressEvent) { openEdit(p.Id) },
						Children: []core.Node{
							core.Text{
								Content:   "/" + p.Name,
								MaxLines:  1,
								Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium, TextOverflow: core.EllipsizeTail},
								StyleFunc: ui.Colored(colors.Text),
							},
						},
					},
					ui.Button{
						Text:    "Delete",
						Variant: ui.ButtonGhost,
						TestID:  "settings-prompt-delete-" + p.Id,
						OnPress: func() {
							deleteErr.Set("")
							target := p
							deleteTarget.Set(&target)
						},
					},
				},
			})
		}
		return insetCard(cx, sizes, rows...)
	})

	editorDialog := ui.Dialog{
		Open: editorOpen.Get,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				closeEditor()
			}
		},
		TitleFunc: func() string {
			if editingID.Get() == "" {
				return "New Prompt"
			}
			if name := savedName.Get(); name != "" {
				return "Edit /" + name
			}
			return "Edit Prompt"
		},
		Children: []core.Node{
			core.Dynamic(func(_ *core.Scope) core.Node {
				if editorLoading.Get() {
					return core.View{
						Style:    core.Style{Padding: core.All(16), AlignItems: core.AlignCenter},
						Children: []core.Node{ui.Spinner{}},
					}
				}
				if errText := editorLoadErr.Get(); errText != "" {
					return core.Text{
						Content:   errText,
						Style:     core.Style{FontSize: sizes.Detail},
						StyleFunc: ui.Colored(colors.Danger),
					}
				}
				return core.View{
					Style: core.Style{Gap: 12},
					Children: []core.Node{
						core.View{
							Style: core.Style{Gap: 4},
							Children: []core.Node{
								core.Text{
									Content:   "Command name",
									Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium},
									StyleFunc: ui.Colored(colors.Text),
								},
								ui.Input{
									Value:       draftName.Get,
									OnChange:    draftName.Set,
									Placeholder: "review",
									Label:       "Command name",
									Disabled:    savePending.Get,
									TestID:      "settings-prompt-name-input",
								},
							},
						},
						core.View{
							Style: core.Style{Gap: 4},
							Children: []core.Node{
								core.Text{
									Content:   "Prompt body",
									Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium},
									StyleFunc: ui.Colored(colors.Text),
								},
								ui.Input{
									Value:       draftBody.Get,
									OnChange:    draftBody.Set,
									Multiline:   true,
									Placeholder: "Write the reusable prompt instructions…",
									Label:       "Prompt body",
									Disabled:    savePending.Get,
									TestID:      "settings-prompt-body-input",
									Style:       core.Style{MinHeight: core.Pt(140)},
								},
							},
						},
						core.Show{
							When: saveConflict.Get,
							Then: func(cx *core.Scope) core.Node {
								return core.View{
									TestID: "settings-prompt-conflict",
									Style:  core.Style{Gap: 8},
									Children: []core.Node{
										settingsNote(cx, sizes, "This Prompt changed while you were editing. Loading the saved version discards your unsaved edits.", true),
										ui.Button{
											Text:     "Load saved version",
											Variant:  ui.ButtonSecondary,
											Disabled: savePending.Get,
											TestID:   "settings-prompt-reload",
											OnPress:  reloadSaved,
										},
									},
								}
							},
						},
						core.Show{
							When: func() bool { return !saveConflict.Get() && saveErr.Get() != "" },
							Then: func(_ *core.Scope) core.Node {
								return core.Text{
									ContentFunc: saveErr.Get,
									Style:       core.Style{FontSize: sizes.Caption},
									StyleFunc:   ui.Colored(colors.Danger),
								}
							},
						},
					},
				}
			}),
		},
		Footer: []core.Node{
			ui.Button{
				Text:     locales.NavCancel(cx),
				Variant:  ui.ButtonSecondary,
				Disabled: savePending.Get,
				OnPress:  closeEditor,
			},
			ui.Button{
				TextFunc: func() string {
					if savePending.Get() {
						return "Saving…"
					}
					return "Save Prompt"
				},
				Variant:  ui.ButtonPrimary,
				Disabled: func() bool { return !canSave() },
				TestID:   "settings-prompt-save",
				OnPress:  submitPrompt,
			},
		},
	}

	deleteDialog := ui.Dialog{
		Open: func() bool { return deleteTarget.Get() != nil },
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open && !deletePending.GetUntracked() {
				deleteTarget.Set(nil)
			}
		},
		TitleFunc: func() string {
			if target := deleteTarget.Get(); target != nil {
				return "Delete /" + target.Name + "?"
			}
			return "Delete Prompt?"
		},
		Description: "This removes the saved Prompt from the library.",
		Children: []core.Node{
			core.Show{
				When: func() bool { return deleteErr.Get() != "" },
				Then: func(_ *core.Scope) core.Node {
					return core.Text{
						ContentFunc: deleteErr.Get,
						Style:       core.Style{FontSize: sizes.Caption},
						StyleFunc:   ui.Colored(colors.Danger),
					}
				},
			},
		},
		Footer: []core.Node{
			ui.Button{
				Text:     locales.NavCancel(cx),
				Variant:  ui.ButtonSecondary,
				Disabled: deletePending.Get,
				OnPress:  func() { deleteTarget.Set(nil) },
			},
			ui.Button{
				TextFunc: func() string {
					if deletePending.Get() {
						return "Deleting…"
					}
					return "Delete Prompt"
				},
				Variant:  ui.ButtonDanger,
				Disabled: deletePending.Get,
				TestID:   "settings-prompt-confirm-delete",
				OnPress: func() {
					target := deleteTarget.GetUntracked()
					if target == nil || deletePending.GetUntracked() {
						return
					}
					if props.OnDeletePrompt == nil {
						deleteTarget.Set(nil)
						return
					}
					deletePending.Set(true)
					deleteErr.Set("")
					props.OnDeletePrompt(target.Id, func(err error) {
						deletePending.Set(false)
						if err != nil {
							deleteErr.Set(err.Error())
							return
						}
						deleteTarget.Set(nil)
					})
				},
			},
		},
	}

	mobileNewButton := core.Show{
		When: isMobile,
		Then: func(_ *core.Scope) core.Node {
			return core.View{
				Style:    core.Style{Direction: core.Row, JustifyContent: core.JustifyEnd},
				Children: []core.Node{newButton},
			}
		},
	}

	return core.Group{
		settingsPageLayout(
			cx,
			sizes,
			"settings-prompts-page",
			"/settings/prompts",
			locales.SettingsPrompts(cx),
			isMobile,
			providerErrors,
			props.OnOpenPath,
			newButton,
			mobileNewButton,
			content,
		),
		editorDialog,
		deleteDialog,
	}
}
