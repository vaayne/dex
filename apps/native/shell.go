package main

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
)

type workspaceShell struct {
	ctx                 context.Context
	client              *workspaceClient
	host                *workspaceHost
	local               *localWorkspace
	notices             *nativeNotifications
	store               *workspaceStore
	artifactViewer      *artifactViewer
	artifactAction      viewAction
	switcherOpen        *core.Signal[bool]
	switchWorkspace     func()
	authExpired         func()
	paneFailed          func()
	appearance          *core.Signal[core.Appearance]
	setAppearance       func(core.Appearance)
	webCanGoBack        *core.Signal[bool]
	sendCommand         func(string)
	sendBack            func()
	navigate            func(string)
	toggleSidebar       func()
	phoneChats          *core.Signal[bool]
	nativeNavActive     *core.Signal[bool]
	sidebarOpen         *core.Signal[bool]
	sidebarWidth        *core.Signal[core.Points]
	dirtyBots           *core.Signal[map[string]bool]
	currentPath         *core.Signal[string]
	boardAttentionInWeb *core.Signal[bool]
	isTabRoot           *core.Signal[bool]
	webOverlays         *core.Signal[int]
	providerErrors      *core.Signal[int]
	tabBarHeight        *core.Signal[core.Points]
	avatarTick          *core.Signal[uint64]
	target              string
	targetLabel         string
}

func (s *workspaceShell) workspace(cx *core.Scope) core.Node {
	cx.Effect(func() {
		if s.switcherOpen != nil && s.switcherOpen.Get() {
			s.artifactViewer.close()
		}
	})
	// Mount the WebView once outside reactive chrome branches so toggling
	// native navigation chrome never unmounts or reloads the workspace.
	web := s.thinWebView(cx)
	colors := ui.ColorsOf(cx)
	mac := cx.Env().OS() == core.OSMacOS
	ios := cx.Env().OS() == core.OSIOS
	android := cx.Env().OS() == core.OSAndroid

	mainPane := core.View{
		Style: ui.FillRest,
		StyleFunc: func() core.Style {
			if mac {
				// Let the unified vibrancy or sidebar backdrop show behind the
				// transparent WKWebView so left native sidebar and right Web
				// session rail share the same surface.
				return core.Style{Background: 0}
			}
			return core.Style{Background: colors.Background()}
		},
		Children: []core.Node{web, core.Show{
			When: func() bool { return s.chromeMode(cx) == chromeTabs },
			Then: s.chatsHome,
		}},
	}

	layout := core.View{
		Style: core.Style{FlexGrow: 1, Direction: core.Row, MinWidth: core.Pt(0), MinHeight: core.Pt(0)},
		StyleFunc: func() core.Style {
			if mac && s.isSidebarOpenTracked(cx) {
				if desktop.ShowsMaterial(cx) && s.target == localWorkspaceTarget {
					return core.Style{Background: 0}
				}
				return core.Style{Background: s.sidebarPaletteColor(cx)}
			}
			return core.Style{}
		},
		Children: []core.Node{
			core.Show{
				When: func() bool { return s.isSidebarOpenTracked(cx) },
				Then: func(cx *core.Scope) core.Node { return s.nativeSidebar(cx) },
			},
			core.View{
				Style: core.Style{FlexGrow: 1, Direction: core.Column, MinWidth: core.Pt(0), MinHeight: core.Pt(0)},
				Children: []core.Node{
					mainPane,
					core.Show{
						When: func() bool { return android && s.tabBarVisibleTracked(cx) },
						Then: func(cx *core.Scope) core.Node {
							return core.View{
								Style: core.Style{FlexShrink: core.NoShrink},
								Children: []core.Node{
									s.nativeTabBar(cx),
								},
							}
						},
					},
				},
			},
		},
	}

	return core.View{TestID: "workspace-shell", Style: ui.FillRest, Children: []core.Node{
		layout,
		core.Show{
			When: func() bool { return ios && s.tabBarVisibleTracked(cx) },
			Then: func(cx *core.Scope) core.Node {
				return core.View{
					Style: core.Style{
						Position: core.Absolute,
						Left:     core.Pt(0),
						Right:    core.Pt(0),
						Bottom:   core.Pt(0),
					},
					OnLayout: func(b core.Bounds) {
						if s.tabBarHeight != nil && b.Size.Height > 0 && s.tabBarHeight.GetUntracked() != b.Size.Height {
							s.tabBarHeight.Set(b.Size.Height)
						}
					},
					Children: []core.Node{
						s.nativeTabBar(cx),
					},
				}
			},
		},
		core.Dynamic(func(cx *core.Scope) core.Node {
			if cx.Env().OS() != core.OSMacOS {
				return nil
			}
			tb := desktop.TitleBar(cx)
			if tb.Top <= 0 {
				return nil
			}
			drag := core.DesktopViewProps{WindowDrag: core.WindowDragOn}
			children := []core.Node{
				core.View{TestID: "mac-titlebar-drag-top", Desktop: drag, Style: core.Style{
					Position: core.Absolute, Top: core.Pt(0), Left: core.Pt(0), Right: core.Pt(0), Height: core.Pt(8),
				}},
			}
			if !s.isSidebarOpenTracked(cx) {
				children = append(children, core.View{TestID: "mac-titlebar-drag-leading", Desktop: drag, Style: core.Style{
					Position: core.Absolute, Top: core.Pt(0), Left: core.Pt(0),
					Width: core.Pt(min(52, max(tb.Left, tb.Right))), Height: core.Pt(tb.Top),
				}})
			}
			return core.Group(children)
		}),
		s.artifactViewer.dialog(cx),
	}}
}

func edgeBack(cx *core.Scope, canBack, back func() bool) *core.Responder {
	// Grant resets Delta. Keep the original window coordinate throughout the drag.
	var origin, sign core.Points
	claim := func(e core.ResponderEvent) bool {
		if !canBack() {
			return false
		}
		g := e.Gesture
		origin, sign = g.Origin.X, 1
		edge := origin
		if cx.Env().RTL() {
			edge, sign = cx.Env().Window().Width-origin, -1
		}
		dx, dy := (g.Position.X-origin)*sign, g.Position.Y-g.Origin.Y
		return edge <= 20 && dx > 10 && dx > 2*max(dy, -dy)
	}
	return &core.Responder{Claims: []core.TouchClaim{{OnMove: true, Capture: true, Ask: claim}},
		OnRelease: func(e core.ResponderEvent) {
			if (e.PagePosition.X-origin)*sign > 80 || e.Gesture.Velocity.X*sign > 500 {
				back()
			}
		}}
}
