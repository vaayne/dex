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
	"github.com/vaayne/dex/experiments/nsgo-hybrid/board"
	"github.com/vaayne/dex/experiments/nsgo-hybrid/settings"
)

func root(cx *core.Scope) core.Node {
	cx.SetTheme(dexTheme())
	ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchAuto, Compact: ui.CompactOff})

	colors := ui.ColorsOf(cx)
	api := newAPIClient()
	appCtx, appCancel := context.WithCancel(cx.Context())
	cx.Cleanup(appCancel)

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
	darkMode := core.NewSignal(cx, cx.Dark())
	chatWidth := core.NewSignal(cx, "centered")
	connStatus := core.NewSignal(cx, "Connecting…")

	bots := core.NewSignalFunc(cx, []BotDTO(nil), func(a, b []BotDTO) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i].ID != b[i].ID || a[i].Name != b[i].Name {
				return false
			}
			var aa, bb int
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
	sessions := core.NewSignalFunc(cx, []SessionDTO(nil), slices.Equal)
	activeSessionID := core.NewSignal(cx, int64(0))
	activeSessionTitle := core.NewSignal(cx, "Main chat")

	tasks := core.NewSignalFunc(cx, []TaskDTO(nil), slices.Equal)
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

	refreshBoard := func() {
		tasksLoading.Set(true)
		tasksError.Set("")
		go func() {
			list, err := api.ListTasks(appCtx)
			att, attErr := api.GetBoardAttention(appCtx)
			cx.Post(func() {
				tasksLoading.Set(false)
				if err != nil {
					tasksError.Set(err.Error())
				} else {
					tasks.Set(list)
				}
				if attErr == nil {
					attentionCount.Set(att.Count())
				}
			})
		}()
	}

	var loadBotSessions func(botID string, preferredSessionID int64)

	resolveDefaultBot := func() string {
		if cur := route.GetUntracked().botID; cur != "" {
			return cur
		}
		if list := bots.GetUntracked(); len(list) > 0 {
			return list[0].ID
		}
		return "default"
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
			// Native settings page renders directly without touching the Web surface.
		case routeTaskDetail:
			lastWebPath.Set(formatRoute(r))
		case routeChat:
			lastChatRoute.Set(r)
			lastWebPath.Set(formatRoute(r))
			loadBotSessions(r.botID, r.sessionID)
		}
	}

	loadBotSessions = func(botID string, preferredSessionID int64) {
		go func() {
			mainSess, mainErr := api.GetMainSession(appCtx, botID)
			list, listErr := api.ListSessions(appCtx, botID)
			cx.Post(func() {
				if mainErr != nil {
					return
				}
				all := make([]SessionDTO, 0, len(list)+1)
				all = append(all, mainSess)
				if listErr == nil {
					for _, s := range list {
						if !s.Main && s.ID != mainSess.ID {
							all = append(all, s)
						}
					}
				}
				sessions.Set(all)

				chosen := mainSess
				if preferredSessionID > 0 {
					if idx := slices.IndexFunc(all, func(s SessionDTO) bool { return s.ID == preferredSessionID }); idx >= 0 {
						chosen = all[idx]
					}
				}
				cur := route.GetUntracked()
				if cur.kind != routeChat || (cur.botID != "" && cur.botID != botID) {
					return
				}
				activeSessionID.Set(chosen.ID)
				title := cmp.Or(strings.TrimSpace(chosen.Title), "New session")
				if chosen.Main {
					title = "Main chat"
				}
				activeSessionTitle.Set(title)
			})
		}()
	}

	refreshBots := func(selectInitial bool) {
		go func() {
			list, err := api.ListBots(appCtx)
			cx.Post(func() {
				if err != nil {
					connStatus.Set("Offline")
					return
				}
				connStatus.Set("Connected")
				bots.Set(list)
				if selectInitial && len(list) > 0 {
					cur := route.GetUntracked()
					if cur.kind == routeBoard {
						refreshBoard()
						return
					}
					if cur.kind == routeSettings || cur.kind == routeTaskDetail {
						return
					}
					botID := cur.botID
					if botID == "" || !slices.ContainsFunc(list, func(b BotDTO) bool { return b.ID == botID }) {
						botID = list[0].ID
						next := appRoute{kind: routeChat, botID: botID, sessionID: cur.sessionID}
						route.Set(next)
						lastWebPath.Set(formatRoute(next))
					}
					loadBotSessions(botID, cur.sessionID)
				}
			})
		}()
	}

	setDark := func(next bool) {
		darkMode.Set(next)
		if next {
			cx.SetAppearance(core.AppearanceDark)
		} else {
			cx.SetAppearance(core.AppearanceLight)
		}
	}

	toggleTheme := func() {
		setDark(!darkMode.GetUntracked())
	}

	createSession := func() {
		botID := resolveDefaultBot()
		go func() {
			created, err := api.CreateSession(appCtx, botID)
			cx.Post(func() {
				if err != nil {
					return
				}
				navigateTo(appRoute{kind: routeChat, botID: botID, sessionID: created.ID}, true)
			})
		}()
	}

	handleShortcut := func(action string) {
		switch action {
		case "search":
			commandOpen.Update(func(open bool) bool { return !open })
		case "toggleSidebar":
			sidebarOpen.Update(func(open bool) bool { return !open })
		case "toggleSessions":
			if route.GetUntracked().kind == routeChat {
				rightRailOpen.Update(func(open bool) bool { return !open })
			}
		case "settings":
			navigateTo(appRoute{kind: routeSettings}, true)
		case "escape":
			if commandOpen.GetUntracked() {
				commandOpen.Set(false)
			}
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

	// Global keyboard shortcuts (also forwarded from the keep-alive Web surface).
	cx.OnKey("mod+k", func() { handleShortcut("search") })
	cx.OnKey("mod+b", func() { handleShortcut("toggleSidebar") })
	cx.OnKey("mod+alt+b", func() { handleShortcut("toggleSessions") })
	cx.OnKey("mod+,", func() { handleShortcut("settings") })
	cx.OnKey("escape", func() { handleShortcut("escape") })

	// Native macOS application menu (ensures Edit copy/paste work in WKWebView too).
	if desktop.IsAvailable(cx) {
		desktop.SetApplicationMenu(cx, []core.MenuItem{
			{Label: "Dex", Items: []core.MenuItem{
				{Label: "About Dex", Role: core.MenuAbout},
				{Separator: true},
				{Label: "Settings…", Shortcut: "mod+,", OnSelect: func() { handleShortcut("settings") }},
				{Separator: true},
				{Role: core.MenuServices},
				{Separator: true},
				{Label: "Hide Dex", Role: core.MenuHide},
				{Role: core.MenuHideOthers},
				{Role: core.MenuShowAll},
				{Separator: true},
				{Label: "Quit Dex", Role: core.MenuQuit, OnSelect: func() { desktop.RequestQuit(cx) }},
			}},
			{Label: "File", Items: []core.MenuItem{
				{Label: "New Session", Shortcut: "mod+n", OnSelect: createSession},
				{Label: "Open Board", Shortcut: "mod+shift+b", OnSelect: func() { navigateTo(appRoute{kind: routeBoard}, true) }},
				{Separator: true},
				{Label: "Close Window", Role: core.MenuClose},
			}},
			{Label: "Edit", Items: []core.MenuItem{
				{Role: core.MenuUndo}, {Role: core.MenuRedo}, {Separator: true},
				{Role: core.MenuCut}, {Role: core.MenuCopy}, {Role: core.MenuPaste},
				{Role: core.MenuPasteAndMatchStyle}, {Role: core.MenuDelete}, {Role: core.MenuSelectAll},
			}},
			{Label: "View", Items: []core.MenuItem{
				{Label: "Search…", Shortcut: "mod+k", OnSelect: func() { handleShortcut("search") }},
				{Label: "Toggle Sidebar", Shortcut: "mod+b", OnSelect: func() { handleShortcut("toggleSidebar") }},
				{Label: "Toggle Sessions", Shortcut: "mod+alt+b", OnSelect: func() { handleShortcut("toggleSessions") }},
				{Separator: true},
				{Role: core.MenuToggleFullScreen},
			}},
			{Role: core.MenuWindowMenu, Items: []core.MenuItem{
				{Role: core.MenuMinimize}, {Role: core.MenuZoom}, {Separator: true}, {Role: core.MenuBringAllToFront},
			}},
		})
	}

	// Browser history Back/Forward synchronization.
	cx.OnAppURLChange(func(change core.AppURLChange) {
		navigateTo(parseRoute(change.URL), false)
	})

	// Initial load + SSE control change stream.
	refreshBots(true)
	refreshBoard()
	api.StreamChanges(appCtx, func() {
		cx.Post(func() {
			connStatus.Set("Connected")
			refreshBots(false)
			refreshBoard()
			if cur := route.GetUntracked(); cur.kind == routeChat && cur.botID != "" {
				loadBotSessions(cur.botID, cur.sessionID)
			}
		})
	}, func() {
		cx.Post(func() {
			refreshBots(false)
			refreshBoard()
			if cur := route.GetUntracked(); cur.kind == routeChat && cur.botID != "" {
				loadBotSessions(cur.botID, cur.sessionID)
			}
		})
	})

	currentBotName := func() string {
		cur := route.Get()
		for _, b := range bots.Get() {
			if b.ID == cur.botID {
				return cmp.Or(b.Name, b.ID)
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
				CornerRadius:   6,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				FlexShrink:     core.NoShrink,
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: colors.Accent()}
			},
			Children: []core.Node{
				ui.Text(initial, 11, ui.Semibold, func() core.Color { return cx.Palette().AccentText }),
			},
		}
	}

	// Custom elevated navigation row matching main's active pill + left terracotta bar.
	navRow := func(label, testID string, leading, trailing core.Node, active func() bool, onPress func()) core.Node {
		return core.View{
			Role:   core.RoleButton,
			TestID: testID,
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          8,
				MinHeight:    core.Pt(34),
				Padding:      core.Edges{Left: 10, Right: 10, Top: 5, Bottom: 5},
				CornerRadius: 10,
				Overflow:     core.Hidden,
			},
			StyleFunc: func() core.Style {
				if active() {
					return core.Style{
						Background:  popoverColor(),
						BorderWidth: 1,
						BorderColor: ui.Alpha(colors.Accent(), 0.16),
						Shadows: []core.BoxShadow{
							{Offset: core.Point{Y: 1}, Blur: 3, Color: ui.Black(0.05)},
						},
					}
				}
				return core.Style{
					Background:  0,
					BorderWidth: 0,
					Hover:       &core.Style{Background: ui.Alpha(colors.Text(), 0.05)},
				}
			},
			OnPress: func(core.PressEvent) { onPress() },
			Children: []core.Node{
				core.Show{
					When: active,
					Then: func(_ *core.Scope) core.Node {
						return core.View{
							Style: core.Style{
								Position:     core.Absolute,
								Left:         core.Pt(0),
								Top:          core.Pt(8),
								Bottom:       core.Pt(8),
								Width:        core.Pt(3),
								CornerRadius: 2,
							},
							StyleFunc: func() core.Style { return core.Style{Background: colors.Accent()} },
						}
					},
				},
				leading,
				core.View{
					Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					Children: []core.Node{
						ui.Textf(func() string { return label }, 13, ui.Medium, func() core.Color {
							if active() {
								return colors.Text()
							}
							return colors.Muted()
						}),
					},
				},
				trailing,
			},
		}
	}

	sectionLabel := func(text string) core.Node {
		return core.View{
			Style: core.Style{Padding: core.Edges{Left: 10, Right: 10, Top: 12, Bottom: 4}},
			Children: []core.Node{
				ui.Text(text, 11, ui.Semibold, colors.Muted),
			},
		}
	}

	searchPill := core.View{
		Style: core.Style{Padding: core.Edges{Left: 10, Right: 10, Top: 2, Bottom: 8}},
		Children: []core.Node{
			core.View{
				Role:   core.RoleButton,
				TestID: "sidebar-search",
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          8,
					Height:       core.Pt(34),
					Padding:      core.Symmetric(0, 10),
					CornerRadius: 10,
					BorderWidth:  1,
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Background:  popoverColor(),
						BorderColor: colors.Border(),
						Shadows: []core.BoxShadow{
							{Offset: core.Point{Y: 1}, Blur: 2, Color: ui.Black(0.04)},
						},
						Hover: &core.Style{BorderColor: colors.Accent()},
					}
				},
				OnPress: func(core.PressEvent) { commandOpen.Set(true) },
				Children: []core.Node{
					core.Icon{SVG: lucide.Search(), Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink}, StyleFunc: func() core.Style { return core.Style{Color: colors.Muted()} }},
					ui.Text("Search", 13, ui.Regular, colors.Muted),
					ui.Spacer{},
					core.View{
						Style: core.Style{
							Padding:      core.Symmetric(2, 6),
							CornerRadius: 5,
						},
						StyleFunc: func() core.Style {
							return core.Style{Background: ui.Alpha(colors.Text(), 0.06)}
						},
						Children: []core.Node{
							ui.Text("⌘K", 11, ui.Medium, colors.Muted),
						},
					},
				},
			},
		},
	}

	sidebarNodes := []core.Node{
		searchPill,
		ui.ScrollView{
			Children: []core.Node{
				core.View{
					Style: core.Style{Padding: core.Edges{Left: 10, Right: 10, Bottom: 8}, Gap: 2},
					Children: []core.Node{
						core.Dynamic(func(_ *core.Scope) core.Node {
							var attBadge core.Node
							if n := attentionCount.Get(); n > 0 {
								attBadge = ui.Badge{Text: fmt.Sprintf("%d", n), Variant: ui.BadgeWarn}
							}
							items := []core.Node{
								navRow(
									"Board",
									"sidebar-board",
									core.Icon{SVG: lucide.LayoutDashboard(), Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.NoShrink}, StyleFunc: func() core.Style { return core.Style{Color: colors.Muted()} }},
									attBadge,
									func() bool {
										k := route.Get().kind
										return k == routeBoard || k == routeTaskDetail
									},
									func() { navigateTo(appRoute{kind: routeBoard}, true) },
								),
								sectionLabel("Bots"),
							}
							for _, b := range bots.Get() {
								bot := b
								var trailing core.Node
								if bot.Activity != nil && bot.Activity.ActiveSessions > 0 {
									trailing = core.View{
										Style:     core.Style{Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4},
										StyleFunc: func() core.Style { return core.Style{Background: colors.Up()} },
									}
								}
								name := cmp.Or(bot.Name, bot.ID)
								items = append(items, navRow(
									name,
									"sidebar-bot-"+bot.ID,
									botAvatarBadge(name),
									trailing,
									func() bool {
										cur := route.Get()
										return cur.kind == routeChat && cur.botID == bot.ID
									},
									func() { navigateTo(appRoute{kind: routeChat, botID: bot.ID}, true) },
								))
							}
							return core.View{Style: core.Style{Gap: 2}, Children: items}
						}),
					},
				},
			},
		},
	}

	sidebarFooter := []core.Node{
		core.View{
			Style: core.Style{Width: core.Pct(100), Gap: 4, Padding: core.Symmetric(4, 2)},
			Children: []core.Node{
				navRow(
					"Settings",
					"sidebar-settings",
					core.Icon{SVG: lucide.Settings(), Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.NoShrink}, StyleFunc: func() core.Style { return core.Style{Color: colors.Muted()} }},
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
								if darkMode.Get() {
									return "Light"
								}
								return "Dark"
							},
							Icon: func() *core.SVG {
								if darkMode.Get() {
									return lucide.Sun()
								}
								return lucide.Moon()
							},
							Variant: ui.ButtonGhost,
							Size:    ui.SizeSmall,
							TestID:  "theme-toggle",
							OnPress: toggleTheme,
						},
						ui.Textf(connStatus.Get, 11, ui.Regular, colors.Muted),
					},
				},
				core.Show{
					When: func() bool { return loadTimingsSummary() != "" },
					Then: func(_ *core.Scope) core.Node {
						return core.View{
							Style:    core.Style{Padding: core.Edges{Left: 10, Right: 8}},
							Children: []core.Node{ui.Text(loadTimingsSummary(), 11, ui.Regular, colors.Faint)},
						}
					},
				},
			},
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
		Error: func(_ *core.Scope, err error, retry func()) core.Node {
			return core.View{
				Style:    core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 12},
				Children: []core.Node{ui.Text(err.Error(), 13, ui.Regular, colors.Danger), ui.Button{Text: "Retry", OnPress: retry}},
			}
		},
		Content: func(cx *core.Scope) core.Node {
			return board.Page(cx, board.Props{
				Tasks: func() []board.Task {
					src := tasks.Get()
					out := make([]board.Task, 0, len(src))
					for _, t := range src {
						out = append(out, board.Task{
							ID:                   t.ID,
							Key:                  t.Key,
							Title:                t.Title,
							Status:               t.Status,
							AssigneeBotID:        t.AssigneeBotID,
							Blocked:              t.Blocked,
							ResponsibleSessionID: t.ResponsibleSessionID,
							AttentionReason:      t.AttentionReason,
						})
					}
					return out
				},
				Bots: func() []board.Bot {
					src := bots.Get()
					out := make([]board.Bot, 0, len(src))
					for _, b := range src {
						out = append(out, board.Bot{ID: b.ID, Name: b.Name})
					}
					return out
				},
				Filter:    boardFilter.Get,
				OnFilter:  boardFilter.Set,
				Loading:   tasksLoading.Get,
				Error:     tasksError.Get,
				OnRefresh: refreshBoard,
				Attention: attentionCount.Get,
				OnOpenTask: func(t board.Task) {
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
		Error: func(_ *core.Scope, err error, retry func()) core.Node {
			return core.View{
				Style:    core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 12},
				Children: []core.Node{ui.Text(err.Error(), 13, ui.Regular, colors.Danger), ui.Button{Text: "Retry", OnPress: retry}},
			}
		},
		Content: func(cx *core.Scope) core.Node {
			return settings.Page(cx, settings.Props{
				Dark:        darkMode.Get,
				OnSetDark:   setDark,
				ChatWidth:   chatWidth.Get,
				OnSetWidth:  chatWidth.Set,
				APIOrigin:   apiOrigin(),
				ConnStatus:  connStatus.Get,
				BotCount:    func() int { return len(bots.Get()) },
				LoadTimings: loadTimingsSummary(),
			})
		},
	}

	isMobile := cx.Env().OS() == core.OSIOS || cx.Env().OS() == core.OSAndroid
	if isMobile {
		tabIndex := func() int {
			switch route.Get().kind {
			case routeBoard:
				return 1
			case routeSettings:
				return 2
			case routeChat, routeTaskDetail:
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
										ui.Textf(currentBotName, 15, ui.Semibold, colors.Text),
										ui.Text("/", 13, ui.Regular, colors.Muted),
										core.View{
											Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
											Children: []core.Node{
												ui.Textf(activeSessionTitle.Get, 14, ui.Medium, colors.Muted),
											},
										},
									},
								}
							},
						},
						core.Show{
							When: func() bool { return route.Get().kind == routeTaskDetail },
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
										ui.Button{
											Text:    "Board",
											Icon:    lucide.ArrowLeft,
											Variant: ui.ButtonGhost,
											Size:    ui.SizeSmall,
											TestID:  "mobile-back-board",
											OnPress: func() { navigateTo(appRoute{kind: routeBoard}, true) },
										},
										ui.Text("/", 13, ui.Regular, colors.Muted),
										ui.Textf(func() string { return route.Get().taskKey }, 14, ui.Semibold, colors.Text),
									},
								}
							},
						},
						core.Show{
							When: func() bool { return route.Get().kind == routeChat },
							Then: func(_ *core.Scope) core.Node {
								return ui.IconButton{
									Icon:     lucide.PanelRight,
									Label:    "Sessions",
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

		sessionsSheet := ui.Sheet{
			Open:         sessionsSheetOpen.Get,
			OnClose:      func() { sessionsSheetOpen.Set(false) },
			CloseOnSwipe: true,
			Label:        "Sessions",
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
						ui.Text("Sessions", 17, ui.Semibold, colors.Text),
						ui.Button{
							Text:    "New session",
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
					Style: core.Style{MaxHeight: core.Pt(380)},
					Children: []core.Node{
						ui.ScrollView{
							Children: []core.Node{
								core.Dynamic(func(_ *core.Scope) core.Node {
									cur := route.Get()
									curBot := resolveDefaultBot()
									curSID := activeSessionID.Get()
									isMainActive := cur.kind == routeChat && cur.sessionID == 0

									var items []core.Node
									if botList := bots.Get(); len(botList) > 1 {
										items = append(items, sectionLabel("Bots"))
										for _, b := range botList {
											bot := b
											name := cmp.Or(bot.Name, bot.ID)
											items = append(items, navRow(
												name,
												"sheet-bot-"+bot.ID,
												botAvatarBadge(name),
												nil,
												func() bool { return curBot == bot.ID },
												func() {
													sessionsSheetOpen.Set(false)
													navigateTo(appRoute{kind: routeChat, botID: bot.ID}, true)
												},
											))
										}
									}

									items = append(items, sectionLabel("Sessions"))
									items = append(items, navRow(
										"Main chat",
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
										title := cmp.Or(strings.TrimSpace(sess.Title), fmt.Sprintf("Session %d", sess.ID))
										items = append(items, navRow(
											title,
											fmt.Sprintf("sheet-session-%d", sess.ID),
											core.Icon{SVG: lucide.MessageSquare(), Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.NoShrink}, StyleFunc: func() core.Style { return core.Style{Color: colors.Muted()} }},
											nil,
											func() bool {
												return cur.kind == routeChat && (cur.sessionID == sess.ID || (cur.sessionID > 0 && curSID == sess.ID))
											},
											func() {
												sessionsSheetOpen.Set(false)
												navigateTo(appRoute{kind: routeChat, botID: curBot, sessionID: sess.ID}, true)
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

		tabs := ui.TabShell{
			Selected: tabIndex,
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
			Label:  "Navigation",
			TestID: "mobile-tab-shell",
			Tabs: []ui.ShellTab{
				{
					Text:       "Chat",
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
								core.View{
									Style: ui.FillRest.Merge(core.Style{Width: core.Pct(100), MinHeight: core.Pt(0)}),
									Children: []core.Node{
										webSurfacePane(cx, webSurfaceProps{
											Path:       lastWebPath.Get,
											Dark:       darkMode.Get,
											ChatWidth:  chatWidth.Get,
											OnNavigate: handleSurfaceNavigate,
											OnExternal: func(u string) { cx.OpenURL(u, nil) },
											OnShortcut: handleShortcut,
										}),
									},
								},
							},
						}
					},
				},
				{
					Text:       "Board",
					SystemIcon: "square.grid.2x2.fill",
					Icon:       lucide.LayoutDashboard,
					TestID:     "tab-board",
					Badge: func() mobile.TabBadge {
						if n := attentionCount.Get(); n > 0 {
							return mobile.TabBadge{Text: fmt.Sprintf("%d", n)}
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
					Text:       "Settings",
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
			Style: core.Style{FlexGrow: 1, Width: core.Pct(100), Height: core.Pct(100)},
			Children: []core.Node{
				tabs,
				sessionsSheet,
			},
		}
	}

	// Keep-alive Web surface: stays mounted permanently in the DOM / WKWebView
	// and hides via DisplayNone while native Board or Settings is active.
	keepAliveWebSurface := core.View{
		StyleFunc: func() core.Style {
			if route.Get().isWebSurface() {
				return ui.FillRest.Merge(core.Style{Width: core.Pct(100), MinHeight: core.Pt(0)})
			}
			return core.Style{Display: core.DisplayNone}
		},
		Children: []core.Node{
			webSurfacePane(cx, webSurfaceProps{
				Path:       lastWebPath.Get,
				Dark:       darkMode.Get,
				ChatWidth:  chatWidth.Get,
				OnNavigate: handleSurfaceNavigate,
				OnExternal: func(u string) { cx.OpenURL(u, nil) },
				OnShortcut: handleShortcut,
			}),
		},
	}

	rightRailHeader := []core.Node{
		ui.Text("Sessions", 13, ui.Semibold, colors.Text),
		ui.Spacer{},
		ui.IconButton{
			Icon:     lucide.Plus,
			Label:    "New session",
			Size:     28,
			IconSize: 15,
			TestID:   "new-session",
			OnPress:  createSession,
		},
	}

	rightRailNodes := []core.Node{
		ui.ScrollView{
			Children: []core.Node{
				core.View{
					Style: core.Style{Padding: core.Edges{Left: 6, Right: 8, Top: 4, Bottom: 12}, Gap: 2},
					Children: []core.Node{
						core.Dynamic(func(_ *core.Scope) core.Node {
							cur := route.Get()
							curBot := cur.botID
							curSID := activeSessionID.Get()
							list := sessions.Get()
							isMainActive := cur.kind == routeChat && cur.sessionID == 0

							rows := []core.Node{
								navRow(
									"Main chat",
									"rail-session-main",
									botAvatarBadge(currentBotName()),
									nil,
									func() bool { return isMainActive },
									func() { navigateTo(appRoute{kind: routeChat, botID: curBot}, true) },
								),
							}

							var recents []core.Node
							for _, s := range list {
								if s.Main {
									continue
								}
								sess := s
								title := cmp.Or(strings.TrimSpace(sess.Title), fmt.Sprintf("Session %d", sess.ID))
								recents = append(recents, navRow(
									title,
									fmt.Sprintf("rail-session-%d", sess.ID),
									core.Icon{SVG: lucide.MessageSquare(), Style: core.Style{Width: core.Pt(15), Height: core.Pt(15), FlexShrink: core.NoShrink}, StyleFunc: func() core.Style { return core.Style{Color: colors.Muted()} }},
									nil,
									func() bool {
										return cur.kind == routeChat && (cur.sessionID == sess.ID || (cur.sessionID > 0 && curSID == sess.ID))
									},
									func() { navigateTo(appRoute{kind: routeChat, botID: curBot, sessionID: sess.ID}, true) },
								))
							}
							if len(recents) > 0 {
								rows = append(rows, sectionLabel("Recent"))
								rows = append(rows, recents...)
							}
							return core.View{Style: core.Style{Gap: 2}, Children: rows}
						}),
					},
				},
			},
		},
	}

	shell := ui.SidebarShell{
		Variant:       ui.SidebarShellInset,
		ChromeStyle:   func() core.Style { return core.Style{} },
		Open:          sidebarOpen.Get,
		OnOpenChange:  sidebarOpen.Set,
		ToggleLabel:   "Toggle sidebar",
		DefaultWidth:  240,
		MinWidth:      180,
		MaxWidth:      360,
		ResizeLabel:   "Resize sidebar",
		Sidebar:       sidebarNodes,
		SidebarFooter: sidebarFooter,
		Header: []core.Node{
			core.Show{
				When: func() bool { return route.Get().kind == routeChat },
				Then: func(_ *core.Scope) core.Node {
					return core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
						Children: []core.Node{
							core.Dynamic(func(_ *core.Scope) core.Node { return botAvatarBadge(currentBotName()) }),
							ui.Textf(currentBotName, 14, ui.Semibold, colors.Text),
							ui.Text("/", 13, ui.Regular, colors.Muted),
							ui.Textf(activeSessionTitle.Get, 14, ui.Semibold, colors.Text),
						},
					}
				},
			},
			core.Show{
				When: func() bool { return route.Get().kind == routeTaskDetail },
				Then: func(_ *core.Scope) core.Node {
					return core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
						Children: []core.Node{
							ui.Button{
								Text:    "Board",
								Icon:    lucide.ArrowLeft,
								Variant: ui.ButtonGhost,
								Size:    ui.SizeSmall,
								TestID:  "header-back-board",
								OnPress: func() { navigateTo(appRoute{kind: routeBoard}, true) },
							},
							ui.Text("/", 13, ui.Regular, colors.Muted),
							ui.Textf(func() string { return route.Get().taskKey }, 14, ui.Semibold, colors.Text),
						},
					}
				},
			},
		},
		Actions: []core.Node{
			core.Show{
				When: func() bool { return route.Get().kind == routeChat },
				Then: func(_ *core.Scope) core.Node {
					return ui.IconButton{
						Icon:     lucide.PanelRight,
						Label:    "Toggle sessions",
						Size:     32,
						IconSize: 16.25,
						TestID:   "toggle-sessions",
						OnPress: func() {
							rightRailOpen.Update(func(open bool) bool { return !open })
						},
					}
				},
			},
			core.Show{
				When: func() bool {
					k := route.Get().kind
					return k == routeBoard || k == routeSettings
				},
				Then: func(_ *core.Scope) core.Node {
					return ui.Button{
						Text:    "Chat",
						Icon:    lucide.MessageSquare,
						Variant: ui.ButtonGhost,
						Size:    ui.SizeSmall,
						TestID:  "header-chat",
						OnPress: func() {
							navigateTo(appRoute{kind: routeChat, botID: resolveDefaultBot()}, true)
						},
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
	// share the exact macOS WindowMaterialSidebar vibrancy (or sidebar fill on Web).
	rightRailPanel := core.Show{
		When: func() bool { return route.Get().kind == routeChat && rightRailOpen.Get() },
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
					p := core.Edges{Right: 5}
					if sidebarOpen.Get() {
						p.Top = 5
						p.Bottom = 5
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
			Label:       "Search Dex",
			Placeholder: "Search bots, sessions, or commands…",
			Items: func() []base.CommandItem {
				items := []base.CommandItem{
					{ID: "nav:board", Label: "Board", Group: "Workspace", Icon: lucide.LayoutDashboard()},
					{ID: "nav:settings", Label: "Settings", Group: "Workspace", Icon: lucide.Settings()},
					{ID: "action:theme", Label: "Toggle Light / Dark Theme", Group: "Actions", Icon: lucide.Sun()},
				}
				for _, b := range bots.Get() {
					items = append(items, base.CommandItem{
						ID:    "bot:" + b.ID,
						Label: cmp.Or(b.Name, b.ID),
						Group: "Bots",
						Icon:  lucide.Bot(),
					})
				}
				curBot := resolveDefaultBot()
				for _, s := range sessions.Get() {
					title := cmp.Or(strings.TrimSpace(s.Title), fmt.Sprintf("Session %d", s.ID))
					if s.Main {
						title = "Main chat"
					}
					sid := s.ID
					if s.Main {
						sid = 0
					}
					items = append(items, base.CommandItem{
						ID:    fmt.Sprintf("session:%s:%d", curBot, sid),
						Label: title,
						Group: "Sessions",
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
				Style:    ui.FillRest,
				Children: []core.Node{shell},
			},
			rightRailPanel,
		},
	}

	return core.View{
		Style: core.Style{FlexGrow: 1, Width: core.Pct(100), Height: core.Pct(100)},
		Children: []core.Node{
			rootRow,
			commandDialog,
		},
	}
}
