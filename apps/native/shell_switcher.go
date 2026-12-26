package main

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/vaayne/dex/apps/native/locales"
	"github.com/vaayne/dex/internal/apitypes"
)

type switcherDialogProps struct {
	Open           func() bool
	InitialBot     func() string // "" for ⌘K (All bots), botID for ⌘J (current bot)
	OnClose        func()
	Bots           func() []apitypes.Bot
	SessionsByBot  func() map[string][]apitypes.Session
	Attention      func() *apitypes.BoardAttention
	Tasks          func() []apitypes.TaskSummary
	CurrentBotID   func() string
	UploadTick     func() int
	Client         *workspaceClient
	AppCtx         context.Context
	OnUploadLoaded func()
	OnNavigate     func(r appRoute)
	OnNewSession   func(botID string)
}

func matchesQuickLabel(label, needle string) bool {
	return needle == "" || strings.Contains(label, needle)
}

func globalSwitcherDialog(cx *core.Scope, props switcherDialogProps) core.Node {
	colors := ui.ColorsOf(cx)
	sizes := shellSizes(cx)

	query := core.NewSignal(cx, "")
	botFilter := core.NewSignal(cx, "")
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
		query.Set("")
		if props.InitialBot != nil {
			botFilter.Set(props.InitialBot())
		} else {
			botFilter.Set("")
		}
	})

	pillButton := func(label, testID string, active func() bool, onPress func()) core.Node {
		return core.View{
			Role:   core.RoleButton,
			TestID: testID,
			Style: core.Style{
				Padding:      core.Symmetric(4, 12),
				CornerRadius: sizes.RadiusPill,
				BorderWidth:  1,
				FlexShrink:   core.NoShrink,
			},
			StyleFunc: func() core.Style {
				if active() {
					return core.Style{
						Background:  colors.Text(),
						BorderColor: colors.Text(),
					}
				}
				return core.Style{
					Background:  colors.Surface(),
					BorderColor: colors.Border(),
					Hover:       &core.Style{Background: colors.Hover()},
				}
			},
			OnPress: func(core.PressEvent) { onPress() },
			Children: []core.Node{
				core.Text{
					Content: label,
					Style:   core.Style{FontSize: sizes.Caption, FontWeight: ui.Medium},
					StyleFunc: ui.Colored(func() core.Color {
						if active() {
							return colors.Background()
						}
						return colors.Text()
					}),
				},
			},
		}
	}

	itemRow := func(label, sublabel, trailingText, testID string, leading core.Node, onPress func()) core.Node {
		textChildren := []core.Node{
			core.Text{
				Content:   label,
				MaxLines:  1,
				Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium, TextOverflow: core.EllipsizeTail},
				StyleFunc: ui.Colored(colors.Text),
			},
		}
		if sublabel != "" {
			textChildren = append(textChildren, core.Text{
				Content:   sublabel,
				MaxLines:  1,
				Style:     core.Style{FontSize: sizes.Micro, TextOverflow: core.EllipsizeTail},
				StyleFunc: ui.Colored(colors.Muted),
			})
		}
		children := []core.Node{
			leading,
			core.View{
				Style:    ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0), Gap: 2}),
				Children: textChildren,
			},
		}
		if trailingText != "" {
			children = append(children, core.Text{
				Content:   trailingText,
				Style:     core.Style{FontSize: sizes.Micro, FontVariant: core.FontTabularNums, FlexShrink: core.NoShrink},
				StyleFunc: ui.Colored(colors.Muted),
			})
		}
		return core.View{
			Role:   core.RoleButton,
			TestID: testID,
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          8,
				MinHeight:    core.Pt(36),
				Padding:      core.Symmetric(6, 8),
				CornerRadius: sizes.RadiusRow,
			},
			StyleFunc: func() core.Style {
				return core.Style{Hover: &core.Style{Background: colors.Hover()}}
			},
			OnPress: func(core.PressEvent) {
				if props.OnClose != nil {
					props.OnClose()
				}
				onPress()
			},
			Children: children,
		}
	}

	sectionHeader := func(text string) core.Node {
		return core.View{
			Style: core.Style{Padding: core.Edges{Left: 8, Right: 8, Top: 8, Bottom: 4}},
			Children: []core.Node{
				core.Text{
					Content:   strings.ToUpper(text),
					Style:     core.Style{FontSize: sizes.Micro, FontWeight: ui.Semibold},
					StyleFunc: ui.Colored(colors.Muted),
				},
			},
		}
	}

	return ui.Dialog{
		Open: props.Open,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open && props.OnClose != nil {
				props.OnClose()
			}
		},
		Bare:   true,
		Label:  locales.NavSearch(cx),
		TestID: "command-dialog",
		Style: core.Style{
			Width:        core.Pt(560),
			MaxWidth:     core.Pct(92),
			CornerRadius: sizes.RadiusGroup,
			BorderWidth:  1,
		},
		StyleFunc: func() core.Style {
			return core.Style{Background: colors.Surface(), BorderColor: colors.Border()}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Direction:  core.Row,
					AlignItems: core.AlignCenter,
					Gap:        8,
					Padding:    core.Symmetric(8, 12),
					Borders:    core.Edges{Bottom: 1},
				},
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: colors.Border()}
				},
				Children: []core.Node{
					ui.Icon(lucide.Search, 16, colors.Muted),
					core.View{
						Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0)}),
						Children: []core.Node{
							ui.Input{
								Value:       query.Get,
								OnChange:    query.Set,
								Placeholder: locales.NavSearchPlaceholder(cx),
								Label:       locales.NavSearch(cx),
								AutoFocus:   true,
								TestID:      "switcher-search-input",
								Style: core.Style{
									BorderWidth: 0,
									Background:  0,
									Padding:     core.All(core.Zero),
								},
							},
						},
					},
					ui.IconButton{
						Icon:     lucide.X,
						Label:    "Close search",
						Size:     28,
						IconSize: 16,
						TestID:   "switcher-close",
						OnPress: func() {
							if props.OnClose != nil {
								props.OnClose()
							}
						},
					},
				},
			},
			core.Dynamic(func(_ *core.Scope) core.Node {
				botList := props.Bots()
				if len(botList) <= 1 {
					return nil
				}
				pills := []core.Node{
					pillButton(
						"All",
						"switcher-filter-all",
						func() bool { return botFilter.Get() == "" },
						func() { botFilter.Set("") },
					),
				}
				for _, b := range botList {
					id := botIDValue(b)
					name := cmp.Or(b.Name, id)
					pills = append(pills, pillButton(
						name,
						"switcher-filter-"+id,
						func() bool { return botFilter.Get() == id },
						func() { botFilter.Set(id) },
					))
				}
				return core.View{
					Style: core.Style{
						Direction: core.Row,
						Wrap:      core.Wrap,
						Gap:       6,
						Padding:   core.Symmetric(8, 12),
						Borders:   core.Edges{Bottom: 1},
					},
					StyleFunc: func() core.Style {
						return core.Style{BorderColor: colors.Border()}
					},
					Children: pills,
				}
			}),
			core.View{
				Style: core.Style{MaxHeight: core.Pt(384)},
				Children: []core.Node{
					ui.ScrollView{
						Children: []core.Node{
							core.Dynamic(func(cx *core.Scope) core.Node {
								q := strings.TrimSpace(query.Get())
								needle := strings.ToLower(q)
								filterBot := botFilter.Get()
								botList := props.Bots()
								sessionsMap := props.SessionsByBot()
								att := props.Attention()
								nowMs := time.Now().UnixMilli()

								botByID := make(map[string]apitypes.Bot, len(botList))
								botNames := make(map[string]string, len(botList))
								botOrder := make([]string, 0, len(botList))
								for _, b := range botList {
									id := botIDValue(b)
									botByID[id] = b
									botNames[id] = cmp.Or(b.Name, id)
									if filterBot == "" || filterBot == id {
										botOrder = append(botOrder, id)
									}
								}

								activeBotID := filterBot
								if activeBotID == "" {
									activeBotID = props.CurrentBotID()
								}

								allRows := mergeSwitcherSessions(botOrder, sessionsMap)
								view := buildSwitcherView(allRows, switcherViewOpts{
									Query:          q,
									NowMs:          nowMs,
									UnreadKeys:     unreadSessionKeys(att),
									AttentionTasks: switcherTaskAttentionMap(props.Tasks(), att),
									BotNames:       botNames,
								})

								var items []core.Node

								// Quick actions for active/filtered Bot
								if matchesQuickLabel("main chat", needle) || matchesQuickLabel("new session", needle) {
									targetBot := botByID[activeBotID]
									if botIDValue(targetBot) == "" && len(botList) > 0 {
										targetBot = botList[0]
										activeBotID = botIDValue(targetBot)
									}
									if activeBotID != "" {
										items = append(items, sectionHeader(cmp.Or(botNames[activeBotID], activeBotID)))
										if matchesQuickLabel("main chat", needle) {
											bid := activeBotID
											items = append(items, itemRow(
												locales.NavMainChat(cx),
												botNames[bid],
												"",
												"switcher-main-"+bid,
												bloubAvatarView(props.AppCtx, cx, targetBot, 20, props.UploadTick, props.Client, props.OnUploadLoaded),
												func() { props.OnNavigate(appRoute{kind: routeChat, botID: bid}) },
											))
										}
										if matchesQuickLabel("new session", needle) {
											bid := activeBotID
											items = append(items, itemRow(
												locales.NavNewSession(cx),
												botNames[bid],
												"⌘N",
												"switcher-new-session",
												ui.Icon(lucide.Plus, 16, colors.Muted),
												func() {
													if props.OnNewSession != nil {
														props.OnNewSession(bid)
													}
												},
											))
										}
									}
								}

								// Matching sessions
								var flatSessions []switcherNode
								if q != "" {
									flatSessions = view.Matches
								} else {
									for _, br := range view.Active {
										flatSessions = append(flatSessions, br.Root)
										flatSessions = append(flatSessions, br.Descendants...)
									}
									for _, br := range view.Recent {
										flatSessions = append(flatSessions, br.Root)
										flatSessions = append(flatSessions, br.Descendants...)
									}
								}
								if len(flatSessions) > 0 {
									items = append(items, sectionHeader(locales.NavSessions(cx)))
									limit := min(len(flatSessions), 24)
									for _, node := range flatSessions[:limit] {
										s := node.Session
										b := botByID[s.OwnerBotID]
										title := sessionDisplayTitle(s.Session)
										var subParts []string
										if filterBot == "" && botNames[s.OwnerBotID] != "" {
											subParts = append(subParts, botNames[s.OwnerBotID])
										}
										if s.TaskKey != nil && *s.TaskKey != "" {
											subParts = append(subParts, *s.TaskKey)
										}
										sid := s.Id
										bid := s.OwnerBotID
										items = append(items, itemRow(
											title,
											strings.Join(subParts, " · "),
											formatSwitcherTime(s.UpdatedAt, nowMs),
											fmt.Sprintf("switcher-session-%s-%d", bid, sid),
											bloubAvatarView(props.AppCtx, cx, b, 20, props.UploadTick, props.Client, props.OnUploadLoaded),
											func() { props.OnNavigate(appRoute{kind: routeChat, botID: bid, sessionID: sid}) },
										))
									}
								}

								// Workspace links
								type wsLink struct {
									label string
									path  string
									icon  func() *core.SVG
									id    string
								}
								wsLinks := []wsLink{
									{label: locales.NavBoard(cx), path: "/board", icon: lucide.ListTodo, id: "switcher-ws-board"},
									{label: locales.Artifacts(cx), path: "/artifacts", icon: lucide.Files, id: "switcher-ws-artifacts"},
									{label: locales.NavIntegrations(cx), path: "/integrations", icon: lucide.Cable, id: "switcher-ws-integrations"},
									{label: locales.NavSettings(cx), path: "/settings/general", icon: lucide.Settings, id: "switcher-ws-settings"},
								}
								var matchedWS []wsLink
								for _, l := range wsLinks {
									if needle == "" || strings.Contains(strings.ToLower(l.label), needle) {
										matchedWS = append(matchedWS, l)
									}
								}
								if len(matchedWS) > 0 {
									items = append(items, sectionHeader(locales.NavWorkspace(cx)))
									for _, l := range matchedWS {
										link := l
										items = append(items, itemRow(
											link.label,
											"",
											"",
											link.id,
											ui.Icon(link.icon, 16, colors.Muted),
											func() { props.OnNavigate(parseRoute(link.path)) },
										))
									}
								}

								if len(items) == 0 {
									items = append(items, core.View{
										Style: core.Style{Padding: core.All(16), AlignItems: core.AlignCenter},
										Children: []core.Node{
											core.Text{
												Content:   "No matching sessions or pages.",
												Style:     core.Style{FontSize: sizes.Detail},
												StyleFunc: ui.Colored(colors.Muted),
											},
										},
									})
								}

								return core.View{
									Style:    core.Style{Padding: core.All(8), Gap: 2},
									Children: items,
								}
							}),
						},
					},
				},
			},
			core.Dynamic(func(_ *core.Scope) core.Node {
				botList := props.Bots()
				botOrder := make([]string, 0, len(botList))
				for _, b := range botList {
					botOrder = append(botOrder, botIDValue(b))
				}
				total := len(mergeSwitcherSessions(botOrder, props.SessionsByBot()))
				return core.View{
					Role:   core.RoleButton,
					TestID: "switcher-all-sessions",
					Style: core.Style{
						Direction:      core.Row,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifySpaceBetween,
						Padding:        core.Symmetric(8, 12),
						Borders:        core.Edges{Top: 1},
					},
					StyleFunc: func() core.Style {
						return core.Style{
							BorderColor: colors.Border(),
							Hover:       &core.Style{Background: colors.Hover()},
						}
					},
					OnPress: func(core.PressEvent) {
						if props.OnClose != nil {
							props.OnClose()
						}
						props.OnNavigate(parseRoute("/sessions"))
					},
					Children: []core.Node{
						core.Text{
							Content:   fmt.Sprintf("All sessions · %d", total),
							Style:     core.Style{FontSize: sizes.Caption, FontWeight: ui.Medium, FontVariant: core.FontTabularNums},
							StyleFunc: ui.Colored(colors.Muted),
						},
						ui.Icon(lucide.ChevronRight, 16, colors.Muted),
					},
				}
			}),
		},
	}
}
