package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"uuid"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/vaayne/dex/experiments/nsgo-hybrid/board"
)

type draftKey struct {
	botID     string
	sessionID int64
}

type draftState struct {
	text      string
	requestID string
}

func root(cx *core.Scope) core.Node {
	cx.SetTheme(dexTheme())
	ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchAuto, Compact: ui.CompactOff})

	colors := ui.ColorsOf(cx)
	api := newAPIClient()
	appCtx, appCancel := context.WithCancel(cx.Context())
	cx.Cleanup(appCancel)

	initialRoute := parseRoute(cx.AppURL())

	route := core.NewSignal(cx, initialRoute)
	sidebarOpen := core.NewSignal(cx, true)
	rightRailOpen := core.NewSignal(cx, true)
	commandOpen := core.NewSignal(cx, false)
	darkMode := core.NewSignal(cx, cx.Dark())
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
	activeSessionTitle := core.NewSignal(cx, "Main")

	tasks := core.NewSignalFunc(cx, []TaskDTO(nil), slices.Equal)
	tasksLoading := core.NewSignal(cx, false)
	tasksError := core.NewSignal(cx, "")
	boardFilter := core.NewSignal(cx, "")
	attentionCount := core.NewSignal(cx, 0)

	transcriptGen := core.NewSignal(cx, uint64(0))
	transcriptFrame := core.NewSignalFunc(cx, transcriptFrameMsg{Type: "frame"}, func(_, _ transcriptFrameMsg) bool {
		return false
	})
	running := core.NewSignal(cx, false)
	runTarget := core.NewSignal(cx, "")

	drafts := map[draftKey]*draftState{}
	composerText := core.NewSignal(cx, "")
	composerFocused := core.NewSignal(cx, false)
	sendBusy := core.NewSignal(cx, false)
	sendError := core.NewSignal(cx, "")

	popoverColor := func() core.Color {
		if c, ok := cx.Palette().Colors["popover"]; ok {
			return c
		}
		return colors.Surface()
	}

	var streamCancel context.CancelFunc
	var streamedBot string
	var streamedSession int64
	var state transcriptState

	cx.Cleanup(func() {
		if streamCancel != nil {
			streamCancel()
		}
	})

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

	saveDraft := func(botID string, sid int64, text string) {
		if botID == "" || sid <= 0 {
			return
		}
		key := draftKey{botID: botID, sessionID: sid}
		d, ok := drafts[key]
		if !ok {
			d = &draftState{}
			drafts[key] = d
		}
		if d.text != text {
			d.text = text
			d.requestID = ""
		}
	}

	loadDraft := func(botID string, sid int64) string {
		if d, ok := drafts[draftKey{botID: botID, sessionID: sid}]; ok {
			return d.text
		}
		return ""
	}

	publishFrame := func() {
		transcriptFrame.Set(transcriptFrameMsg{
			Type:       "frame",
			Generation: transcriptGen.GetUntracked(),
			BotID:      streamedBot,
			SessionID:  streamedSession,
			Items:      state.rawItems(),
			Running:    state.running,
			Dark:       darkMode.GetUntracked(),
			ChatWidth:  "centered",
		})
	}

	startTranscriptStream := func(botID string, sid int64) {
		if botID == "" || sid <= 0 {
			return
		}
		if streamedBot == botID && streamedSession == sid && streamCancel != nil {
			return
		}
		if streamCancel != nil {
			streamCancel()
		}
		streamedBot, streamedSession = botID, sid
		state = transcriptState{}
		transcriptGen.Update(func(n uint64) uint64 { return n + 1 })
		running.Set(false)
		runTarget.Set("")
		publishFrame()

		streamCtx, cancel := context.WithCancel(appCtx)
		streamCancel = cancel
		api.StreamTranscript(streamCtx, botID, sid, func(kind string, raw []byte) {
			cx.Post(func() {
				if streamCtx.Err() != nil {
					return
				}
				if state.apply(kind, raw) {
					running.Set(state.running)
					runTarget.Set(state.runTarget)
					publishFrame()
				}
			})
		}, func(err error) {
			if err != nil {
				cx.Post(func() {
					if streamCtx.Err() == nil {
						connStatus.Set("Reconnecting…")
					}
				})
			}
		})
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

	navigateTo := func(r appRoute, push bool) {
		prev := route.GetUntracked()
		if prev.kind == routeChat && streamedBot != "" && streamedSession > 0 {
			saveDraft(streamedBot, streamedSession, composerText.GetUntracked())
		}
		sendError.Set("")
		route.Set(r)
		syncURL(r, push)

		if r.kind == routeBoard {
			refreshBoard()
			return
		}

		targetBot := r.botID
		if targetBot == "" {
			if list := bots.GetUntracked(); len(list) > 0 {
				targetBot = list[0].ID
			}
		}
		if targetBot != "" {
			loadBotSessions(targetBot, r.sessionID)
		}
	}

	loadBotSessions = func(botID string, preferredSessionID int64) {
		go func() {
			mainSess, mainErr := api.GetMainSession(appCtx, botID)
			list, listErr := api.ListSessions(appCtx, botID)
			cx.Post(func() {
				if mainErr != nil {
					sendError.Set(fmt.Sprintf("Load session failed: %v", mainErr))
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
				if cur := route.GetUntracked(); cur.kind != routeChat || (cur.botID != "" && cur.botID != botID) {
					return
				}
				activeSessionID.Set(chosen.ID)
				title := cmp.Or(strings.TrimSpace(chosen.Title), "New session")
				if chosen.Main {
					title = "Main"
				}
				activeSessionTitle.Set(title)
				composerText.Set(loadDraft(botID, chosen.ID))
				startTranscriptStream(botID, chosen.ID)
				syncURL(appRoute{kind: routeChat, botID: botID, sessionID: func() int64 {
					if chosen.Main {
						return 0
					}
					return chosen.ID
				}()}, false)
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
					botID := cur.botID
					if botID == "" || !slices.ContainsFunc(list, func(b BotDTO) bool { return b.ID == botID }) {
						botID = list[0].ID
						route.Set(appRoute{kind: routeChat, botID: botID, sessionID: cur.sessionID})
					}
					loadBotSessions(botID, cur.sessionID)
				}
			})
		}()
	}

	toggleTheme := func() {
		next := !darkMode.GetUntracked()
		darkMode.Set(next)
		if next {
			cx.SetAppearance(core.AppearanceDark)
		} else {
			cx.SetAppearance(core.AppearanceLight)
		}
		publishFrame()
	}

	abortRun := func() {
		botID := route.GetUntracked().botID
		sid := activeSessionID.GetUntracked()
		target := runTarget.GetUntracked()
		if botID == "" || sid <= 0 || !running.GetUntracked() {
			return
		}
		go func() {
			if err := api.AbortSession(appCtx, botID, sid, target); err != nil {
				cx.Post(func() { sendError.Set(fmt.Sprintf("Stop failed: %v", err)) })
			}
		}()
	}

	sendMessage := func() {
		botID := route.GetUntracked().botID
		sid := activeSessionID.GetUntracked()
		text := strings.TrimSpace(composerText.GetUntracked())
		if botID == "" || sid <= 0 || text == "" || sendBusy.GetUntracked() {
			return
		}
		saveDraft(botID, sid, composerText.GetUntracked())
		d := drafts[draftKey{botID: botID, sessionID: sid}]
		if d.requestID == "" {
			d.requestID = uuid.NewV7().String()
		}
		reqID := d.requestID
		sendBusy.Set(true)
		sendError.Set("")
		go func() {
			err := api.SendMessage(appCtx, botID, sid, MessageInputDTO{ID: reqID, Text: text})
			cx.Post(func() {
				sendBusy.Set(false)
				if err != nil {
					sendError.Set(fmt.Sprintf("Send failed: %v", err))
					return
				}
				if d.requestID == reqID {
					d.text = ""
					d.requestID = ""
				}
				if route.GetUntracked().botID == botID && activeSessionID.GetUntracked() == sid {
					composerText.Set("")
				}
			})
		}()
	}

	createSession := func() {
		botID := route.GetUntracked().botID
		if botID == "" {
			if list := bots.GetUntracked(); len(list) > 0 {
				botID = list[0].ID
			}
		}
		if botID == "" {
			return
		}
		go func() {
			created, err := api.CreateSession(appCtx, botID)
			cx.Post(func() {
				if err != nil {
					sendError.Set(fmt.Sprintf("Create session failed: %v", err))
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
		case "escape":
			if commandOpen.GetUntracked() {
				commandOpen.Set(false)
			} else if running.GetUntracked() {
				abortRun()
			}
		}
	}

	handleTranscriptNavigate := func(rawPath string) {
		parsed := parseRoute(rawPath)
		navigateTo(parsed, true)
	}

	// Global keyboard shortcuts (also forwarded from Transcript WebView/Shadow DOM).
	cx.OnKey("mod+k", func() { handleShortcut("search") })
	cx.OnKey("mod+b", func() { handleShortcut("toggleSidebar") })
	cx.OnKey("mod+alt+b", func() { handleShortcut("toggleSessions") })
	cx.OnKey("escape", func() { handleShortcut("escape") })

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
		})
	}, func() {
		cx.Post(func() {
			refreshBots(false)
			refreshBoard()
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

	sidebarNodes := []core.Node{
		core.View{
			Style: core.Style{Padding: core.Edges{Left: 8, Right: 8, Top: 4, Bottom: 8}},
			Children: []core.Node{
				ui.Button{
					Text:     "Search",
					Icon:     lucide.Search,
					Shortcut: "mod+k",
					Variant:  ui.ButtonSecondary,
					Style:    core.Style{Width: core.Pct(100)},
					TestID:   "sidebar-search",
					OnPress:  func() { commandOpen.Set(true) },
				},
			},
		},
		core.Dynamic(func(_ *core.Scope) core.Node {
			cur := route.Get()
			selected := ""
			if cur.kind == routeBoard {
				selected = "workspace:board"
			} else if cur.botID != "" {
				selected = "bot:" + cur.botID
			}

			var attBadge core.Node
			if n := attentionCount.Get(); n > 0 {
				attBadge = ui.Badge{Text: fmt.Sprintf("%d", n), Variant: ui.BadgeWarn}
			}

			botItems := make([]ui.SidebarItem, 0, len(bots.Get()))
			for _, b := range bots.Get() {
				var trailing core.Node
				if b.Activity != nil && b.Activity.ActiveSessions > 0 {
					trailing = core.View{
						Style:     core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4},
						StyleFunc: func() core.Style { return core.Style{Background: colors.Up()} },
					}
				}
				botItems = append(botItems, ui.SidebarItem{
					ID:       "bot:" + b.ID,
					Text:     cmp.Or(b.Name, b.ID),
					Icon:     lucide.Bot,
					Trailing: trailing,
					TestID:   "sidebar-bot-" + b.ID,
				})
			}

			return ui.Sidebar{
				Selected: func() string { return selected },
				OnSelect: func(id string) {
					if id == "workspace:board" {
						navigateTo(appRoute{kind: routeBoard}, true)
						return
					}
					if botID, ok := strings.CutPrefix(id, "bot:"); ok {
						navigateTo(appRoute{kind: routeChat, botID: botID}, true)
					}
				},
				Sections: []ui.SidebarSection{
					{
						Title: "Workspace",
						Items: []ui.SidebarItem{
							{ID: "workspace:board", Text: "Board", Icon: lucide.LayoutDashboard, Trailing: attBadge, TestID: "sidebar-board"},
						},
					},
					{
						Title: "Bots",
						Items: botItems,
					},
				},
			}
		}),
	}

	sidebarFooter := []core.Node{
		core.View{
			Style: core.Style{Width: core.Pct(100), Gap: 6, Padding: core.Symmetric(4, 8)},
			Children: []core.Node{
				core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 8},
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
						return ui.Text(loadTimingsSummary(), 11, ui.Regular, colors.Faint)
					},
				},
			},
		},
	}

	chatContent := core.View{
		Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Width: core.Pct(100)},
		Children: []core.Node{
			// Hybrid Transcript surface: WKWebView on macOS, inline Shadow DOM via core.Native on Web.
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Width: core.Pct(100)},
				Children: []core.Node{transcriptPane(cx, transcriptPaneProps{
					Frame:      transcriptFrame.Get,
					Dark:       darkMode.Get,
					OnNavigate: handleTranscriptNavigate,
					OnExternal: func(u string) { cx.OpenURL(u, nil) },
					OnShortcut: handleShortcut,
				})},
			},

			// Native NSGo Composer.
			core.View{
				Style: core.Style{
					Width:     core.Pct(100),
					MaxWidth:  core.Pt(760),
					AlignSelf: core.AlignCenter,
					Padding:   core.Edges{Left: 16, Right: 16, Top: 8, Bottom: 16},
					Gap:       6,
				},
				Children: []core.Node{
					core.Show{
						When: func() bool { return sendError.Get() != "" },
						Then: func(_ *core.Scope) core.Node {
							return ui.Textf(sendError.Get, 12, ui.Regular, colors.Danger)
						},
					},
					core.View{
						Style: core.Style{
							Direction:    core.Row,
							AlignItems:   core.AlignEnd,
							Gap:          8,
							Padding:      core.All(8),
							CornerRadius: 20,
							BorderWidth:  1,
						},
						StyleFunc: func() core.Style {
							border := colors.Border()
							if composerFocused.Get() {
								border = colors.Accent()
							}
							return core.Style{Background: popoverColor(), BorderColor: border}
						},
						Children: []core.Node{
							core.Input{
								Value:       composerText.Get,
								Placeholder: "Message your bot…",
								Multiline:   true,
								TestID:      "composer-input",
								Style: core.Style{
									FlexGrow:   1,
									FlexShrink: core.Shrink(1),
									MinHeight:  core.Pt(36),
									MaxHeight:  core.Pt(140),
									Padding:    core.Symmetric(8, 10),
									FontSize:   14,
								},
								StyleFunc: func() core.Style {
									return core.Style{
										Color:            colors.Text(),
										PlaceholderColor: colors.Faint(),
										SelectionColor:   cx.Palette().Selection,
										CaretColor:       colors.Accent(),
									}
								},
								OnFocus: func() { composerFocused.Set(true) },
								OnBlur:  func() { composerFocused.Set(false) },
								OnChange: func(text string) {
									composerText.Set(text)
									saveDraft(route.GetUntracked().botID, activeSessionID.GetUntracked(), text)
								},
								SubmitBehavior: core.SubmitBehaviorSubmit,
								OnSubmit: func(string) {
									sendMessage()
								},
							},
							core.Show{
								When: running.Get,
								Then: func(_ *core.Scope) core.Node {
									return ui.Button{
										Text:    "Stop",
										Icon:    lucide.Square,
										Variant: ui.ButtonDanger,
										TestID:  "composer-stop",
										OnPress: abortRun,
									}
								},
								Else: func(_ *core.Scope) core.Node {
									return ui.Button{
										Text:     "Send",
										Icon:     lucide.Send,
										Variant:  ui.ButtonPrimary,
										TestID:   "composer-send",
										Busy:     sendBusy.Get,
										Disabled: func() bool { return strings.TrimSpace(composerText.Get()) == "" },
										OnPress:  sendMessage,
									}
								},
							},
						},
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
					navigateTo(appRoute{kind: routeChat, botID: t.AssigneeBotID, sessionID: t.ResponsibleSessionID}, true)
				},
			})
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
		core.Dynamic(func(_ *core.Scope) core.Node {
			curBot := route.Get().botID
			curSID := activeSessionID.Get()
			list := sessions.Get()

			selected := "session:main"
			var recentItems []ui.SidebarItem
			for _, s := range list {
				if s.Main {
					continue
				}
				if s.ID == curSID {
					selected = fmt.Sprintf("session:%d", s.ID)
				}
				title := cmp.Or(strings.TrimSpace(s.Title), fmt.Sprintf("Session %d", s.ID))
				recentItems = append(recentItems, ui.SidebarItem{
					ID:     fmt.Sprintf("session:%d", s.ID),
					Text:   title,
					Icon:   lucide.MessageSquare,
					TestID: fmt.Sprintf("rail-session-%d", s.ID),
				})
			}

			railSections := []ui.SidebarSection{
				{
					Items: []ui.SidebarItem{
						{
							ID:     "session:main",
							Text:   "Main chat",
							Icon:   lucide.MessageSquare,
							TestID: "rail-session-main",
						},
					},
				},
			}
			if len(recentItems) > 0 {
				railSections = append(railSections, ui.SidebarSection{
					Title: "Recent",
					Items: recentItems,
				})
			}

			return ui.Sidebar{
				Selected: func() string { return selected },
				OnSelect: func(id string) {
					if id == "session:main" {
						navigateTo(appRoute{kind: routeChat, botID: curBot}, true)
						return
					}
					if sidStr, ok := strings.CutPrefix(id, "session:"); ok {
						if sid, err := strconv.ParseInt(sidStr, 10, 64); err == nil && sid > 0 {
							navigateTo(appRoute{kind: routeChat, botID: curBot, sessionID: sid}, true)
						}
					}
				},
				Sections: railSections,
			}
		}),
	}

	shell := ui.SidebarShell{
		Variant: ui.SidebarShellInset,
		ChromeStyle: func() core.Style {
			if c, ok := cx.Palette().Colors["sidebar"]; ok {
				return core.Style{Background: c}
			}
			return core.Style{Background: colors.Background()}
		},
		Open:          sidebarOpen.Get,
		OnOpenChange:  sidebarOpen.Set,
		ToggleLabel:   "Toggle sidebar",
		DefaultWidth:  240,
		MinWidth:      180,
		MaxWidth:      360,
		ResizeLabel:   "Resize sidebar",
		Sidebar:       sidebarNodes,
		SidebarFooter: sidebarFooter,
		Right:         rightRailNodes,
		RightHeader:   rightRailHeader,
		RightOpen:     func() bool { return route.Get().kind == routeChat && rightRailOpen.Get() },
		OnRightOpenChange: func(open bool) {
			if route.GetUntracked().kind == routeChat {
				rightRailOpen.Set(open)
			}
		},
		RightToggleLabel:  "Toggle sessions",
		RightResizeLabel:  "Resize sessions",
		RightDefaultWidth: 272,
		RightMinWidth:     220,
		RightMaxWidth:     360,
		Header: []core.Node{
			core.Show{
				When: func() bool { return route.Get().kind == routeChat },
				Then: func(_ *core.Scope) core.Node {
					return core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
						Children: []core.Node{
							ui.Textf(currentBotName, 15, ui.Semibold, colors.Text),
							ui.Textf(activeSessionTitle.Get, 13, ui.Regular, colors.Muted),
						},
					}
				},
			},
		},
		Actions: []core.Node{
			core.Show{
				When: func() bool { return route.Get().kind == routeChat && running.Get() },
				Then: func(_ *core.Scope) core.Node {
					return ui.Badge{Text: "Running", Variant: ui.BadgeSuccess}
				},
			},
			core.Show{
				When: func() bool { return route.Get().kind == routeBoard },
				Then: func(_ *core.Scope) core.Node {
					return ui.Button{
						Text:    "Chat",
						Icon:    lucide.MessageSquare,
						Variant: ui.ButtonGhost,
						Size:    ui.SizeSmall,
						TestID:  "header-chat",
						OnPress: func() {
							botID := streamedBot
							if botID == "" {
								if list := bots.GetUntracked(); len(list) > 0 {
									botID = list[0].ID
								}
							}
							navigateTo(appRoute{kind: routeChat, botID: botID}, true)
						},
					}
				},
			},
		},
		Content: []core.Node{
			core.Show{
				When: func() bool { return route.Get().kind == routeBoard },
				Then: func(_ *core.Scope) core.Node { return boardContent },
				Else: func(_ *core.Scope) core.Node { return chatContent },
			},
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
				curBot := route.Get().botID
				for _, s := range sessions.Get() {
					title := cmp.Or(strings.TrimSpace(s.Title), fmt.Sprintf("Session %d", s.ID))
					if s.Main {
						title = "Main"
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

	return core.View{
		Style: core.Style{FlexGrow: 1, Width: core.Pct(100), Height: core.Pct(100)},
		Children: []core.Node{
			shell,
			commandDialog,
		},
	}
}
