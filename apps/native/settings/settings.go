// Package settings provides the lazy-loaded native Settings page.
package settings

import (
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	tokens "github.com/vaayne/dex/apps/native/internal/theme"
	"github.com/vaayne/dex/apps/native/locales"
)

// Props configures the Settings page.
type Props struct {
	Appearance      func() core.Appearance
	OnSetAppearance func(core.Appearance)
	ChatWidth       func() string
	OnSetWidth      func(string)
	ConnStatus      func() string
	BotCount        func() int
	OnOpenPath      func(path string)
}

// Page renders the native Settings page.
func Page(cx *core.Scope, props Props) core.Node {
	colors := ui.ColorsOf(cx)
	sizes := tokens.Pointer()
	if ui.Touch(cx) {
		sizes = tokens.Touch()
	}

	popoverColor := func() core.Color {
		if c, ok := cx.Palette().Colors["popover"]; ok {
			return c
		}
		return colors.Surface()
	}

	card := func(title, hint string, children ...core.Node) core.Node {
		header := []core.Node{
			core.Text{
				Content:   title,
				Role:      core.RoleHeader,
				Style:     core.Style{FontSize: sizes.Title, FontWeight: sizes.WeightTitle},
				StyleFunc: ui.Colored(colors.Text),
			},
		}
		if hint != "" {
			header = append(header, core.Text{
				Content:   hint,
				Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Regular},
				StyleFunc: ui.Colored(colors.Muted),
			})
		}
		content := append([]core.Node{
			core.View{Style: core.Style{Gap: 4}, Children: header},
		}, children...)
		return core.View{
			Style: core.Style{
				Padding:      core.All(16),
				CornerRadius: sizes.RadiusGroup,
				BorderWidth:  1,
				Gap:          12,
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: popoverColor(), BorderColor: colors.Border()}
			},
			Children: content,
		}
	}

	choiceButton := func(label, testID string, active func() bool, onPress func()) core.Node {
		return core.View{
			Role:   core.RoleButton,
			TestID: testID,
			Style: core.Style{
				Padding:      core.Symmetric(8, 16),
				CornerRadius: sizes.RadiusRow,
				BorderWidth:  1,
				AlignItems:   core.AlignCenter,
			},
			StyleFunc: func() core.Style {
				if active() {
					return core.Style{
						Background:  colors.Accent(),
						BorderColor: colors.Accent(),
					}
				}
				return core.Style{
					Background:  colors.Background(),
					BorderColor: colors.Border(),
					Hover:       &core.Style{Background: colors.Hover()},
				}
			},
			OnPress: func(core.PressEvent) { onPress() },
			Children: []core.Node{
				core.Text{
					Content: label,
					Style:   core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium},
					StyleFunc: ui.Colored(func() core.Color {
						if active() {
							return cx.Palette().AccentText
						}
						return colors.Text()
					}),
				},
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
				core.Text{
					Content:   label,
					Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Regular},
					StyleFunc: ui.Colored(colors.Muted),
				},
				core.Text{
					ContentFunc: value,
					Style:       core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium, FontVariant: core.FontTabularNums},
					StyleFunc:   ui.Colored(colors.Text),
				},
			},
		}
	}

	linkRow := func(label, path, testID string) core.Node {
		return core.View{
			Role:   core.RoleButton,
			TestID: testID,
			Style: core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifySpaceBetween,
				Padding:        core.Symmetric(8, 12),
				CornerRadius:   sizes.RadiusRow,
				MinHeight:      core.Pt(sizes.RowMin),
				Gap:            8,
			},
			StyleFunc: func() core.Style {
				return core.Style{Hover: &core.Style{Background: colors.Hover()}}
			},
			OnPress: func(core.PressEvent) {
				if props.OnOpenPath != nil {
					props.OnOpenPath(path)
				}
			},
			Children: []core.Node{
				core.Text{
					Content:   label,
					Style:     core.Style{FontSize: sizes.Body, FontWeight: ui.Medium},
					StyleFunc: ui.Colored(colors.Text),
				},
				ui.Icon(lucide.ChevronRight, 16, colors.Muted),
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
				Padding:        core.Symmetric(6, 0),
			},
			Children: []core.Node{
				core.Text{
					Content:   action,
					Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Regular},
					StyleFunc: ui.Colored(colors.Text),
				},
				core.View{
					Style: core.Style{
						Padding:      core.Symmetric(2, 8),
						CornerRadius: sizes.RadiusRow,
						BorderWidth:  1,
					},
					StyleFunc: func() core.Style {
						return core.Style{Background: colors.Background(), BorderColor: colors.Border()}
					},
					Children: []core.Node{
						core.Text{
							Content:   keys,
							Style:     core.Style{FontSize: sizes.Micro, FontWeight: ui.Medium},
							StyleFunc: ui.Colored(colors.Muted),
						},
					},
				},
			},
		}
	}

	return ui.ScrollView{
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Width:     core.Pct(100),
					MaxWidth:  core.Pt(760),
					AlignSelf: core.AlignCenter,
					Padding:   core.All(24),
					Gap:       20,
				},
				Children: []core.Node{
					core.Text{
						Content:            locales.NavSettings(cx),
						Role:               core.RoleHeader,
						AccessibilityLevel: func() int { return 1 },
						Style:              core.Style{FontSize: sizes.TitleLg, FontWeight: sizes.WeightTitle},
						StyleFunc:          ui.Colored(colors.Text),
					},
					card(
						locales.SettingsAppearanceTitle(cx),
						locales.SettingsAppearanceHint(cx),
						core.View{
							Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
							Children: []core.Node{
								choiceButton(
									locales.NavSystemTheme(cx),
									"settings-theme-system",
									func() bool { return props.Appearance() == core.AppearanceSystem },
									func() { props.OnSetAppearance(core.AppearanceSystem) },
								),
								choiceButton(
									locales.NavLightTheme(cx),
									"settings-theme-light",
									func() bool { return props.Appearance() == core.AppearanceLight },
									func() { props.OnSetAppearance(core.AppearanceLight) },
								),
								choiceButton(
									locales.NavDarkTheme(cx),
									"settings-theme-dark",
									func() bool { return props.Appearance() == core.AppearanceDark },
									func() { props.OnSetAppearance(core.AppearanceDark) },
								),
							},
						},
					),
					card(
						locales.SettingsChatWidthTitle(cx),
						locales.SettingsChatWidthHint(cx),
						core.View{
							Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
							Children: []core.Node{
								choiceButton(
									locales.SettingsChatWidthCentered(cx),
									"settings-width-centered",
									func() bool { return props.ChatWidth() != "wide" },
									func() { props.OnSetWidth("centered") },
								),
								choiceButton(
									locales.SettingsChatWidthWide(cx),
									"settings-width-wide",
									func() bool { return props.ChatWidth() == "wide" },
									func() { props.OnSetWidth("wide") },
								),
							},
						},
					),
					card(
						locales.SettingsMoreTitle(cx),
						"",
						core.View{
							Style: core.Style{Gap: 4},
							Children: []core.Node{
								linkRow(locales.SettingsProviders(cx), "/settings/providers", "settings-link-providers"),
								linkRow(locales.SettingsRunners(cx), "/settings/runners", "settings-link-runners"),
								linkRow(locales.SettingsPrompts(cx), "/settings/prompts", "settings-link-prompts"),
								linkRow(locales.SettingsAbout(cx), "/settings/about", "settings-link-about"),
							},
						},
					),
					card(
						locales.SettingsWorkspaceTitle(cx),
						locales.SettingsWorkspaceHint(cx),
						core.View{
							Style: core.Style{Gap: 4},
							Children: []core.Node{
								infoRow(locales.SettingsConnectionLabel(cx), props.ConnStatus),
								infoRow(locales.SettingsBotsLoadedLabel(cx), func() string { return strconv.Itoa(props.BotCount()) }),
							},
						},
					),
					card(
						locales.SettingsShortcutsTitle(cx),
						"",
						core.View{
							Style: core.Style{Gap: 4},
							Children: []core.Node{
								shortcutRow(locales.SettingsShortcutSearch(cx), "⌘K"),
								shortcutRow(locales.SettingsShortcutSidebar(cx), "⌘B"),
								shortcutRow(locales.SettingsShortcutSessions(cx), "⌘⌥B"),
								shortcutRow(locales.SettingsShortcutSettings(cx), "⌘,"),
							},
						},
					),
				},
			},
		},
	}
}
