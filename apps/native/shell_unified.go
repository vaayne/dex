package main

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/ui"
	tokens "github.com/vaayne/dex/apps/native/internal/theme"
	"github.com/vaayne/dex/apps/native/locales"
	"github.com/vaayne/dex/apps/native/settings"
	"github.com/vaayne/dex/internal/apitypes"
)

const (
	sidebarOpenKey  = "dex.sidebar.open"
	sidebarWidthKey = "dex.sidebar.width"
)

type unifiedShellConfig struct {
	client             *workspaceClient
	appearance         *core.Signal[core.Appearance]
	setAppearance      func(core.Appearance)
	onSwitchWorkspace  func()
	desktopProps       *settings.DesktopProps
	appInfo            func(cx *core.Scope) *settings.AppInfo
	onCheckAppUpdates  func()
	isLocalWorkspace   bool
	surfaceBuilder     func(cx *core.Scope, props webSurfaceProps) core.Node
	onHideSurface      func()
	webCanGoBack       func() bool
	onSurfaceBack      func()
	onRegisterHandlers func(unifiedShellHandlers)
}

type unifiedShellHandlers struct {
	navigate func(path string)
	command  func(name string)
	canBack  func() bool
	back     func() bool
}

type unifiedShellNode struct {
	cfg unifiedShellConfig
}

func deepEqual[T any](a, b T) bool { return reflect.DeepEqual(a, b) }

func unifiedShell(cfg unifiedShellConfig) core.Node {
	return unifiedShellNode{cfg: cfg}
}

func (n unifiedShellNode) Render(cx *core.Scope) core.Node {
	cfg := n.cfg
	client := cfg.client
	cx.SetTheme(unifiedShellTheme())
	ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchAuto, Compact: ui.CompactOff})

	colors := ui.ColorsOf(cx)
	sizes := core.Untracked(cx, func() tokens.Sizes { return shellSizes(cx) })
	isWeb := core.Untracked(cx, func() bool { return cx.Env().OS() == core.OSWeb })
	initialMobile := core.Untracked(cx, func() bool {
		if touchPlatform(cx) {
			return true
		}
		w := cx.Env().Window().Width
		return cx.Env().OS() == core.OSWeb && w > 0 && w < 768
	})

	appCtx, appCancel := context.WithCancel(cx.Context())
	cx.Cleanup(appCancel)

	appearance, setAppearance := cfg.appearance, cfg.setAppearance
	if appearance == nil || setAppearance == nil {
		appearance, setAppearance = nativeAppearance(cx)
	}
	chatWidth, setChatWidth := nativeChatWidth(cx)

	storage := cx.Storage()
	initSidebarOpen := true
	if saved, ok := storage.GetItem(sidebarOpenKey); ok && saved == "false" {
		initSidebarOpen = false
	}
	initSidebarWidth := core.Points(260)
	if saved, ok := storage.GetItem(sidebarWidthKey); ok {
		if parsed, err := strconv.ParseFloat(saved, 64); err == nil && parsed >= 180 && parsed <= 380 {
			initSidebarWidth = core.Points(parsed)
		}
	}

	rawInitialURL := core.Untracked(cx, cx.AppURL)
	initialRoute := parseRoute(rawInitialURL)
	if initialMobile && (rawInitialURL == "" || rawInitialURL == "/") {
		initialRoute = appRoute{kind: routeBots}
	}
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
	sidebarOpen := core.NewSignal(cx, initSidebarOpen)
	sidebarWidth := core.NewSignal(cx, initSidebarWidth)
	rightRailOpen := core.NewSignal(cx, true)
	sessionsSheetOpen := core.NewSignal(cx, false)
	commandOpen := core.NewSignal(cx, false)
	commandInitialBot := core.NewSignal(cx, "")
	createBotOpen := core.NewSignal(cx, false)
	quotaOpen := core.NewSignal(cx, false)
	surfaceCmd := core.NewSignal(cx, surfaceCommand{})
	currentBotMeta := core.NewSignal(cx, botMeta{})
	uploadTick := core.NewSignal(cx, 0)
	expandedBranches := core.NewSignalFunc(cx, map[string]bool{}, nil)

	bots := core.NewSignalFunc(cx, []apitypes.Bot(nil), func(a, b []apitypes.Bot) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if botIDValue(a[i]) != botIDValue(b[i]) ||
				a[i].Name != b[i].Name ||
				botAvatarValue(a[i]) != botAvatarValue(b[i]) ||
				a[i].Provider != b[i].Provider ||
				a[i].ModelId != b[i].ModelId {
				return false
			}
			var aa, bb, ra, rb int64
			if a[i].Activity != nil {
				aa, ra = a[i].Activity.ActiveSessions, a[i].Activity.RunningChannels
			}
			if b[i].Activity != nil {
				bb, rb = b[i].Activity.ActiveSessions, b[i].Activity.RunningChannels
			}
			if aa != bb || ra != rb {
				return false
			}
		}
		return true
	})
	sessionsByBot := core.NewSignalFunc(cx, map[string][]apitypes.Session{}, nil)
	activeSessionID := core.NewSignal(cx, int64(0))
	activeSessionTitle := core.NewSignal(cx, locales.NavMainChat(cx))

	tasks := core.NewSignalFunc(cx, []apitypes.TaskSummary(nil), deepEqual)
	attention := core.NewSignalFunc(cx, (*apitypes.BoardAttention)(nil), deepEqual)
	heldEvents := core.NewSignalFunc(cx, (*heldEventsResponse)(nil), deepEqual)
	settingsData := core.NewSignalFunc(cx, (*apitypes.Settings)(nil), nil)
	modelsList := core.NewSignalFunc(cx, []apitypes.Model(nil), nil)
	defaultBot := core.NewSignalFunc(cx, (*apitypes.Bot)(nil), nil)
	settingsLoading := core.NewSignal(cx, false)
	settingsErr := core.NewSignal(cx, "")
	promptsList := core.NewSignalFunc(cx, []apitypes.PromptSummary(nil), deepEqual)
	promptsLoading := core.NewSignal(cx, false)
	promptsErr := core.NewSignal(cx, "")
	healthData := core.NewSignalFunc(cx, (*apitypes.Health)(nil), deepEqual)
	systemStatus := core.NewSignalFunc(cx, (*apitypes.SystemStatus)(nil), deepEqual)
	aboutLoading := core.NewSignal(cx, false)
	aboutErr := core.NewSignal(cx, "")
	runnersList := core.NewSignalFunc(cx, []apitypes.Runner(nil), deepEqual)
	runnersLoading := core.NewSignal(cx, false)
	runnersErr := core.NewSignal(cx, "")
	sshConfig := core.NewSignalFunc(cx, (*apitypes.SshConfigDiscovery)(nil), deepEqual)
	quotas := core.NewSignalFunc(cx, map[string]quotaState{}, nil)

	paletteColor := func(key string, fallback func() core.Color) core.Color {
		if c, ok := cx.Palette().Colors[key]; ok {
			return c
		}
		return fallback()
	}

	sendSurfaceCommand := func(name string) {
		surfaceCmd.Update(func(prev surfaceCommand) surfaceCommand {
			return surfaceCommand{Seq: prev.Seq + 1, Name: name}
		})
	}

	syncURL := func(r appRoute, push bool) {
		if !isWeb {
			return
		}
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
		if cur := route.GetUntracked(); cur.botID != "" {
			return cur.botID
		}
		if last := lastChatRoute.GetUntracked(); last.botID != "" {
			return last.botID
		}
		if list := bots.GetUntracked(); len(list) > 0 {
			if id := botIDValue(list[0]); id != "" {
				return id
			}
		}
		return "default"
	}

	findBot := func(botID string) apitypes.Bot {
		for _, b := range bots.Get() {
			if botIDValue(b) == botID {
				return b
			}
		}
		id := cmp.Or(botID, "default")
		return apitypes.Bot{Id: &id, Name: cmp.Or(botID, "Dex")}
	}

	currentBotName := func() string {
		cur := route.Get()
		bid := cur.botID
		if bid == "" {
			bid = lastChatRoute.Get().botID
		}
		for _, b := range bots.Get() {
			if botIDValue(b) == bid {
				return cmp.Or(b.Name, bid)
			}
		}
		return cmp.Or(bid, "Dex")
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

	var loadBotSessions func(botID string, preferredSessionID int64)

	refreshAttention := func() {
		if client == nil {
			return
		}
		go func() {
			att, attErr := client.GetBoardAttention(appCtx)
			held, heldErr := client.ListHeldEvents(appCtx)
			taskList, taskErr := client.ListTasks(appCtx)
			postCurrent(appCtx, cx, func() {
				if attErr == nil {
					attention.Set(att)
				}
				if heldErr == nil {
					heldEvents.Set(held)
				}
				if taskErr == nil {
					tasks.Set(taskList)
				}
			})
		}()
	}

	refreshSettings := func() {
		if client == nil {
			return
		}
		settingsLoading.Set(true)
		settingsErr.Set("")
		go func() {
			s, sErr := client.GetSettings(appCtx)
			m, mErr := client.ListModels(appCtx)
			def, defErr := client.GetBot(appCtx, "default")
			postCurrent(appCtx, cx, func() {
				settingsLoading.Set(false)
				if sErr != nil {
					settingsErr.Set(sErr.Error())
				} else {
					settingsData.Set(s)
				}
				if mErr == nil {
					modelsList.Set(m)
				}
				if defErr == nil {
					defaultBot.Set(def)
				}
			})
		}()
	}

	refreshPrompts := func() {
		if client == nil {
			return
		}
		promptsLoading.Set(true)
		promptsErr.Set("")
		go func() {
			list, err := client.ListPrompts(appCtx)
			postCurrent(appCtx, cx, func() {
				promptsLoading.Set(false)
				if err != nil {
					promptsErr.Set(err.Error())
					return
				}
				promptsList.Set(list)
			})
		}()
	}

	refreshAbout := func() {
		if client == nil {
			return
		}
		aboutLoading.Set(true)
		aboutErr.Set("")
		go func() {
			h, hErr := client.GetHealth(appCtx)
			st, sErr := client.GetSystemStatus(appCtx)
			postCurrent(appCtx, cx, func() {
				aboutLoading.Set(false)
				if hErr == nil {
					healthData.Set(h)
				}
				if sErr == nil {
					systemStatus.Set(st)
					aboutErr.Set("")
				} else {
					aboutErr.Set(sErr.Error())
				}
			})
		}()
	}

	cx.Effect(func() {
		if route.Get().kind != routeSettingsAbout || client == nil {
			return
		}
		st := systemStatus.Get()
		if st == nil || (st.State != apitypes.SystemStatusStateDownloading && st.State != apitypes.SystemStatusStateWaitingIdle && st.State != apitypes.SystemStatusStateRestarting) {
			return
		}
		stop := cx.AfterFunc(time.Second, refreshAbout)
		cx.Cleanup(func() { stop() })
	})

	refreshRunners := func() {
		if client == nil {
			return
		}
		runnersLoading.Set(true)
		runnersErr.Set("")
		go func() {
			list, err := client.ListRunners(appCtx)
			postCurrent(appCtx, cx, func() {
				runnersLoading.Set(false)
				if err != nil {
					runnersErr.Set(err.Error())
					return
				}
				runnersList.Set(list)
			})
		}()
	}

	refreshSSHConfig := func() {
		if client == nil {
			return
		}
		go func() {
			cfg, err := client.DiscoverSSHConfig(appCtx)
			if err != nil {
				return
			}
			postCurrent(appCtx, cx, func() {
				sshConfig.Set(cfg)
			})
		}()
	}

	refreshHealth := func() {
		if client == nil {
			return
		}
		go func() {
			h, err := client.GetHealth(appCtx)
			if err != nil {
				return
			}
			postCurrent(appCtx, cx, func() {
				healthData.Set(h)
			})
		}()
	}

	cx.Effect(func() {
		if route.Get().kind != routeSettingsRunners || client == nil {
			return
		}
		hasMachine := slices.ContainsFunc(runnersList.Get(), func(r apitypes.Runner) bool {
			return r.Kind == apitypes.RunnerKindRunner
		})
		if !hasMachine {
			return
		}
		stop := cx.AfterFunc(5*time.Second, refreshRunners)
		cx.Cleanup(func() { stop() })
	})

	refreshAllQuotas := func() {
		if client == nil {
			return
		}
		for _, p := range oarProviders(settingsData.GetUntracked()) {
			fetchProviderQuota(appCtx, cx, client, p.Id, quotas)
		}
	}

	loadAllBotSessions := func() {
		if client == nil {
			return
		}
		list := bots.GetUntracked()
		for _, b := range list {
			bid := botIDValue(b)
			if bid == "" {
				continue
			}
			go func(botID string) {
				sessList, err := client.ListSessions(appCtx, botID)
				if err != nil {
					return
				}
				postCurrent(appCtx, cx, func() {
					sessionsByBot.Update(func(prev map[string][]apitypes.Session) map[string][]apitypes.Session {
						next := make(map[string][]apitypes.Session, len(prev)+1)
						maps.Copy(next, prev)
						next[botID] = sessList
						return next
					})
				})
			}(bid)
		}
	}

	loadBotSessions = func(botID string, preferredSessionID int64) {
		if client == nil || botID == "" {
			return
		}
		go func() {
			mainSess, mainErr := client.GetMainSession(appCtx, botID)
			list, listErr := client.ListSessions(appCtx, botID)
			postCurrent(appCtx, cx, func() {
				if mainErr != nil && listErr != nil {
					return
				}
				all := make([]apitypes.Session, 0, len(list)+1)
				if mainErr == nil {
					all = append(all, mainSess)
				}
				if listErr == nil {
					for _, s := range list {
						if !s.Main && (mainErr != nil || s.Id != mainSess.Id) {
							all = append(all, s)
						}
					}
				}
				sessionsByBot.Update(func(prev map[string][]apitypes.Session) map[string][]apitypes.Session {
					next := make(map[string][]apitypes.Session, len(prev)+1)
					maps.Copy(next, prev)
					next[botID] = all
					return next
				})

				cur := route.GetUntracked()
				if cur.kind != routeChat || (cur.botID != "" && cur.botID != botID) {
					return
				}
				chosen := mainSess
				if preferredSessionID > 0 {
					if idx := slices.IndexFunc(all, func(s apitypes.Session) bool { return s.Id == preferredSessionID }); idx >= 0 {
						chosen = all[idx]
					}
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

	navigateTo := func(r appRoute, push bool) {
		if r.kind == routeChat && r.botID == "" {
			if isMobileLayout.GetUntracked() {
				r = appRoute{kind: routeBots}
			} else {
				r.botID = resolveDefaultBot()
			}
		}
		if !isMobileLayout.GetUntracked() && r.kind == routeSettingsIndex {
			r = appRoute{kind: routeSettingsGeneral}
		}
		wasSurface := route.GetUntracked().isWebSurface()
		route.Set(r)
		syncURL(r, push)
		if wasSurface && !r.isWebSurface() && cfg.onHideSurface != nil {
			cfg.onHideSurface()
		}

		switch r.kind {
		case routeBots:
			refreshAttention()
		case routeSettingsIndex, routeSettingsGeneral:
			refreshSettings()
		case routeSettingsProviders:
			refreshSettings()
			refreshRunners()
			refreshAllQuotas()
		case routeSettingsRunners:
			refreshRunners()
			refreshSSHConfig()
			refreshHealth()
			refreshSettings()
		case routeSettingsPrompts:
			refreshPrompts()
		case routeSettingsAbout:
			refreshAbout()
		case routeTaskDetail, routeWebPassthrough:
			lastWebPath.Set(formatRoute(r))
		case routeChat:
			lastChatRoute.Set(r)
			lastWebPath.Set(formatRoute(r))
			loadBotSessions(r.botID, r.sessionID)
		}
	}

	refreshBots := func(selectInitial bool) {
		if client == nil {
			return
		}
		go func() {
			list, err := client.ListBots(appCtx)
			if err != nil {
				return
			}
			postCurrent(appCtx, cx, func() {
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

	createSession := func(botID string) {
		if client == nil {
			return
		}
		targetBot := cmp.Or(botID, resolveDefaultBot())
		go func() {
			created, err := client.CreateSession(appCtx, targetBot)
			if err != nil {
				return
			}
			postCurrent(appCtx, cx, func() {
				navigateTo(appRoute{kind: routeChat, botID: targetBot, sessionID: created.Id}, true)
			})
		}()
	}

	markSessionRead := func(botID string, sessionID int64) {
		if client == nil || botID == "" || sessionID <= 0 {
			return
		}
		go func() {
			if err := client.MarkSessionSeen(appCtx, botID, sessionID); err == nil {
				postCurrent(appCtx, cx, func() {
					refreshAttention()
					loadBotSessions(botID, route.GetUntracked().sessionID)
				})
			}
		}()
	}

	openSwitcher := func(botID string) {
		commandInitialBot.Set(botID)
		commandOpen.Set(true)
		loadAllBotSessions()
	}

	cycleSession := func(delta int) {
		cur := route.GetUntracked()
		bid := cmp.Or(cur.botID, resolveDefaultBot())
		if bid == "" {
			return
		}
		order := switcherCycleOrder(
			bid,
			sessionsByBot.GetUntracked()[bid],
			time.Now().UnixMilli(),
			unreadSessionKeys(attention.GetUntracked()),
			switcherTaskAttentionMap(tasks.GetUntracked(), attention.GetUntracked()),
		)
		if len(order) <= 1 {
			return
		}
		curSID := int64(0)
		if cur.kind == routeChat && cur.botID == bid {
			curSID = cur.sessionID
		}
		idx := max(slices.Index(order, curSID), 0)
		nextIdx := (idx + delta + len(order)) % len(order)
		navigateTo(appRoute{kind: routeChat, botID: bid, sessionID: order[nextIdx]}, true)
	}

	handleShortcut := func(action string) {
		switch action {
		case "search", "switcher":
			if commandOpen.GetUntracked() {
				commandOpen.Set(false)
			} else {
				openSwitcher("")
			}
		case "bot-switcher":
			if commandOpen.GetUntracked() {
				commandOpen.Set(false)
			} else {
				openSwitcher(resolveDefaultBot())
			}
		case "toggleSidebar", "toggle-sidebar":
			sidebarOpen.Update(func(open bool) bool {
				next := !open
				_ = storage.SetItem(sidebarOpenKey, strconv.FormatBool(next))
				return next
			})
		case "toggleSessions", "toggle-session-rail":
			if route.GetUntracked().kind == routeChat {
				if isMobileLayout.GetUntracked() || !canDockRightRail.GetUntracked() {
					sessionsSheetOpen.Update(func(open bool) bool { return !open })
				} else {
					rightRailOpen.Update(func(open bool) bool { return !open })
				}
			}
		case "settings":
			if isMobileLayout.GetUntracked() {
				navigateTo(appRoute{kind: routeSettingsIndex}, true)
			} else {
				navigateTo(appRoute{kind: routeSettingsGeneral}, true)
			}
		case "board":
			navigateTo(parseRoute("/board"), true)
		case "new-chat", "new-session":
			createSession(resolveDefaultBot())
		case "command":
			if commandOpen.GetUntracked() {
				commandOpen.Set(false)
			} else {
				openSwitcher("")
			}
		case "prev-session":
			cycleSession(-1)
		case "next-session":
			cycleSession(1)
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

	if cfg.onRegisterHandlers != nil {
		canGoBack := func() bool {
			if commandOpen.GetUntracked() || sessionsSheetOpen.GetUntracked() || createBotOpen.GetUntracked() || quotaOpen.GetUntracked() {
				return true
			}
			cur := route.GetUntracked()
			if cur.isWebSurface() && cfg.webCanGoBack != nil && cfg.webCanGoBack() {
				return true
			}
			return isMobileLayout.GetUntracked() && !isMobileTabRoot(cur)
		}
		goBack := func() bool {
			switch {
			case commandOpen.GetUntracked():
				commandOpen.Set(false)
				return true
			case createBotOpen.GetUntracked():
				createBotOpen.Set(false)
				return true
			case quotaOpen.GetUntracked():
				quotaOpen.Set(false)
				return true
			case sessionsSheetOpen.GetUntracked():
				sessionsSheetOpen.Set(false)
				return true
			}
			cur := route.GetUntracked()
			if cur.isWebSurface() && cfg.webCanGoBack != nil && cfg.webCanGoBack() && cfg.onSurfaceBack != nil {
				cfg.onSurfaceBack()
				return true
			}
			if isMobileLayout.GetUntracked() && !isMobileTabRoot(cur) {
				switch {
				case cur.kind == routeTaskDetail:
					navigateTo(parseRoute("/board"), true)
				case cur.kind == routeSettingsGeneral || cur.kind == routeSettingsProviders || cur.kind == routeSettingsRunners || cur.kind == routeSettingsPrompts || cur.kind == routeSettingsAbout || (cur.kind == routeWebPassthrough && strings.HasPrefix(cur.rawPath, "/settings/")):
					navigateTo(appRoute{kind: routeSettingsIndex}, true)
				case cur.kind == routeWebPassthrough && cur.botID != "":
					navigateTo(appRoute{kind: routeChat, botID: cur.botID}, true)
				default:
					navigateTo(appRoute{kind: routeBots}, true)
				}
				return true
			}
			return false
		}
		cfg.onRegisterHandlers(unifiedShellHandlers{
			navigate: handleSurfaceNavigate,
			command:  handleShortcut,
			canBack:  canGoBack,
			back:     goBack,
		})
	}

	// Register shell shortcuts without an unconditional root Escape listener so
	// Shadow DOM overlays (DropdownMenu, Popover, Dialog) receive Escape cleanly.
	cx.OnKey("mod+k", func() { handleShortcut("search") })
	cx.OnKey("mod+j", func() { handleShortcut("bot-switcher") })
	cx.OnKey("mod+b", func() { handleShortcut("toggleSidebar") })
	cx.OnKey("mod+alt+b", func() { handleShortcut("toggleSessions") })
	cx.OnKey("mod+,", func() { handleShortcut("settings") })
	cx.OnKey("mod+n", func() { handleShortcut("new-session") })
	cx.OnKey("mod+shift+b", func() { handleShortcut("board") })
	cx.OnKey("mod+[", func() { handleShortcut("prev-session") })
	cx.OnKey("mod+]", func() { handleShortcut("next-session") })

	for i := 1; i <= 9; i++ {
		slot := i - 1
		cx.OnKey(fmt.Sprintf("mod+%d", i), func() {
			list := bots.GetUntracked()
			if slot < len(list) {
				if id := botIDValue(list[slot]); id != "" {
					navigateTo(appRoute{kind: routeChat, botID: id}, true)
				}
			}
		})
		cx.OnKey(fmt.Sprintf("mod+alt+%d", i), func() {
			bid := resolveDefaultBot()
			order := switcherCycleOrder(
				bid,
				sessionsByBot.GetUntracked()[bid],
				time.Now().UnixMilli(),
				unreadSessionKeys(attention.GetUntracked()),
				switcherTaskAttentionMap(tasks.GetUntracked(), attention.GetUntracked()),
			)
			if slot < len(order) {
				navigateTo(appRoute{kind: routeChat, botID: bid, sessionID: order[slot]}, true)
			}
		})
	}

	if isWeb {
		cx.OnAppURLChange(func(change core.AppURLChange) {
			navigateTo(parseRoute(change.URL), false)
		})
	}

	if client != nil {
		refreshBots(true)
		refreshAttention()
		refreshSettings()
		go client.streamChanges(appCtx, func() {
			postCurrent(appCtx, cx, func() {
				refreshBots(false)
				refreshAttention()
				refreshSettings()
				if cur := route.GetUntracked(); cur.kind == routeChat && cur.botID != "" {
					loadBotSessions(cur.botID, cur.sessionID)
				}
			})
		}, func(_ []string) {
			postCurrent(appCtx, cx, func() {
				refreshBots(false)
				refreshAttention()
				cur := route.GetUntracked()
				switch {
				case cur.kind == routeChat && cur.botID != "":
					loadBotSessions(cur.botID, cur.sessionID)
				case cur.kind == routeSettingsPrompts:
					refreshPrompts()
				case cur.kind == routeSettingsProviders:
					refreshSettings()
					refreshRunners()
					refreshAllQuotas()
				case cur.kind == routeSettingsRunners:
					refreshRunners()
					refreshHealth()
				case cur.kind == routeSettingsAbout:
					refreshAbout()
				case cur.isSettingsRoute():
					refreshSettings()
				}
			})
		}, func() {})
	}

	onUploadLoaded := func() {
		uploadTick.Update(func(v int) int { return v + 1 })
	}

	attentionCount := func() int {
		return attentionItemsCount(attention.Get(), heldEvents.Get())
	}

	providerErrors := func() int {
		return providerErrorCount(settingsData.Get())
	}

	quotaSummary := func() string {
		s, _ := quotaSummaryText(settingsData.Get(), quotas.Get())
		return s
	}

	quotaAlert := func() bool {
		_, alert := quotaSummaryText(settingsData.Get(), quotas.Get())
		return alert
	}

	hasQuota := func() bool {
		return len(oarProviders(settingsData.Get())) > 0
	}

	// Shared selected sidebar row: warm tomato sidebarAccent fill + sidebarAccentText
	// + 4pt left primary bar + subtle ring, aligned on a consistent 28pt lead + 8pt gap edge.
	sidebarRow := func(label, testID string, leading, trailing core.Node, active func() bool, minHeight core.Points, onPress func()) core.Node {
		return core.View{
			Role:   core.RoleButton,
			TestID: testID,
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          8,
				MinHeight:    core.Pt(minHeight),
				Padding:      core.Symmetric(4, 8),
				CornerRadius: sizes.RadiusRow,
			},
			StyleFunc: func() core.Style {
				if active() {
					return core.Style{
						Background:  paletteColor("sidebarAccent", colors.Hover),
						BorderWidth: 1,
						BorderColor: colors.Accent().Faded(0.18),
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
				core.View{
					Style: core.Style{
						Width:          core.Pt(28),
						Height:         core.Pt(28),
						Direction:      core.Row,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						FlexShrink:     core.NoShrink,
					},
					Children: []core.Node{
						core.Show{
							When: active,
							Then: func(_ *core.Scope) core.Node {
								return core.View{
									Style: core.Style{
										Position:     core.Absolute,
										Left:         core.Pt(-8),
										Width:        core.Pt(4),
										Height:       core.Pt(16),
										CornerRadius: sizes.RadiusPill,
									},
									StyleFunc: func() core.Style { return core.Style{Background: colors.Accent()} },
								}
							},
						},
						leading,
					},
				},
				core.View{
					Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					Children: []core.Node{
						core.Text{
							Content:  label,
							MaxLines: 1,
							Style:    core.Style{FontSize: sizes.Detail, TextOverflow: core.EllipsizeTail},
							StyleFunc: func() core.Style {
								if active() {
									return core.Style{
										Color:      paletteColor("sidebarAccentText", colors.Text),
										FontWeight: ui.Semibold,
									}
								}
								return core.Style{Color: colors.Text(), FontWeight: ui.Medium}
							},
						},
					},
				},
				trailing,
			},
		}
	}

	sectionLabel := func(text string, action core.Node) core.Node {
		children := []core.Node{
			core.Text{
				Content:   strings.ToUpper(text),
				Style:     core.Style{FontSize: sizes.Micro, FontWeight: ui.Semibold},
				StyleFunc: ui.Colored(colors.Muted),
			},
		}
		if action != nil {
			children = append(children, action)
		}
		return core.View{
			Style: core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifySpaceBetween,
				Padding:        core.Edges{Left: 8, Right: 4, Top: 8, Bottom: 4},
			},
			Children: children,
		}
	}

	dotNode := func(colorKey string, fallback func() core.Color) core.Node {
		return core.View{
			Style: core.Style{
				Width:        core.Pt(8),
				Height:       core.Pt(8),
				CornerRadius: sizes.RadiusPill,
				FlexShrink:   core.NoShrink,
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: paletteColor(colorKey, fallback)}
			},
		}
	}

	// SessionToolsMenu (⋮) shared between desktop and mobile Chat headers.
	sessionToolsMenu := func(testID string) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			meta := currentBotMeta.Get()
			bid := cmp.Or(route.Get().botID, resolveDefaultBot())

			var menuItems []core.Node
			menuItems = append(menuItems, ui.MenuItem{
				TextFunc: func() string {
					if chatWidth.Get() == "wide" {
						return "Centered reading width"
					}
					return "Wide reading width"
				},
				Icon: func() *core.SVG {
					if chatWidth.Get() == "wide" {
						return lucide.Minimize2()
					}
					return lucide.Maximize2()
				},
				Checked: func() bool { return chatWidth.Get() == "wide" },
				TestID:  "session-tool-width",
				OnSelect: func() {
					if chatWidth.GetUntracked() == "wide" {
						setChatWidth("centered")
					} else {
						setChatWidth("wide")
					}
				},
			})

			if meta.DesktopAvailable {
				runnerLabel := "Desktop"
				if meta.DesktopRunnerName != "" {
					runnerLabel = "Desktop · " + meta.DesktopRunnerName
				}
				menuItems = append(menuItems, ui.MenuItem{
					Text:     runnerLabel,
					Icon:     lucide.Laptop,
					Checked:  func() bool { return currentBotMeta.Get().DesktopOpen },
					TestID:   "session-tool-desktop",
					OnSelect: func() { sendSurfaceCommand("toggle-desktop") },
				})
			}

			var autoTrailing, botTrailing core.Node
			if meta.AutomationFailed {
				autoTrailing = dotNode("dangerSolid", colors.Danger)
			}
			if meta.InstructionsDirty {
				botTrailing = dotNode("warningSolid", colors.Warn)
			}

			menuItems = append(menuItems,
				ui.MenuSeparator{},
				ui.MenuItem{
					Text:     locales.Artifacts(cx),
					Icon:     lucide.Files,
					TestID:   "session-tool-artifacts",
					OnSelect: func() { navigateTo(parseRoute("/b/"+bid+"/artifacts"), true) },
				},
				ui.MenuItem{
					Text:     "Automations",
					Icon:     lucide.Clock,
					Trailing: autoTrailing,
					TestID:   "session-tool-automations",
					OnSelect: func() { navigateTo(parseRoute("/b/"+bid+"/automations"), true) },
				},
				ui.MenuItem{
					Text:     "Bot settings",
					Icon:     lucide.SlidersHorizontal,
					Trailing: botTrailing,
					TestID:   "session-tool-bot-settings",
					OnSelect: func() { navigateTo(parseRoute("/b/"+bid+"/bot"), true) },
				},
			)

			return ui.Menu{
				Label:     "Session tools",
				TestID:    testID,
				Placement: core.PlaceBottom,
				Align:     core.AlignEnd,
				Face: core.View{
					Style: core.Style{
						Width:          core.Pt(32),
						Height:         core.Pt(32),
						CornerRadius:   sizes.RadiusRow,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
					},
					StyleFunc: func() core.Style {
						return core.Style{Hover: &core.Style{Background: colors.Hover()}}
					},
					Children: []core.Node{
						ui.Icon(lucide.EllipsisVertical, 16, colors.Muted),
					},
				},
				Children: menuItems,
			}
		})
	}

	surfaceProps := webSurfaceProps{
		Path:       lastWebPath.Get,
		Appearance: func() string { return appearanceKeyOf(appearance.Get()) },
		ChatWidth:  chatWidth.Get,
		Command:    surfaceCmd.Get,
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
		OnBotMeta: func(meta botMeta) {
			currentBotMeta.Set(meta)
		},
	}

	// Single keep-alive Web Surface instance mounted once per layout mode.
	surfaceNode := webSurfacePane
	if cfg.surfaceBuilder != nil {
		surfaceNode = cfg.surfaceBuilder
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
			surfaceNode(cx, surfaceProps),
		},
	}

	buildSettingsProps := func() settings.Props {
		return settings.Props{
			Appearance:        appearance.Get,
			OnSetAppearance:   setAppearance,
			ChatWidth:         chatWidth.Get,
			OnSetWidth:        setChatWidth,
			OnOpenPath:        handleSurfaceNavigate,
			OnSwitchWorkspace: cfg.onSwitchWorkspace,
			Desktop:           cfg.desktopProps,
			Settings:          settingsData.Get,
			Models:            modelsList.Get,
			DefaultBot:        defaultBot.Get,
			Loading:           settingsLoading.Get,
			LoadError:         settingsErr.Get,
			OnRetry:           refreshSettings,
			ProviderErrors:    providerErrors,
			Mobile:            isMobileLayout.Get,
			OnSavePrimaryModel: func(provider, modelID string, thinking apitypes.ThinkingLevel) error {
				if client == nil {
					return nil
				}
				cur := defaultBot.GetUntracked()
				name := "Dex"
				var fbProv, fbModel string
				if cur != nil {
					name = cmp.Or(cur.Name, name)
					fbProv = cur.FallbackProvider
					fbModel = cur.FallbackModelId
				}
				if modelID == "" {
					fbProv, fbModel = "", ""
				}
				input := apitypes.BotInput{
					Name:             name,
					Provider:         provider,
					ModelId:          modelID,
					ThinkingLevel:    &thinking,
					FallbackProvider: &fbProv,
					FallbackModelId:  &fbModel,
				}
				go func() {
					if updated, err := client.UpdateBot(appCtx, "default", input); err == nil {
						postCurrent(appCtx, cx, func() {
							defaultBot.Set(updated)
							refreshBots(false)
						})
					}
				}()
				return nil
			},
			OnSaveFallbackModel: func(provider, modelID string) error {
				if client == nil {
					return nil
				}
				cur := defaultBot.GetUntracked()
				if cur == nil {
					return nil
				}
				tl := cur.ThinkingLevel
				input := apitypes.BotInput{
					Name:             cmp.Or(cur.Name, "Dex"),
					Provider:         cur.Provider,
					ModelId:          cur.ModelId,
					ThinkingLevel:    &tl,
					FallbackProvider: &provider,
					FallbackModelId:  &modelID,
				}
				go func() {
					if updated, err := client.UpdateBot(appCtx, "default", input); err == nil {
						postCurrent(appCtx, cx, func() {
							defaultBot.Set(updated)
							refreshBots(false)
						})
					}
				}()
				return nil
			},
			OnSaveContextWindow: func(value *int64) error {
				if client == nil {
					return nil
				}
				go func() {
					if err := client.SetContextWindow(appCtx, value); err == nil {
						postCurrent(appCtx, cx, refreshSettings)
					}
				}()
				return nil
			},
			OnSaveWorkdir: func(workdir apitypes.Workdir) error {
				if client == nil {
					return nil
				}
				cur := defaultBot.GetUntracked()
				if cur == nil {
					return nil
				}
				rawWD, err := json.Marshal(workdir)
				if err != nil {
					return err
				}
				tl := cur.ThinkingLevel
				fbProv := cur.FallbackProvider
				fbModel := cur.FallbackModelId
				input := apitypes.BotInput{
					Name:             cmp.Or(cur.Name, "Dex"),
					Provider:         cur.Provider,
					ModelId:          cur.ModelId,
					ThinkingLevel:    &tl,
					FallbackProvider: &fbProv,
					FallbackModelId:  &fbModel,
					Workdir:          jsontext.Value(rawWD),
				}
				go func() {
					if updated, err := client.UpdateBot(appCtx, "default", input); err == nil {
						postCurrent(appCtx, cx, func() {
							defaultBot.Set(updated)
						})
					}
				}()
				return nil
			},
		}
	}

	settingsIndexContent := core.Deferred{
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
			return settings.IndexPage(cx, buildSettingsProps())
		},
	}

	settingsGeneralContent := core.Deferred{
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
			return settings.GeneralPage(cx, buildSettingsProps())
		},
	}

	buildProvidersProps := func() settings.ProvidersProps {
		return settings.ProvidersProps{
			Mobile:           isMobileLayout.Get,
			ProviderErrors:   providerErrors,
			OnOpenPath:       handleSurfaceNavigate,
			Settings:         settingsData.Get,
			Bots:             bots.Get,
			Runners:          runnersList.Get,
			Loading:          settingsLoading.Get,
			LoadError:        settingsErr.Get,
			OnRetry:          refreshSettings,
			OnRefreshRunners: refreshRunners,
			QuotaText: func(providerID string) (string, bool) {
				st, ok := quotas.Get()[providerID]
				if !ok || st.Data == nil {
					return "", false
				}
				alert := st.Data.RateLimited || st.Data.FailedAt != nil
				var bestUsed float64 = -1
				var bestLabel string
				for _, w := range st.Data.Windows {
					used := w.UsedPercent
					if used < 0 {
						used = 0
					}
					if used > 100 {
						used = 100
					}
					if used >= 80 {
						alert = true
					}
					if used > bestUsed {
						bestUsed = used
						bestLabel = fmt.Sprintf("%s %.0f%%", formatQuotaWindowPeriod(w), used)
					}
				}
				if bestUsed >= 0 {
					return bestLabel, alert
				}
				return "", alert
			},
			OnSaveProvider: func(providerID string, input apitypes.ProviderInput, done func(*apitypes.Provider, error)) {
				if client == nil {
					done(nil, errors.New("not connected"))
					return
				}
				go func() {
					saved, err := client.SetProvider(appCtx, providerID, input)
					postCurrent(appCtx, cx, func() {
						refreshSettings()
						refreshAllQuotas()
						done(saved, err)
					})
				}()
			},
			OnDeleteProvider: func(providerID string, affected []apitypes.Bot, replacement *apitypes.Model, done func(error)) {
				if client == nil {
					done(errors.New("not connected"))
					return
				}
				go func() {
					if err := client.DeleteProvider(appCtx, providerID); err != nil {
						postCurrent(appCtx, cx, func() {
							refreshSettings()
							done(err)
						})
						return
					}
					others, _ := client.ListModelsExcludingProvider(appCtx, providerID)
					var updateErr error
					for _, user := range affected {
						bid := botIDValue(user)
						if bid == "" {
							continue
						}
						fresh, err := client.GetBot(appCtx, bid)
						if err != nil {
							updateErr = err
							continue
						}
						fbProv, fbModel := fresh.FallbackProvider, fresh.FallbackModelId
						if fbProv == providerID {
							fbProv, fbModel = "", ""
						}
						primProv, primModel := fresh.Provider, fresh.ModelId
						thinking := fresh.ThinkingLevel
						if primProv == providerID {
							if replacement != nil {
								primProv, primModel = replacement.Provider, replacement.Id
								if !slices.Contains(replacement.ThinkingLevels, thinking) {
									thinking = apitypes.ThinkingLevelEmpty
								}
							} else {
								primProv, primModel = fbProv, fbModel
								fbProv, fbModel = "", ""
								matched := false
								for _, m := range others {
									if m.Provider == primProv && m.Id == primModel {
										matched = slices.Contains(m.ThinkingLevels, thinking)
										break
									}
								}
								if !matched {
									thinking = apitypes.ThinkingLevelEmpty
								}
							}
						}
						input := apitypes.BotInput{
							Name:             cmp.Or(fresh.Name, bid),
							Provider:         primProv,
							ModelId:          primModel,
							ThinkingLevel:    &thinking,
							FallbackProvider: &fbProv,
							FallbackModelId:  &fbModel,
						}
						if _, err := client.UpdateBot(appCtx, bid, input); err != nil {
							updateErr = err
						}
					}
					postCurrent(appCtx, cx, func() {
						refreshSettings()
						refreshBots(false)
						done(updateErr)
					})
				}()
			},
			OnListProviderModels: func(input apitypes.ProviderModelsInput, done func([]apitypes.ProviderModel, error)) {
				if client == nil {
					done(nil, errors.New("not connected"))
					return
				}
				go func() {
					list, err := client.ListProviderModels(appCtx, input)
					postCurrent(appCtx, cx, func() { done(list, err) })
				}()
			},
			OnListReplacementModels: func(excludeID string, done func([]apitypes.Model, error)) {
				if client == nil {
					done(nil, errors.New("not connected"))
					return
				}
				go func() {
					list, err := client.ListModelsExcludingProvider(appCtx, excludeID)
					postCurrent(appCtx, cx, func() { done(list, err) })
				}()
			},
			OnSaveProviderGroups: func(groups []apitypes.ProviderGroup, done func(error)) {
				if client == nil {
					done(errors.New("not connected"))
					return
				}
				go func() {
					err := client.SetProviderGroups(appCtx, groups)
					postCurrent(appCtx, cx, func() {
						if err == nil {
							refreshSettings()
						}
						done(err)
					})
				}()
			},
		}
	}

	settingsProvidersContent := core.Deferred{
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
			return settings.ProvidersPage(cx, buildProvidersProps())
		},
	}

	buildRunnersProps := func() settings.RunnersProps {
		serverVersion := func() string {
			if h := healthData.Get(); h != nil {
				return h.Version
			}
			return ""
		}
		origin := func() string {
			if client != nil && client.origin != "" && client.origin != "local" {
				return client.origin
			}
			return ""
		}
		return settings.RunnersProps{
			Mobile:         isMobileLayout.Get,
			ProviderErrors: providerErrors,
			OnOpenPath:     handleSurfaceNavigate,
			Runners:        runnersList.Get,
			Bots:           bots.Get,
			Settings:       settingsData.Get,
			ServerVersion:  serverVersion,
			Origin:         origin,
			SSHConfig:      sshConfig.Get,
			Loading:        runnersLoading.Get,
			LoadError:      runnersErr.Get,
			OnRetry:        refreshRunners,
			OnCreateRunner: func(input apitypes.RunnerInput, done func(*apitypes.Runner, error)) {
				if client == nil {
					done(nil, errors.New("not connected"))
					return
				}
				go func() {
					saved, err := client.CreateRunner(appCtx, input)
					postCurrent(appCtx, cx, func() {
						if err == nil {
							refreshRunners()
						}
						done(saved, err)
					})
				}()
			},
			OnUpdateRunner: func(id string, input apitypes.RunnerInput, done func(*apitypes.Runner, error)) {
				if client == nil {
					done(nil, errors.New("not connected"))
					return
				}
				go func() {
					saved, err := client.UpdateRunner(appCtx, id, input)
					postCurrent(appCtx, cx, func() {
						if err == nil {
							refreshRunners()
						}
						done(saved, err)
					})
				}()
			},
			OnDeleteRunner: func(id string, affected []apitypes.Bot, targetRunnerID string, done func(error)) {
				if client == nil {
					done(errors.New("not connected"))
					return
				}
				go func() {
					for _, user := range affected {
						bid := botIDValue(user)
						if bid == "" {
							continue
						}
						fresh, err := client.GetBot(appCtx, bid)
						if err != nil {
							postCurrent(appCtx, cx, func() { done(err) })
							return
						}
						rawWD, err := json.Marshal(apitypes.Workdir{RunnerId: targetRunnerID, Path: ""})
						if err != nil {
							postCurrent(appCtx, cx, func() { done(err) })
							return
						}
						tl := fresh.ThinkingLevel
						fbProv, fbModel := fresh.FallbackProvider, fresh.FallbackModelId
						input := apitypes.BotInput{
							Name:             cmp.Or(fresh.Name, bid),
							Provider:         fresh.Provider,
							ModelId:          fresh.ModelId,
							ThinkingLevel:    &tl,
							FallbackProvider: &fbProv,
							FallbackModelId:  &fbModel,
							Workdir:          jsontext.Value(rawWD),
						}
						if _, err := client.UpdateBot(appCtx, bid, input); err != nil {
							postCurrent(appCtx, cx, func() { done(err) })
							return
						}
					}
					err := client.DeleteRunner(appCtx, id)
					postCurrent(appCtx, cx, func() {
						refreshRunners()
						refreshBots(false)
						done(err)
					})
				}()
			},
			OnTestRunner: func(id string, done func(*apitypes.RunnerTestResult, error)) {
				if client == nil {
					done(nil, errors.New("not connected"))
					return
				}
				go func() {
					res, err := client.TestRunner(appCtx, id)
					postCurrent(appCtx, cx, func() { done(res, err) })
				}()
			},
			OnProbeRunner: func(input apitypes.RunnerProbeInput, done func(*apitypes.RunnerTestResult, error)) {
				if client == nil {
					done(nil, errors.New("not connected"))
					return
				}
				go func() {
					res, err := client.ProbeRunner(appCtx, input)
					postCurrent(appCtx, cx, func() { done(res, err) })
				}()
			},
			OnIssueCode: func(id string, done func(*settings.RunnerPairingCode, error)) {
				if client == nil {
					done(nil, errors.New("not connected"))
					return
				}
				go func() {
					res, err := client.IssueRunnerCode(appCtx, id)
					var out *settings.RunnerPairingCode
					if res != nil {
						out = &settings.RunnerPairingCode{
							Code:            res.Code,
							TailcatAddress:  res.TailcatAddress,
							InstallerTag:    res.InstallerTag,
							InstallerSHA256: res.InstallerSHA256,
						}
					}
					postCurrent(appCtx, cx, func() { done(out, err) })
				}()
			},
			OnRevokeRunner: func(id string, done func(error)) {
				if client == nil {
					done(errors.New("not connected"))
					return
				}
				go func() {
					err := client.RevokeRunner(appCtx, id)
					postCurrent(appCtx, cx, func() {
						if err == nil {
							refreshRunners()
						}
						done(err)
					})
				}()
			},
			OnForgetHostKey: func(id string, done func(error)) {
				if client == nil {
					done(errors.New("not connected"))
					return
				}
				go func() {
					err := client.ForgetRunnerHostKey(appCtx, id)
					postCurrent(appCtx, cx, func() { done(err) })
				}()
			},
			OnLoadPreview: func(done func(*apitypes.PreviewSettings, error)) {
				if client == nil {
					done(nil, errors.New("not connected"))
					return
				}
				go func() {
					res, err := client.GetPreviewSettings(appCtx)
					postCurrent(appCtx, cx, func() { done(res, err) })
				}()
			},
			OnSavePreview: func(domain string, done func(*apitypes.PreviewSettings, error)) {
				if client == nil {
					done(nil, errors.New("not connected"))
					return
				}
				go func() {
					res, err := client.SetPreviewSettings(appCtx, domain)
					postCurrent(appCtx, cx, func() { done(res, err) })
				}()
			},
		}
	}

	settingsRunnersContent := core.Deferred{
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
			return settings.RunnersPage(cx, buildRunnersProps())
		},
	}

	buildPromptsProps := func() settings.PromptsProps {
		return settings.PromptsProps{
			Mobile:         isMobileLayout.Get,
			ProviderErrors: providerErrors,
			OnOpenPath:     handleSurfaceNavigate,
			Prompts:        promptsList.Get,
			Loading:        promptsLoading.Get,
			LoadError:      promptsErr.Get,
			OnRetry:        refreshPrompts,
			IsConflict: func(err error) bool {
				var conflict *workspaceConflictError
				return errors.As(err, &conflict)
			},
			OnLoadPrompt: func(id string, done func(*apitypes.Prompt, error)) {
				if client == nil {
					done(nil, errors.New("not connected"))
					return
				}
				go func() {
					row, err := client.GetPrompt(appCtx, id)
					postCurrent(appCtx, cx, func() { done(row, err) })
				}()
			},
			OnCreatePrompt: func(input apitypes.PromptInput, done func(error)) {
				if client == nil {
					done(errors.New("not connected"))
					return
				}
				go func() {
					_, err := client.CreatePrompt(appCtx, input)
					postCurrent(appCtx, cx, func() {
						if err == nil {
							refreshPrompts()
						}
						done(err)
					})
				}()
			},
			OnUpdatePrompt: func(id string, input apitypes.PromptUpdate, done func(error)) {
				if client == nil {
					done(errors.New("not connected"))
					return
				}
				go func() {
					err := client.UpdatePrompt(appCtx, id, input)
					postCurrent(appCtx, cx, func() {
						refreshPrompts()
						done(err)
					})
				}()
			},
			OnDeletePrompt: func(id string, done func(error)) {
				if client == nil {
					done(errors.New("not connected"))
					return
				}
				go func() {
					err := client.DeletePrompt(appCtx, id)
					postCurrent(appCtx, cx, func() {
						if err == nil {
							refreshPrompts()
						}
						done(err)
					})
				}()
			},
		}
	}

	settingsPromptsContent := core.Deferred{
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
			return settings.PromptsPage(cx, buildPromptsProps())
		},
	}

	buildAboutProps := func(inner *core.Scope) settings.AboutProps {
		var appInfoFn func() *settings.AppInfo
		if cfg.appInfo != nil {
			appInfoFn = func() *settings.AppInfo { return cfg.appInfo(inner) }
		}
		applySystem := func(st *apitypes.SystemStatus, err error, done func(error)) {
			postCurrent(appCtx, cx, func() {
				if err == nil && st != nil {
					systemStatus.Set(st)
					aboutErr.Set("")
				}
				done(err)
			})
		}
		return settings.AboutProps{
			Mobile:            isMobileLayout.Get,
			ProviderErrors:    providerErrors,
			OnOpenPath:        handleSurfaceNavigate,
			AppInfo:           appInfoFn,
			OnCheckAppUpdates: cfg.onCheckAppUpdates,
			IsLocal:           func() bool { return cfg.isLocalWorkspace },
			Health:            healthData.Get,
			Status:            systemStatus.Get,
			Loading:           aboutLoading.Get,
			LoadError:         aboutErr.Get,
			OnRetry:           refreshAbout,
			OnSetChannel: func(channel apitypes.SystemUpdateChannel, done func(error)) {
				if client == nil {
					done(errors.New("not connected"))
					return
				}
				go func() {
					st, err := client.UpdateSystemSettings(appCtx, channel)
					applySystem(st, err, done)
				}()
			},
			OnCheckUpdate: func(done func(error)) {
				if client == nil {
					done(errors.New("not connected"))
					return
				}
				go func() {
					st, err := client.CheckSystemUpdate(appCtx)
					applySystem(st, err, done)
				}()
			},
			OnUpgrade: func(version string, force bool, done func(error)) {
				if client == nil {
					done(errors.New("not connected"))
					return
				}
				go func() {
					var ver *string
					if version != "" {
						ver = &version
					}
					st, err := client.UpgradeSystem(appCtx, ver, force)
					applySystem(st, err, done)
				}()
			},
			OnRestart: func(force bool, done func(error)) {
				if client == nil {
					done(errors.New("not connected"))
					return
				}
				go func() {
					st, err := client.RestartSystem(appCtx, force)
					applySystem(st, err, done)
				}()
			},
			OnCancelOp: func(done func(error)) {
				if client == nil {
					done(errors.New("not connected"))
					return
				}
				go func() {
					st, err := client.CancelSystemOperation(appCtx)
					applySystem(st, err, done)
				}()
			},
			OnBackup: func(done func(error)) {
				if client == nil {
					done(errors.New("not connected"))
					return
				}
				go func() {
					_, err := client.BackupSystemDatabase(appCtx)
					postCurrent(appCtx, cx, func() {
						if err == nil {
							refreshAbout()
						}
						done(err)
					})
				}()
			},
			OnLoadLogs: func(done func(*apitypes.SystemLogs, error)) {
				if client == nil {
					done(nil, errors.New("not connected"))
					return
				}
				go func() {
					logs, err := client.GetSystemLogs(appCtx, 200)
					postCurrent(appCtx, cx, func() { done(logs, err) })
				}()
			},
		}
	}

	settingsAboutContent := core.Deferred{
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
			return settings.AboutPage(cx, buildAboutProps(cx))
		},
	}

	// Render session tree rows (shared by right Sessions rail & mobile/tablet Sessions Sheet).
	renderSessionList := func(cx *core.Scope, prefix string, onSelected func()) core.Node {
		cur := route.Get()
		curBot := resolveDefaultBot()
		curSID := activeSessionID.Get()
		isMainActive := cur.kind == routeChat && cur.sessionID == 0
		att := attention.Get()
		nowMs := time.Now().UnixMilli()
		unreadKeys := unreadSessionKeys(att)
		attTasks := switcherTaskAttentionMap(tasks.Get(), att)
		bot := findBot(curBot)
		mainStatus := botStatus(curBot, att, nowMs)

		var mainTrailing core.Node
		switch mainStatus {
		case "working":
			mainTrailing = dotNode("successSolid", func() core.Color { return cx.Palette().Success })
		case "needs":
			mainTrailing = dotNode("warningSolid", colors.Warn)
		}

		items := []core.Node{
			sidebarRow(
				locales.NavMainChat(cx),
				prefix+"-session-main",
				bloubAvatarView(appCtx, cx, bot, 20, uploadTick.Get, client, onUploadLoaded),
				mainTrailing,
				func() bool { return isMainActive },
				36,
				func() {
					if onSelected != nil {
						onSelected()
					}
					navigateTo(appRoute{kind: routeChat, botID: curBot}, true)
				},
			),
		}

		merged := mergeSwitcherSessions([]string{curBot}, sessionsByBot.Get())
		curKey := ""
		if cur.kind == routeChat && cur.sessionID > 0 {
			curKey = switcherKey(curBot, cur.sessionID)
		}
		view := buildSwitcherView(merged, switcherViewOpts{
			NowMs:          nowMs,
			UnreadKeys:     unreadKeys,
			CurrentKey:     curKey,
			AttentionTasks: attTasks,
		})

		renderSessionRow := func(node switcherNode, branchRootKey string, childCount int, expanded bool) core.Node {
			s := node.Session
			sid := s.Id
			bid := s.OwnerBotID
			rowBot := findBot(bid)
			st := sessionStateOf(s.Session, nowMs)
			isUnread := switcherUnread(s, st, unreadKeys)
			meta, hasMeta := switcherRowStatus(s, st, isUnread, attTasks)
			title := sessionDisplayTitle(s.Session)
			timeText := formatSwitcherTime(s.UpdatedAt, nowMs)
			isActive := func() bool {
				r := route.Get()
				return r.kind == routeChat && r.botID == bid && (r.sessionID == sid || (r.sessionID > 0 && curSID == sid))
			}

			var beacon core.Node
			if hasMeta && meta.Beacon != "" {
				switch meta.Beacon {
				case "running":
					beacon = dotNode("successSolid", func() core.Color { return cx.Palette().Success })
				case "review":
					beacon = dotNode("warningSolid", colors.Warn)
				case "error":
					beacon = dotNode("dangerSolid", colors.Danger)
				case "notice":
					beacon = dotNode("blueSolid", colors.Accent)
				}
			}

			leading := core.View{
				Style: core.Style{
					Width:          core.Pt(20),
					Height:         core.Pt(20),
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					FlexShrink:     core.NoShrink,
				},
				Children: []core.Node{
					bloubAvatarView(appCtx, cx, rowBot, 20, uploadTick.Get, client, onUploadLoaded),
				},
			}

			metaRowChildren := []core.Node{}
			if beacon != nil {
				metaRowChildren = append(metaRowChildren, beacon)
			}
			if hasMeta {
				metaRowChildren = append(metaRowChildren, core.Text{
					Content:   meta.Label,
					Style:     core.Style{FontSize: sizes.Micro, FontWeight: ui.Medium},
					StyleFunc: ui.Colored(colors.Muted),
				})
			}
			if node.Depth == 0 && s.TaskKey != nil && *s.TaskKey != "" {
				metaRowChildren = append(metaRowChildren, core.View{
					Style: core.Style{
						Padding:      core.Symmetric(0, 6),
						CornerRadius: sizes.RadiusRow,
						BorderWidth:  1,
					},
					StyleFunc: func() core.Style {
						return core.Style{BorderColor: colors.Border()}
					},
					Children: []core.Node{
						core.Text{
							Content:   *s.TaskKey,
							Style:     core.Style{FontSize: sizes.Micro, FontWeight: ui.Medium},
							StyleFunc: ui.Colored(colors.Muted),
						},
					},
				})
			}
			if timeText != "" {
				metaRowChildren = append(metaRowChildren, core.Text{
					Content:   timeText,
					Style:     core.Style{FontSize: sizes.Micro, FontVariant: core.FontTabularNums},
					StyleFunc: ui.Colored(colors.Muted),
				})
			}

			textCol := []core.Node{
				core.Text{
					Content:  title,
					MaxLines: 1,
					Style:    core.Style{FontSize: sizes.Detail, TextOverflow: core.EllipsizeTail},
					StyleFunc: func() core.Style {
						if isActive() {
							return core.Style{
								Color:      paletteColor("sidebarAccentText", colors.Text),
								FontWeight: ui.Semibold,
							}
						}
						return core.Style{Color: colors.Text(), FontWeight: ui.Medium}
					},
				},
			}
			if len(metaRowChildren) > 0 {
				textCol = append(textCol, core.View{
					Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, Gap: 6},
					Children: metaRowChildren,
				})
			}

			trailingChildren := []core.Node{}
			if isUnread {
				trailingChildren = append(trailingChildren, ui.IconButton{
					Icon:     lucide.Check,
					Label:    "Mark as read",
					Size:     24,
					IconSize: 14,
					TestID:   fmt.Sprintf("%s-mark-read-%d", prefix, sid),
					OnPress:  func() { markSessionRead(bid, sid) },
				})
			}
			if childCount > 0 {
				toggleIcon := lucide.ChevronRight
				if expanded {
					toggleIcon = lucide.ChevronDown
				}
				rootKey := branchRootKey
				trailingChildren = append(trailingChildren, core.View{
					Role:   core.RoleButton,
					TestID: fmt.Sprintf("%s-toggle-tree-%d", prefix, sid),
					Style: core.Style{
						Direction:    core.Row,
						AlignItems:   core.AlignCenter,
						Gap:          2,
						Padding:      core.Symmetric(2, 4),
						CornerRadius: sizes.RadiusRow,
						FlexShrink:   core.NoShrink,
					},
					StyleFunc: func() core.Style {
						return core.Style{Hover: &core.Style{Background: colors.Hover()}}
					},
					OnPress: func(core.PressEvent) {
						expandedBranches.Update(func(prev map[string]bool) map[string]bool {
							next := make(map[string]bool, len(prev)+1)
							maps.Copy(next, prev)
							next[rootKey] = !expanded
							return next
						})
					},
					Children: []core.Node{
						ui.Icon(lucide.GitBranch, 12, colors.Muted),
						core.Text{
							Content:   strconv.Itoa(childCount),
							Style:     core.Style{FontSize: sizes.Micro, FontVariant: core.FontTabularNums},
							StyleFunc: ui.Colored(colors.Muted),
						},
						ui.Icon(toggleIcon, 12, colors.Muted),
					},
				})
			}

			rowChildren := []core.Node{
				leading,
				core.View{
					Style:    ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0), Gap: 2}),
					Children: textCol,
				},
			}
			if len(trailingChildren) > 0 {
				rowChildren = append(rowChildren, core.View{
					Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 2, FlexShrink: core.NoShrink},
					Children: trailingChildren,
				})
			}

			return core.View{
				Role:   core.RoleButton,
				TestID: fmt.Sprintf("%s-session-%d", prefix, sid),
				Style: core.Style{
					Direction:    core.Row,
					AlignItems:   core.AlignCenter,
					Gap:          8,
					MinHeight:    core.Pt(36),
					Padding:      core.Symmetric(6, 8),
					CornerRadius: sizes.RadiusRow,
				},
				StyleFunc: func() core.Style {
					if isActive() {
						return core.Style{
							Background:  paletteColor("sidebarAccent", colors.Hover),
							BorderWidth: 1,
							BorderColor: colors.Accent().Faded(0.18),
						}
					}
					return core.Style{Hover: &core.Style{Background: colors.Hover()}}
				},
				OnPress: func(core.PressEvent) {
					if onSelected != nil {
						onSelected()
					}
					navigateTo(appRoute{kind: routeChat, botID: bid, sessionID: sid}, true)
				},
				Children: rowChildren,
			}
		}

		appendBranches := func(branches []switcherBranch) {
			expOverrides := expandedBranches.Get()
			for _, br := range branches {
				rootKey := switcherKey(br.Root.Session.OwnerBotID, br.Root.Session.Id)
				expanded := br.Expanded
				if override, ok := expOverrides[rootKey]; ok {
					expanded = override
				}
				items = append(items, renderSessionRow(br.Root, rootKey, len(br.Descendants), expanded))
				if expanded && len(br.Descendants) > 0 {
					childNodes := make([]core.Node, 0, len(br.Descendants))
					for _, desc := range br.Descendants {
						childNodes = append(childNodes, renderSessionRow(desc, rootKey, 0, false))
					}
					items = append(items, core.View{
						Style: core.Style{
							Padding: core.Edges{Left: 12},
							Borders: core.Edges{Left: 1},
							Gap:     2,
						},
						StyleFunc: func() core.Style {
							return core.Style{BorderColor: colors.Border()}
						},
						Children: childNodes,
					})
				}
			}
		}

		if len(view.Active) > 0 {
			var unreadList []switcherSession
			for _, br := range view.Active {
				if switcherUnread(br.Root.Session, sessionStateOf(br.Root.Session.Session, nowMs), unreadKeys) {
					unreadList = append(unreadList, br.Root.Session)
				}
				for _, d := range br.Descendants {
					if switcherUnread(d.Session, sessionStateOf(d.Session.Session, nowMs), unreadKeys) {
						unreadList = append(unreadList, d.Session)
					}
				}
			}
			var markAllAction core.Node
			if len(unreadList) > 0 {
				listCopy := unreadList
				markAllAction = ui.Button{
					Text:    fmt.Sprintf("Mark all read (%d)", len(listCopy)),
					Variant: ui.ButtonGhost,
					Size:    ui.SizeSmall,
					TestID:  prefix + "-mark-all-read",
					OnPress: func() {
						for _, u := range listCopy {
							markSessionRead(u.OwnerBotID, u.Id)
						}
					},
				}
			}
			items = append(items, sectionLabel("Active", markAllAction))
			appendBranches(view.Active)
		}

		if len(view.Recent) > 0 {
			items = append(items, sectionLabel("Recent", nil))
			appendBranches(view.Recent)
		}

		return core.View{Style: core.Style{Gap: 2}, Children: items}
	}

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
							createSession(resolveDefaultBot())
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
								return renderSessionList(cx, "sheet", func() { sessionsSheetOpen.Set(false) })
							}),
						},
					},
				},
			},
		},
	}

	// Desktop Left Sidebar (260pt default, 180-380pt, 28pt lead + 8pt gap vertical edge)
	searchTrigger := core.View{
		Role:   core.RoleButton,
		TestID: "sidebar-search",
		Style: core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Gap:          8,
			Height:       core.Pt(36),
			Padding:      core.Symmetric(4, 8),
			CornerRadius: sizes.RadiusRow,
			BorderWidth:  1,
		},
		StyleFunc: func() core.Style {
			return core.Style{
				Background:  colors.Surface(),
				BorderColor: colors.Border(),
				Hover:       &core.Style{Background: colors.Hover()},
			}
		},
		OnPress: func(core.PressEvent) { openSwitcher("") },
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Width:          core.Pt(28),
					Height:         core.Pt(28),
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					FlexShrink:     core.NoShrink,
				},
				Children: []core.Node{ui.Icon(lucide.Search, 16, colors.Muted)},
			},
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
						sidebarRow(
							locales.NavBoard(cx),
							"sidebar-board",
							ui.Icon(lucide.ListTodo, 16, colors.Muted),
							core.Show{
								When: func() bool { return attentionCount() > 0 },
								Then: func(_ *core.Scope) core.Node {
									return ui.Badge{TextFunc: func() string { return strconv.Itoa(attentionCount()) }, Variant: ui.BadgeWarn}
								},
							},
							func() bool {
								r := route.Get()
								return r.isBoardSurface() || r.kind == routeTaskDetail
							},
							36,
							func() { navigateTo(parseRoute("/board"), true) },
						),
						sidebarRow(
							locales.Artifacts(cx),
							"sidebar-artifacts",
							ui.Icon(lucide.Files, 16, colors.Muted),
							nil,
							func() bool {
								r := route.Get()
								return r.kind == routeWebPassthrough && strings.HasPrefix(r.rawPath, "/artifacts")
							},
							36,
							func() { navigateTo(parseRoute("/artifacts"), true) },
						),
						sidebarRow(
							locales.NavIntegrations(cx),
							"sidebar-integrations",
							ui.Icon(lucide.Cable, 16, colors.Muted),
							nil,
							func() bool {
								return route.Get().isIntegrationsSurface()
							},
							36,
							func() { navigateTo(parseRoute("/integrations"), true) },
						),
					},
				},
				sectionLabel(locales.NavBots(cx), ui.IconButton{
					Icon:     lucide.Plus,
					Label:    locales.NavNewBot(cx),
					Size:     24,
					IconSize: 14,
					TestID:   "sidebar-new-bot",
					OnPress:  func() { createBotOpen.Set(true) },
				}),
				core.Dynamic(func(cx *core.Scope) core.Node {
					list := bots.Get()
					att := attention.Get()
					nowMs := time.Now().UnixMilli()
					items := make([]core.Node, 0, len(list))
					for _, bot := range list {
						b := bot
						id := botIDValue(b)
						name := cmp.Or(b.Name, id)
						st := botStatus(id, att, nowMs)
						var trailing core.Node
						switch st {
						case "needs":
							trailing = core.View{
								Style: core.Style{
									Direction:  core.Row,
									AlignItems: core.AlignCenter,
									Gap:        4,
									FlexShrink: core.NoShrink,
								},
								Children: []core.Node{
									dotNode("warningSolid", colors.Warn),
									core.Text{
										Content:   "Needs you",
										Style:     core.Style{FontSize: sizes.Micro, FontWeight: ui.Medium},
										StyleFunc: ui.Colored(colors.Warn),
									},
								},
							}
						case "working":
							trailing = dotNode("successSolid", func() core.Color { return cx.Palette().Success })
						}
						items = append(items, sidebarRow(
							name,
							"sidebar-bot-"+id,
							bloubAvatarView(appCtx, cx, b, 28, uploadTick.Get, client, onUploadLoaded),
							trailing,
							func() bool {
								cur := route.Get()
								return cur.kind == routeChat && cur.botID == id
							},
							40,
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
			Style: core.Style{Width: core.Pct(100), Gap: 2, Padding: core.Symmetric(4, 4)},
			Children: []core.Node{
				core.Show{
					When: hasQuota,
					Then: func(cx *core.Scope) core.Node {
						return sidebarRow(
							locales.NavQuota(cx),
							"sidebar-quota",
							ui.Icon(lucide.Gauge, 16, colors.Muted),
							core.Text{
								ContentFunc: quotaSummary,
								Style:       core.Style{FontSize: sizes.Micro, FontWeight: ui.Medium, FontVariant: core.FontTabularNums, FlexShrink: core.NoShrink},
								StyleFunc: ui.Colored(func() core.Color {
									if quotaAlert() {
										return colors.Warn()
									}
									return colors.Muted()
								}),
							},
							func() bool { return false },
							36,
							func() {
								quotaOpen.Set(true)
								refreshAllQuotas()
							},
						)
					},
				},
				sidebarRow(
					locales.NavSettings(cx),
					"sidebar-settings",
					ui.Icon(lucide.Settings, 16, colors.Muted),
					core.Show{
						When: func() bool { return providerErrors() > 0 },
						Then: func(_ *core.Scope) core.Node { return dotNode("dangerSolid", colors.Danger) },
					},
					func() bool { return route.Get().isSettingsRoute() },
					36,
					func() { navigateTo(appRoute{kind: routeSettingsGeneral}, true) },
				),
				core.Show{
					When: func() bool { return cfg.onSwitchWorkspace != nil },
					Then: func(cx *core.Scope) core.Node {
						return sidebarRow(
							locales.SwitchWorkspace(cx),
							"sidebar-switch-workspace",
							ui.Icon(lucide.FolderOpen, 16, colors.Muted),
							nil,
							func() bool { return false },
							36,
							func() {
								if cfg.onSwitchWorkspace != nil {
									cfg.onSwitchWorkspace()
								}
							},
						)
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
			OnPress:  func() { createSession(resolveDefaultBot()) },
		},
	}

	rightRailNodes := []core.Node{
		ui.ScrollView{
			Children: []core.Node{
				core.View{
					Style: core.Style{Padding: core.Symmetric(4, 8), Gap: 2},
					Children: []core.Node{
						core.Dynamic(func(cx *core.Scope) core.Node {
							return renderSessionList(cx, "rail", nil)
						}),
					},
				},
			},
		},
	}

	botSubpageTitle := func(rawPath string) string {
		switch {
		case strings.Contains(rawPath, "/artifacts"):
			return "Artifacts"
		case strings.Contains(rawPath, "/automations"):
			return "Automations"
		case strings.Contains(rawPath, "/bot"):
			return "Bot settings"
		case strings.Contains(rawPath, "/integrations"):
			return "Integrations"
		case strings.Contains(rawPath, "/sessions"):
			return "Sessions"
		default:
			return ""
		}
	}

	desktopHeader := []core.Node{
		core.Show{
			When: func() bool { return route.Get().kind == routeChat },
			Then: func(_ *core.Scope) core.Node {
				return core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, MinWidth: core.Pt(0)},
					Children: []core.Node{
						core.Dynamic(func(cx *core.Scope) core.Node {
							bid := cmp.Or(route.Get().botID, resolveDefaultBot())
							return bloubAvatarView(appCtx, cx, findBot(bid), 28, uploadTick.Get, client, onUploadLoaded)
						}),
						core.View{
							Role:   core.RoleButton,
							TestID: "header-bot-name",
							Style:  core.Style{Padding: core.Symmetric(2, 4), CornerRadius: sizes.RadiusRow},
							StyleFunc: func() core.Style {
								return core.Style{Hover: &core.Style{Background: colors.Hover()}}
							},
							OnPress: func(core.PressEvent) {
								navigateTo(appRoute{kind: routeChat, botID: resolveDefaultBot()}, true)
							},
							Children: []core.Node{
								core.Text{
									ContentFunc: currentBotName,
									Style:       core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium},
									StyleFunc:   ui.Colored(colors.Muted),
								},
							},
						},
						core.Text{
							Content:   "/",
							Style:     core.Style{FontSize: sizes.Detail},
							StyleFunc: ui.Colored(colors.Muted),
						},
						core.Text{
							ContentFunc: activeSessionTitle.Get,
							MaxLines:    1,
							Style:       core.Style{FontSize: sizes.Detail, FontWeight: ui.Semibold, TextOverflow: core.EllipsizeTail},
							StyleFunc:   ui.Colored(colors.Text),
						},
					},
				}
			},
		},
		core.Show{
			When: func() bool { return route.Get().kind == routeTaskDetail },
			Then: func(cx *core.Scope) core.Node {
				return core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
					Children: []core.Node{
						ui.Button{
							Text:    locales.NavBoard(cx),
							Variant: ui.ButtonGhost,
							Size:    ui.SizeSmall,
							TestID:  "header-back-board",
							OnPress: func() { navigateTo(parseRoute("/board"), true) },
						},
						core.Text{
							Content:   "/",
							Style:     core.Style{FontSize: sizes.Detail},
							StyleFunc: ui.Colored(colors.Muted),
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
			When: func() bool {
				r := route.Get()
				return r.kind == routeWebPassthrough && r.botID != "" && botSubpageTitle(r.rawPath) != ""
			},
			Then: func(_ *core.Scope) core.Node {
				return core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
					Children: []core.Node{
						ui.Button{
							TextFunc: currentBotName,
							Variant:  ui.ButtonGhost,
							Size:     ui.SizeSmall,
							TestID:   "header-back-bot",
							OnPress: func() {
								navigateTo(appRoute{kind: routeChat, botID: route.GetUntracked().botID}, true)
							},
						},
						core.Text{
							Content:   "/",
							Style:     core.Style{FontSize: sizes.Detail},
							StyleFunc: ui.Colored(colors.Muted),
						},
						core.Text{
							ContentFunc: func() string { return botSubpageTitle(route.Get().rawPath) },
							Style:       core.Style{FontSize: sizes.Detail, FontWeight: ui.Semibold},
							StyleFunc:   ui.Colored(colors.Text),
						},
					},
				}
			},
		},
	}

	desktopActions := []core.Node{
		core.Show{
			When: func() bool { return route.Get().kind == routeChat && currentBotMeta.Get().TaskKey != "" },
			Then: func(_ *core.Scope) core.Node {
				return core.View{
					Role:   core.RoleButton,
					TestID: "header-task-key-pill",
					Style: core.Style{
						Padding:      core.Symmetric(2, 8),
						CornerRadius: sizes.RadiusPill,
						BorderWidth:  1,
					},
					StyleFunc: func() core.Style {
						return core.Style{
							Background:  colors.Surface(),
							BorderColor: colors.Border(),
							Hover:       &core.Style{Background: colors.Hover()},
						}
					},
					OnPress: func(core.PressEvent) {
						if tk := currentBotMeta.GetUntracked().TaskKey; tk != "" {
							navigateTo(appRoute{kind: routeTaskDetail, taskKey: tk}, true)
						}
					},
					Children: []core.Node{
						core.Text{
							ContentFunc: func() string { return currentBotMeta.Get().TaskKey },
							Style:       core.Style{FontSize: sizes.Caption, FontWeight: ui.Medium},
							StyleFunc:   ui.Colored(colors.Text),
						},
					},
				}
			},
		},
		core.Show{
			When: func() bool { return route.Get().kind == routeChat },
			Then: func(cx *core.Scope) core.Node {
				return core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4},
					Children: []core.Node{
						sessionToolsMenu("desktop-session-tools"),
						ui.IconButton{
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
						},
					},
				}
			},
		},
	}

	shell := ui.SidebarShell{
		Variant:      ui.SidebarShellInset,
		ChromeStyle:  func() core.Style { return core.Style{Background: 0} },
		Open:         sidebarOpen.Get,
		OnOpenChange: func(open bool) { sidebarOpen.Set(open); _ = storage.SetItem(sidebarOpenKey, strconv.FormatBool(open)) },
		Width:        sidebarWidth.Get,
		OnWidthChange: func(w core.Points) {
			sidebarWidth.Set(w)
			_ = storage.SetItem(sidebarWidthKey, strconv.FormatFloat(float64(w), 'f', 0, 64))
		},
		DefaultWidth:  260,
		MinWidth:      180,
		MaxWidth:      380,
		Sidebar:       sidebarBody,
		SidebarFooter: sidebarFooter,
		Header:        desktopHeader,
		Actions:       desktopActions,
		Content: []core.Node{
			keepAliveWebSurface,
			core.Show{
				When: func() bool { return route.Get().kind == routeBots },
				Then: func(cx *core.Scope) core.Node {
					return botsPage(cx, botsPageProps{
						Bots:           bots.Get,
						Attention:      attention.Get,
						QuotaSummary:   quotaSummary,
						QuotaAlert:     quotaAlert,
						HasQuota:       hasQuota,
						UploadTick:     uploadTick.Get,
						Client:         client,
						AppCtx:         appCtx,
						OnUploadLoaded: onUploadLoaded,
						OnSelectBot:    func(id string) { navigateTo(appRoute{kind: routeChat, botID: id}, true) },
						OnOpenSearch:   func() { openSwitcher("") },
						OnOpenCreate:   func() { createBotOpen.Set(true) },
						OnOpenQuota:    func() { quotaOpen.Set(true); refreshAllQuotas() },
					})
				},
			},
			core.Show{
				When: func() bool {
					k := route.Get().kind
					return k == routeSettingsIndex || k == routeSettingsGeneral
				},
				Then: func(_ *core.Scope) core.Node { return settingsGeneralContent },
			},
			core.Show{
				When: func() bool { return route.Get().kind == routeSettingsProviders },
				Then: func(_ *core.Scope) core.Node { return settingsProvidersContent },
			},
			core.Show{
				When: func() bool { return route.Get().kind == routeSettingsRunners },
				Then: func(_ *core.Scope) core.Node { return settingsRunnersContent },
			},
			core.Show{
				When: func() bool { return route.Get().kind == routeSettingsPrompts },
				Then: func(_ *core.Scope) core.Node { return settingsPromptsContent },
			},
			core.Show{
				When: func() bool { return route.Get().kind == routeSettingsAbout },
				Then: func(_ *core.Scope) core.Node { return settingsAboutContent },
			},
		},
	}

	// Render right Sessions rail as a sibling of ui.SidebarShell so the center inset
	// card keeps all four rounded corners and both side rails share the sidebar canvas.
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
			return core.Style{Background: paletteColor("sidebar", colors.Background), Color: colors.Text()}
		},
		Children: []core.Node{
			core.View{
				Style:    ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0)}),
				Children: []core.Node{shell},
			},
			rightRailPanel,
		},
	}

	// Mobile 4-Tab IA (Bots / Board / Integrations / Settings) with ONE single
	// keepAliveWebSurface mounted once and never remounted across tab switches or
	// secondary routes. Uses native mobile.TabBar (iOS Liquid Glass / Android M3)
	// and drawn base.Tabs on Web, hidden automatically on secondary routes.
	buildMobileShell := func(cx *core.Scope) core.Node {
		mobileTabIndex := func() int {
			r := route.Get()
			switch {
			case r.kind == routeBots || r.kind == routeChat:
				return 0
			case r.isBoardSurface() || r.kind == routeTaskDetail:
				return 1
			case r.isIntegrationsSurface():
				return 2
			case r.isSettingsRoute():
				return 3
			default:
				return 0
			}
		}

		onSelectTab := func(idx int) {
			switch idx {
			case 0:
				navigateTo(appRoute{kind: routeBots}, true)
			case 1:
				navigateTo(parseRoute("/board"), true)
			case 2:
				navigateTo(parseRoute("/integrations"), true)
			case 3:
				navigateTo(appRoute{kind: routeSettingsIndex}, true)
			}
		}

		barHidden := func() bool {
			return !isMobileTabRoot(route.Get()) || cx.Env().KeyboardHeight() > 0
		}

		useNativeTabBar := cx.Env().OS() == core.OSIOS || cx.Env().OS() == core.OSAndroid
		floatingTabBar := cx.Env().OS() == core.OSIOS
		barHeight := core.NewSignal(cx, core.Points(0))

		mobileHeader := core.Show{
			When: func() bool { return !isMobileTabRoot(route.Get()) },
			Then: func(cx *core.Scope) core.Node {
				backTarget := func() (string, appRoute) {
					r := route.Get()
					switch {
					case r.kind == routeChat:
						return locales.NavBots(cx), appRoute{kind: routeBots}
					case r.kind == routeTaskDetail:
						return locales.NavBoard(cx), parseRoute("/board")
					case r.kind == routeSettingsGeneral || r.kind == routeSettingsProviders || r.kind == routeSettingsRunners || r.kind == routeSettingsPrompts || r.kind == routeSettingsAbout || (r.kind == routeWebPassthrough && strings.HasPrefix(r.rawPath, "/settings/")):
						return locales.NavSettings(cx), appRoute{kind: routeSettingsIndex}
					case r.kind == routeWebPassthrough && r.botID != "":
						return currentBotName(), appRoute{kind: routeChat, botID: r.botID}
					default:
						return locales.NavBots(cx), appRoute{kind: routeBots}
					}
				}

				headerTitle := func() string {
					r := route.Get()
					switch r.kind {
					case routeSettingsGeneral:
						return locales.SettingsGeneral(cx)
					case routeSettingsProviders:
						return locales.SettingsProviders(cx)
					case routeSettingsRunners:
						return locales.SettingsRunners(cx)
					case routeSettingsPrompts:
						return locales.SettingsPrompts(cx)
					case routeSettingsAbout:
						return locales.SettingsAbout(cx)
					case routeTaskDetail:
						return r.taskKey
					case routeWebPassthrough:
						if strings.HasPrefix(r.rawPath, "/settings/providers") {
							return locales.SettingsProviders(cx)
						}
						if strings.HasPrefix(r.rawPath, "/settings/runners") {
							return locales.SettingsRunners(cx)
						}
						if strings.HasPrefix(r.rawPath, "/settings/prompts") {
							return locales.SettingsPrompts(cx)
						}
						if strings.HasPrefix(r.rawPath, "/settings/about") {
							return locales.SettingsAbout(cx)
						}
						if sub := botSubpageTitle(r.rawPath); sub != "" {
							return sub
						}
						return ""
					case routeChat, routeBots, routeSettingsIndex:
						return ""
					default:
						return ""
					}
				}

				return core.View{
					TestID: "mobile-secondary-header",
					Style: core.Style{
						PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea},
						Borders:    core.Edges{Bottom: 1},
						FlexShrink: core.NoShrink,
					},
					StyleFunc: func() core.Style {
						return core.Style{Background: colors.Background(), BorderColor: colors.Border()}
					},
					Children: []core.Node{
						core.View{
							Style: core.Style{
								Direction:      core.Row,
								AlignItems:     core.AlignCenter,
								JustifyContent: core.JustifySpaceBetween,
								Height:         core.Pt(56),
								Padding:        core.Edges{Left: 8, Right: 8},
								Gap:            8,
							},
							Children: []core.Node{
								ui.Button{
									TextFunc: func() string {
										lbl, _ := backTarget()
										return lbl
									},
									Icon:    lucide.ArrowLeft,
									Variant: ui.ButtonGhost,
									Size:    ui.SizeSmall,
									TestID:  "mobile-header-back",
									OnPress: func() {
										_, target := backTarget()
										navigateTo(target, true)
									},
								},
								core.Show{
									When: func() bool { return route.Get().kind == routeChat },
									Then: func(_ *core.Scope) core.Node {
										return core.View{
											Role:   core.RoleButton,
											TestID: "mobile-open-sessions",
											Style: core.Style{
												FlexGrow:       1,
												FlexShrink:     core.Shrink(1),
												MinWidth:       core.Pt(0),
												AlignItems:     core.AlignCenter,
												JustifyContent: core.JustifyCenter,
												Padding:        core.Symmetric(4, 8),
												CornerRadius:   sizes.RadiusRow,
											},
											StyleFunc: func() core.Style {
												return core.Style{Hover: &core.Style{Background: colors.Hover()}}
											},
											OnPress: func(core.PressEvent) { sessionsSheetOpen.Set(true) },
											Children: []core.Node{
												core.Text{
													ContentFunc: currentBotName,
													MaxLines:    1,
													Style:       core.Style{FontSize: sizes.Detail, FontWeight: ui.Semibold, TextOverflow: core.EllipsizeTail},
													StyleFunc:   ui.Colored(colors.Text),
												},
												core.Text{
													ContentFunc: activeSessionTitle.Get,
													MaxLines:    1,
													Style:       core.Style{FontSize: sizes.Micro, TextOverflow: core.EllipsizeTail},
													StyleFunc:   ui.Colored(colors.Muted),
												},
											},
										}
									},
									Else: func(_ *core.Scope) core.Node {
										return core.View{
											Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, MinWidth: core.Pt(0)},
											Children: []core.Node{
												core.Text{
													ContentFunc: headerTitle,
													MaxLines:    1,
													Style:       core.Style{FontSize: sizes.Body, FontWeight: ui.Semibold, TextOverflow: core.EllipsizeTail},
													StyleFunc:   ui.Colored(colors.Text),
												},
											},
										}
									},
								},
								core.Show{
									When: func() bool { return route.Get().kind == routeChat },
									Then: func(_ *core.Scope) core.Node {
										return sessionToolsMenu("mobile-session-tools")
									},
									Else: func(_ *core.Scope) core.Node {
										return core.View{Style: core.Style{Width: core.Pt(32), FlexShrink: core.NoShrink}}
									},
								},
							},
						},
					},
				}
			},
		}

		var tabBarNode core.Node
		if useNativeTabBar {
			tabBarNode = mobile.TabBar{
				ItemsFunc: func() []mobile.TabBarItem {
					var boardBadge mobile.TabBadge
					if n := attentionCount(); n > 0 {
						boardBadge = mobile.TabBadge{Text: strconv.Itoa(n)}
					}
					var settingsBadge mobile.TabBadge
					if n := providerErrors(); n > 0 {
						settingsBadge = mobile.TabBadge{Dot: true}
					}
					return []mobile.TabBarItem{
						{Title: locales.NavBots(cx), Icon: "bubble.left.and.bubble.right.fill", SVG: lucide.Bot(), TestID: "tab-bots"},
						{Title: locales.NavBoard(cx), Icon: "checklist", SVG: lucide.ListTodo(), Badge: boardBadge, TestID: "tab-board"},
						{Title: locales.NavIntegrations(cx), Icon: "puzzlepiece.extension.fill", SVG: lucide.Cable(), TestID: "tab-integrations"},
						{Title: locales.NavSettings(cx), Icon: "gearshape.fill", SVG: lucide.Settings(), Badge: settingsBadge, TestID: "tab-settings"},
					}
				},
				Selected: mobileTabIndex,
				OnChange: onSelectTab,
				Edge:     mobile.TabBarBottom,
				Label:    locales.NavNavigation(cx),
				TestID:   "tab-bar",
				Style:    core.Style{FlexGrow: 1},
			}
		} else {
			type drawnTabSpec struct {
				idx    int
				label  string
				icon   func() *core.SVG
				testID string
				badge  func() core.Node
			}
			tabSpecs := []drawnTabSpec{
				{idx: 0, label: locales.NavBots(cx), icon: lucide.Bot, testID: "tab-bots"},
				{
					idx: 1, label: locales.NavBoard(cx), icon: lucide.ListTodo, testID: "tab-board",
					badge: func() core.Node {
						return core.Show{
							When: func() bool { return attentionCount() > 0 },
							Then: func(_ *core.Scope) core.Node {
								return ui.Badge{TextFunc: func() string { return strconv.Itoa(attentionCount()) }, Variant: ui.BadgeWarn}
							},
						}
					},
				},
				{idx: 2, label: locales.NavIntegrations(cx), icon: lucide.Cable, testID: "tab-integrations"},
				{
					idx: 3, label: locales.NavSettings(cx), icon: lucide.Settings, testID: "tab-settings",
					badge: func() core.Node {
						return core.Show{
							When: func() bool { return providerErrors() > 0 },
							Then: func(_ *core.Scope) core.Node { return dotNode("dangerSolid", colors.Danger) },
						}
					},
				},
			}
			drawnTabs := make([]core.Node, 0, len(tabSpecs))
			for _, spec := range tabSpecs {
				sp := spec
				isSel := func() bool { return mobileTabIndex() == sp.idx }
				iconRow := []core.Node{
					ui.Icon(sp.icon, 20, func() core.Color {
						if isSel() {
							return colors.Accent()
						}
						return colors.Muted()
					}),
				}
				if sp.badge != nil {
					iconRow = append(iconRow, sp.badge())
				}
				drawnTabs = append(drawnTabs, base.Tab{
					Label:    sp.label,
					TestID:   sp.testID,
					Selected: isSel,
					OnPress:  func(core.PressEvent) { onSelectTab(sp.idx) },
					Style: core.Style{
						FlexGrow:       1,
						FlexBasis:      core.Pt(0),
						MinWidth:       core.Pt(0),
						MinHeight:      core.Pt(52),
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
						Gap:            2,
						Padding:        core.Symmetric(4, 4),
					},
					Children: []core.Node{
						core.View{
							Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4},
							Children: iconRow,
						},
						core.Text{
							Content:  sp.label,
							MaxLines: 1,
							Style:    core.Style{FontSize: sizes.Micro, FontWeight: ui.Medium},
							StyleFunc: ui.Colored(func() core.Color {
								if isSel() {
									return colors.Accent()
								}
								return colors.Muted()
							}),
						},
					},
				})
			}
			tabBarNode = base.Tabs{
				Label:  locales.NavNavigation(cx),
				TestID: "tab-bar",
				Style: core.Style{
					Direction:  core.Row,
					AlignItems: core.AlignCenter,
					PaddingEnv: core.EnvEdges{Bottom: core.EnvSafeArea},
					Borders:    core.Edges{Top: 1},
				},
				StyleFunc: func() core.Style {
					return core.Style{
						Background:  paletteColor("sidebar", colors.Background),
						BorderColor: colors.Border(),
					}
				},
				Children: drawnTabs,
			}
		}

		mobileViewport := core.View{
			Style: ui.FillRest.Merge(core.Style{Width: core.Pct(100), MinHeight: core.Pt(0)}),
			StyleFunc: func() core.Style {
				st := core.Style{Background: colors.Background()}
				if isMobileTabRoot(route.Get()) {
					st.PaddingEnv = core.EnvEdges{Top: core.EnvSafeArea}
				}
				if floatingTabBar && !barHidden() {
					st.Padding = core.Edges{Bottom: barHeight.Get()}
				}
				return st
			},
			Children: []core.Node{
				keepAliveWebSurface,
				core.Show{
					When: func() bool { return route.Get().kind == routeBots },
					Then: func(cx *core.Scope) core.Node {
						return botsPage(cx, botsPageProps{
							Bots:           bots.Get,
							Attention:      attention.Get,
							QuotaSummary:   quotaSummary,
							QuotaAlert:     quotaAlert,
							HasQuota:       hasQuota,
							UploadTick:     uploadTick.Get,
							Client:         client,
							AppCtx:         appCtx,
							OnUploadLoaded: onUploadLoaded,
							OnSelectBot:    func(id string) { navigateTo(appRoute{kind: routeChat, botID: id}, true) },
							OnOpenSearch:   func() { openSwitcher("") },
							OnOpenCreate:   func() { createBotOpen.Set(true) },
							OnOpenQuota:    func() { quotaOpen.Set(true); refreshAllQuotas() },
						})
					},
				},
				core.Show{
					When: func() bool { return route.Get().kind == routeSettingsIndex },
					Then: func(_ *core.Scope) core.Node { return settingsIndexContent },
				},
				core.Show{
					When: func() bool { return route.Get().kind == routeSettingsGeneral },
					Then: func(_ *core.Scope) core.Node { return settingsGeneralContent },
				},
				core.Show{
					When: func() bool { return route.Get().kind == routeSettingsProviders },
					Then: func(_ *core.Scope) core.Node { return settingsProvidersContent },
				},
				core.Show{
					When: func() bool { return route.Get().kind == routeSettingsRunners },
					Then: func(_ *core.Scope) core.Node { return settingsRunnersContent },
				},
				core.Show{
					When: func() bool { return route.Get().kind == routeSettingsPrompts },
					Then: func(_ *core.Scope) core.Node { return settingsPromptsContent },
				},
				core.Show{
					When: func() bool { return route.Get().kind == routeSettingsAbout },
					Then: func(_ *core.Scope) core.Node { return settingsAboutContent },
				},
			},
		}

		return core.View{
			TestID: "dex-mobile-shell",
			Style:  ui.FillRest.Merge(core.Style{Width: core.Pct(100), Height: core.Pct(100)}),
			StyleFunc: func() core.Style {
				return core.Style{Background: colors.Background(), Color: colors.Text()}
			},
			Children: []core.Node{
				core.View{
					TestID: "mobile-tab-shell",
					Style:  ui.FillRest.Merge(core.Style{Width: core.Pct(100), Height: core.Pct(100)}),
					Children: []core.Node{
						mobileHeader,
						mobileViewport,
						core.View{
							TestID: "mobile-tab-bar-container",
							OnLayout: func(b core.Bounds) {
								if floatingTabBar {
									barHeight.Set(b.Size.Height)
								}
							},
							StyleFunc: func() core.Style {
								var st core.Style
								if floatingTabBar {
									st = core.Style{Position: core.Absolute, Right: core.Pt(0), Bottom: core.Pt(0), Left: core.Pt(0)}
								}
								if barHidden() {
									st.Display = core.DisplayNone
								}
								return st
							},
							Children: []core.Node{tabBarNode},
						},
					},
				},
			},
		}
	}

	switcher := globalSwitcherDialog(cx, switcherDialogProps{
		Open:           commandOpen.Get,
		InitialBot:     commandInitialBot.Get,
		OnClose:        func() { commandOpen.Set(false) },
		Bots:           bots.Get,
		SessionsByBot:  sessionsByBot.Get,
		Attention:      attention.Get,
		Tasks:          tasks.Get,
		CurrentBotID:   resolveDefaultBot,
		UploadTick:     uploadTick.Get,
		Client:         client,
		AppCtx:         appCtx,
		OnUploadLoaded: onUploadLoaded,
		OnNavigate:     func(r appRoute) { navigateTo(r, true) },
		OnNewSession:   createSession,
	})

	createDialog := botCreateDialog(cx, botCreateDialogProps{
		Open:    createBotOpen.Get,
		OnClose: func() { createBotOpen.Set(false) },
		Client:  client,
		AppCtx:  appCtx,
		Models:  modelsList.Get,
		Default: defaultBot.Get,
		OnCreated: func(created *apitypes.Bot) {
			refreshBots(false)
			if created != nil {
				if id := botIDValue(*created); id != "" {
					navigateTo(appRoute{kind: routeChat, botID: id}, true)
				}
			}
		},
	})

	quotaDlg := quotaDialog(cx, quotaDialogProps{
		Open:            quotaOpen.Get,
		OnClose:         func() { quotaOpen.Set(false) },
		Settings:        settingsData.Get,
		Quotas:          quotas.Get,
		OnRefresh:       func(providerID string) { fetchProviderQuota(appCtx, cx, client, providerID, quotas) },
		OnRefreshAll:    refreshAllQuotas,
		OnOpenProviders: func() { navigateTo(parseRoute("/settings/providers"), true) },
	})

	return core.View{
		Style: core.Style{FlexGrow: 1, Width: core.Pct(100), Height: core.Pct(100)},
		Children: []core.Node{
			core.Show{
				When: isMobileLayout.Get,
				Then: buildMobileShell,
				Else: func(_ *core.Scope) core.Node { return rootRow },
			},
			sessionsSheet,
			switcher,
			createDialog,
			quotaDlg,
		},
	}
}
