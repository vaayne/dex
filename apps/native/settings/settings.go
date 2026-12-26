// Package settings provides the lazy-loaded native Settings pages
// (mobile /settings index and cross-platform /settings/general).
package settings

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	tokens "github.com/vaayne/dex/apps/native/internal/theme"
	"github.com/vaayne/dex/apps/native/locales"
	"github.com/vaayne/dex/internal/apitypes"
)

// DesktopHotKey reports the registration status of a global macOS shortcut.
type DesktopHotKey struct {
	Action   string
	Shortcut string
	State    string
}

// DesktopProps configures macOS-only app settings rendered inside General Settings.
type DesktopProps struct {
	LaunchAtLogin      func() bool
	OnSetLaunchAtLogin func(bool)
	HotKeys            func() []DesktopHotKey
}

// Props configures the native Settings pages.
type Props struct {
	Appearance          func() core.Appearance
	OnSetAppearance     func(core.Appearance)
	ChatWidth           func() string
	OnSetWidth          func(string)
	OnOpenPath          func(path string)
	OnSwitchWorkspace   func()
	WorkspaceTitle      func() string
	WorkspaceSubtitle   func() string
	Desktop             *DesktopProps
	Settings            func() *apitypes.Settings
	Models              func() []apitypes.Model
	DefaultBot          func() *apitypes.Bot
	Loading             func() bool
	LoadError           func() string
	OnRetry             func()
	ProviderErrors      func() int
	Mobile              func() bool
	OnSavePrimaryModel  func(provider, modelID string, thinking apitypes.ThinkingLevel) error
	OnSaveFallbackModel func(provider, modelID string) error
	OnSaveContextWindow func(value *int64) error
	OnSaveWorkdir       func(workdir apitypes.Workdir) error
}

type settingsTab struct {
	path   string
	label  func(*core.Scope) string
	testID string
}

var globalSettingsTabs = []settingsTab{
	{path: "/settings/general", label: locales.SettingsGeneral, testID: "settings-tab-general"},
	{path: "/settings/providers", label: locales.SettingsProviders, testID: "settings-tab-providers"},
	{path: "/settings/runners", label: locales.SettingsRunners, testID: "settings-tab-runners"},
	{path: "/settings/prompts", label: locales.SettingsPrompts, testID: "settings-tab-prompts"},
	{path: "/settings/about", label: locales.SettingsAbout, testID: "settings-tab-about"},
}

func themeChoiceLabel(cx *core.Scope, a core.Appearance) string {
	switch a {
	case core.AppearanceLight:
		return locales.NavLightTheme(cx)
	case core.AppearanceDark:
		return locales.NavDarkTheme(cx)
	case core.AppearanceSystem:
		return locales.NavSystemTheme(cx)
	default:
		return locales.NavSystemTheme(cx)
	}
}

func providerErrorDot(cx *core.Scope) core.Node {
	sizes := tokens.Pointer()
	colors := ui.ColorsOf(cx)
	return core.View{
		TestID: "settings-provider-error-dot",
		Style: core.Style{
			Width:        core.Pt(8),
			Height:       core.Pt(8),
			CornerRadius: sizes.RadiusPill,
			FlexShrink:   core.NoShrink,
		},
		StyleFunc: func() core.Style {
			if c, ok := cx.Palette().Colors["dangerSolid"]; ok {
				return core.Style{Background: c}
			}
			return core.Style{Background: colors.Danger()}
		},
	}
}

func insetCard(cx *core.Scope, sizes tokens.Sizes, children ...core.Node) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{
		Style: core.Style{
			CornerRadius: sizes.RadiusGroup,
			BorderWidth:  1,
			Overflow:     core.Hidden,
		},
		StyleFunc: func() core.Style {
			return core.Style{
				Background:  colors.Surface(),
				BorderColor: colors.Border(),
			}
		},
		Children: children,
	}
}

func hairlineDivider(cx *core.Scope) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{
		Style: core.Style{
			Width:  core.Pct(100),
			Height: core.Pt(1),
		},
		StyleFunc: func() core.Style {
			return core.Style{Background: colors.Border()}
		},
	}
}

func settingsSectionBlock(cx *core.Scope, sizes tokens.Sizes, title, caption string, body core.Node) core.Node {
	colors := ui.ColorsOf(cx)
	header := []core.Node{
		core.Text{
			Content:   title,
			Role:      core.RoleHeader,
			Style:     core.Style{FontSize: sizes.Title, FontWeight: sizes.WeightTitle},
			StyleFunc: ui.Colored(colors.Text),
		},
	}
	if caption != "" {
		header = append(header, core.Text{
			Content:   caption,
			Style:     core.Style{FontSize: sizes.Detail},
			StyleFunc: ui.Colored(colors.Muted),
		})
	}
	return core.View{
		Style: core.Style{Gap: 12},
		Children: []core.Node{
			core.View{Style: core.Style{Gap: 4}, Children: header},
			body,
		},
	}
}

func settingsRow(cx *core.Scope, sizes tokens.Sizes, label, hint string, control core.Node) core.Node {
	colors := ui.ColorsOf(cx)
	textChildren := []core.Node{
		core.Text{
			Content:   label,
			Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium},
			StyleFunc: ui.Colored(colors.Text),
		},
	}
	if hint != "" {
		textChildren = append(textChildren, core.Text{
			Content:   hint,
			Style:     core.Style{FontSize: sizes.Caption},
			StyleFunc: ui.Colored(colors.Muted),
		})
	}
	return core.View{
		Style: core.Style{
			Direction:      core.Row,
			Wrap:           core.Wrap,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
			Gap:            12,
			Padding:        core.Symmetric(12, 16),
		},
		Children: []core.Node{
			core.View{
				Style:    ui.FillRest.Merge(core.Style{MinWidth: core.Pt(160), Gap: 2}),
				Children: textChildren,
			},
			control,
		},
	}
}

func settingsBadge(cx *core.Scope, sizes tokens.Sizes, label string, tone string) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{
		Style: core.Style{
			Padding:      core.Symmetric(2, 8),
			CornerRadius: sizes.RadiusPill,
			FlexShrink:   core.NoShrink,
		},
		StyleFunc: func() core.Style {
			switch tone {
			case "warn":
				return core.Style{Background: ui.Alpha(colors.Warn(), 0.14)}
			case "danger":
				return core.Style{Background: ui.Alpha(colors.Danger(), 0.14)}
			case "up":
				return core.Style{Background: ui.Alpha(colors.Up(), 0.14)}
			case "info":
				return core.Style{Background: ui.Alpha(colors.Info(), 0.14)}
			default:
				return core.Style{Background: ui.Alpha(colors.Text(), 0.08)}
			}
		},
		Children: []core.Node{
			core.Text{
				Content: label,
				Style:   core.Style{FontSize: sizes.Caption, FontWeight: ui.Medium},
				StyleFunc: func() core.Style {
					switch tone {
					case "warn":
						return core.Style{Color: colors.Warn()}
					case "danger":
						return core.Style{Color: colors.Danger()}
					case "up":
						return core.Style{Color: colors.Up()}
					case "info":
						return core.Style{Color: colors.Info()}
					default:
						return core.Style{Color: colors.Muted()}
					}
				},
			},
		},
	}
}

func settingsNote(cx *core.Scope, sizes tokens.Sizes, text string, warn bool) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{
		Style: core.Style{
			Padding:      core.Symmetric(12, 16),
			CornerRadius: sizes.RadiusRow,
		},
		StyleFunc: func() core.Style {
			if warn {
				return core.Style{Background: ui.Alpha(colors.Warn(), 0.14)}
			}
			return core.Style{Background: ui.Alpha(colors.Text(), 0.06)}
		},
		Children: []core.Node{
			core.Text{
				Content: text,
				Style:   core.Style{FontSize: sizes.Caption},
				StyleFunc: func() core.Style {
					if warn {
						return core.Style{Color: colors.Text()}
					}
					return core.Style{Color: colors.Muted()}
				},
			},
		},
	}
}

func settingsShortcutBadge(cx *core.Scope, sizes tokens.Sizes, keys string) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{
		Style: core.Style{
			Padding:      core.Symmetric(2, 6),
			CornerRadius: sizes.RadiusRow,
			BorderWidth:  1,
			FlexShrink:   core.NoShrink,
		},
		StyleFunc: func() core.Style {
			return core.Style{
				Background:  colors.Surface(),
				BorderColor: colors.Border(),
			}
		},
		Children: []core.Node{
			core.Text{
				Content:   keys,
				Style:     core.Style{FontSize: sizes.Caption, FontWeight: ui.Medium},
				StyleFunc: ui.Colored(colors.Text),
			},
		},
	}
}

func settingsTabBar(cx *core.Scope, sizes tokens.Sizes, activePath string, isMobile func() bool, providerErrors func() int, onOpenPath func(string)) core.Node {
	colors := ui.ColorsOf(cx)
	return core.Show{
		When: func() bool { return !isMobile() },
		Then: func(cx *core.Scope) core.Node {
			tabs := make([]core.Node, 0, len(globalSettingsTabs))
			for _, tab := range globalSettingsTabs {
				t := tab
				isCurrent := t.path == activePath
				tabChildren := []core.Node{
					core.Text{
						Content: t.label(cx),
						Style:   core.Style{FontSize: sizes.Detail},
						StyleFunc: func() core.Style {
							if isCurrent {
								return core.Style{Color: colors.Text(), FontWeight: ui.Semibold}
							}
							return core.Style{Color: colors.Muted(), FontWeight: ui.Medium}
						},
					},
				}
				if t.path == "/settings/providers" {
					tabChildren = append(tabChildren, core.Show{
						When: func() bool { return providerErrors() > 0 },
						Then: providerErrorDot,
					})
				}
				tabs = append(tabs, core.View{
					Role:   core.RoleButton,
					TestID: t.testID,
					Style: core.Style{
						Direction:  core.Row,
						AlignItems: core.AlignCenter,
						Gap:        8,
						MinHeight:  core.Pt(36),
						Padding:    core.Symmetric(6, 8),
					},
					StyleFunc: func() core.Style {
						if isCurrent {
							return core.Style{
								Borders:     core.Edges{Bottom: 2},
								BorderColor: colors.Accent(),
							}
						}
						return core.Style{
							Borders:     core.Edges{Bottom: 2},
							BorderColor: 0,
							Hover:       &core.Style{Background: colors.Hover()},
						}
					},
					OnPress: func(core.PressEvent) {
						if !isCurrent && onOpenPath != nil {
							onOpenPath(t.path)
						}
					},
					Children: tabChildren,
				})
			}
			return core.View{
				TestID: "settings-tab-bar",
				Style: core.Style{
					Direction:  core.Row,
					AlignItems: core.AlignCenter,
					Gap:        4,
					Borders:    core.Edges{Bottom: 1},
				},
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: colors.Border()}
				},
				Children: tabs,
			}
		},
	}
}

func settingsPageLayout(cx *core.Scope, sizes tokens.Sizes, testID, activePath, title string, isMobile func() bool, providerErrors func() int, onOpenPath func(string), actions core.Node, body ...core.Node) core.Node {
	colors := ui.ColorsOf(cx)
	headerChildren := []core.Node{
		core.Text{
			Content:            title,
			Role:               core.RoleHeader,
			AccessibilityLevel: func() int { return 1 },
			Style:              core.Style{FontSize: sizes.TitleLg, FontWeight: sizes.WeightTitle, FlexGrow: 1},
			StyleFunc:          ui.Colored(colors.Text),
		},
	}
	if actions != nil {
		headerChildren = append(headerChildren, actions)
	}
	children := []core.Node{
		core.Show{
			When: func() bool { return !isMobile() },
			Then: func(_ *core.Scope) core.Node {
				return core.View{
					Style: core.Style{
						Direction:      core.Row,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifySpaceBetween,
						Gap:            12,
					},
					Children: headerChildren,
				}
			},
		},
		settingsTabBar(cx, sizes, activePath, isMobile, providerErrors, onOpenPath),
	}
	children = append(children, body...)
	return ui.ScrollView{
		Style: ui.FillRest,
		Children: []core.Node{
			core.View{
				TestID: testID,
				Style: core.Style{
					Width:     core.Pct(100),
					MaxWidth:  core.Pt(816),
					AlignSelf: core.AlignCenter,
					Padding:   core.All(24),
					Gap:       24,
				},
				Children: children,
			},
		},
	}
}

// IndexPage renders the mobile /settings hub matching apps/web/src/routes/settings-index.tsx.
func IndexPage(cx *core.Scope, props Props) core.Node {
	colors := ui.ColorsOf(cx)
	sizes := tokens.Touch()

	providerErrors := func() int {
		if props.ProviderErrors == nil {
			return 0
		}
		return props.ProviderErrors()
	}

	var rows []core.Node
	for i, tab := range globalSettingsTabs {
		t := tab
		if i > 0 {
			rows = append(rows, hairlineDivider(cx))
		}
		rowChildren := []core.Node{
			core.View{
				Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0)}),
				Children: []core.Node{
					core.Text{
						Content:   t.label(cx),
						Style:     core.Style{FontSize: sizes.Body, FontWeight: ui.Medium},
						StyleFunc: ui.Colored(colors.Text),
					},
				},
			},
		}
		if t.path == "/settings/general" {
			rowChildren = append(rowChildren, core.Text{
				ContentFunc: func() string { return themeChoiceLabel(cx, props.Appearance()) },
				Style:       core.Style{FontSize: sizes.Caption},
				StyleFunc:   ui.Colored(colors.Muted),
			})
		}
		if t.path == "/settings/providers" {
			rowChildren = append(rowChildren, core.Show{
				When: func() bool { return providerErrors() > 0 },
				Then: providerErrorDot,
			})
		}
		rowChildren = append(rowChildren, ui.Icon(lucide.ChevronRight, 16, colors.Muted))

		rows = append(rows, core.View{
			Role:   core.RoleButton,
			TestID: "settings-index-" + strings.TrimPrefix(t.path, "/settings/"),
			Style: core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Gap:        12,
				MinHeight:  core.Pt(52),
				Padding:    core.Symmetric(12, 16),
			},
			StyleFunc: func() core.Style {
				return core.Style{Hover: &core.Style{Background: colors.Hover()}}
			},
			OnPress: func(core.PressEvent) {
				if props.OnOpenPath != nil {
					props.OnOpenPath(t.path)
				}
			},
			Children: rowChildren,
		})
	}

	if props.OnSwitchWorkspace != nil {
		rows = append(rows, hairlineDivider(cx), core.View{
			Role:   core.RoleButton,
			TestID: "settings-switch-workspace",
			Style: core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Gap:        12,
				MinHeight:  core.Pt(52),
				Padding:    core.Symmetric(12, 16),
			},
			StyleFunc: func() core.Style {
				return core.Style{Hover: &core.Style{Background: colors.Hover()}}
			},
			OnPress: func(core.PressEvent) { props.OnSwitchWorkspace() },
			Children: []core.Node{
				core.View{
					Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0)}),
					Children: []core.Node{
						core.Text{
							Content:   locales.SwitchWorkspace(cx),
							Style:     core.Style{FontSize: sizes.Body, FontWeight: ui.Medium},
							StyleFunc: ui.Colored(colors.Text),
						},
					},
				},
				ui.Icon(lucide.ChevronRight, 16, colors.Muted),
			},
		})
	}

	return ui.ScrollView{
		Style: ui.FillRest,
		Children: []core.Node{
			core.View{
				TestID: "settings-index-page",
				Style: core.Style{
					Width:   core.Pct(100),
					Padding: core.Edges{Left: 16, Right: 16, Top: 12, Bottom: 24},
					Gap:     16,
				},
				Children: []core.Node{
					core.Text{
						Content:            locales.NavSettings(cx),
						Role:               core.RoleHeader,
						AccessibilityLevel: func() int { return 1 },
						Style:              core.Style{FontSize: sizes.TitleLg, FontWeight: sizes.WeightTitle},
						StyleFunc:          ui.Colored(colors.Text),
					},
					insetCard(cx, sizes, rows...),
				},
			},
		},
	}
}

func encodeModelKey(provider, modelID string) string {
	if modelID == "" {
		return ""
	}
	return provider + "\x00" + modelID
}

func decodeModelKey(raw string) (provider, modelID string) {
	if raw == "" {
		return "", ""
	}
	p, m, ok := strings.Cut(raw, "\x00")
	if !ok {
		return "", raw
	}
	return p, m
}

func findCatalogModel(provider, modelID string, models []apitypes.Model) (*apitypes.Model, bool) {
	if modelID == "" {
		return nil, false
	}
	for i := range models {
		if models[i].Provider == provider && models[i].Id == modelID {
			return &models[i], true
		}
	}
	return nil, false
}

func thinkingLabel(level apitypes.ThinkingLevel) string {
	switch level {
	case apitypes.ThinkingLevelEmpty:
		return "Default"
	case apitypes.ThinkingLevelOff:
		return "Off"
	case apitypes.ThinkingLevelMinimal:
		return "Minimal"
	case apitypes.ThinkingLevelLow:
		return "Low"
	case apitypes.ThinkingLevelMedium:
		return "Medium"
	case apitypes.ThinkingLevelHigh:
		return "High"
	case apitypes.ThinkingLevelXhigh, apitypes.ThinkingLevelMax:
		return "Max"
	default:
		return string(level)
	}
}

func formatTokens(n int) string {
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		return s + " tokens"
	}
	var out strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		out.WriteString(s[:rem])
		if len(s) > rem {
			out.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			out.WriteByte(',')
		}
		out.WriteString(s[i : i+3])
	}
	out.WriteString(" tokens")
	return out.String()
}

func workdirSummary(wd apitypes.Workdir) string {
	runner := cmp.Or(strings.TrimSpace(wd.RunnerId), "Local")
	if runner == "local" {
		runner = "Local"
	}
	path := cmp.Or(strings.TrimSpace(wd.Path), "Bot workspace")
	return runner + " · " + path
}

// GeneralPage renders desktop /settings & /settings/general and mobile /settings/general
// with 1:1 parity to apps/web/src/routes/general-settings.tsx.
func GeneralPage(cx *core.Scope, props Props) core.Node {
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

	ctxEditing := core.NewSignal(cx, false)
	ctxDraft := core.NewSignal(cx, "")
	ctxSaving := core.NewSignal(cx, false)
	ctxErr := core.NewSignal(cx, "")

	wdEditing := core.NewSignal(cx, false)
	wdRunner := core.NewSignal(cx, "")
	wdPath := core.NewSignal(cx, "")
	wdSaving := core.NewSignal(cx, false)
	wdErr := core.NewSignal(cx, "")

	modelErr := core.NewSignal(cx, "")

	sectionBlock := func(title, caption string, body core.Node) core.Node {
		header := []core.Node{
			core.Text{
				Content:   title,
				Role:      core.RoleHeader,
				Style:     core.Style{FontSize: sizes.Title, FontWeight: sizes.WeightTitle},
				StyleFunc: ui.Colored(colors.Text),
			},
		}
		if caption != "" {
			header = append(header, core.Text{
				Content:   caption,
				Style:     core.Style{FontSize: sizes.Detail},
				StyleFunc: ui.Colored(colors.Muted),
			})
		}
		return core.View{
			Style: core.Style{Gap: 12},
			Children: []core.Node{
				core.View{Style: core.Style{Gap: 4}, Children: header},
				body,
			},
		}
	}

	appearanceSegment := func(label, testID string, icon func() *core.SVG, active func() bool, onPress func()) core.Node {
		return core.View{
			Role:   core.RoleButton,
			TestID: testID,
			Style: core.Style{
				FlexGrow:       1,
				FlexBasis:      core.Pt(0),
				MinHeight:      core.Pt(40),
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				Gap:            8,
				Padding:        core.Symmetric(8, 12),
				CornerRadius:   sizes.RadiusRow,
			},
			StyleFunc: func() core.Style {
				if active() {
					return core.Style{
						Background:  colors.Background(),
						BorderWidth: 2,
						BorderColor: colors.Text(),
					}
				}
				return core.Style{
					Background:  colors.Surface(),
					BorderWidth: 1,
					BorderColor: colors.Border(),
					Hover:       &core.Style{Background: colors.Hover()},
				}
			},
			OnPress: func(core.PressEvent) { onPress() },
			Children: []core.Node{
				ui.Icon(icon, 16, func() core.Color {
					if active() {
						return colors.Text()
					}
					return colors.Muted()
				}),
				core.Text{
					Content: label,
					Style:   core.Style{FontSize: sizes.Detail},
					StyleFunc: func() core.Style {
						if active() {
							return core.Style{Color: colors.Text(), FontWeight: ui.Semibold}
						}
						return core.Style{Color: colors.Muted(), FontWeight: ui.Medium}
					},
				},
			},
		}
	}

	settingRow := func(label, hint string, control core.Node) core.Node {
		textChildren := []core.Node{
			core.Text{
				Content:   label,
				Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium},
				StyleFunc: ui.Colored(colors.Text),
			},
		}
		if hint != "" {
			textChildren = append(textChildren, core.Text{
				Content:   hint,
				Style:     core.Style{FontSize: sizes.Caption},
				StyleFunc: ui.Colored(colors.Muted),
			})
		}
		return core.View{
			Style: core.Style{
				Direction:      core.Row,
				Wrap:           core.Wrap,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifySpaceBetween,
				Gap:            12,
				Padding:        core.Symmetric(12, 16),
			},
			Children: []core.Node{
				core.View{
					Style:    ui.FillRest.Merge(core.Style{MinWidth: core.Pt(160), Gap: 2}),
					Children: textChildren,
				},
				control,
			},
		}
	}

	tabBar := core.Show{
		When: func() bool { return !isMobile() },
		Then: func(cx *core.Scope) core.Node {
			tabs := make([]core.Node, 0, len(globalSettingsTabs))
			for _, tab := range globalSettingsTabs {
				t := tab
				isCurrent := t.path == "/settings/general"
				tabChildren := []core.Node{
					core.Text{
						Content: t.label(cx),
						Style:   core.Style{FontSize: sizes.Detail},
						StyleFunc: func() core.Style {
							if isCurrent {
								return core.Style{Color: colors.Text(), FontWeight: ui.Semibold}
							}
							return core.Style{Color: colors.Muted(), FontWeight: ui.Medium}
						},
					},
				}
				if t.path == "/settings/providers" {
					tabChildren = append(tabChildren, core.Show{
						When: func() bool { return providerErrors() > 0 },
						Then: providerErrorDot,
					})
				}
				tabs = append(tabs, core.View{
					Role:   core.RoleButton,
					TestID: t.testID,
					Style: core.Style{
						Direction:  core.Row,
						AlignItems: core.AlignCenter,
						Gap:        8,
						MinHeight:  core.Pt(36),
						Padding:    core.Symmetric(6, 8),
					},
					StyleFunc: func() core.Style {
						if isCurrent {
							return core.Style{
								Borders:     core.Edges{Bottom: 2},
								BorderColor: colors.Accent(),
							}
						}
						return core.Style{
							Borders:     core.Edges{Bottom: 2},
							BorderColor: 0,
							Hover:       &core.Style{Background: colors.Hover()},
						}
					},
					OnPress: func(core.PressEvent) {
						if !isCurrent && props.OnOpenPath != nil {
							props.OnOpenPath(t.path)
						}
					},
					Children: tabChildren,
				})
			}
			return core.View{
				TestID: "settings-tab-bar",
				Style: core.Style{
					Direction:  core.Row,
					AlignItems: core.AlignCenter,
					Gap:        4,
					Borders:    core.Edges{Bottom: 1},
				},
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: colors.Border()}
				},
				Children: tabs,
			}
		},
	}

	appearanceSection := sectionBlock(
		locales.SettingsAppearanceTitle(cx),
		"",
		insetCard(cx, sizes,
			core.View{
				Style: core.Style{
					Direction: core.Row,
					Gap:       8,
					Padding:   core.All(16),
				},
				Children: []core.Node{
					appearanceSegment(
						locales.NavSystemTheme(cx),
						"settings-theme-system",
						lucide.Monitor,
						func() bool { return props.Appearance() == core.AppearanceSystem },
						func() { props.OnSetAppearance(core.AppearanceSystem) },
					),
					appearanceSegment(
						locales.NavLightTheme(cx),
						"settings-theme-light",
						lucide.Sun,
						func() bool { return props.Appearance() == core.AppearanceLight },
						func() { props.OnSetAppearance(core.AppearanceLight) },
					),
					appearanceSegment(
						locales.NavDarkTheme(cx),
						"settings-theme-dark",
						lucide.Moon,
						func() bool { return props.Appearance() == core.AppearanceDark },
						func() { props.OnSetAppearance(core.AppearanceDark) },
					),
				},
			},
			core.Show{
				When: func() bool { return !isMobile() },
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						Children: []core.Node{
							hairlineDivider(cx),
							settingRow(
								locales.SettingsWideWidthTitle(cx),
								locales.SettingsWideWidthHint(cx),
								ui.Switch{
									Checked: func() bool { return props.ChatWidth() == "wide" },
									OnChange: func(wide bool) {
										if wide {
											props.OnSetWidth("wide")
										} else {
											props.OnSetWidth("centered")
										}
									},
									Label:  locales.SettingsWideWidthTitle(cx),
									TestID: "settings-wide-width-switch",
								},
							),
						},
					}
				},
			},
		),
	)

	var workspaceSection core.Node
	if props.OnSwitchWorkspace != nil {
		title := func() string {
			if props.WorkspaceTitle != nil {
				if v := props.WorkspaceTitle(); v != "" {
					return v
				}
			}
			return locales.LocalWorkspace(cx)
		}
		subtitle := func() string {
			if props.WorkspaceSubtitle != nil {
				return props.WorkspaceSubtitle()
			}
			return ""
		}
		workspaceSection = sectionBlock(
			locales.SettingsWorkspaceTitle(cx),
			"",
			insetCard(cx, sizes,
				core.View{
					Style: core.Style{
						Direction:      core.Row,
						Wrap:           core.Wrap,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifySpaceBetween,
						Gap:            12,
						Padding:        core.Symmetric(12, 16),
					},
					Children: []core.Node{
						core.View{
							Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(160), Gap: 2}),
							Children: []core.Node{
								core.Text{
									ContentFunc: title,
									Style:       core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium},
									StyleFunc:   ui.Colored(colors.Text),
								},
								core.Show{
									When: func() bool { return subtitle() != "" },
									Then: func(_ *core.Scope) core.Node {
										return core.Text{
											ContentFunc: subtitle,
											Style:       core.Style{FontSize: sizes.Caption},
											StyleFunc:   ui.Colored(colors.Muted),
										}
									},
								},
							},
						},
						ui.Button{
							Text:    locales.SwitchWorkspace(cx),
							Variant: ui.ButtonSecondary,
							TestID:  "settings-switch-workspace",
							OnPress: props.OnSwitchWorkspace,
						},
					},
				},
			),
		)
	}

	var desktopSection core.Node
	if props.Desktop != nil {
		d := props.Desktop
		desktopSection = core.Dynamic(func(cx *core.Scope) core.Node {
			rows := []core.Node{
				settingsRow(
					cx,
					sizes,
					"Launch at login",
					"Start Dex automatically when you sign in to macOS.",
					ui.Switch{
						Checked: d.LaunchAtLogin,
						OnChange: func(on bool) {
							if d.OnSetLaunchAtLogin != nil {
								d.OnSetLaunchAtLogin(on)
							}
						},
						Label:  "Launch at login",
						TestID: "settings-launch-at-login",
					},
				),
			}
			if d.HotKeys != nil {
				for _, hk := range d.HotKeys() {
					label := "Quick Ask"
					hint := "Open Quick Ask from any app."
					if hk.Action == "show" {
						label = "Show Dex"
						hint = "Bring the main window to the front."
					}
					controls := make([]core.Node, 0, 2)
					switch hk.State {
					case "taken":
						hint = "In use by another app."
						controls = append(controls, settingsBadge(cx, sizes, "In use", "warn"))
					case "unsupported":
						hint = "Unavailable on this system."
						controls = append(controls, settingsBadge(cx, sizes, "Unavailable", "neutral"))
					}
					controls = append(controls, settingsShortcutBadge(cx, sizes, hk.Shortcut))
					rows = append(rows, hairlineDivider(cx), settingsRow(
						cx,
						sizes,
						label,
						hint,
						core.View{
							Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
							Children: controls,
						},
					))
				}
			}
			return settingsSectionBlock(
				cx,
				sizes,
				"Desktop",
				"Settings for the Dex app on this Mac.",
				insetCard(cx, sizes, rows...),
			)
		})
	}

	botDefaultsSection := core.Dynamic(func(cx *core.Scope) core.Node {
		if props.Loading != nil && props.Loading() && (props.DefaultBot == nil || props.DefaultBot() == nil) {
			return core.View{
				Style:    core.Style{Padding: core.All(16), AlignItems: core.AlignCenter},
				Children: []core.Node{ui.Spinner{}},
			}
		}
		if props.LoadError != nil && props.LoadError() != "" && (props.DefaultBot == nil || props.DefaultBot() == nil) {
			return insetCard(cx, sizes, core.View{
				Style: core.Style{Padding: core.All(16), Gap: 8},
				Children: []core.Node{
					core.Text{
						Content:   "Could not load settings: " + props.LoadError(),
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

		var settingsData *apitypes.Settings
		if props.Settings != nil {
			settingsData = props.Settings()
		}
		var modelsList []apitypes.Model
		if props.Models != nil {
			modelsList = props.Models()
		}
		var defBot *apitypes.Bot
		if props.DefaultBot != nil {
			defBot = props.DefaultBot()
		}

		modelOpts := make([]ui.Option[string], 0, len(modelsList))
		for _, m := range modelsList {
			modelOpts = append(modelOpts, ui.Option[string]{
				Value: encodeModelKey(m.Provider, m.Id),
				Label: cmp.Or(m.Name, m.Id),
				Group: m.Provider,
			})
		}

		var primaryProv, primaryID, fallbackProv, fallbackID string
		var curThinking apitypes.ThinkingLevel
		var curWorkdir apitypes.Workdir
		if defBot != nil {
			primaryProv, primaryID = defBot.Provider, defBot.ModelId
			fallbackProv, fallbackID = defBot.FallbackProvider, defBot.FallbackModelId
			curThinking = defBot.ThinkingLevel
			curWorkdir = defBot.Workdir
		}
		primaryModel, primaryOK := findCatalogModel(primaryProv, primaryID, modelsList)
		fallbackModel, fallbackOK := findCatalogModel(fallbackProv, fallbackID, modelsList)

		var primaryProvider *apitypes.Provider
		if settingsData != nil {
			for i := range settingsData.Providers {
				if settingsData.Providers[i].Id == primaryProv {
					primaryProvider = &settingsData.Providers[i]
					break
				}
			}
		}

		primaryDetail := ""
		if primaryID != "" {
			primaryDetail = primaryProv + "/" + primaryID
			if primaryModel != nil && primaryModel.Reasoning {
				primaryDetail += " · " + thinkingLabel(curThinking)
			}
			if !primaryOK {
				primaryDetail += " · Unavailable"
			}
		}

		fallbackDetail := ""
		if fallbackID != "" {
			fallbackDetail = fallbackProv + "/" + fallbackID
			if !fallbackOK {
				fallbackDetail += " · Unavailable"
			}
		}

		primaryControls := []core.Node{
			ui.Select[string]{
				Options:           modelOpts,
				Value:             func() string { return encodeModelKey(primaryProv, primaryID) },
				Placeholder:       "Choose model",
				Searchable:        true,
				SearchPlaceholder: "Filter models…",
				Empty:             "No matching models",
				Label:             "Primary model",
				TestID:            "settings-primary-model",
				Style:             core.Style{Width: core.Pt(220)},
				OnClear: func() {
					if props.OnSavePrimaryModel == nil {
						return
					}
					if err := props.OnSavePrimaryModel("", "", apitypes.ThinkingLevelEmpty); err != nil {
						modelErr.Set(err.Error())
					} else {
						modelErr.Set("")
					}
				},
				OnChange: func(val string) {
					if props.OnSavePrimaryModel == nil {
						return
					}
					p, id := decodeModelKey(val)
					nextThink := curThinking
					if m, ok := findCatalogModel(p, id, modelsList); ok && !m.Reasoning {
						nextThink = apitypes.ThinkingLevelEmpty
					}
					if err := props.OnSavePrimaryModel(p, id, nextThink); err != nil {
						modelErr.Set(err.Error())
					} else {
						modelErr.Set("")
					}
				},
			},
		}

		if primaryModel != nil && primaryModel.Reasoning {
			levels := []apitypes.ThinkingLevel{apitypes.ThinkingLevelEmpty}
			if len(primaryModel.ThinkingLevels) > 0 {
				for _, lv := range primaryModel.ThinkingLevels {
					if !slices.Contains(levels, lv) {
						levels = append(levels, lv)
					}
				}
			} else {
				levels = append(levels, apitypes.ThinkingLevelOff, apitypes.ThinkingLevelLow, apitypes.ThinkingLevelMedium, apitypes.ThinkingLevelHigh)
			}
			tOpts := make([]ui.Option[apitypes.ThinkingLevel], 0, len(levels))
			for _, lv := range levels {
				tOpts = append(tOpts, ui.Option[apitypes.ThinkingLevel]{Value: lv, Label: thinkingLabel(lv)})
			}
			primaryControls = append(primaryControls, ui.Select[apitypes.ThinkingLevel]{
				Options: tOpts,
				Value:   func() apitypes.ThinkingLevel { return curThinking },
				Label:   "Thinking level",
				TestID:  "settings-thinking-level",
				Style:   core.Style{Width: core.Pt(128)},
				OnChange: func(lv apitypes.ThinkingLevel) {
					if props.OnSavePrimaryModel == nil {
						return
					}
					if err := props.OnSavePrimaryModel(primaryProv, primaryID, lv); err != nil {
						modelErr.Set(err.Error())
					} else {
						modelErr.Set("")
					}
				},
			})
		}

		var cardRows []core.Node
		cardRows = append(cardRows, settingRow(
			"Primary model",
			primaryDetail,
			core.View{
				Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, Gap: 8},
				Children: primaryControls,
			},
		))

		if !primaryOK && primaryID != "" {
			warnMsg := "The provider of this model is removed. "
			if primaryProvider != nil {
				warnMsg = fmt.Sprintf("%s does not list this model now. ", primaryProvider.Name)
			}
			if fallbackOK && fallbackModel != nil {
				warnMsg += fmt.Sprintf("Messages use the fallback model (%s) until you choose an available primary model.", cmp.Or(fallbackModel.Name, fallbackModel.Id))
			} else {
				warnMsg += "New messages stay off until you choose an available model. Stop still works."
			}
			cardRows = append(cardRows, hairlineDivider(cx), core.View{
				Style: core.Style{Padding: core.Symmetric(12, 16)},
				Children: []core.Node{
					core.Text{
						Content:   warnMsg,
						Style:     core.Style{FontSize: sizes.Caption},
						StyleFunc: ui.Colored(colors.Warn),
					},
				},
			})
		}

		noProviders := settingsData != nil && len(settingsData.Providers) == 0 && len(modelsList) == 0
		if noProviders {
			cardRows = append(cardRows, hairlineDivider(cx), core.View{
				Style: core.Style{
					Direction:  core.Row,
					Wrap:       core.Wrap,
					AlignItems: core.AlignCenter,
					Gap:        6,
					Padding:    core.Symmetric(12, 16),
				},
				Children: []core.Node{
					core.Text{
						Content:   "Add a provider first.",
						Style:     core.Style{FontSize: sizes.Caption},
						StyleFunc: ui.Colored(colors.Muted),
					},
					ui.Button{
						Text:    "Go to Providers",
						Variant: ui.ButtonGhost,
						Size:    ui.SizeSmall,
						TestID:  "settings-go-to-providers",
						OnPress: func() {
							if props.OnOpenPath != nil {
								props.OnOpenPath("/settings/providers")
							}
						},
					},
				},
			})
		}

		var fallbackControl core.Node
		if primaryID != "" {
			fallbackControl = ui.Select[string]{
				Options:           modelOpts,
				Value:             func() string { return encodeModelKey(fallbackProv, fallbackID) },
				Placeholder:       "Choose fallback",
				Searchable:        true,
				SearchPlaceholder: "Filter models…",
				Empty:             "No matching models",
				Label:             "Fallback model",
				TestID:            "settings-fallback-model",
				Style:             core.Style{Width: core.Pt(220)},
				OnClear: func() {
					if props.OnSaveFallbackModel == nil {
						return
					}
					if err := props.OnSaveFallbackModel("", ""); err != nil {
						modelErr.Set(err.Error())
					} else {
						modelErr.Set("")
					}
				},
				OnChange: func(val string) {
					if props.OnSaveFallbackModel == nil {
						return
					}
					p, id := decodeModelKey(val)
					if err := props.OnSaveFallbackModel(p, id); err != nil {
						modelErr.Set(err.Error())
					} else {
						modelErr.Set("")
					}
				},
			}
		} else {
			fallbackControl = core.Text{
				Content:   "Choose a primary model first",
				Style:     core.Style{FontSize: sizes.Detail},
				StyleFunc: ui.Colored(colors.Muted),
			}
		}

		cardRows = append(cardRows, hairlineDivider(cx), settingRow("Fallback model", fallbackDetail, fallbackControl))

		// API context window row
		var globalLimit *int
		if settingsData != nil {
			globalLimit = settingsData.ContextWindow
		}
		ctxHint := "Model default · Unless overridden by a Bot."
		if globalLimit != nil {
			ctxHint = "Global limit · " + formatTokens(*globalLimit) + " · Unless overridden by a Bot."
		}
		if primaryProvider != nil && primaryProvider.Api == "oar" {
			ctxHint += " The primary CLI manages its own context."
		}

		saveContext := func(next *int64) {
			if props.OnSaveContextWindow == nil || ctxSaving.GetUntracked() {
				return
			}
			ctxSaving.Set(true)
			ctxErr.Set("")
			if err := props.OnSaveContextWindow(next); err != nil {
				ctxErr.Set(err.Error())
				ctxSaving.Set(false)
				return
			}
			ctxSaving.Set(false)
			ctxEditing.Set(false)
		}

		cardRows = append(cardRows, hairlineDivider(cx), core.View{
			Style: core.Style{Padding: core.Symmetric(12, 16), Gap: 8},
			Children: []core.Node{
				core.View{
					Style: core.Style{
						Direction:      core.Row,
						Wrap:           core.Wrap,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifySpaceBetween,
						Gap:            12,
					},
					Children: []core.Node{
						core.View{
							Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(160), Gap: 2}),
							Children: []core.Node{
								core.Text{
									Content:   "API context window",
									Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium},
									StyleFunc: ui.Colored(colors.Text),
								},
								core.Text{
									Content:   ctxHint,
									Style:     core.Style{FontSize: sizes.Caption},
									StyleFunc: ui.Colored(colors.Muted),
								},
							},
						},
						core.Show{
							When: func() bool { return !ctxEditing.Get() },
							Then: func(_ *core.Scope) core.Node {
								return ui.Button{
									Text:    "Edit context",
									Variant: ui.ButtonSecondary,
									TestID:  "settings-edit-context",
									OnPress: func() {
										ctxErr.Set("")
										if globalLimit != nil {
											ctxDraft.Set(strconv.Itoa(*globalLimit))
										} else {
											ctxDraft.Set("")
										}
										ctxEditing.Set(true)
									},
								}
							},
						},
					},
				},
				core.Show{
					When: ctxEditing.Get,
					Then: func(_ *core.Scope) core.Node {
						return core.View{
							Style: core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, Gap: 8},
							Children: []core.Node{
								ui.Input{
									Value:       ctxDraft.Get,
									OnChange:    ctxDraft.Set,
									Placeholder: "e.g. 128000",
									Label:       "API model context window",
									TestID:      "settings-context-input",
									Style:       core.Style{Width: core.Pt(144)},
								},
								core.Text{
									Content:   "tokens",
									Style:     core.Style{FontSize: sizes.Caption},
									StyleFunc: ui.Colored(colors.Muted),
								},
								ui.Button{
									TextFunc: func() string {
										if ctxSaving.Get() {
											return "Saving…"
										}
										return "Save"
									},
									Variant:  ui.ButtonPrimary,
									Disabled: ctxSaving.Get,
									TestID:   "settings-context-save",
									OnPress: func() {
										n, err := strconv.ParseInt(strings.TrimSpace(ctxDraft.GetUntracked()), 10, 64)
										if err != nil || n <= 0 {
											ctxErr.Set("Enter a positive integer token limit.")
											return
										}
										saveContext(&n)
									},
								},
								ui.Button{
									Text:     "Cancel",
									Variant:  ui.ButtonSecondary,
									Disabled: ctxSaving.Get,
									OnPress:  func() { ctxEditing.Set(false) },
								},
								core.Show{
									When: func() bool { return globalLimit != nil },
									Then: func(_ *core.Scope) core.Node {
										return ui.Button{
											Text:     "Use model default",
											Variant:  ui.ButtonGhost,
											Disabled: ctxSaving.Get,
											TestID:   "settings-context-reset",
											OnPress:  func() { saveContext(nil) },
										}
									},
								},
							},
						}
					},
				},
				core.Show{
					When: func() bool { return ctxErr.Get() != "" },
					Then: func(_ *core.Scope) core.Node {
						return core.Text{
							ContentFunc: ctxErr.Get,
							Style:       core.Style{FontSize: sizes.Caption},
							StyleFunc:   ui.Colored(colors.Danger),
						}
					},
				},
			},
		})

		// Working directory row
		cardRows = append(cardRows, hairlineDivider(cx), core.View{
			Style: core.Style{Padding: core.Symmetric(12, 16), Gap: 8},
			Children: []core.Node{
				core.View{
					Style: core.Style{
						Direction:      core.Row,
						Wrap:           core.Wrap,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifySpaceBetween,
						Gap:            12,
					},
					Children: []core.Node{
						core.View{
							Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(160), Gap: 2}),
							Children: []core.Node{
								core.Text{
									Content:   "Working directory",
									Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium},
									StyleFunc: ui.Colored(colors.Text),
								},
								core.Text{
									Content:   workdirSummary(curWorkdir),
									Style:     core.Style{FontSize: sizes.Caption},
									StyleFunc: ui.Colored(colors.Muted),
								},
							},
						},
						core.Show{
							When: func() bool { return !wdEditing.Get() },
							Then: func(_ *core.Scope) core.Node {
								return ui.Button{
									Text:    "Change workdir",
									Variant: ui.ButtonSecondary,
									TestID:  "settings-edit-workdir",
									OnPress: func() {
										wdErr.Set("")
										wdRunner.Set(curWorkdir.RunnerId)
										wdPath.Set(curWorkdir.Path)
										wdEditing.Set(true)
									},
								}
							},
						},
					},
				},
				core.Show{
					When: wdEditing.Get,
					Then: func(_ *core.Scope) core.Node {
						return core.View{
							Style: core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, Gap: 8},
							Children: []core.Node{
								ui.Input{
									Value:       wdPath.Get,
									OnChange:    wdPath.Set,
									Placeholder: "Absolute directory path (empty = Bot workspace)",
									Label:       "Working directory path",
									TestID:      "settings-workdir-input",
									Style:       core.Style{Width: core.Pt(280)},
								},
								ui.Button{
									TextFunc: func() string {
										if wdSaving.Get() {
											return "Saving…"
										}
										return "Apply"
									},
									Variant:  ui.ButtonPrimary,
									Disabled: wdSaving.Get,
									TestID:   "settings-workdir-save",
									OnPress: func() {
										if props.OnSaveWorkdir == nil || wdSaving.GetUntracked() {
											return
										}
										wdSaving.Set(true)
										wdErr.Set("")
										err := props.OnSaveWorkdir(apitypes.Workdir{
											RunnerId: strings.TrimSpace(wdRunner.GetUntracked()),
											Path:     strings.TrimSpace(wdPath.GetUntracked()),
										})
										wdSaving.Set(false)
										if err != nil {
											wdErr.Set(err.Error())
											return
										}
										wdEditing.Set(false)
									},
								},
								ui.Button{
									Text:     "Cancel",
									Variant:  ui.ButtonSecondary,
									Disabled: wdSaving.Get,
									OnPress:  func() { wdEditing.Set(false) },
								},
							},
						}
					},
				},
				core.Show{
					When: func() bool { return wdErr.Get() != "" },
					Then: func(_ *core.Scope) core.Node {
						return core.Text{
							ContentFunc: wdErr.Get,
							Style:       core.Style{FontSize: sizes.Caption},
							StyleFunc:   ui.Colored(colors.Danger),
						}
					},
				},
			},
		})

		if modelErr.Get() != "" {
			cardRows = append(cardRows, hairlineDivider(cx), core.View{
				Style: core.Style{Padding: core.Symmetric(12, 16)},
				Children: []core.Node{
					core.Text{
						ContentFunc: modelErr.Get,
						Style:       core.Style{FontSize: sizes.Caption},
						StyleFunc:   ui.Colored(colors.Danger),
					},
				},
			})
		}

		return sectionBlock(
			locales.SettingsBotDefaultsTitle(cx),
			locales.SettingsBotDefaultsCaption(cx),
			insetCard(cx, sizes, cardRows...),
		)
	})

	children := []core.Node{
		core.Show{
			When: func() bool { return !isMobile() },
			Then: func(cx *core.Scope) core.Node {
				return core.Text{
					Content:            locales.SettingsGeneral(cx),
					Role:               core.RoleHeader,
					AccessibilityLevel: func() int { return 1 },
					Style:              core.Style{FontSize: sizes.TitleLg, FontWeight: sizes.WeightTitle},
					StyleFunc:          ui.Colored(colors.Text),
				}
			},
		},
		tabBar,
		appearanceSection,
	}
	if workspaceSection != nil {
		children = append(children, workspaceSection)
	}
	if desktopSection != nil {
		children = append(children, desktopSection)
	}
	children = append(children, botDefaultsSection)

	return ui.ScrollView{
		Style: ui.FillRest,
		Children: []core.Node{
			core.View{
				TestID: "settings-general-page",
				Style: core.Style{
					Width:     core.Pct(100),
					MaxWidth:  core.Pt(816),
					AlignSelf: core.AlignCenter,
					Padding:   core.All(24),
					Gap:       24,
				},
				Children: children,
			},
		},
	}
}
