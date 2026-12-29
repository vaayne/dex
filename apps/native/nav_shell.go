package main

import (
	"maps"
	"math"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/vaayne/dex/apps/native/locales"
	"github.com/vaayne/dex/internal/api"
)

const (
	nativeSidebarOpenKey                  = "dex.sidebar.open"
	nativeSidebarWidthKey                 = "dex.sidebar.width"
	nativeSidebarMinWidth     core.Points = 180
	nativeSidebarMaxWidth     core.Points = 380
	nativeSidebarDefaultWidth core.Points = 260
	nativeSidebarMacInset     core.Points = 6
	nativeSidebarMinMain      core.Points = 320
	nativeSidebarKeyStep      core.Points = 20
	nativeSidebarGearInset    core.Points = 36
)

func clampNativeSidebarWidth(width core.Points) core.Points {
	rounded := core.Points(math.Round(float64(width)))
	return min(max(rounded, nativeSidebarMinWidth), nativeSidebarMaxWidth)
}

type nativeChromeMode uint8

const (
	chromeNone nativeChromeMode = iota
	chromeSidebar
	chromeTabs
)

func (s *workspaceShell) initNavSignals(cx *core.Scope, target string) {
	initialSidebarOpen := true
	// Storage.GetItem is reactive in NSGo; read it untracked so saving the
	// toggle state never re-runs the outer Dynamic that owns the WebView.
	saved := core.Untracked(cx, func() string {
		v, _ := cx.Storage().GetItem(nativeSidebarOpenKey)
		return v
	})
	if saved == "false" {
		initialSidebarOpen = false
	}
	initialSidebarWidth := nativeSidebarDefaultWidth
	savedWidth := core.Untracked(cx, func() string {
		v, _ := cx.Storage().GetItem(nativeSidebarWidthKey)
		return v
	})
	if parsed, err := strconv.Atoi(savedWidth); err == nil {
		w := core.Points(parsed)
		if w >= nativeSidebarMinWidth && w <= nativeSidebarMaxWidth {
			initialSidebarWidth = w
		}
	}
	initialPath := "/b/default"
	if core.Untracked(cx, func() bool { return touchPlatform(cx) && isPhoneViewport(cx) }) {
		initialPath = "/bots"
	}
	s.nativeNavActive = core.NewSignal(cx, false)
	s.sidebarOpen = core.NewSignal(cx, initialSidebarOpen)
	s.sidebarWidth = core.NewSignal(cx, initialSidebarWidth)
	s.dirtyBots = core.NewSignalFunc(cx, map[string]bool{}, maps.Equal)
	s.currentPath = core.NewSignal(cx, initialPath)
	s.boardAttentionInWeb = core.NewSignal(cx, false)
	s.isTabRoot = core.NewSignal(cx, true)
	s.webOverlays = core.NewSignal(cx, 0)
	s.providerErrors = core.NewSignal(cx, 0)
	s.tabBarHeight = core.NewSignal(cx, core.Points(0))
	s.avatarTick = core.NewSignal(cx, uint64(0))
	s.target = target
	if target == localWorkspaceTarget {
		s.targetLabel = locales.LocalWorkspace(cx)
	} else {
		s.targetLabel = workspaceShortLabel(target)
	}
	s.toggleSidebar = func() {
		if s.sidebarOpen == nil {
			return
		}
		next := !s.sidebarOpen.GetUntracked()
		s.sidebarOpen.Set(next)
		_ = cx.Storage().SetItem(nativeSidebarOpenKey, strconv.FormatBool(next))
	}
}

func isPhoneViewport(cx *core.Scope) bool {
	size := cx.Env().Window()
	if size.Width <= 0 || size.Height <= 0 {
		return cx.Env().Idiom() == core.IdiomPhone
	}
	return size.Width < 640 || size.Height < 500
}

func (s *workspaceShell) isNativeNavActive() bool {
	return s.nativeNavActive != nil && s.nativeNavActive.GetUntracked()
}

func (s *workspaceShell) isNativeNavActiveTracked() bool {
	return s.nativeNavActive != nil && s.nativeNavActive.Get()
}

func (s *workspaceShell) setNativeNavActive(active bool) {
	if s.nativeNavActive != nil {
		s.nativeNavActive.Set(active)
	}
}

func (s *workspaceShell) setWebOverlays(count int) {
	if s.webOverlays != nil {
		s.webOverlays.Set(max(count, 0))
	}
}

func (s *workspaceShell) chromeMode(cx *core.Scope) nativeChromeMode {
	if !s.isNativeNavActiveTracked() {
		return chromeNone
	}
	if touchPlatform(cx) && isPhoneViewport(cx) {
		return chromeTabs
	}
	return chromeSidebar
}

func (s *workspaceShell) isSidebarOpen(cx *core.Scope) bool {
	if s.chromeMode(cx) != chromeSidebar || s.sidebarOpen == nil {
		return false
	}
	return s.sidebarOpen.GetUntracked()
}

func (s *workspaceShell) isSidebarOpenTracked(cx *core.Scope) bool {
	if s.chromeMode(cx) != chromeSidebar || s.sidebarOpen == nil {
		return false
	}
	return s.sidebarOpen.Get()
}

func (s *workspaceShell) tabBarVisible(cx *core.Scope) bool {
	if s.chromeMode(cx) != chromeTabs || s.isTabRoot == nil || s.webOverlays == nil {
		return false
	}
	return s.isTabRoot.GetUntracked() && s.webOverlays.GetUntracked() == 0 && cx.Env().KeyboardHeight() == 0
}

func (s *workspaceShell) tabBarVisibleTracked(cx *core.Scope) bool {
	if s.chromeMode(cx) != chromeTabs || s.isTabRoot == nil || s.webOverlays == nil {
		return false
	}
	return s.isTabRoot.Get() && s.webOverlays.Get() == 0 && cx.Env().KeyboardHeight() == 0
}

func (s *workspaceShell) currentTabBarHeight() core.Points {
	if s.tabBarHeight == nil {
		return 0
	}
	return s.tabBarHeight.GetUntracked()
}

func (s *workspaceShell) currentTabBarHeightTracked() core.Points {
	if s.tabBarHeight == nil {
		return 0
	}
	return s.tabBarHeight.Get()
}

func isNativeMobileTabRoot(path string) bool {
	trimmed := strings.TrimRight(path, "/")
	switch trimmed {
	case "/bots", "/board", "/integrations", "/settings":
		return true
	}
	return false
}

func validNavRoute(path string) bool {
	if validStatusRoute(path) {
		return true
	}
	switch path {
	case "/bots", "/artifacts", "/automations", "/integrations", "/settings", "/settings/general":
		return true
	}
	parts := strings.Split(path, "/")
	return len(parts) == 4 && parts[0] == "" && parts[1] == "b" && notificationSegment(parts[2]) && parts[3] == "bot"
}

func (s *workspaceShell) recordPath(path string) {
	if path == "" || !strings.HasPrefix(path, "/") {
		return
	}
	if s.currentPath != nil {
		s.currentPath.Set(path)
	}
	if s.isTabRoot != nil {
		s.isTabRoot.Set(isNativeMobileTabRoot(path))
	}
}

func (s *workspaceShell) applyRouteState(path string, tabRoot bool, overlays, providerErrors int, boardAttentionInWeb bool, dirtyBots []string) {
	if s.boardAttentionInWeb != nil {
		s.boardAttentionInWeb.Set(boardAttentionInWeb)
	}
	if s.dirtyBots != nil {
		next := make(map[string]bool, len(dirtyBots))
		for _, id := range dirtyBots {
			if id != "" {
				next[id] = true
			}
		}
		s.dirtyBots.Set(next)
	}
	if s.currentPath != nil && path != "" && strings.HasPrefix(path, "/") {
		s.currentPath.Set(path)
	}
	if s.isTabRoot != nil {
		s.isTabRoot.Set(tabRoot)
	}
	if s.webOverlays != nil {
		s.webOverlays.Set(max(overlays, 0))
	}
	if s.providerErrors != nil {
		s.providerErrors.Set(max(providerErrors, 0))
	}
}

func (s *workspaceShell) activePath() string {
	if s.currentPath == nil {
		return ""
	}
	return s.currentPath.Get()
}

func (s *workspaceShell) attentionCount() int {
	if s.store == nil {
		return 0
	}
	count, _ := workspaceCounts(s.store.attention.Get(), s.store.held.Get())
	return count
}

func (s *workspaceShell) botList() []api.Bot {
	if s.store == nil {
		return nil
	}
	return s.store.bots.Get()
}

func (s *workspaceShell) botStatusOf(botID string) (needs, busy bool) {
	if s.store == nil {
		return false, false
	}
	count, working := attentionForBot(s.store.attention.Get(), botID)
	return count > 0, working > 0
}

func (s *workspaceShell) errorCount() int {
	if s.providerErrors == nil {
		return 0
	}
	return s.providerErrors.Get()
}

func (s *workspaceShell) sidebarPaletteColor(cx *core.Scope) core.Color {
	p := cx.Palette()
	if c, ok := p.Colors["sidebar"]; ok {
		return c
	}
	return p.Surface
}

func (s *workspaceShell) sidebarAccentColor(cx *core.Scope) core.Color {
	p := cx.Palette()
	if c, ok := p.Colors["sidebarAccent"]; ok {
		return c
	}
	return ui.ColorsOf(cx).Hover()
}

func (s *workspaceShell) isBotDirty(botID string) bool {
	if s.dirtyBots == nil {
		return false
	}
	return s.dirtyBots.Get()[botID]
}

func (s *workspaceShell) currentSidebarWidth() core.Points {
	if s.sidebarWidth == nil {
		return nativeSidebarDefaultWidth
	}
	return clampNativeSidebarWidth(s.sidebarWidth.GetUntracked())
}

func (s *workspaceShell) setSidebarWidth(cx *core.Scope, width core.Points) {
	clamped := clampNativeSidebarWidth(width)
	if s.sidebarWidth != nil {
		s.sidebarWidth.Set(clamped)
	}
	_ = cx.Storage().SetItem(nativeSidebarWidthKey, strconv.Itoa(int(clamped)))
}

func (s *workspaceShell) clampDisplayedSidebarInnerWidth(cx *core.Scope, inner core.Points) core.Points {
	w := clampNativeSidebarWidth(inner)
	inset := core.Points(0)
	if cx.Env().OS() == core.OSMacOS {
		inset = nativeSidebarMacInset
	}
	if winWidth := cx.Env().Window().Width; winWidth > 0 {
		maxFit := winWidth - nativeSidebarMinMain - inset
		if maxFit < w {
			w = max(nativeSidebarMinWidth, maxFit)
		}
	}
	return w
}

func (s *workspaceShell) displayedSidebarInnerWidth(cx *core.Scope) core.Points {
	return s.clampDisplayedSidebarInnerWidth(cx, s.currentSidebarWidth())
}

func (s *workspaceShell) effectiveSidebarWidth(cx *core.Scope) core.Points {
	if touchPlatform(cx) {
		return 280
	}
	inset := core.Points(0)
	if cx.Env().OS() == core.OSMacOS {
		// 6pt outer inset + inner sidebar width (180..380pt, default 260pt) matches Web's macOS shell.
		inset = nativeSidebarMacInset
	}
	w := nativeSidebarDefaultWidth
	if s.sidebarWidth != nil {
		w = s.sidebarWidth.Get()
	}
	// On narrow windows, keep the main pane usable without overwriting the remembered width.
	return s.clampDisplayedSidebarInnerWidth(cx, w) + inset
}

func (s *workspaceShell) nativeSidebar(cx *core.Scope) core.Node {
	colors := ui.ColorsOf(cx)
	sizes := shellSizes(cx)
	mac := cx.Env().OS() == core.OSMacOS
	touch := touchPlatform(cx)
	rowHeight := core.Points(36)
	if touch {
		rowHeight = max(44, sizes.Target)
	}
	hoveredBotID := core.NewSignal(cx, "")
	focusedBotID := core.NewSignal(cx, "")
	resizerHovered := core.NewSignal(cx, false)
	resizerFocused := core.NewSignal(cx, false)
	resizing := core.NewSignal(cx, false)

	navRow := func(label, testID string, icon func() *core.SVG, trailing func() core.Node, active func() bool, onPress func()) core.Node {
		return core.View{
			Role:   core.RoleButton,
			Label:  label,
			TestID: testID,
			Style: core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Height:       core.Pt(rowHeight),
				Padding:      core.Symmetric(0, 8),
				Gap:          8,
				CornerRadius: sizes.RadiusField,
				FlexShrink:   core.NoShrink,
			},
			StyleFunc: func() core.Style {
				if active != nil && active() {
					return core.Style{
						Background:  s.sidebarAccentColor(cx),
						BorderWidth: 1,
						BorderColor: cx.Palette().Accent.Faded(0.15),
					}
				}
				return core.Style{Hover: &core.Style{Background: colors.Hover()}}
			},
			OnPress: func(core.PressEvent) {
				if touchPlatform(cx) {
					mobile.PlayHaptic(cx, mobile.HapticSelection)
				}
				onPress()
			},
			Children: []core.Node{
				core.Show{
					When: func() bool { return active != nil && active() },
					Then: func(*core.Scope) core.Node {
						return core.View{
							Style:     core.Style{Position: core.Absolute, Left: core.Pt(0), Top: core.Pt(8), Bottom: core.Pt(8), Width: core.Pt(4), CornerRadius: 2},
							StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Accent} },
						}
					},
				},
				shellIcon(icon, 16, func() core.Color {
					if active != nil && active() {
						return colors.Text()
					}
					return colors.Muted()
				}),
				core.Text{
					Content:  label,
					MaxLines: 1,
					Style:    core.Style{FontSize: sizes.Detail, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					StyleFunc: func() core.Style {
						if active != nil && active() {
							return core.Style{Color: colors.Text(), FontWeight: ui.Semibold}
						}
						return core.Style{Color: colors.Muted(), FontWeight: ui.Medium}
					},
				},
				core.Dynamic(func(*core.Scope) core.Node {
					if trailing == nil {
						return nil
					}
					return trailing()
				}),
			},
		}
	}

	header := core.Dynamic(func(cx *core.Scope) core.Node {
		if mac {
			tb := desktop.TitleBar(cx)
			headerHeight := max(core.Points(36), tb.Top-12)
			if tb.Top <= 0 {
				headerHeight = 44
			}
			leftPad := max(core.Points(8), max(tb.Left, tb.Right)-6)
			return core.View{
				Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOn},
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyStart,
					Height:         core.Pt(headerHeight),
					Padding:        core.Edges{Left: leftPad, Right: 8},
					FlexShrink:     core.NoShrink,
				},
				Children: []core.Node{
					ui.Button{
						Icon:     lucide.PanelLeft,
						Variant:  ui.ButtonGhost,
						Side:     32,
						IconSize: 16,
						Tint:     colors.Muted,
						Label:    locales.SidebarHide(cx),
						TestID:   "native-sidebar-collapse",
						OnPress: func() {
							if s.toggleSidebar != nil {
								s.toggleSidebar()
							}
						},
					},
				},
			}
		}
		side := core.Points(32)
		if touchPlatform(cx) {
			side = 0
		}
		return core.View{
			Style: core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifySpaceBetween,
				Height:         core.Pt(48),
				Padding:        core.Edges{Left: 12, Right: 8},
				FlexShrink:     core.NoShrink,
			},
			Children: []core.Node{
				core.Text{
					Content:   "Dex",
					Role:      core.RoleHeader,
					Style:     core.Style{FontSize: sizes.Body, FontWeight: ui.Semibold},
					StyleFunc: colorStyle(colors.Text),
				},
				ui.Button{
					Icon:     lucide.PanelLeft,
					Variant:  ui.ButtonGhost,
					Size:     ui.SizeDefault,
					Side:     side,
					IconSize: 16,
					Tint:     colors.Muted,
					Label:    locales.SidebarHide(cx),
					TestID:   "native-sidebar-collapse",
					OnPress: func() {
						if s.toggleSidebar != nil {
							s.toggleSidebar()
						}
					},
				},
			},
		}
	})

	searchButton := core.View{
		Role:   core.RoleButton,
		Label:  locales.NavSearch(cx),
		TestID: "native-nav-search",
		Style: core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Height:       core.Pt(rowHeight),
			Padding:      core.Symmetric(0, 8),
			Gap:          8,
			CornerRadius: sizes.RadiusField,
			BorderWidth:  1,
			FlexShrink:   core.NoShrink,
		},
		StyleFunc: func() core.Style {
			return core.Style{
				Background:  colors.Field(),
				BorderColor: colors.Border(),
				Hover:       &core.Style{Background: colors.Hover()},
			}
		},
		OnPress: func(core.PressEvent) {
			if s.sendCommand != nil {
				s.sendCommand("search")
			}
		},
		Children: []core.Node{
			shellIcon(lucide.Search, 15, colors.Muted),
			core.Text{
				Content:   locales.NavSearch(cx),
				Style:     core.Style{FontSize: sizes.Detail, FlexGrow: 1},
				StyleFunc: colorStyle(colors.Muted),
			},
			core.Show{
				When: func() bool { return mac },
				Then: func(*core.Scope) core.Node {
					return core.View{
						Style: core.Style{
							Padding:      core.Symmetric(1, 6),
							CornerRadius: sizes.RadiusRow,
							BorderWidth:  1,
						},
						StyleFunc: func() core.Style {
							return core.Style{BorderColor: colors.Border()}
						},
						Children: []core.Node{
							core.Text{
								Content:   "⌘K",
								Style:     core.Style{FontSize: sizes.Micro, FontWeight: ui.Medium},
								StyleFunc: colorStyle(colors.Muted),
							},
						},
					}
				},
			},
		},
	}

	boardBadge := func() core.Node {
		count := s.attentionCount()
		if count <= 0 || strings.TrimRight(s.activePath(), "/") == "/board" || s.boardAttentionInWeb != nil && s.boardAttentionInWeb.Get() {
			return nil
		}
		text := strconv.Itoa(count)
		if count > 99 {
			text = "99+"
		}
		return core.View{
			Style: core.Style{
				Padding:      core.Symmetric(1, 6),
				CornerRadius: sizes.RadiusPill,
				FlexShrink:   core.NoShrink,
			},
			StyleFunc: func() core.Style {
				return core.Style{Background: colors.Warn().Faded(0.18)}
			},
			Children: []core.Node{
				core.Text{
					Content:   text,
					Style:     core.Style{FontSize: sizes.Micro, FontWeight: ui.Semibold},
					StyleFunc: colorStyle(colors.Warn),
				},
			},
		}
	}

	settingsBadge := func() core.Node {
		if s.errorCount() <= 0 {
			return nil
		}
		return core.View{
			Style:     core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4, FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style { return core.Style{Background: colors.Danger()} },
		}
	}

	botsHeader := core.View{
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
			Padding:        core.Edges{Left: 8, Right: 8, Top: 12, Bottom: 4},
			FlexShrink:     core.NoShrink,
		},
		Children: []core.Node{
			core.Text{
				Content:   strings.ToUpper(locales.NavBots(cx)),
				Style:     core.Style{FontSize: sizes.Micro, FontWeight: ui.Semibold},
				StyleFunc: colorStyle(colors.Muted),
			},
			ui.Button{
				Icon:    lucide.Plus,
				Variant: ui.ButtonGhost,
				Size:    ui.SizeSmall,
				Label:   locales.NavNewBot(cx),
				TestID:  "native-nav-new-bot",
				OnPress: func() {
					if s.sendCommand != nil {
						s.sendCommand("new-bot")
					}
				},
			},
		},
	}

	botsList := core.Scroll{
		Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				bots := s.botList()
				rows := make([]core.Node, 0, len(bots))
				for _, b := range bots {
					botCopy := b
					prefix := "/b/" + botCopy.ID
					active := func() bool {
						p := s.activePath()
						return p == prefix || strings.HasPrefix(p, prefix+"/")
					}
					gearVisible := func() bool {
						return touch || s.isBotDirty(botCopy.ID) || hoveredBotID.Get() == botCopy.ID || focusedBotID.Get() == botCopy.ID
					}
					gearStyle := core.Style{
						Width:        core.Pt(28),
						Height:       core.Pt(28),
						CornerRadius: sizes.RadiusRow,
						FlexShrink:   core.NoShrink,
					}
					if !touch {
						gearStyle.Position = core.Absolute
						gearStyle.Right = core.Pt(4)
						gearStyle.Top = core.Pt((rowHeight + 4 - 28) / 2)
					}
					rows = append(rows, core.View{
						Role:   core.RoleButton,
						Label:  botCopy.Name,
						TestID: "native-nav-bot-" + botCopy.ID,
						Style: core.Style{
							Direction:    core.Row,
							AlignItems:   core.AlignCenter,
							Height:       core.Pt(rowHeight + 4),
							Padding:      core.Symmetric(0, 8),
							Gap:          8,
							CornerRadius: sizes.RadiusField,
							FlexShrink:   core.NoShrink,
						},
						StyleFunc: func() core.Style {
							var style core.Style
							if !touch && gearVisible() {
								// Reserve space for the right-aligned gear so status indicators never sit under it.
								style.Padding = core.Edges{Left: 8, Right: nativeSidebarGearInset}
							} else {
								style.Padding = core.Symmetric(0, 8)
							}
							if active() {
								style.Background = s.sidebarAccentColor(cx)
								style.BorderWidth = 1
								style.BorderColor = cx.Palette().Accent.Faded(0.15)
								return style
							}
							style.Hover = &core.Style{Background: colors.Hover()}
							return style
						},
						OnMouseEnter: func(core.MouseEvent) {
							if !touch {
								hoveredBotID.Set(botCopy.ID)
							}
						},
						OnMouseLeave: func(core.MouseEvent) {
							if hoveredBotID.GetUntracked() == botCopy.ID {
								hoveredBotID.Set("")
							}
						},
						OnFocusIn: func() {
							if !touch {
								focusedBotID.Set(botCopy.ID)
							}
						},
						OnFocusOut: func() {
							if focusedBotID.GetUntracked() == botCopy.ID {
								focusedBotID.Set("")
							}
						},
						OnPress: func(core.PressEvent) {
							if touch {
								mobile.PlayHaptic(cx, mobile.HapticSelection)
							}
							if s.navigate != nil {
								s.navigate(prefix)
							}
						},
						Children: []core.Node{
							core.Show{
								When: active,
								Then: func(*core.Scope) core.Node {
									return core.View{
										Style:     core.Style{Position: core.Absolute, Left: core.Pt(0), Top: core.Pt(8), Bottom: core.Pt(8), Width: core.Pt(4), CornerRadius: 2},
										StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Accent} },
									}
								},
							},
							navBotAvatar(s.ctx, cx, s.target, s.client, botCopy, 26, s.avatarTick),
							core.Text{
								Content:  botCopy.Name,
								MaxLines: 1,
								Style:    core.Style{FontSize: sizes.Detail, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
								StyleFunc: func() core.Style {
									if active() {
										return core.Style{Color: colors.Text(), FontWeight: ui.Semibold}
									}
									return core.Style{Color: colors.Muted(), FontWeight: ui.Medium}
								},
							},
							core.Dynamic(func(*core.Scope) core.Node {
								needs, busy := s.botStatusOf(botCopy.ID)
								if needs {
									return core.View{
										TestID: "native-nav-bot-status-" + botCopy.ID,
										Style: core.Style{
											Direction:  core.Row,
											AlignItems: core.AlignCenter,
											Gap:        6,
											FlexShrink: core.NoShrink,
										},
										Children: []core.Node{
											core.View{
												Style:     core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4},
												StyleFunc: func() core.Style { return core.Style{Background: colors.Warn()} },
											},
											core.Text{
												Content:   locales.NavNeedsYou(cx),
												Style:     core.Style{FontSize: sizes.Micro, FontWeight: ui.Medium},
												StyleFunc: colorStyle(colors.Warn),
											},
										},
									}
								}
								if busy {
									return core.View{
										TestID:    "native-nav-bot-status-" + botCopy.ID,
										Style:     core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4, FlexShrink: core.NoShrink},
										StyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Success} },
									}
								}
								return nil
							}),
							core.View{
								TestID: "native-nav-bot-settings-wrap-" + botCopy.ID,
								Style:  gearStyle,
								StyleFunc: func() core.Style {
									if !gearVisible() {
										return core.Style{Opacity: core.Alpha(0)}
									}
									return core.Style{Opacity: core.Alpha(1)}
								},
								Children: []core.Node{
									ui.Button{
										Icon:     lucide.Settings,
										Variant:  ui.ButtonGhost,
										Side:     28,
										IconSize: 14,
										Tint:     colors.Muted,
										Label:    "Bot settings for " + botCopy.Name,
										TestID:   "native-nav-bot-settings-" + botCopy.ID,
										OnPress: func() {
											if s.navigate != nil {
												s.navigate(prefix + "/bot")
											}
										},
									},
									core.Show{
										When: func() bool { return s.isBotDirty(botCopy.ID) },
										Then: func(*core.Scope) core.Node {
											return core.View{
												TestID: "native-nav-bot-dirty-" + botCopy.ID,
												Label:  "Unsaved draft",
												Style: core.Style{
													Position: core.Absolute, Top: core.Pt(2), Right: core.Pt(2),
													Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4,
												},
												StyleFunc: func() core.Style { return core.Style{Background: colors.Warn()} },
											}
										},
									},
								},
							},
						},
					})
				}
				return core.View{
					Style:    core.Style{Gap: 2, Padding: core.Edges{Bottom: 8}},
					Children: rows,
				}
			}),
		},
	}

	workspaceIcon := lucide.Globe
	if s.target == localWorkspaceTarget {
		workspaceIcon = lucide.Monitor
	}
	workspaceRow := core.View{
		Role:   core.RoleButton,
		Label:  locales.SwitchWorkspace(cx),
		TestID: "native-nav-workspace",
		Style: core.Style{
			Direction:    core.Row,
			AlignItems:   core.AlignCenter,
			Height:       core.Pt(rowHeight + 2),
			Padding:      core.Symmetric(0, 8),
			Gap:          8,
			CornerRadius: sizes.RadiusField,
			FlexShrink:   core.NoShrink,
		},
		StyleFunc: func() core.Style {
			return core.Style{Hover: &core.Style{Background: colors.Hover()}}
		},
		OnPress: func(core.PressEvent) {
			if s.switchWorkspace != nil {
				s.switchWorkspace()
			}
		},
		Children: []core.Node{
			shellIcon(workspaceIcon, 16, colors.Muted),
			core.Text{
				Content:   s.targetLabel,
				MaxLines:  1,
				Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				StyleFunc: colorStyle(colors.Text),
			},
			shellIcon(lucide.ChevronsUpDown, 14, colors.Muted),
		},
	}

	footer := core.View{
		Style: core.Style{
			Padding:    core.Edges{Top: 6, Left: 8, Right: 8, Bottom: 8},
			Gap:        2,
			FlexShrink: core.NoShrink,
		},
		Children: []core.Node{
			core.View{
				Style:     core.Style{Height: core.Pt(1), Margin: core.Edges{Bottom: 6}},
				StyleFunc: func() core.Style { return core.Style{Background: colors.Border()} },
			},
			navRow(locales.NavQuota(cx), "native-nav-quota", lucide.Gauge, nil, nil, func() {
				if s.sendCommand != nil {
					s.sendCommand("quota")
				}
			}),
			navRow(locales.NavSettings(cx), "native-nav-settings", lucide.Settings, settingsBadge, func() bool {
				return strings.HasPrefix(s.activePath(), "/settings")
			}, func() {
				if s.navigate != nil {
					s.navigate("/settings/general")
				}
			}),
			workspaceRow,
		},
	}

	var dragSavedWidth core.Points
	var dragStartWidth core.Points
	var dragOriginPageX core.Points
	var dragging bool
	resizerTop := core.Points(0)
	if mac {
		// Reserve the top 8pt strip for mac-titlebar-drag-top.
		resizerTop = 8
	}
	resizer := core.Show{
		When: func() bool { return !touch },
		Then: func(*core.Scope) core.Node {
			return core.View{
				TestID:                   "native-sidebar-resizer",
				Role:                     core.RoleAdjustable,
				Label:                    "Resize sidebar",
				AccessibilityOrientation: core.AccessibilityVertical,
				Focusable:                func() bool { return true },
				Style: core.Style{
					Position:   core.Absolute,
					Top:        core.Pt(resizerTop),
					Bottom:     core.Pt(0),
					Right:      core.Pt(0),
					Width:      core.Pt(8),
					ZIndex:     20,
					Cursor:     core.CursorColResize,
					AlignItems: core.AlignCenter,
				},
				OnMouseEnter: func(core.MouseEvent) { resizerHovered.Set(true) },
				OnMouseLeave: func(core.MouseEvent) { resizerHovered.Set(false) },
				OnFocus:      func() { resizerFocused.Set(true) },
				OnBlur:       func() { resizerFocused.Set(false) },
				OnMouseDown: func(e core.MouseButtonEvent) {
					if e.Button == core.MouseButtonLeft && e.Clicks == 2 {
						s.setSidebarWidth(cx, nativeSidebarDefaultWidth)
					}
				},
				PanActivation: core.PanActivation{ActiveOffsetX: 1},
				OnPan: func(e core.PanEvent) {
					switch e.Phase {
					case core.GestureBegan:
						dragSavedWidth = s.currentSidebarWidth()
						dragStartWidth = s.displayedSidebarInnerWidth(cx)
						dragOriginPageX = e.PagePosition.X - e.Translation.X
						dragging = true
						resizing.Set(true)
						next := s.clampDisplayedSidebarInnerWidth(cx, dragStartWidth+(e.PagePosition.X-dragOriginPageX))
						if s.sidebarWidth != nil {
							s.sidebarWidth.Set(next)
						}
					case core.GestureChanged:
						if !dragging {
							return
						}
						next := s.clampDisplayedSidebarInnerWidth(cx, dragStartWidth+(e.PagePosition.X-dragOriginPageX))
						if s.sidebarWidth != nil {
							s.sidebarWidth.Set(next)
						}
					case core.GestureEnded:
						if !dragging {
							return
						}
						dragging = false
						resizing.Set(false)
						next := s.clampDisplayedSidebarInnerWidth(cx, dragStartWidth+(e.PagePosition.X-dragOriginPageX))
						s.setSidebarWidth(cx, next)
					case core.GestureCancelled:
						if !dragging {
							return
						}
						dragging = false
						resizing.Set(false)
						if s.sidebarWidth != nil {
							s.sidebarWidth.Set(dragSavedWidth)
						}
					}
				},
				OnKeyDown: func(e core.KeyEvent) bool {
					switch e.Key {
					case "left":
						s.setSidebarWidth(cx, s.displayedSidebarInnerWidth(cx)-nativeSidebarKeyStep)
					case "right":
						s.setSidebarWidth(cx, s.clampDisplayedSidebarInnerWidth(cx, s.displayedSidebarInnerWidth(cx)+nativeSidebarKeyStep))
					case "home":
						s.setSidebarWidth(cx, nativeSidebarMinWidth)
					case "end":
						s.setSidebarWidth(cx, s.clampDisplayedSidebarInnerWidth(cx, nativeSidebarMaxWidth))
					case "enter":
						if s.toggleSidebar != nil {
							s.toggleSidebar()
						}
					default:
						return false
					}
					return true
				},
				Children: []core.Node{
					core.Show{
						When: func() bool { return resizing.Get() || resizerFocused.Get() || resizerHovered.Get() },
						Then: func(*core.Scope) core.Node {
							return core.View{
								TestID: "native-sidebar-resizer-indicator",
								Style: core.Style{
									Position: core.Absolute,
									Top:      core.Pt(0),
									Bottom:   core.Pt(0),
									Left:     core.Pt(4),
									Borders:  core.Edges{Left: 2},
								},
								StyleFunc: func() core.Style {
									if resizing.Get() || resizerFocused.Get() {
										return core.Style{BorderColor: cx.Palette().Accent}
									}
									return core.Style{BorderColor: cx.Palette().Accent.Faded(0.6)}
								},
							}
						},
					},
				},
			}
		},
	}

	return core.View{
		TestID: "native-sidebar",
		Style: core.Style{
			FlexShrink: core.NoShrink,
			Gap:        0,
		},
		StyleFunc: func() core.Style {
			style := core.Style{
				Width: core.Pt(s.effectiveSidebarWidth(cx)),
			}
			if mac {
				// On macOS, layout owns the unified vibrancy or sidebar backdrop
				// and the floating main card in Web draws its own border and radius.
				// Right padding stays 0 because Web's .dex-shell provides the 6px gap.
				style.Background = 0
				style.Padding = core.Edges{Top: 6, Bottom: 6, Left: 6}
			} else {
				style.Background = s.sidebarPaletteColor(cx)
				style.Borders = core.Edges{Right: 1}
				style.BorderColor = colors.Border()
			}
			if touch {
				style.PaddingEnv = core.EnvEdges{Top: core.EnvSafeArea, Bottom: core.EnvSafeArea, Left: core.EnvSafeArea}
			}
			return style
		},
		Children: []core.Node{
			header,
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Padding: core.Edges{Left: 8, Right: 8}, Gap: 4},
				Children: []core.Node{
					searchButton,
					core.View{
						Style: core.Style{Padding: core.Edges{Top: 6}, Gap: 2, FlexShrink: core.NoShrink},
						Children: []core.Node{
							navRow(locales.NavBoard(cx), "native-nav-board", lucide.ListTodo, boardBadge, func() bool {
								return strings.HasPrefix(s.activePath(), "/board")
							}, func() {
								if s.navigate != nil {
									s.navigate("/board")
								}
							}),
							navRow(locales.NavArtifacts(cx), "native-nav-artifacts", lucide.Files, nil, func() bool {
								return strings.HasPrefix(s.activePath(), "/artifacts")
							}, func() {
								if s.navigate != nil {
									s.navigate("/artifacts")
								}
							}),
							navRow("Automations", "native-nav-automations", lucide.Clock, nil, func() bool {
								return strings.HasPrefix(s.activePath(), "/automations")
							}, func() {
								if s.navigate != nil {
									s.navigate("/automations")
								}
							}),
							navRow(locales.NavIntegrations(cx), "native-nav-integrations", lucide.Cable, nil, func() bool {
								return strings.HasPrefix(s.activePath(), "/integrations")
							}, func() {
								if s.navigate != nil {
									s.navigate("/integrations")
								}
							}),
						},
					},
					botsHeader,
					botsList,
				},
			},
			footer,
			resizer,
		},
	}
}

func (s *workspaceShell) nativeTabIndex() int {
	path := s.activePath()
	switch {
	case strings.HasPrefix(path, "/board"):
		return 1
	case strings.HasPrefix(path, "/integrations"):
		return 2
	case strings.HasPrefix(path, "/settings"):
		return 3
	default:
		return 0
	}
}

func (s *workspaceShell) nativeTabBar(cx *core.Scope) core.Node {
	routes := [...]string{"/bots", "/board", "/integrations", "/settings"}
	return mobile.TabBar{
		TestID: "native-tab-bar",
		Edge:   mobile.TabBarBottom,
		Label:  locales.NavNavigation(cx),
		ItemsFunc: func() []mobile.TabBarItem {
			var boardBadge mobile.TabBadge
			if n := s.attentionCount(); n > 0 && strings.TrimRight(s.activePath(), "/") != "/board" {
				if n > 99 {
					boardBadge = mobile.TabBadge{Text: "99+"}
				} else {
					boardBadge = mobile.TabBadge{Text: strconv.Itoa(n)}
				}
			}
			var settingsBadge mobile.TabBadge
			if s.errorCount() > 0 {
				settingsBadge = mobile.TabBadge{Dot: true}
			}
			return []mobile.TabBarItem{
				{Title: locales.NavBots(cx), Icon: "bubble.left.and.bubble.right.fill", SVG: lucide.Bot(), TestID: "tab-bots"},
				{Title: locales.NavBoard(cx), Icon: "checklist", SVG: lucide.ListTodo(), Badge: boardBadge, TestID: "tab-board"},
				{Title: locales.NavIntegrations(cx), Icon: "puzzlepiece.extension.fill", SVG: lucide.Cable(), TestID: "tab-integrations"},
				{Title: locales.NavSettings(cx), Icon: "gearshape.fill", SVG: lucide.Settings(), Badge: settingsBadge, TestID: "tab-settings"},
			}
		},
		Selected: s.nativeTabIndex,
		OnChange: func(index int) {
			if index < 0 || index >= len(routes) {
				return
			}
			mobile.PlayHaptic(cx, mobile.HapticSelection)
			if s.navigate != nil {
				s.navigate(routes[index])
			}
		},
	}
}
