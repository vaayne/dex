package main

import (
	"encoding/json/v2"
	"net/url"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/vaayne/dex/apps/native/internal/webview"
	"github.com/vaayne/dex/apps/native/locales"
)

const (
	savedWorkspacesKey = "dex.workspaces"
	maxSavedWorkspaces = 20
)

func loadSavedWorkspaces(store core.Storage, mac bool, current string) []string {
	var rawList []string
	if raw, ok := store.GetItem(savedWorkspacesKey); ok && strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &rawList)
	}
	out := make([]string, 0, len(rawList)+1)
	add := func(candidate string) {
		if candidate == "" || candidate == localWorkspaceTarget {
			return
		}
		origin, ok := webview.CanonicalOrigin(candidate, mac)
		if !ok || origin != candidate || slices.Contains(out, origin) {
			return
		}
		if len(out) < maxSavedWorkspaces {
			out = append(out, origin)
		}
	}
	if current != "" && current != localWorkspaceTarget {
		add(current)
	}
	for _, item := range rawList {
		add(item)
	}
	return out
}

func saveWorkspaces(store core.Storage, origins []string) error {
	if len(origins) == 0 {
		store.RemoveItem(savedWorkspacesKey)
		return nil
	}
	data, err := json.Marshal(origins)
	if err != nil {
		return err
	}
	return store.SetItem(savedWorkspacesKey, string(data))
}

func rememberWorkspace(origins []string, origin string) []string {
	if origin == "" || origin == localWorkspaceTarget {
		return origins
	}
	out := make([]string, 0, min(len(origins)+1, maxSavedWorkspaces))
	out = append(out, origin)
	for _, existing := range origins {
		if existing == origin || existing == "" || existing == localWorkspaceTarget {
			continue
		}
		if len(out) >= maxSavedWorkspaces {
			break
		}
		out = append(out, existing)
	}
	return out
}

func removeWorkspaceOrigin(origins []string, origin string) []string {
	if origin == "" || len(origins) == 0 {
		return origins
	}
	out := make([]string, 0, len(origins))
	for _, existing := range origins {
		if existing != origin {
			out = append(out, existing)
		}
	}
	return out
}

func workspaceShortLabel(origin string) string {
	u, err := url.Parse(origin)
	if err == nil && u.Host != "" {
		return u.Host
	}
	return origin
}

type workspaceSwitcherProps struct {
	open            *core.Signal[bool]
	addingServer    *core.Signal[bool]
	storeOwner      *core.Signal[string]
	savedWorkspaces *core.Signal[[]string]
	draft           *core.Signal[string]
	needToken       *core.Signal[string]
	tokenDraft      *core.Signal[string]
	status          func() string
	isError         func() bool
	canRetry        func() bool
	busy            func() bool
	onSelectLocal   func()
	onSelectRemote  func(origin string)
	onSubmitRemote  func()
	onRetry         func()
	onForget        func(origin string)
	onClearMessage  func()
	onClearToken    func()
}

func workspaceSwitcherDialog(cx *core.Scope, p workspaceSwitcherProps) core.Node {
	colors := ui.ColorsOf(cx)
	sizes := shellSizes(cx)
	touch := ui.Touch(cx)
	controlHeight := core.Points(36)
	inputFontSize := core.Points(13)
	if touch {
		controlHeight = 44
		inputFontSize = 16
	}
	rowButtonStyle := func(active bool) func() core.Style {
		return func() core.Style {
			bg := core.Color(0)
			if active {
				bg = ui.Alpha(colors.Text(), 0.08)
			}
			return core.Style{
				Background:   bg,
				Hover:        &core.Style{Background: ui.Alpha(colors.Text(), 0.06)},
				FocusVisible: ui.FocusRing(-2),
			}
		}
	}
	workspaceRow := func(testID string, icon func() *core.SVG, title, subtitle string, active bool, onSelect func(), onForget func()) core.Node {
		row := base.Button{
			TestID:   testID,
			Label:    title,
			Disabled: p.busy,
			OnPress: func(core.PressEvent) {
				if !p.busy() {
					onSelect()
				}
			},
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          8,
				FlexGrow:     1,
				FlexShrink:   core.Shrink(1),
				MinWidth:     core.Pt(0),
				MinHeight:    core.Pt(44),
				Padding:      core.Symmetric(6, 8),
				CornerRadius: sizes.RadiusField,
			},
			StyleFunc: rowButtonStyle(active),
			Children: []core.Node{
				shellIcon(icon, 16, colors.Muted),
				core.View{
					Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2},
					Children: []core.Node{
						core.Text{
							Content:   title,
							MaxLines:  1,
							Style:     ui.TypeBody.Merge(core.Style{FontWeight: ui.Medium, NumberOfLines: 1, TextOverflow: core.EllipsizeTail}),
							StyleFunc: colorStyle(colors.Text),
						},
						core.Text{
							Content:   subtitle,
							MaxLines:  1,
							Style:     ui.TypeCaption.Merge(core.Style{NumberOfLines: 1, TextOverflow: core.EllipsizeTail}),
							StyleFunc: colorStyle(colors.Muted),
						},
					},
				},
				core.Show{When: func() bool { return active }, Then: func(*core.Scope) core.Node {
					return shellIcon(lucide.Check, 16, colors.Accent)
				}},
			},
		}
		if onForget == nil {
			return row
		}
		return core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4},
			Children: []core.Node{
				row,
				ui.IconButton{
					TestID:   testID + "-forget",
					Icon:     lucide.X,
					Label:    locales.Forget(cx) + " " + title,
					Size:     32,
					IconSize: 14,
					Disabled: p.busy,
					OnPress:  onForget,
				},
			},
		}
	}

	list := core.Dynamic(func(cx *core.Scope) core.Node {
		owner := p.storeOwner.Get()
		saved := p.savedWorkspaces.Get()
		rows := make([]core.Node, 0, len(saved)+1)
		localActive := owner == localWorkspaceTarget
		var forgetLocal func()
		if localActive {
			forgetLocal = func() { p.onForget(localWorkspaceTarget) }
		}
		rows = append(rows, workspaceRow(
			"workspace-item-local",
			lucide.Laptop,
			locales.LocalWorkspace(cx),
			"On this device",
			localActive,
			func() {
				if localActive {
					p.open.Set(false)
					return
				}
				p.onSelectLocal()
			},
			forgetLocal,
		))
		for _, origin := range saved {
			active := owner == origin
			rows = append(rows, workspaceRow(
				"workspace-item-"+origin,
				lucide.Globe,
				workspaceShortLabel(origin),
				origin,
				active,
				func() {
					if active {
						p.open.Set(false)
						return
					}
					p.onSelectRemote(origin)
				},
				func() { p.onForget(origin) },
			))
		}
		return core.View{Style: core.Style{Gap: 4}, Children: rows}
	})

	showForm := func() bool {
		return p.addingServer.Get() || p.needToken.Get() != ""
	}

	addServerForm := core.Show{
		When: showForm,
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				Style: core.Style{
					Gap:          8,
					Padding:      core.All(12),
					CornerRadius: sizes.RadiusGroup,
					BorderWidth:  1,
				},
				StyleFunc: func() core.Style {
					pal := cx.Palette()
					return core.Style{Background: pal.Surface, BorderColor: pal.Border}
				},
				Children: []core.Node{
					ui.Input{
						TestID:          "server-address",
						Value:           p.draft.Get,
						Disabled:        p.busy,
						LabelFunc:       func() string { return locales.Address(cx) },
						PlaceholderFunc: func() string { return locales.AddressPlaceholder(cx) },
						KeyboardType:    core.KeyboardURL,
						AutoCapitalize:  core.AutoCapitalizeNone,
						NoAutoCorrect:   true,
						ReturnKeyType:   core.ReturnKeyGo,
						Style:           core.Style{Height: core.Pt(controlHeight), FontSize: inputFontSize, CornerRadius: sizes.RadiusField},
						OnChange: func(value string) {
							if value != p.draft.Get() {
								p.onClearToken()
							}
							p.draft.Set(value)
							p.onClearMessage()
						},
						OnSubmit: func(value string) {
							if !p.busy() {
								p.draft.Set(value)
								p.onSubmitRemote()
							}
						},
					},
					core.Show{
						When: func() bool { return p.needToken.Get() != "" },
						Then: func(cx *core.Scope) core.Node {
							return ui.Input{
								TestID:          "server-token",
								Value:           p.tokenDraft.Get,
								Disabled:        p.busy,
								Masked:          true,
								NoAutoCorrect:   true,
								AutoComplete:    core.AutoCompleteOff,
								AutoCapitalize:  core.AutoCapitalizeNone,
								ReturnKeyType:   core.ReturnKeyGo,
								LabelFunc:       func() string { return locales.TokenLabel(cx) },
								PlaceholderFunc: func() string { return locales.TokenPlaceholder(cx) },
								Style:           core.Style{Height: core.Pt(controlHeight), FontSize: inputFontSize, CornerRadius: sizes.RadiusField},
								OnChange:        p.tokenDraft.Set,
								OnSubmit: func(value string) {
									if !p.busy() {
										p.tokenDraft.Set(value)
										p.onSubmitRemote()
									}
								},
							}
						},
					},
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyEnd, Gap: 8},
						Children: []core.Node{
							ui.Button{
								Text:     locales.NavCancel(cx),
								Variant:  ui.ButtonGhost,
								Disabled: p.busy,
								OnPress: func() {
									p.addingServer.Set(false)
									p.onClearToken()
									p.onClearMessage()
								},
							},
							ui.Button{
								TextFunc: func() string {
									if p.needToken.Get() != "" {
										return locales.SignIn(cx)
									}
									return locales.Connect(cx)
								},
								Variant:  ui.ButtonPrimary,
								Disabled: p.busy,
								OnPress:  p.onSubmitRemote,
							},
						},
					},
				},
			}
		},
		Else: func(cx *core.Scope) core.Node {
			return ui.Button{
				TestID:   "add-server-button",
				Icon:     lucide.Plus,
				Text:     locales.RemoteServer(cx),
				Variant:  ui.ButtonSecondary,
				Disabled: p.busy,
				OnPress: func() {
					p.onClearMessage()
					p.onClearToken()
					p.draft.Set("")
					p.addingServer.Set(true)
				},
			}
		},
	}

	statusRow := core.Show{
		When: func() bool { return p.status() != "" || p.canRetry() },
		Then: func(_ *core.Scope) core.Node {
			return core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
				Children: []core.Node{
					core.Text{
						TestID:      "connection-status",
						ContentFunc: p.status,
						LiveRegion:  core.LiveRegionPolite,
						Style:       ui.TypeCaption.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)}),
						StyleFunc: colorStyle(func() core.Color {
							if p.isError() {
								return colors.Danger()
							}
							return colors.Muted()
						}),
					},
					core.Show{
						When: p.canRetry,
						Then: func(cx *core.Scope) core.Node {
							return ui.Button{
								Text:     locales.Retry(cx),
								Variant:  ui.ButtonSecondary,
								Disabled: p.busy,
								OnPress:  p.onRetry,
							}
						},
					},
				},
			}
		},
	}

	return nativeDialog{
		TestID: "workspace-switcher-dialog",
		Title:  locales.SwitchWorkspace(cx),
		Open:   p.open.Get,
		OnOpenChange: func(next bool, _ base.Reason) {
			if p.busy() {
				return
			}
			p.open.Set(next)
			if !next {
				p.addingServer.Set(false)
				p.onClearToken()
				p.onClearMessage()
			}
		},
		StyleFunc: func() core.Style {
			if !touch {
				return core.Style{Width: core.Pt(420), MaxWidth: core.Pct(92)}
			}
			env := cx.Env()
			kb := env.KeyboardHeight()
			safe := env.SafeArea()
			avail := max(core.Points(220), env.Window().Height-safe.Top-12)
			if kb <= 0 {
				return core.Style{MaxHeight: core.Pt(avail)}
			}
			return core.Style{
				MaxHeight: core.Pt(avail),
				Padding:   core.Edges{Bottom: max(core.Points(0), kb-safe.Bottom)},
			}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Gap: 12},
				Children: []core.Node{
					list,
					statusRow,
					addServerForm,
				},
			},
		},
	}
}
