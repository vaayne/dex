package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/vaayne/dex/apps/native/board"
	"github.com/vaayne/dex/apps/native/locales"
	"github.com/vaayne/dex/apps/native/settings"
	"github.com/vaayne/dex/internal/apitypes"
)

//nolint:unparam // main_web.go passes a live same-origin client on js/wasm.
func unifiedShell(cx *core.Scope, client *workspaceClient) core.Node {
	cx.SetTheme(dexTheme())
	ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchAuto, Compact: ui.CompactOff})

	colors := ui.ColorsOf(cx)
	sizes := shellSizes(cx)
	appCtx, appCancel := context.WithCancel(cx.Context())
	cx.Cleanup(appCancel)

	appearance, setAppearance := nativeAppearance(cx)
	chatWidth, setChatWidth := nativeChatWidth(cx)

	initialRoute := parseRoute(cx.AppURL())
	initialWebPath := "/b/default"
	if initialRoute.isWebSurface() && formatRoute(initialRoute) != "/" {
		initialWebPath = formatRoute(initialRoute)
	}
	initialChatRoute := appRoute{kind: routeChat, botID: "default"}
	if initialRoute.kind == routeChat && initialRoute.botID != "" {
		initialChatRoute = initialRoute
	}

	route := core.NewSignal(cx, initialRoute)
	lastWebPath := core.NewSignal(cx, initialWebPath)
	lastChatRoute := core.NewSignal(cx, initialChatRoute)
	sidebarOpen := core.NewSignal(cx, true)
	rightRailOpen := core.NewSignal(cx, true)
	sessionsSheetOpen := core.NewSignal(cx, false)
	commandOpen := core.NewSignal(cx, false)
	connStatus := core.NewSignal(cx, locales.Connecting(cx))

	bots := core.NewSignalFunc(cx, []apitypes.Bot(nil), func(a, b []apitypes.Bot) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if botIDValue(a[i]) != botIDValue(b[i]) || a[i].Name != b[i].Name {
				return false
			}
			var aa, bb int64
			if a[i].Activity != nil {
				aa = a[i].Activity.ActiveSessions
			}
			if b[i].Activity != nil {
				bb = b[i].Activity.ActiveSessions
			}
			if aa != bb {
				return false
			}
		}
		return true
	})
	sessions := core.NewSignalFunc(cx, []apitypes.Session(nil), nil)
	activeSessionID := core.NewSignal(cx, int64(0))
	activeSessionTitle := core.NewSignal(cx, locales.NavMainChat(cx))

	tasks := core.NewSignalFunc(cx, []apitypes.TaskSummary(nil), nil)
	tasksLoading := core.NewSignal(cx, false)
	tasksError := core.NewSignal(cx, "")
	boardFilter := core.NewSignal(cx, "")
	attentionCount := core.NewSignal(cx, 0)

	popoverColor := func() core.Color {
		if c, ok := cx.Palette().Colors["popover"]; ok {
			return c
		}
		return colors.Surface()
	}

	syncURL := func(r appRoute, push bool) {
		target := formatRoute(r)
		if cx.AppURL() == target {
			return
		}
		opts := core.AppURLOptions{History: core.HistoryReplace}
		if push {
			opts.History = core.HistoryPush
		}
		_ = cx.SetAppURL(target, opts)
	}

	resolveDefaultBot := func() string {
		if cur := route.GetUntracked().botID; cur != "" {
			return cur
		}
		if list := bots.GetUntracked(); len(list) > 0 {
			if id := botIDValue(list[0]); id != "" {
				return id
			}
		}
		return "default"
	}

	var loadBotSessions func(botID string, preferredSessionID int64)

	refreshBoard := func() {
		if client == nil {
			return
		}
		tasksLoading.Set(true)
		tasksError.Set("")
		go func() {
			list, err := client.ListTasks(appCtx)
			att, attErr := client.GetBoardAttention(appCtx)
			postCurrent(appCtx, cx, func() {
				tasksLoading.Set(false)
				if err != nil {
					tasksError.Set(err.Error())
				} else {
					tasks.Set(list)
				}
				if attErr == nil {
					attentionCount.Set(boardAttentionCount(att))
				}
			})
		}()
	}

	navigateTo := func(r appRoute, push bool) {
		if r.kind == routeChat && r.botID == "" {
			r.botID = resolveDefaultBot()
		}
		route.Set(r)
		syncURL(r, push)

		switch r.kind {
		case routeBoard:
			refreshBoard()
		case routeSettings:
			// Native settings page renders directly without unmounting the Web surface.
		case routeTaskDetail, routeWebPassthrough:
			lastWebPath.Set(formatRoute(r))
		case routeChat:
			lastChatRoute.Set(r)
			lastWebPath.Set(formatRoute(r))
			loadBotSessions(r.botID, r.sessionID)
		}
	}

	loadBotSessions = func(botID string, preferredSessionID int64) {
		if client == nil {
			return
		}
		go func() {
			mainSess, mainErr := client.GetMainSession(appCtx, botID)
			list, listErr := client.ListSessions(appCtx, botID)
			postCurrent(appCtx, cx, func() {
				if mainErr != nil {
					return
				}
				all := make([]apitypes.Session, 0, len(list)+1)
				all = append(all, mainSess)
				if listErr == nil {
					for _, s := range list {
						if !s.Main && s.Id != mainSess.Id {
							all = append(all, s)
						}
					}
				}
				sessions.Set(all)

				chosen := mainSess
				if preferredSessionID > 0 {
					if idx := slices.IndexFunc(all, func(s apitypes.Session) bool { return s.Id == preferredSessionID }); idx >= 0 {
						chosen = all[idx]
					}
				}
				cur := route.GetUntracked()
				if cur.kind != routeChat || (cur.botID != "" && cur.botID != botID) {
					return
				}
				activeSessionID.Set(chosen.Id)
				title := cmp.Or(strings.TrimSpace(chosen.Title), locales.NavNewSession(cx))
				if chosen.Main {
					title = locales.NavMainChat(cx)
				}
				activeSessionTitle.Set(title)
			})
		}()
	}

	refreshBots := func(selectInitial bool) {
		if client == nil {
			return
		}
		go func() {
			list, err := client.ListBots(appCtx)
			postCurrent(appCtx, cx, func() {
				if err != nil {
					connStatus.Set(locales.StatusOffline(cx))
					return
				}
				connStatus.Set(locales.StatusConnected(cx))
				bots.Set(list)
				if selectInitial && len(list) > 0 {
					cur := route.GetUntracked()
					if cur.kind == routeChat && cur.botID == "" {
						firstID := cmp.Or(botIDValue(list[0]), "default")
						navigateTo(appRoute{kind: routeChat, botID: firstID}, false)
					} else if cur.kind == routeChat && cur.botID != "" {
						loadBotSessions(cur.botID, cur.sessionID)
					}
				}
			})
		}()
	}

	createSession := func() {
		if client == nil {
			return
		}
		botID := resolveDefaultBot()
		go func() {
			created, err := client.CreateSession(appCtx, botID)
			if err != nil {
				return
			}
			postCurrent(appCtx, cx, func() {
				navigateTo(appRoute{kind: routeChat, botID: botID, sessionID: created.Id}, true)
			})
		}()
	}

	toggleTheme := func() {
		if cx.Dark() {
			setAppearance(core.AppearanceLight)
		} else {
			setAppearance(core.AppearanceDark)
		}
	}

	handleShortcut := func(action string) {
		switch action {
		case "search", "switcher":
			commandOpen.Update(func(open bool) bool { return !open })
		case "toggleSidebar", "toggle-sidebar":
			sidebarOpen.Update(func(open bool) bool { return !open })
		case "toggleSessions", "toggle-session-rail":
			if route.GetUntracked().kind == routeChat {
				w := cx.Env().Window().Width
				if touchPlatform(cx) || (w > 0 && w < 1024) {
					sessionsSheetOpen.Update(func(open bool) bool { return !open })
				} else {
					rightRailOpen.Update(func(open bool) bool { return !open })
				}
			}
		case "settings":
			navigateTo(appRoute{kind: routeSettings}, true)
		case "board":
			navigateTo(appRoute{kind: routeBoard}, true)
		case "new-session":
			createSession()
		}
	}

	handleSurfaceNavigate := func(rawPath string) {
		parsed := parseRoute(rawPath)
		if parsed.kind == routeChat && parsed.botID == "" {
			parsed.botID = resolveDefaultBot()
		}
		if formatRoute(parsed) == formatRoute(route.GetUntracked()) {
			return
		}
		navigateTo(parsed, true)
	}

	// Register shell shortcuts without an unconditional root Escape listener so
	// Shadow DOM overlays (DropdownMenu, Popover, Dialog) receive Escape cleanly.
	cx.OnKey("mod+k", func() { handleShortcut("search") })
	cx.OnKey("mod+j", func() { handleShortcut("search") })
	cx.OnKey("mod+b", func() { handleShortcut("toggleSidebar") })
	cx.OnKey("mod+alt+b", func() { handleShortcut("toggleSessions") })
	cx.OnKey("mod+,", func() { handleShortcut("settings") })

	cx.OnAppURLChange(func(change core.AppURLChange) {
		navigateTo(parseRoute(change.URL), false)
	})

	if client != nil {
		refreshBots(true)
		refreshBoard()
		go client.streamChanges(appCtx, func() {
			postCurrent(appCtx, cx, func() {
				connStatus.Set(locales.StatusConnected(cx))
				refreshBots(false)
				refreshBoard()
				if cur := route.GetUntracked(); cur.kind == routeChat && cur.botID != "" {
					loadBotSessions(cur.botID, cur.sessionID)
				}
			})
		}, func(_ []string) {
			postCurrent(appCtx, cx, func() {
				refreshBots(false)
				refreshBoard()
				if cur := route.GetUntracked(); cur.kind == routeChat && cur.botID != "" {
					loadBotSessions(cur.botID, cur.sessionID)
				}
			})
		}, func() {
			postCurrent(appCtx, cx, func() {
				connStatus.Set(locales.StatusOffline(cx))
			})
		})
	}

	currentBotName := func() string {
		cur := route.Get()
		for _, b := range bots.Get() {
			if botIDValue(b) == cur.botID {
				return cmp.Or(b.Name, cur.botID)
			}
		}
		return cmp.Or(cur.botID, "Dex")
	}

	botAvatarBadge := func(name string) core.Node {
		initial := "D"
		if r := []rune(strings.TrimSpace(name)); len(r) > 0 {
			initial = strings.ToUpper(string(r[0]))
		}
		return core.View{
			Style: core.Style{
				Width:          core.Pt(20),
				Height:         core.Pt(20),
				CornerRadius:   sizes.RadiusRow,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				FlexShrink:     core.NoShrink,
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: colors.Accent()}
			},
			Children: []core.Node{
				core.Text{
					Content:   initial,
					Style:     core.Style{FontSize: sizes.Micro, FontWeight: ui.Semibold},
					StyleFunc: ui.Colored(func() core.Color { return cx.Palette().AccentText }),
				},
			},
		}
	}

	navRow := func(label, testID string, leading, trailing core.Node, active func() bool, onPress func()) core.Node {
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
				if active() {
					return core.Style{
						Background:  popoverColor(),
						BorderWidth: 1,
						BorderColor: colors.Border(),
					}
				}
				return core.Style{
					Background:  0,
					BorderWidth: 0,
					Hover:       &core.Style{Background: colors.Hover()},
				}
			},
			OnPress: func(core.PressEvent) { onPress() },
			Children: []core.Node{
				core.Show{
					When: active,
					Then: func(_ *core.Scope) core.Node {
						return core.View{
							Style: core.Style{
								Width:        core.Pt(4),
								Height:       core.Pt(16),
								CornerRadius: sizes.RadiusPill,
								FlexShrink:   core.NoShrink,
							},
							StyleFunc: func() core.Style { return core.Style{Background: colors.Accent()} },
						}
					},
				},
				leading,
				core.View{
					Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					Children: []core.Node{
						core.Text{
							Content:   label,
							MaxLines:  1,
							Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium, TextOverflow: core.EllipsizeTail},
							StyleFunc: ui.Colored(colors.Text),
						},
					},
				},
				trailing,
			},
		}
	}

	sectionLabel := func(text string) core.Node {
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

	surfaceProps := webSurfaceProps{
		Path:       lastWebPath.Get,
		Appearance: func() string { return appearanceKeyOf(appearance.Get()) },
		ChatWidth:  chatWidth.Get,
		OnNavigate: handleSurfaceNavigate,
		OnExternal: func(u string) { cx.OpenURL(u, nil) },
		OnShortcut: handleShortcut,
		OnAppearance: func(value string) {
			for _, option := range appearances {
				if option.key == value {
					setAppearance(option.value)
					return
				}
			}
		},
		OnChatWidth: setChatWidth,
	}

	keepAliveWebSurface := core.View{
		TestID: "keep-alive-web-surface",
		Style:  ui.FillRest.Merge(core.Style{Width: core.Pct(100), MinHeight: core.Pt(0)}),
		StyleFunc: func() core.Style {
			if !route.Get().isWebSurface() {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{}
		},
		Children: []core.Node{
			webSurfacePane(cx, surfaceProps),
		},
	}

	boardContent := core.Deferred{
		Chunk: "board",
		Fallback: func(_ *core.Scope) core.Node {
			return core.View{
				Style:    core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
				Children: []core.Node{ui.Spinner{}},
			}
		},
		Error: func(cx *core.Scope, err error, retry func()) core.Node {
			return core.View{
				Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 12},
				Children: []core.Node{
					core.Text{Content: err.Error(), Style: core.Style{FontSize: sizes.Detail}, StyleFunc: ui.Colored(colors.Danger)},
					ui.Button{Text: locales.Retry(cx), OnPress: retry},
				},
			}
		},
		Content: func(cx *core.Scope) core.Node {
			return board.Page(cx, board.Props{
				Tasks: tasks.Get,
				Bots: func() []board.Bot {
					src := bots.Get()
					out := make([]board.Bot, 0, len(src))
					for _, b := range src {
						out = append(out, board.Bot{ID: botIDValue(b), Name: b.Name})
					}
					return out
				},
				Filter:    boardFilter.Get,
				OnFilter:  boardFilter.Set,
				Loading:   tasksLoading.Get,
				Error:     tasksError.Get,
				OnRefresh: refreshBoard,
				Attention: attentionCount.Get,
				OnOpenTask: func(t apitypes.TaskSummary) {
					navigateTo(appRoute{kind: routeTaskDetail, taskKey: t.Key}, true)
				},
			})
		},
	}

	settingsContent := core.Deferred{
		Chunk: "settings",
		Fallback: func(_ *core.Scope) core.Node {
			return core.View{
				Style:    core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
				Children: []core.Node{ui.Spinner{}},
			}
		},
		Error: func(cx *core.Scope, err error, retry func()) core.Node {
			return core.View{
				Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 12},
				Children: []core.Node{
					core.Text{Content: err.Error(), Style: core.Style{FontSize: sizes.Detail}, StyleFunc: ui.Colored(colors.Danger)},
					ui.Button{Text: locales.Retry(cx), OnPress: retry},
				},
			}
		},
		Content: func(cx *core.Scope) core.Node {
			return settings.Page(cx, settings.Props{
				Appearance:      appearance.Get,
				OnSetAppearance: setAppearance,
				ChatWidth:       chatWidth.Get,
				OnSetWidth:      setChatWidth,
				ConnStatus:      connStatus.Get,
				BotCount:        func() int { return len(bots.Get()) },
				OnOpenPath:      handleSurfaceNavigate,
			})
		},
	}

	isMobileLayout := core.NewMemo(cx, func() bool {
		if touchPlatform(cx) {
			return true
		}
		w := cx.Env().Window().Width
		return cx.Env().OS() == core.OSWeb && w > 0 && w < 768
	})
	canDockRightRail := core.NewMemo(cx, func() bool {
		w := cx.Env().Window().Width
		return w == 0 || w >= 1024
	})

	sessionsSheet := ui.Sheet{
		Open:         sessionsSheetOpen.Get,
		OnClose:      func() { sessionsSheetOpen.Set(false) },
		CloseOnSwipe: true,
		Label:        locales.NavSessions(cx),
		TestID:       "mobile-sessions-sheet",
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
						Content:   locales.NavSessions(cx),
						Style:     core.Style{FontSize: sizes.Body, FontWeight: ui.Semibold},
						StyleFunc: ui.Colored(colors.Text),
					},
					ui.Button{
						Text:    locales.NavNewSession(cx),
						Icon:    lucide.Plus,
						Variant: ui.ButtonPrimary,
						Size:    ui.SizeSmall,
						TestID:  "mobile-new-session",
						OnPress: func() {
							sessionsSheetOpen.Set(false)
							createSession()
						},
					},
				},
			},
			core.View{
				Style: core.Style{MaxHeight: core.Pt(384)},
				Children: []core.Node{
					ui.ScrollView{
						Children: []core.Node{
							core.Dynamic(func(cx *core.Scope) core.Node {
								cur := route.Get()
								curBot := resolveDefaultBot()
								curSID := activeSessionID.Get()
								isMainActive := cur.kind == routeChat && cur.sessionID == 0

								var items []core.Node
								if botList := bots.Get(); len(botList) > 1 {
									items = append(items, sectionLabel(locales.NavBots(cx)))
									for _, b := range botList {
										id := botIDValue(b)
										name := cmp.Or(b.Name, id)
										items = append(items, navRow(
											name,
											"sheet-bot-"+id,
											botAvatarBadge(name),
											nil,
											func() bool { return curBot == id },
											func() {
												sessionsSheetOpen.Set(false)
												navigateTo(appRoute{kind: routeChat, botID: id}, true)
											},
										))
									}
								}

								items = append(items, sectionLabel(locales.NavSessions(cx)))
								items = append(items, navRow(
									locales.NavMainChat(cx),
									"sheet-session-main",
									botAvatarBadge(currentBotName()),
									nil,
									func() bool { return isMainActive },
									func() {
										sessionsSheetOpen.Set(false)
										navigateTo(appRoute{kind: routeChat, botID: curBot}, true)
									},
								))

								for _, s := range sessions.Get() {
									if s.Main {
										continue
									}
									sess := s
									title := cmp.Or(strings.TrimSpace(sess.Title), fmt.Sprintf("Session %d", sess.Id))
									items = append(items, navRow(
										title,
										fmt.Sprintf("sheet-session-%d", sess.Id),
										ui.Icon(lucide.MessageSquare, 16, colors.Muted),
										nil,
										func() bool {
											return cur.kind == routeChat && (cur.sessionID == sess.Id || (cur.sessionID > 0 && curSID == sess.Id))
										},
										func() {
											sessionsSheetOpen.Set(false)
											navigateTo(appRoute{kind: routeChat, botID: curBot, sessionID: sess.Id}, true)
										},
									))
								}
								return core.View{Style: core.Style{Gap: 4}, Children: items}
							}),
						},
					},
				},
			},
		},
	}

	buildMobileShell := func(cx *core.Scope) core.Node {
		tabIndex := func() int {
			switch route.Get().kind {
			case routeBoard:
				return 1
			case routeSettings:
				return 2
			case routeChat, routeTaskDetail, routeWebPassthrough:
				return 0
			default:
				return 0
			}
		}

		mobileHeader := core.View{
			Style: core.Style{
				PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea},
				Borders:    core.Edges{Bottom: 1},
				FlexShrink: core.NoShrink,
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: colors.Surface(), BorderColor: colors.Border()}
			},
			Children: []core.Node{
				core.View{
					Style: core.Style{
						Direction:      core.Row,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifySpaceBetween,
						Height:         core.Pt(48),
						Padding:        core.Edges{Left: 12, Right: 8},
						Gap:            8,
					},
					Children: []core.Node{
						core.Show{
							When: func() bool { return route.Get().kind == routeChat },
							Then: func(_ *core.Scope) core.Node {
								return core.View{
									Style: core.Style{
										Direction:  core.Row,
										AlignItems: core.AlignCenter,
										Gap:        8,
										FlexGrow:   1,
										FlexShrink: core.Shrink(1),
										MinWidth:   core.Pt(0),
									},
									Children: []core.Node{
										core.Dynamic(func(_ *core.Scope) core.Node { return botAvatarBadge(currentBotName()) }),
										core.Text{
											ContentFunc: currentBotName,
											Style:       core.Style{FontSize: sizes.Body, FontWeight: ui.Semibold},
											StyleFunc:   ui.Colored(colors.Text),
										},
										core.Text{
											Content:   "/",
											Style:     core.Style{FontSize: sizes.Detail},
											StyleFunc: ui.Colored(colors.Muted),
										},
										core.View{
											Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
											Children: []core.Node{
												core.Text{
													ContentFunc: activeSessionTitle.Get,
													MaxLines:    1,
													Style:       core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium, TextOverflow: core.EllipsizeTail},
													StyleFunc:   ui.Colored(colors.Muted),
												},
											},
										},
									},
								}
							},
						},
						core.Show{
							When: func() bool { return route.Get().kind == routeTaskDetail },
							Then: func(cx *core.Scope) core.Node {
								return core.View{
									Style: core.Style{
										Direction:  core.Row,
										AlignItems: core.AlignCenter,
										Gap:        8,
										FlexGrow:   1,
										FlexShrink: core.Shrink(1),
										MinWidth:   core.Pt(0),
									},
									Children: []core.Node{
										ui.Button{
											Text:    locales.NavBoard(cx),
											Icon:    lucide.ArrowLeft,
											Variant: ui.ButtonGhost,
											Size:    ui.SizeSmall,
											TestID:  "mobile-back-board",
											OnPress: func() { navigateTo(appRoute{kind: routeBoard}, true) },
										},
										core.Text{
											ContentFunc: func() string { return route.Get().taskKey },
											Style:       core.Style{FontSize: sizes.Detail, FontWeight: ui.Semibold},
											StyleFunc:   ui.Colored(colors.Text),
										},
									},
								}
							},
						},
						core.Show{
							When: func() bool { return route.Get().kind == routeWebPassthrough },
							Then: func(cx *core.Scope) core.Node {
								return core.View{
									Style: core.Style{
										Direction:  core.Row,
										AlignItems: core.AlignCenter,
										Gap:        8,
										FlexGrow:   1,
										FlexShrink: core.Shrink(1),
										MinWidth:   core.Pt(0),
									},
									Children: []core.Node{
										ui.Button{
											Text:    locales.NavChat(cx),
											Icon:    lucide.ArrowLeft,
											Variant: ui.ButtonGhost,
											Size:    ui.SizeSmall,
											TestID:  "mobile-back-chat",
											OnPress: func() { navigateTo(lastChatRoute.GetUntracked(), true) },
										},
									},
								}
							},
						},
						core.Show{
							When: func() bool { return route.Get().kind == routeChat },
							Then: func(cx *core.Scope) core.Node {
								return ui.IconButton{
									Icon:     lucide.PanelRight,
									Label:    locales.NavSessions(cx),
									Size:     36,
									IconSize: 18,
									TestID:   "mobile-open-sessions",
									OnPress:  func() { sessionsSheetOpen.Set(true) },
								}
							},
						},
					},
				},
			},
		}

		tabs := ui.TabShell{
			Selected: tabIndex,
			Edge:     mobile.TabBarBottom,
			OnChange: func(idx int) {
				switch idx {
				case 0:
					navigateTo(lastChatRoute.GetUntracked(), true)
				case 1:
					navigateTo(appRoute{kind: routeBoard}, true)
				case 2:
					navigateTo(appRoute{kind: routeSettings}, true)
				}
			},
			Label:  locales.NavNavigation(cx),
			TestID: "mobile-tab-shell",
			Tabs: []ui.ShellTab{
				{
					Text:       locales.NavChat(cx),
					SystemIcon: "bubble.left.and.bubble.right.fill",
					Icon:       lucide.MessageSquare,
					TestID:     "tab-chat",
					Content: func(cx *core.Scope) core.Node {
						return core.View{
							Style: ui.FillRest.Merge(core.Style{Width: core.Pct(100)}),
							StyleFunc: func() core.Style {
								return core.Style{
									Background: colors.Surface(),
									Padding:    core.Edges{Bottom: ui.TabBarInset(cx)},
								}
							},
							Children: []core.Node{
								mobileHeader,
								keepAliveWebSurface,
							},
						}
					},
				},
				{
					Text:       locales.NavBoard(cx),
					SystemIcon: "square.grid.2x2.fill",
					Icon:       lucide.LayoutDashboard,
					TestID:     "tab-board",
					Badge: func() mobile.TabBadge {
						if n := attentionCount.Get(); n > 0 {
							return mobile.TabBadge{Text: strconv.Itoa(n)}
						}
						return mobile.TabBadge{}
					},
					Content: func(cx *core.Scope) core.Node {
						return core.View{
							Style: ui.FillRest.Merge(core.Style{
								Width:      core.Pct(100),
								PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea},
							}),
							StyleFunc: func() core.Style {
								return core.Style{
									Background: colors.Background(),
									Padding:    core.Edges{Bottom: ui.TabBarInset(cx)},
								}
							},
							Children: []core.Node{boardContent},
						}
					},
				},
				{
					Text:       locales.NavSettings(cx),
					SystemIcon: "gearshape.fill",
					Icon:       lucide.Settings,
					TestID:     "tab-settings",
					Content: func(cx *core.Scope) core.Node {
						return core.View{
							Style: ui.FillRest.Merge(core.Style{
								Width:      core.Pct(100),
								PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea},
							}),
							StyleFunc: func() core.Style {
								return core.Style{
									Background: colors.Background(),
									Padding:    core.Edges{Bottom: ui.TabBarInset(cx)},
								}
							},
							Children: []core.Node{settingsContent},
						}
					},
				},
			},
		}

		return core.View{
			TestID: "dex-mobile-shell",
			Style:  ui.FillRest.Merge(core.Style{Width: core.Pct(100), Height: core.Pct(100)}),
			Children: []core.Node{
				tabs,
			},
		}
	}

	searchTrigger := core.View{
		Role:   core.RoleButton,
		TestID: "sidebar-search",
		Style: core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          8,
			Height:       core.Pt(36),
			Padding:      core.Symmetric(6, 12),
			CornerRadius: sizes.RadiusRow,
			BorderWidth:  1,
		},
		StyleFunc: func() core.Style {
			return core.Style{
				Background:  popoverColor(),
				BorderColor: colors.Border(),
				Hover:       &core.Style{Background: colors.Hover()},
			}
		},
		OnPress: func(core.PressEvent) { commandOpen.Set(true) },
		Children: []core.Node{
			ui.Icon(lucide.Search, 16, colors.Muted),
			core.View{
				Style: core.Style{FlexGrow: 1},
				Children: []core.Node{
					core.Text{
						Content:   locales.NavSearch(cx),
						Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Regular},
						StyleFunc: ui.Colored(colors.Muted),
					},
				},
			},
			core.Text{
				Content:   "⌘K",
				Style:     core.Style{FontSize: sizes.Micro, FontWeight: ui.Medium},
				StyleFunc: ui.Colored(colors.Muted),
			},
		},
	}

	sidebarBody := []core.Node{
		core.View{
			Style: core.Style{Gap: 8, Padding: core.Symmetric(4, 4)},
			Children: []core.Node{
				searchTrigger,
				core.View{
					Style: core.Style{Gap: 2},
					Children: []core.Node{
						navRow(
							locales.NavBoard(cx),
							"sidebar-board",
							ui.Icon(lucide.LayoutDashboard, 16, colors.Muted),
							core.Show{
								When: func() bool { return attentionCount.Get() > 0 },
								Then: func(_ *core.Scope) core.Node {
									return ui.Badge{Text: strconv.Itoa(attentionCount.Get()), Variant: ui.BadgeWarn}
								},
							},
							func() bool { return route.Get().kind == routeBoard },
							func() { navigateTo(appRoute{kind: routeBoard}, true) },
						),
						navRow(
							locales.Artifacts(cx),
							"sidebar-artifacts",
							ui.Icon(lucide.FileText, 16, colors.Muted),
							nil,
							func() bool {
								r := route.Get()
								return r.kind == routeWebPassthrough && strings.HasPrefix(r.rawPath, "/artifacts")
							},
							func() { navigateTo(parseRoute("/artifacts"), true) },
						),
						navRow(
							locales.NavIntegrations(cx),
							"sidebar-integrations",
							ui.Icon(lucide.Blocks, 16, colors.Muted),
							nil,
							func() bool {
								r := route.Get()
								return r.kind == routeWebPassthrough && strings.HasPrefix(r.rawPath, "/integrations")
							},
							func() { navigateTo(parseRoute("/integrations"), true) },
						),
					},
				},
				sectionLabel(locales.NavBots(cx)),
				core.Dynamic(func(_ *core.Scope) core.Node {
					list := bots.Get()
					items := make([]core.Node, 0, len(list))
					for _, b := range list {
						id := botIDValue(b)
						name := cmp.Or(b.Name, id)
						var trailing core.Node
						if b.Activity != nil && b.Activity.ActiveSessions > 0 {
							trailing = ui.Badge{Text: strconv.FormatInt(b.Activity.ActiveSessions, 10), Variant: ui.BadgeAccent}
						}
						items = append(items, navRow(
							name,
							"sidebar-bot-"+id,
							botAvatarBadge(name),
							trailing,
							func() bool {
								cur := route.Get()
								return cur.kind == routeChat && cur.botID == id
							},
							func() { navigateTo(appRoute{kind: routeChat, botID: id}, true) },
						))
					}
					return core.View{Style: core.Style{Gap: 2}, Children: items}
				}),
			},
		},
	}

	sidebarFooter := []core.Node{
		core.View{
			Style: core.Style{Width: core.Pct(100), Gap: 4, Padding: core.Symmetric(4, 2)},
			Children: []core.Node{
				navRow(
					locales.NavSettings(cx),
					"sidebar-settings",
					ui.Icon(lucide.Settings, 16, colors.Muted),
					nil,
					func() bool { return route.Get().kind == routeSettings },
					func() { navigateTo(appRoute{kind: routeSettings}, true) },
				),
				core.View{
					Style: core.Style{
						Direction:      core.Row,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifySpaceBetween,
						Padding:        core.Symmetric(2, 8),
						Gap:            8,
					},
					Children: []core.Node{
						ui.Button{
							TextFunc: func() string {
								if cx.Dark() {
									return locales.NavLightTheme(cx)
								}
								return locales.NavDarkTheme(cx)
							},
							Icon: func() *core.SVG {
								if cx.Dark() {
									return lucide.Sun()
								}
								return lucide.Moon()
							},
							Variant: ui.ButtonGhost,
							Size:    ui.SizeSmall,
							TestID:  "theme-toggle",
							OnPress: toggleTheme,
						},
						core.Text{
							ContentFunc: connStatus.Get,
							Style:       core.Style{FontSize: sizes.Micro, FontWeight: ui.Regular},
							StyleFunc:   ui.Colored(colors.Muted),
						},
					},
				},
			},
		},
	}

	rightRailHeader := []core.Node{
		core.Text{
			Content:   locales.NavSessions(cx),
			Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Semibold},
			StyleFunc: ui.Colored(colors.Text),
		},
		core.View{Style: core.Style{FlexGrow: 1}},
		ui.IconButton{
			Icon:     lucide.Plus,
			Label:    locales.NavNewSession(cx),
			Size:     28,
			IconSize: 16,
			TestID:   "rail-new-session",
			OnPress:  createSession,
		},
	}

	rightRailNodes := []core.Node{
		ui.ScrollView{
			Children: []core.Node{
				core.View{
					Style: core.Style{Padding: core.Symmetric(4, 8), Gap: 2},
					Children: []core.Node{
						core.Dynamic(func(cx *core.Scope) core.Node {
							cur := route.Get()
							curBot := resolveDefaultBot()
							curSID := activeSessionID.Get()
							isMainActive := cur.kind == routeChat && cur.sessionID == 0

							items := []core.Node{
								navRow(
									locales.NavMainChat(cx),
									"rail-session-main",
									botAvatarBadge(currentBotName()),
									nil,
									func() bool { return isMainActive },
									func() { navigateTo(appRoute{kind: routeChat, botID: curBot}, true) },
								),
							}
							for _, s := range sessions.Get() {
								if s.Main {
									continue
								}
								sess := s
								title := cmp.Or(strings.TrimSpace(sess.Title), fmt.Sprintf("Session %d", sess.Id))
								items = append(items, navRow(
									title,
									fmt.Sprintf("rail-session-%d", sess.Id),
									ui.Icon(lucide.MessageSquare, 16, colors.Muted),
									nil,
									func() bool {
										return cur.kind == routeChat && (cur.sessionID == sess.Id || (cur.sessionID > 0 && curSID == sess.Id))
									},
									func() {
										navigateTo(appRoute{kind: routeChat, botID: curBot, sessionID: sess.Id}, true)
									},
								))
							}
							return core.View{Style: core.Style{Gap: 2}, Children: items}
						}),
					},
				},
			},
		},
	}

	shell := ui.SidebarShell{
		Variant:       ui.SidebarShellInset,
		ChromeStyle:   func() core.Style { return core.Style{Background: 0} },
		Open:          sidebarOpen.Get,
		OnOpenChange:  sidebarOpen.Set,
		DefaultWidth:  232,
		MinWidth:      180,
		MaxWidth:      360,
		Sidebar:       sidebarBody,
		SidebarFooter: sidebarFooter,
		Header: []core.Node{
			core.Show{
				When: func() bool { return route.Get().kind == routeChat },
				Then: func(_ *core.Scope) core.Node {
					return core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
						Children: []core.Node{
							core.Dynamic(func(_ *core.Scope) core.Node { return botAvatarBadge(currentBotName()) }),
							core.Text{
								ContentFunc: currentBotName,
								Style:       core.Style{FontSize: sizes.Body, FontWeight: ui.Semibold},
								StyleFunc:   ui.Colored(colors.Text),
							},
							core.Text{
								Content:   "/",
								Style:     core.Style{FontSize: sizes.Detail},
								StyleFunc: ui.Colored(colors.Muted),
							},
							core.Text{
								ContentFunc: activeSessionTitle.Get,
								MaxLines:    1,
								Style:       core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium, TextOverflow: core.EllipsizeTail},
								StyleFunc:   ui.Colored(colors.Muted),
							},
						},
					}
				},
			},
			core.Show{
				When: func() bool { return route.Get().kind == routeTaskDetail },
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
						Children: []core.Node{
							ui.Button{
								Text:    locales.NavBoard(cx),
								Icon:    lucide.ArrowLeft,
								Variant: ui.ButtonGhost,
								Size:    ui.SizeSmall,
								TestID:  "header-back-board",
								OnPress: func() { navigateTo(appRoute{kind: routeBoard}, true) },
							},
							core.Text{
								ContentFunc: func() string { return route.Get().taskKey },
								Style:       core.Style{FontSize: sizes.Detail, FontWeight: ui.Semibold},
								StyleFunc:   ui.Colored(colors.Text),
							},
						},
					}
				},
			},
		},
		Actions: []core.Node{
			core.Show{
				When: func() bool { return route.Get().kind == routeChat },
				Then: func(cx *core.Scope) core.Node {
					return ui.IconButton{
						Icon:     lucide.PanelRight,
						Label:    locales.MenuToggleSessions(cx),
						Size:     32,
						IconSize: 16,
						TestID:   "toggle-right-rail",
						OnPress: func() {
							if canDockRightRail.GetUntracked() {
								rightRailOpen.Update(func(open bool) bool { return !open })
							} else {
								sessionsSheetOpen.Set(true)
							}
						},
					}
				},
			},
			core.Show{
				When: func() bool { return route.Get().kind != routeChat },
				Then: func(cx *core.Scope) core.Node {
					return ui.Button{
						Text:    locales.NavChat(cx),
						Icon:    lucide.MessageSquare,
						Variant: ui.ButtonGhost,
						Size:    ui.SizeSmall,
						TestID:  "header-chat",
						OnPress: func() { navigateTo(lastChatRoute.GetUntracked(), true) },
					}
				},
			},
		},
		Content: []core.Node{
			keepAliveWebSurface,
			core.Show{
				When: func() bool { return route.Get().kind == routeBoard },
				Then: func(_ *core.Scope) core.Node { return boardContent },
			},
			core.Show{
				When: func() bool { return route.Get().kind == routeSettings },
				Then: func(_ *core.Scope) core.Node { return settingsContent },
			},
		},
	}

	// Render the right Sessions rail as a sibling of ui.SidebarShell so the
	// center inset card keeps all four rounded corners and both side rails
	// share the exact sidebar surface/vibrancy.
	rightRailPanel := core.Show{
		When: func() bool { return route.Get().kind == routeChat && rightRailOpen.Get() && canDockRightRail.Get() },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "right-sessions-rail",
				Style: core.Style{
					Width:      core.Pt(272),
					FlexShrink: core.NoShrink,
					Height:     core.Pct(100),
					Background: 0,
				},
				StyleFunc: func() core.Style {
					p := core.Edges{Right: 6}
					if sidebarOpen.Get() {
						p.Top = 6
						p.Bottom = 6
					}
					return core.Style{Padding: p}
				},
				Children: []core.Node{
					core.View{
						Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOn},
						Style: core.Style{
							Direction:  core.Row,
							AlignItems: core.AlignCenter,
							Height:     core.Pt(ui.ShellHeaderHeight(cx)),
							Padding:    core.Edges{Left: 8, Right: 8},
							FlexShrink: core.NoShrink,
						},
						Children: rightRailHeader,
					},
					core.View{
						Style:    ui.FillRest,
						Children: rightRailNodes,
					},
				},
			}
		},
	}

	commandDialog := ui.CommandDialog{
		Open: commandOpen.Get,
		OnOpenChange: func(open bool, _ base.Reason) {
			commandOpen.Set(open)
		},
		TestID: "command-dialog",
		Command: ui.Command{
			Label:       locales.NavSearch(cx),
			Placeholder: locales.NavSearchPlaceholder(cx),
			Items: func() []base.CommandItem {
				items := []base.CommandItem{
					{ID: "nav:board", Label: locales.NavBoard(cx), Group: locales.NavWorkspace(cx), Icon: lucide.LayoutDashboard()},
					{ID: "nav:artifacts", Label: locales.Artifacts(cx), Group: locales.NavWorkspace(cx), Icon: lucide.FileText()},
					{ID: "nav:integrations", Label: locales.NavIntegrations(cx), Group: locales.NavWorkspace(cx), Icon: lucide.Blocks()},
					{ID: "nav:settings", Label: locales.NavSettings(cx), Group: locales.NavWorkspace(cx), Icon: lucide.Settings()},
					{ID: "action:theme", Label: locales.NavToggleTheme(cx), Group: locales.NavWorkspace(cx), Icon: lucide.Sun()},
				}
				for _, b := range bots.Get() {
					id := botIDValue(b)
					items = append(items, base.CommandItem{
						ID:    "bot:" + id,
						Label: cmp.Or(b.Name, id),
						Group: locales.NavBots(cx),
						Icon:  lucide.Bot(),
					})
				}
				curBot := resolveDefaultBot()
				for _, s := range sessions.Get() {
					title := cmp.Or(strings.TrimSpace(s.Title), fmt.Sprintf("Session %d", s.Id))
					if s.Main {
						title = locales.NavMainChat(cx)
					}
					sid := s.Id
					if s.Main {
						sid = 0
					}
					items = append(items, base.CommandItem{
						ID:    fmt.Sprintf("session:%s:%d", curBot, sid),
						Label: title,
						Group: locales.NavSessions(cx),
						Icon:  lucide.MessageSquare(),
					})
				}
				return items
			},
			OnSelect: func(id string) {
				commandOpen.Set(false)
				switch {
				case id == "nav:board":
					navigateTo(appRoute{kind: routeBoard}, true)
				case id == "nav:artifacts":
					navigateTo(parseRoute("/artifacts"), true)
				case id == "nav:integrations":
					navigateTo(parseRoute("/integrations"), true)
				case id == "nav:settings":
					navigateTo(appRoute{kind: routeSettings}, true)
				case id == "action:theme":
					toggleTheme()
				case strings.HasPrefix(id, "bot:"):
					navigateTo(appRoute{kind: routeChat, botID: strings.TrimPrefix(id, "bot:")}, true)
				case strings.HasPrefix(id, "session:"):
					rest := strings.TrimPrefix(id, "session:")
					if botID, sidStr, ok := strings.Cut(rest, ":"); ok {
						if sid, err := strconv.ParseInt(sidStr, 10, 64); err == nil {
							navigateTo(appRoute{kind: routeChat, botID: botID, sessionID: sid}, true)
						}
					}
				}
			},
		},
	}

	rootRow := core.View{
		TestID: "dex-desktop-shell",
		Style: core.Style{
			Direction: core.Row,
			FlexGrow:  1,
			Width:     core.Pct(100),
			Height:    core.Pct(100),
		},
		StyleFunc: func() core.Style {
			if desktop.ShowsMaterial(cx) {
				return core.Style{Color: colors.Text()}
			}
			bg := colors.Background()
			if c, ok := cx.Palette().Colors["sidebar"]; ok {
				bg = c
			}
			return core.Style{Background: bg, Color: colors.Text()}
		},
		Children: []core.Node{
			core.View{
				Style:    ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0)}),
				Children: []core.Node{shell},
			},
			rightRailPanel,
		},
	}

	return core.View{
		Style: core.Style{FlexGrow: 1, Width: core.Pct(100), Height: core.Pct(100)},
		Children: []core.Node{
			core.Show{
				When: isMobileLayout.Get,
				Then: buildMobileShell,
				Else: func(_ *core.Scope) core.Node { return rootRow },
			},
			sessionsSheet,
			commandDialog,
		},
	}
}
