package main

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/vaayne/dex/apps/native/locales"
	"github.com/vaayne/dex/internal/apitypes"
)

type botsPageProps struct {
	Bots           func() []apitypes.Bot
	Attention      func() *apitypes.BoardAttention
	QuotaSummary   func() string
	QuotaAlert     func() bool
	HasQuota       func() bool
	UploadTick     func() int
	Client         *workspaceClient
	AppCtx         context.Context
	OnUploadLoaded func()
	OnSelectBot    func(botID string)
	OnOpenSearch   func()
	OnOpenCreate   func()
	OnOpenQuota    func()
}

func botActivitySummary(bot apitypes.Bot) string {
	if bot.Activity == nil {
		return ""
	}
	if n := bot.Activity.ActiveSessions; n > 0 {
		if n == 1 {
			return "1 active session"
		}
		return fmt.Sprintf("%d active sessions", n)
	}
	if n := bot.Activity.RunningChannels; n > 0 {
		if n == 1 {
			return "1 running channel"
		}
		return fmt.Sprintf("%d running channels", n)
	}
	return ""
}

func botsPage(cx *core.Scope, props botsPageProps) core.Node {
	colors := ui.ColorsOf(cx)
	sizes := shellSizes(cx)
	query := core.NewSignal(cx, "")

	paletteColor := func(key string, fallback func() core.Color) core.Color {
		if c, ok := cx.Palette().Colors[key]; ok {
			return c
		}
		return fallback()
	}

	return ui.ScrollView{
		Style: ui.FillRest,
		Children: []core.Node{
			core.View{
				TestID: "mobile-bots-page",
				Style: core.Style{
					Width:   core.Pct(100),
					Padding: core.Edges{Left: 16, Right: 16, Top: 12, Bottom: 24},
					Gap:     12,
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{
							Direction:      core.Row,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifySpaceBetween,
							Gap:            8,
						},
						Children: []core.Node{
							core.Text{
								Content:            locales.NavBots(cx),
								Role:               core.RoleHeader,
								AccessibilityLevel: func() int { return 1 },
								Style:              core.Style{FontSize: sizes.TitleLg, FontWeight: sizes.WeightTitle},
								StyleFunc:          ui.Colored(colors.Text),
							},
							core.View{
								Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4},
								Children: []core.Node{
									ui.IconButton{
										Icon:     lucide.Search,
										Label:    locales.NavSearch(cx),
										Size:     44,
										IconSize: 20,
										TestID:   "bots-search-button",
										OnPress:  props.OnOpenSearch,
									},
									ui.IconButton{
										Icon:     lucide.Plus,
										Label:    locales.NavNewBot(cx),
										Size:     44,
										IconSize: 20,
										TestID:   "bots-new-button",
										OnPress:  props.OnOpenCreate,
									},
								},
							},
						},
					},
					core.View{
						Style: core.Style{
							Direction:    core.Row,
							AlignItems:   core.AlignCenter,
							Gap:          8,
							MinHeight:    core.Pt(44),
							Padding:      core.Symmetric(0, 12),
							CornerRadius: sizes.RadiusField,
							BorderWidth:  1,
						},
						StyleFunc: func() core.Style {
							return core.Style{
								Background:  colors.Surface(),
								BorderColor: colors.Border(),
							}
						},
						Children: []core.Node{
							ui.Icon(lucide.ListFilter, 16, colors.Muted),
							core.View{
								Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0)}),
								Children: []core.Node{
									base.Input{
										Value:       query.Get,
										OnChange:    query.Set,
										Placeholder: "Filter by name or model",
										Label:       "Search bots",
										TestID:      "bots-filter-input",
										Style: core.Style{
											FontSize: sizes.Detail,
											Height:   core.Pt(36),
											Padding:  core.All(core.Zero),
										},
										StyleFunc: func() core.Style {
											return core.Style{
												Color:            colors.Text(),
												PlaceholderColor: colors.Faint(),
												SelectionColor:   cx.Palette().Selection,
												CaretColor:       colors.Accent(),
											}
										},
									},
								},
							},
						},
					},
					core.Show{
						When: func() bool { return props.HasQuota != nil && props.HasQuota() },
						Then: func(cx *core.Scope) core.Node {
							return core.View{
								Role:   core.RoleButton,
								TestID: "bots-quota-card",
								Style: core.Style{
									Direction:      core.Row,
									AlignItems:     core.AlignCenter,
									JustifyContent: core.JustifySpaceBetween,
									MinHeight:      core.Pt(44),
									Padding:        core.Symmetric(8, 12),
									CornerRadius:   sizes.RadiusRow,
									BorderWidth:    1,
									Gap:            8,
								},
								StyleFunc: func() core.Style {
									return core.Style{
										Background:  colors.Surface(),
										BorderColor: colors.Border(),
										Hover:       &core.Style{Background: colors.Hover()},
									}
								},
								OnPress: func(core.PressEvent) {
									if props.OnOpenQuota != nil {
										props.OnOpenQuota()
									}
								},
								Children: []core.Node{
									core.View{
										Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
										Children: []core.Node{
											ui.Icon(lucide.Gauge, 16, colors.Muted),
											core.Text{
												Content:   locales.NavQuota(cx),
												Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium},
												StyleFunc: ui.Colored(colors.Text),
											},
										},
									},
									core.View{
										Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
										Children: []core.Node{
											core.Text{
												ContentFunc: props.QuotaSummary,
												Style:       core.Style{FontSize: sizes.Caption, FontWeight: ui.Medium, FontVariant: core.FontTabularNums},
												StyleFunc: ui.Colored(func() core.Color {
													if props.QuotaAlert != nil && props.QuotaAlert() {
														return colors.Warn()
													}
													return colors.Muted()
												}),
											},
											ui.Icon(lucide.ChevronRight, 16, colors.Muted),
										},
									},
								},
							}
						},
					},
					core.Dynamic(func(cx *core.Scope) core.Node {
						needle := strings.ToLower(strings.TrimSpace(query.Get()))
						att := props.Attention()
						nowMs := time.Now().UnixMilli()
						list := props.Bots()

						var visible []apitypes.Bot
						for _, b := range list {
							if needle == "" ||
								strings.Contains(strings.ToLower(b.Name), needle) ||
								strings.Contains(strings.ToLower(b.ModelId), needle) ||
								strings.Contains(strings.ToLower(b.Provider), needle) {
								visible = append(visible, b)
							}
						}

						if len(visible) == 0 {
							emptyTitle := "No bots yet"
							emptyHint := ""
							if needle != "" {
								emptyTitle = "No matching bots"
								emptyHint = "Try a different Bot name or model."
							}
							nodes := []core.Node{
								core.Text{
									Content:   emptyTitle,
									Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium},
									StyleFunc: ui.Colored(colors.Muted),
								},
							}
							if emptyHint != "" {
								nodes = append(nodes, core.Text{
									Content:   emptyHint,
									Style:     core.Style{FontSize: sizes.Caption},
									StyleFunc: ui.Colored(colors.Muted),
								})
							}
							return core.View{
								Style:    core.Style{Padding: core.Symmetric(16, 4), Gap: 4},
								Children: nodes,
							}
						}

						rows := make([]core.Node, 0, len(visible))
						for _, bot := range visible {
							b := bot
							id := botIDValue(b)
							name := cmp.Or(b.Name, id)
							status := botStatus(id, att, nowMs)
							unread := botUnreadCount(id, att)

							var detailParts []string
							if needle != "" && b.ModelId != "" {
								detailParts = append(detailParts, b.ModelId)
							}
							if summary := botActivitySummary(b); summary != "" {
								detailParts = append(detailParts, summary)
							}
							detail := strings.Join(detailParts, " · ")

							textCol := []core.Node{
								core.Text{
									Content:   name,
									MaxLines:  1,
									Style:     core.Style{FontSize: sizes.Body, FontWeight: ui.Medium, TextOverflow: core.EllipsizeTail},
									StyleFunc: ui.Colored(colors.Text),
								},
							}
							if detail != "" {
								textCol = append(textCol, core.Text{
									Content:   detail,
									MaxLines:  1,
									Style:     core.Style{FontSize: sizes.Caption, TextOverflow: core.EllipsizeTail},
									StyleFunc: ui.Colored(colors.Muted),
								})
							}

							rowChildren := []core.Node{
								bloubAvatarView(props.AppCtx, cx, b, 40, props.UploadTick, props.Client, props.OnUploadLoaded),
								core.View{
									Style:    ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0), Gap: 2}),
									Children: textCol,
								},
							}

							switch status {
							case "working":
								rowChildren = append(rowChildren, core.View{
									Style: core.Style{
										Direction:    core.Row,
										AlignItems:   core.AlignCenter,
										Gap:          6,
										Padding:      core.Symmetric(2, 8),
										CornerRadius: sizes.RadiusPill,
										FlexShrink:   core.NoShrink,
									},
									StyleFunc: func() core.Style {
										return core.Style{Background: paletteColor("greenTint", colors.Surface)}
									},
									Children: []core.Node{
										core.View{
											Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: sizes.RadiusPill},
											StyleFunc: func() core.Style {
												return core.Style{Background: paletteColor("successSolid", func() core.Color { return cx.Palette().Success })}
											},
										},
										core.Text{
											Content:   "Running",
											Style:     core.Style{FontSize: sizes.Caption, FontWeight: ui.Medium},
											StyleFunc: ui.Colored(func() core.Color { return cx.Palette().Success }),
										},
									},
								})
							case "needs":
								rowChildren = append(rowChildren, core.View{
									Style: core.Style{
										Direction:    core.Row,
										AlignItems:   core.AlignCenter,
										Gap:          6,
										Padding:      core.Symmetric(2, 8),
										CornerRadius: sizes.RadiusPill,
										FlexShrink:   core.NoShrink,
									},
									StyleFunc: func() core.Style {
										return core.Style{Background: paletteColor("orangeTint", colors.Surface)}
									},
									Children: []core.Node{
										core.View{
											Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: sizes.RadiusPill},
											StyleFunc: func() core.Style {
												return core.Style{Background: paletteColor("warningSolid", colors.Warn)}
											},
										},
										core.Text{
											Content:   "Needs you",
											Style:     core.Style{FontSize: sizes.Caption, FontWeight: ui.Medium},
											StyleFunc: ui.Colored(colors.Warn),
										},
									},
								})
							}

							if unread > 0 {
								rowChildren = append(rowChildren, core.View{
									Style: core.Style{
										Padding:      core.Symmetric(2, 8),
										CornerRadius: sizes.RadiusPill,
										FlexShrink:   core.NoShrink,
									},
									StyleFunc: func() core.Style {
										return core.Style{Background: paletteColor("blueTint", colors.Surface)}
									},
									Children: []core.Node{
										core.Text{
											Content:   strconv.Itoa(unread),
											Style:     core.Style{FontSize: sizes.Caption, FontWeight: ui.Medium, FontVariant: core.FontTabularNums},
											StyleFunc: ui.Colored(func() core.Color { return paletteColor("blueSolid", colors.Accent) }),
										},
									},
								})
							}

							rows = append(rows, core.View{
								Role:   core.RoleButton,
								TestID: "mobile-bot-row-" + id,
								Style: core.Style{
									Direction:    core.Row,
									AlignItems:   core.AlignCenter,
									Gap:          12,
									MinHeight:    core.Pt(52),
									Padding:      core.Symmetric(6, 4),
									CornerRadius: sizes.RadiusRow,
								},
								StyleFunc: func() core.Style {
									return core.Style{Hover: &core.Style{Background: colors.Hover()}}
								},
								OnPress: func(core.PressEvent) {
									if props.OnSelectBot != nil {
										props.OnSelectBot(id)
									}
								},
								Children: rowChildren,
							})
						}

						return core.View{Style: core.Style{Gap: 4}, Children: rows}
					}),
				},
			},
		},
	}
}
