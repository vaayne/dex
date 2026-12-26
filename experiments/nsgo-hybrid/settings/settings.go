// Package settings provides the lazy-loaded native Settings page for the NSGo hybrid shell.
package settings

import (
	"fmt"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

type Props struct {
	Dark        func() bool
	OnSetDark   func(dark bool)
	ChatWidth   func() string
	OnSetWidth  func(width string)
	APIOrigin   string
	ConnStatus  func() string
	BotCount    func() int
	LoadTimings string
}

func Page(cx *core.Scope, props Props) core.Node {
	colors := ui.ColorsOf(cx)
	popoverColor := func() core.Color {
		if c, ok := cx.Palette().Colors["popover"]; ok {
			return c
		}
		return colors.Surface()
	}

	card := func(title, subtitle string, body core.Node) core.Node {
		return core.View{
			Style: core.Style{
				CornerRadius: 16,
				BorderWidth:  1,
				Padding:      core.All(18),
				Gap:          14,
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: popoverColor(), BorderColor: colors.Border()}
			},
			Children: []core.Node{
				core.View{
					Style: core.Style{Gap: 2},
					Children: []core.Node{
						ui.Text(title, 15, ui.Semibold, colors.Text),
						ui.Text(subtitle, 12, ui.Regular, colors.Muted),
					},
				},
				body,
			},
		}
	}

	choiceButton := func(label, testID string, active func() bool, onPress func()) core.Node {
		return core.View{
			Role:   core.RoleButton,
			TestID: testID,
			Style: core.Style{
				Padding:      core.Symmetric(8, 16),
				CornerRadius: 10,
				BorderWidth:  1,
				AlignItems:   core.AlignCenter,
			},
			StyleFunc: func() core.Style {
				if active() {
					return core.Style{
						Background:  colors.Accent(),
						BorderColor: colors.Accent(),
						Color:       cx.Palette().AccentText,
					}
				}
				return core.Style{
					Background:  colors.Background(),
					BorderColor: colors.Border(),
					Color:       colors.Text(),
					Hover:       &core.Style{Background: colors.Hover()},
				}
			},
			OnPress: func(core.PressEvent) { onPress() },
			Children: []core.Node{
				ui.Textf(func() string { return label }, 13, ui.Medium, func() core.Color {
					if active() {
						return cx.Palette().AccentText
					}
					return colors.Text()
				}),
			},
		}
	}

	infoRow := func(label string, value func() string) core.Node {
		return core.View{
			Style: core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifySpaceBetween,
				Gap:            12,
				Padding:        core.Symmetric(6, 0),
			},
			Children: []core.Node{
				ui.Text(label, 13, ui.Regular, colors.Muted),
				ui.Textf(value, 13, ui.Medium, colors.Text),
			},
		}
	}

	shortcutRow := func(action, keys string) core.Node {
		return core.View{
			Style: core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifySpaceBetween,
				Gap:            12,
				Padding:        core.Symmetric(5, 0),
			},
			Children: []core.Node{
				ui.Text(action, 13, ui.Regular, colors.Text),
				core.View{
					Style: core.Style{
						Padding:      core.Symmetric(3, 8),
						CornerRadius: 6,
						BorderWidth:  1,
					},
					StyleFunc: func() core.Style {
						return core.Style{Background: colors.Background(), BorderColor: colors.Border()}
					},
					Children: []core.Node{
						ui.Text(keys, 11, ui.Medium, colors.Muted),
					},
				},
			},
		}
	}

	workspaceRows := []core.Node{
		infoRow("API origin", func() string { return props.APIOrigin }),
		infoRow("Connection", props.ConnStatus),
		infoRow("Bots loaded", func() string { return fmt.Sprintf("%d", props.BotCount()) }),
	}
	if props.LoadTimings != "" {
		workspaceRows = append(workspaceRows, infoRow("Runtime", func() string { return props.LoadTimings }))
	}

	return ui.ScrollView{
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Width:     core.Pct(100),
					MaxWidth:  core.Pt(760),
					AlignSelf: core.AlignCenter,
					Padding:   core.All(24),
					Gap:       18,
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{Gap: 2},
						Children: []core.Node{
							core.View{
								Role:               core.RoleHeader,
								AccessibilityLevel: func() int { return 1 },
								Children:           []core.Node{ui.Text("Settings", 26, ui.Semibold, colors.Text)},
							},
							ui.Text("Native NSGo preferences synced live with the keep-alive Web surface", 13, ui.Regular, colors.Muted),
						},
					},
					card(
						"Appearance",
						"Switch between Warm Editorial light and dark surfaces across NSGo and Web.",
						core.View{
							Style: core.Style{Direction: core.Row, Gap: 10},
							Children: []core.Node{
								choiceButton("Light", "settings-theme-light", func() bool { return !props.Dark() }, func() { props.OnSetDark(false) }),
								choiceButton("Dark", "settings-theme-dark", props.Dark, func() { props.OnSetDark(true) }),
							},
						},
					),
					card(
						"Chat width",
						"Control the readable measure used by the embedded React Chat surface.",
						core.View{
							Style: core.Style{Direction: core.Row, Gap: 10},
							Children: []core.Node{
								choiceButton("Centered (760px)", "settings-width-centered", func() bool { return props.ChatWidth() != "wide" }, func() { props.OnSetWidth("centered") }),
								choiceButton("Wide (1280px)", "settings-width-wide", func() bool { return props.ChatWidth() == "wide" }, func() { props.OnSetWidth("wide") }),
							},
						},
					),
					card(
						"Workspace",
						"Active host connection and runtime diagnostics.",
						core.View{
							Style:    core.Style{Gap: 2},
							Children: workspaceRows,
						},
					),
					card(
						"Keyboard shortcuts",
						"Handled by NSGo and forwarded seamlessly from the Web surface.",
						core.View{
							Style: core.Style{Gap: 2},
							Children: []core.Node{
								shortcutRow("Search bots, sessions, or commands", "⌘K"),
								shortcutRow("Toggle left sidebar", "⌘B"),
								shortcutRow("Toggle sessions rail", "⌘⌥B"),
								shortcutRow("Open settings", "⌘,"),
							},
						},
					),
				},
			},
		},
	}
}
