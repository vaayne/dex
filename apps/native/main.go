package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/widget"
	"github.com/recally-io/dex/apps/native/internal/webview"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/cliproc"
)

const savedOriginKey = "dex.origin"
const localWorkspaceTarget = webview.LocalTarget

type connectionPhase uint8

const (
	editAddress connectionPhase = iota
	switchWorkspace
	checkingServer
	clearingSignIn
	offline
	online
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == cliproc.CLIMCPBridge {
		if err := runCLIMCPBridge(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	widget.OnAction(dispatchWidgetAction)
	nsgo.Run(root, append([]nsgo.Option{
		nsgo.WindowSize(1120, 760),
		nsgo.WindowConstraints(core.WindowConstraints{MinWidth: 760, MinHeight: 520}),
	}, webview.Options()...)...)
}

func runCLIMCPBridge() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return cliproc.RunCLIMCPCommand(ctx, os.Stdin, os.Stdout, os.Args[2:])
}

func root(cx *core.Scope) core.Node {
	isMobile := touchPlatform(cx)
	theme := dexTheme()
	if isMobile {
		theme.Light.Background, _ = theme.Light.Color("sidebar")
		theme.Dark.Background, _ = theme.Dark.Color("sidebar")
	}
	cx.SetTheme(theme)
	// NSGo v0.6.0 sizes ui controls for the desktop unless the root opts in;
	// keep finger-sized controls on touch screens and use sheets only for dialogs.
	ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchAuto, Compact: ui.CompactOff})
	ctx, cancel := context.WithCancel(cx.Context())
	mac := cx.Env().OS() == core.OSMacOS

	store := cx.Storage()
	secrets := cx.Secrets()
	secrets.Accessible = core.SecretWhenUnlockedThisDeviceOnly
	stored, _ := store.GetItem(savedOriginKey)
	if origin, ok := webview.CanonicalOrigin(stored, mac); stored != localWorkspaceTarget && (!ok || origin != stored) {
		stored = ""
		store.RemoveItem(savedOriginKey)
	}
	address := stored
	if address == localWorkspaceTarget {
		address = ""
	}
	if address == "" && mac {
		address = macDefaultOrigin
	}
	// Keep the Mac default for users of an existing loopback service.
	initial := stored
	if initial == "" && mac {
		initial = macDefaultOrigin
	}
	// The Mac default can own the view without being a saved selection.
	storeOwner := core.NewSignal(cx, initial)
	savedWorkspaces := core.NewSignalFunc(cx, loadSavedWorkspaces(store, mac, stored), slices.Equal)
	attempt := core.NewSignal(cx, initial)
	phase := core.NewSignal(cx, editAddress)
	switcherOpen := core.NewSignal(cx, false)
	addingServer := core.NewSignal(cx, false)
	switcherBusy := core.NewSignal(cx, false)
	switcherClearing := core.NewSignal(cx, false)
	switcherOffline := core.NewSignal(cx, false)
	canReturn := core.NewSignal(cx, false)
	recovering := core.NewSignal(cx, stored != "" && stored != localWorkspaceTarget)
	draft := core.NewSignal(cx, address)
	needToken := core.NewSignal(cx, "")
	tokenDraft := core.NewSignal(cx, "")
	clearTokenInput := func() { needToken.Set(""); tokenDraft.Set("") }
	message := core.NewSignalFunc(cx, (func(*core.Scope) string)(nil), func(a, b func(*core.Scope) string) bool {
		return a == nil && b == nil
	})
	var confirmAttempt, requestedSettings bool
	mountSig := core.NewSignal(cx, uint64(0))
	var local localWorkspace
	var localHandler http.Handler
	var activeClient *workspaceClient
	host := workspaceHost{target: initial, status: startNativeStatus()}
	appearance, setAppearance := nativeAppearance(cx)
	chatWidth, setChatWidth := nativeChatWidth(cx)
	var shell *workspaceShell
	var toggleSidebar, toggleQuickAsk func()
	var shellBack func() bool
	var notices nativeNotifications
	setTarget := func(target string) {
		if target != host.target {
			host.switchTarget(target)
			notices.badge = 0
			notices.clearPending()
			cx.SetBadge(0)
		}
		storeOwner.Set(target)
	}
	appDir, version := cx.DataDir(), core.App().Version
	closeLocal := func() {
		if err := local.close(); err != nil {
			slog.Error("close local workspace", "err", err)
		}
	}
	cx.Cleanup(func() {
		host.cancelOAuth()
		// NSGo cancels the scope context after it runs cleanup functions.
		cancel()
		closeLocal()
	})
	leaveLocal := func(done func()) {
		localHandler = nil
		go func() {
			closeLocal()
			cx.Post(done)
		}()
	}

	showForm := func() {
		recovering.Set(false)
		canReturn.Set(false)
		if localHandler != nil && storeOwner.Get() != localWorkspaceTarget {
			leaveLocal(func() { phase.Set(editAddress) })
			return
		}
		phase.Set(editAddress)
	}

	clearOriginSignIn := func(target string, inPlace bool, done func()) {
		if inPlace {
			switcherBusy.Set(true)
			switcherClearing.Set(true)
		} else {
			canReturn.Set(false)
			phase.Set(clearingSignIn)
		}
		message.Set(nil)
		cleared := func(err error) {
			if err != nil {
				message.Set(locales.ClearFailed)
				if inPlace {
					switcherBusy.Set(false)
					switcherClearing.Set(false)
				} else {
					showForm()
				}
				return
			}
			go func() {
				err := secrets.Delete(tokenAccount(target))
				cx.Post(func() {
					if err != nil && !errors.Is(err, core.ErrSecretsUnavailable) {
						message.Set(locales.ClearTokenFailed)
						if inPlace {
							switcherBusy.Set(false)
							switcherClearing.Set(false)
						} else {
							showForm()
						}
						return
					}
					if inPlace {
						switcherBusy.Set(false)
						switcherClearing.Set(false)
					} else {
						activeClient = nil
					}
					done()
				})
			}()
		}
		// WebKit can only clear the active store after the workspace view unmounts.
		if !inPlace && cx.Env().OS() == core.OSIOS {
			cx.Run(func() { cx.RequestAnimationFrame(func(time.Time) { webview.ClearSiteData(cx, target, cleared) }) })
			return
		}
		webview.ClearSiteData(cx, target, cleared)
	}

	connect := func(target string, confirm bool, token string) {
		inPlace := phase.GetUntracked() == online && switcherOpen.GetUntracked()
		attempt.Set(target)
		confirmAttempt = confirm
		requestedSettings = false
		switcherOffline.Set(false)
		if inPlace {
			switcherBusy.Set(true)
		} else {
			phase.Set(checkingServer)
		}
		message.Set(nil)
		go func() {
			client := &workspaceClient{origin: target}
			var probe probeResult
			if target == localWorkspaceTarget {
				instance, err := local.start(ctx, appDir, version, mac)
				probe.err = err
				if err == nil {
					client.local = instance.Handler()
				}
			} else {
				probe = authorizeWorkspace(ctx, client, mac, secrets, token)
			}
			cx.Post(func() {
				if client.local != nil {
					localHandler = client.local
				}
				if requestedSettings {
					requestedSettings = false
					switcherBusy.Set(false)
					showForm()
					return
				}
				if probe.authRequired {
					needToken.Set(target)
					recovering.Set(false)
					switch {
					case errors.Is(probe.err, errTokenRejected):
						tokenDraft.Set("")
						message.Set(locales.TokenRejected)
					case errors.Is(probe.err, core.ErrSecretsUnavailable):
						message.Set(locales.SecureStoreUnavailable)
					case errors.Is(probe.err, errTokenRead):
						message.Set(locales.ReadTokenFailed)
					case probe.err != nil:
						detail := probeErrorSummary(probe.err)
						message.Set(func(cx *core.Scope) string { return offlineStatus(cx, target, detail) })
					}
					if inPlace {
						draft.Set(target)
						addingServer.Set(true)
						switcherBusy.Set(false)
					} else {
						phase.Set(editAddress)
					}
					return
				}
				if err := probe.err; err != nil {
					switch {
					case target == localWorkspaceTarget:
						message.Set(func(cx *core.Scope) string { return locales.LocalStartFailed(cx, err.Error()) })
					case errors.Is(err, errDexAuthRequired):
						message.Set(locales.AuthRequired)
					default:
						detail := probeErrorSummary(err)
						message.Set(func(cx *core.Scope) string { return offlineStatus(cx, target, detail) })
					}
					if inPlace {
						switcherOffline.Set(true)
						switcherBusy.Set(false)
					} else {
						phase.Set(offline)
					}
					return
				}
				open := func() {
					if confirm {
						if err := store.SetItem(savedOriginKey, target); err != nil {
							message.Set(locales.SaveFailed)
							if inPlace {
								switcherBusy.Set(false)
							} else {
								showForm()
							}
							return
						}
						stored = target
					}
					if target != localWorkspaceTarget {
						nextSaved := rememberWorkspace(savedWorkspaces.GetUntracked(), target)
						if err := saveWorkspaces(store, nextSaved); err == nil {
							savedWorkspaces.Set(nextSaved)
						}
					}
					finish := func() {
						if inPlace {
							host.reset()
						}
						recovering.Set(false)
						setTarget(target)
						if target != localWorkspaceTarget {
							draft.Set(target)
						}
						canReturn.Set(false)
						switcherBusy.Set(false)
						switcherOffline.Set(false)
						if requestedSettings {
							requestedSettings = false
							switcherOpen.Set(false)
							addingServer.Set(false)
							phase.Set(editAddress)
							return
						}
						activeClient = client
						clearTokenInput()
						switcherOpen.Set(false)
						addingServer.Set(false)
						mountSig.Set(mountSig.GetUntracked() + 1)
						phase.Set(online)
					}
					if target != localWorkspaceTarget && localHandler != nil {
						if !inPlace {
							phase.Set(checkingServer)
						}
						leaveLocal(finish)
					} else {
						finish()
					}
				}
				persist := func() {
					if token == "" || client.token == "" {
						open()
						return
					}
					if !inPlace {
						phase.Set(checkingServer)
					}
					go func() {
						err := secrets.Set(tokenAccount(target), client.token)
						cx.Post(func() {
							if err != nil {
								message.Set(locales.SaveTokenFailed)
								if errors.Is(err, core.ErrSecretsUnavailable) {
									message.Set(locales.SecureStoreUnavailable)
								}
								if inPlace {
									switcherBusy.Set(false)
								} else {
									showForm()
								}
								return
							}
							open()
						})
					}()
				}
				persist()
			})
		}()
	}

	busy := func() bool {
		return phase.Get() == checkingServer || phase.Get() == clearingSignIn || switcherBusy.Get()
	}
	submit := func() {
		if busy() {
			return
		}
		target, ok := webview.CanonicalOrigin(draft.Get(), mac)
		if !ok {
			message.Set(locales.InvalidAddress)
			return
		}
		mobile.PlayHaptic(cx, mobile.HapticLight)
		draft.Set(target)
		token := ""
		if needToken.Get() == target {
			token = strings.TrimSpace(tokenDraft.Get())
			if token == "" {
				message.Set(locales.TokenMissing)
				return
			}
		}
		connect(target, true, token)
	}
	retry := func() {
		if busy() || attempt.Get() == "" {
			return
		}
		if current := attempt.Get(); current != localWorkspaceTarget && strings.TrimSpace(draft.Get()) != current {
			submit()
			return
		}
		mobile.PlayHaptic(cx, mobile.HapticLight)
		connect(attempt.Get(), confirmAttempt, strings.TrimSpace(tokenDraft.Get()))
	}
	retryWorkspace := func() {
		if !busy() {
			mobile.PlayHaptic(cx, mobile.HapticLight)
			connect(stored, false, "")
		}
	}
	forgetTarget := func(target string) {
		if busy() || target == "" {
			return
		}
		isCurrent := target == storeOwner.GetUntracked()
		removeFromSaved := func() {
			if target != localWorkspaceTarget {
				nextSaved := removeWorkspaceOrigin(savedWorkspaces.GetUntracked(), target)
				_ = saveWorkspaces(store, nextSaved)
				savedWorkspaces.Set(nextSaved)
			}
		}
		if !isCurrent {
			if target == localWorkspaceTarget {
				return
			}
			clearOriginSignIn(target, true, func() {
				removeFromSaved()
				if needToken.GetUntracked() == target {
					clearTokenInput()
				}
			})
			return
		}
		canReturn.Set(false)
		switcherOpen.Set(false)
		addingServer.Set(false)
		switcherOffline.Set(false)
		reset := func() {
			removeFromSaved()
			store.RemoveItem(savedOriginKey)
			stored = ""
			activeClient = nil
			clearTokenInput()
			setTarget("")
			attempt.Set("")
			draft.Set("")
			phase.Set(editAddress)
		}
		if target == localWorkspaceTarget {
			phase.Set(clearingSignIn)
			leaveLocal(reset)
		} else {
			clearOriginSignIn(target, false, reset)
		}
	}
	forget := func() {
		forgetTarget(storeOwner.Get())
	}
	cx.OnNotificationPress(func(id string) {
		if window := cx.CurrentWindow(); window != nil {
			window.Focus()
		}
		host.openNotification(id)
	})
	mobile.OnShared(cx, func(items []mobile.SharedItem) {
		if host.target == "" {
			return
		}
		generation := host.generation
		items = slices.Clone(items)
		go func() {
			draft := readSharedDraft(items)
			cx.Post(func() { host.queueShare(generation, draft) })
		}()
	})
	if initial != "" {
		connect(initial, false, "")
	}

	openSettings := func() {
		switch phase.Get() {
		case checkingServer:
			requestedSettings = true
		case online:
			message.Set(nil)
			clearTokenInput()
			switcherOffline.Set(false)
			addingServer.Set(false)
			switcherOpen.Set(true)
		case offline:
			if recovering.Get() {
				message.Set(nil)
				showForm()
			}
		case editAddress, switchWorkspace, clearingSignIn:
		}
	}
	requireSignIn := func() {
		if phase.Get() != online || activeClient == nil || activeClient.local != nil {
			return
		}
		target := activeClient.origin
		activeClient = nil
		host.reset()
		notices.clearPending()
		recovering.Set(false)
		canReturn.Set(false)
		draft.Set(target)
		tokenDraft.Set("")
		needToken.Set(target)
		message.Set(locales.TokenRejected)
		phase.Set(editAddress)
	}
	canReturnNow := func() bool {
		return canReturn.Get() && !busy()
	}
	backToWorkspace := func() {
		owner := storeOwner.Get()
		if owner == "" {
			return
		}
		mobile.PlayHaptic(cx, mobile.HapticLight)
		canReturn.Set(false)
		attempt.Set(owner)
		if owner != localWorkspaceTarget {
			draft.Set(owner)
		}
		message.Set(nil)
		clearTokenInput()
		mountSig.Set(mountSig.GetUntracked() + 1)
		phase.Set(online)
	}
	if isMobile {
		cx.OnBackPress(func() bool {
			if canReturnNow() {
				backToWorkspace()
				return true
			}
			return phase.Get() == online && shellBack != nil && shellBack()
		})
	}
	showWindow := func() {
		if w := cx.CurrentWindow(); w != nil {
			w.Focus()
		}
	}
	// A system link also opens settings when an older server has no settings link.
	cx.OnOpenLinks(func(links []string) {
		for _, link := range links {
			switch {
			case link == webview.SettingsURL:
				openSettings()
			case host.openStatusLink(link):
				showWindow()
			}
		}
	})
	if mac {
		cx.Effect(func() {
			if phase.Get() != online {
				desktop.SetTitleBar(cx, core.TitleBarHidden, macTitleBarHeight)
			}
		})
		workspace := core.NewMemoFunc(cx, func() quickAskWorkspace {
			if phase.Get() != online {
				return quickAskWorkspace{needsAuth: needToken.Get() != ""}
			}
			return quickAskWorkspace{client: activeClient, onAuthExpired: requireSignIn}
		}, nil)
		panel := openQuickAsk(cx, workspace.Get, showWindow, host.openRoute)
		toggleQuickAsk = panel.Toggle
		setupMacDesktop(cx, func() bool { return phase.Get() == online }, func(command string) {
			if shell == nil {
				return
			}
			switch command {
			case "settings", "board":
				shell.selectAction(command)
			case "search":
				shell.search.Set(true)
			case "allSessions":
				shell.selectAction("sessions")
			case "toggleSidebar":
				if toggleSidebar != nil {
					toggleSidebar()
				}
			}
		}, openSettings, toggleQuickAsk)
	}

	label := func(text func(*core.Scope) string) func() string { return func() string { return text(cx) } }
	colors := ui.ColorsOf(cx)
	muted := ui.Colored(colors.Muted)
	padding, controlHeight, ghostHeight, inputFontSize := core.Points(24), core.Points(42), core.Points(42), core.Points(16)
	if mac {
		padding, controlHeight, ghostHeight, inputFontSize = 32, 36, 28, 14
	}
	buttonStyle := core.Style{AlignSelf: core.AlignStart, Height: core.Pt(controlHeight), CornerRadius: 6}
	buttonText := core.Style{FontWeight: ui.Medium}
	ghostStyle := buttonStyle.Merge(core.Style{Height: core.Pt(ghostHeight)})
	section := func(title, caption func(*core.Scope) string, current func() bool, content ...core.Node) core.Node {
		return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
			core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
				core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
					Children: []core.Node{
						core.Text{ContentFunc: label(title), Role: core.RoleHeader, Style: core.Style{FontSize: shellSizes(cx).Body, FontWeight: ui.Semibold, FlexShrink: core.Shrink(1)}},
						core.Show{When: current, Then: func(*core.Scope) core.Node {
							return core.View{
								Style: core.Style{Padding: core.Symmetric(2, 6), CornerRadius: 6, BorderWidth: 1},
								StyleFunc: func() core.Style {
									p := cx.Palette()
									return core.Style{Background: p.SurfaceHover, BorderColor: p.Border}
								},
								Children: []core.Node{ui.Textf(label(locales.CurrentWorkspace), 11, ui.Medium, colors.Muted)},
							}
						}},
					},
				},
				core.Text{ContentFunc: label(caption), Style: ui.TypeBody, StyleFunc: muted},
			}},
			core.View{
				Style: core.Style{Padding: core.All(16), Gap: 12, BorderWidth: 1, CornerRadius: 12},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Surface, BorderColor: p.Border}
				},
				Children: content,
			},
		}}
	}
	remoteHelp := locales.RemoteHelp
	if mac {
		remoteHelp = locales.MacHelp
	}
	status := core.NewMemo(cx, func() string {
		if m := message.Get(); m != nil {
			return m(cx)
		}
		if switcherClearing.Get() {
			return locales.Clearing(cx)
		}
		if switcherBusy.Get() {
			if attempt.Get() == localWorkspaceTarget {
				return locales.OpeningLocal(cx)
			}
			return locales.Connecting(cx)
		}
		switch phase.Get() {
		case checkingServer:
			if attempt.Get() == localWorkspaceTarget {
				return locales.OpeningLocal(cx)
			}
			return locales.Connecting(cx)
		case clearingSignIn:
			if storeOwner.Get() == localWorkspaceTarget {
				return locales.ClosingLocal(cx)
			}
			return locales.Clearing(cx)
		case offline:
			if attempt.Get() == localWorkspaceTarget {
				return locales.LocalViewFailed(cx)
			}
			return offlineStatus(cx, attempt.Get(), "")
		case editAddress, switchWorkspace, online:
		}
		return ""
	})
	showStatus := func() bool { return status.Get() != "" || phase.Get() == offline }
	showForget := func() bool { return storeOwner.Get() != "" && !busy() }
	return core.View{
		Style: core.Style{FlexGrow: 1},
		StyleFunc: func() core.Style {
			style := core.Style{PaddingEnv: core.EnvAll(core.EnvSafeArea), Background: cx.Palette().Background}
			if mac && desktop.ShowsMaterial(cx) {
				style.Background = 0
			}
			if isMobile {
				if phase.Get() == online {
					// The workspace uses its own padding so it can follow the tab bar.
					style.PaddingEnv = core.EnvEdges{}
				} else if cx.Env().KeyboardHeight() > 0 {
					style.PaddingEnv.Bottom = 0
				}
			}
			return style
		},
		Children: []core.Node{core.Show{
			When: func() bool { return mac && phase.Get() != online },
			Then: func(view *core.Scope) core.Node {
				return core.View{
					TestID:  "connection-title-bar",
					Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOn},
					StyleFunc: func() core.Style {
						return core.Style{Height: core.Pt(desktop.TitleBar(view).Top)}
					},
				}
			},
		}, core.Show{
			When: func() bool { return phase.Get() == online },
			Then: func(*core.Scope) core.Node {
				return core.View{
					Style: ui.FillRest,
					Children: []core.Node{
						core.Dynamic(func(view *core.Scope) core.Node {
							id := mountSig.Get()
							target := storeOwner.GetUntracked()
							active := func() bool { return phase.Get() == online && id == mountSig.GetUntracked() }
							authExpired := func() {
								if active() {
									requireSignIn()
								}
							}
							s := &workspaceShell{ctx: view.Context(), navigation: core.NewSignal[*navigationModel](view, nil), createBot: core.NewSignal(view, false), client: activeClient, host: &host, local: &local, notices: &notices,
								search: core.NewSignal(view, false), switcherOpen: switcherOpen, switchWorkspace: openSettings,
								quickAsk: toggleQuickAsk, authExpired: authExpired, appearance: appearance, setAppearance: setAppearance,
								chatWidth: chatWidth, setChatWidth: setChatWidth,
								paneFailed: func() {
									if !active() {
										return
									}
									host.reset()
									switcherOpen.Set(false)
									if target != localWorkspaceTarget && target == stored {
										recovering.Set(true)
										message.Set(locales.RemoteViewFailed)
									}
									phase.Set(offline)
								},
							}
							s.webOverlayOpen = core.NewSignal(view, false)
							s.artifactAction = newViewAction(view, s)
							s.chatSessionName = core.NewSignal(view, "")
							s.chatSessionMain = core.NewSignal[*bool](view, nil)
							s.chatSessionMeta = core.NewSignal(view, chatHeaderMeta{})
							s.store = startWorkspaceStore(view, activeClient, &host, &notices, authExpired)
							host.nativeStore = s.store
							s.store.avatarBots = func() []navigationBot { return s.model().Bots }
							shell = s
							host.navigate = func(raw string) bool {
								r, ok := parseNativeRoute(raw)
								if !active() || !ok {
									return false
								}
								s.open(r)
								return true
							}
							view.Cleanup(func() {
								if shell == s {
									shell = nil
									host.nativeStore = nil
									host.navigate = nil
									host.onShare = nil
									toggleSidebar = nil
									shellBack = nil
								}
							})
							body := s.workspace(view, func(toggle func()) { toggleSidebar = toggle }, func(back func() bool) { shellBack = back })
							node := body
							if isMobile {
								// SidebarShell owns the top and side safe areas; reserve only the bottom safe area or software keyboard here.
								offset := core.NewSignal(view, core.Points(0))
								var edge *core.Responder
								if !showSidebarDrawer(view) {
									edge = s.edgeBack(view, offset, shellBack)
								}
								node = core.View{TestID: "mobile-content", Responder: edge, Style: ui.FillRest, StyleFunc: func() core.Style {
									padding := core.EnvEdges{Bottom: core.EnvSafeArea}
									if view.Env().KeyboardHeight() > 0 {
										padding.Bottom = core.EnvKeyboard
									} else if s.showTabBar() {
										padding.Bottom = 0
									}
									return core.Style{PaddingEnv: padding, Transform: core.Transform{TranslateX: offset.Get()}}
								}, Children: []core.Node{body}}
							}
							host.onShare = s.routeShares
							view.Effect(func() {
								// A share can arrive before the first Bot list.
								_ = s.model().Bots
								core.Untracked(view, func() bool { s.routeShares(); return true })
							})
							if host.route != "" {
								view.Untrack(func() { host.openRoute(host.route) })
								host.route = ""
							}
							return node
						}),
						workspaceSwitcherDialog(cx, workspaceSwitcherProps{
							open:            switcherOpen,
							addingServer:    addingServer,
							storeOwner:      storeOwner,
							savedWorkspaces: savedWorkspaces,
							draft:           draft,
							needToken:       needToken,
							tokenDraft:      tokenDraft,
							status:          status.Get,
							isError:         func() bool { return switcherOffline.Get() || message.Get() != nil },
							canRetry:        switcherOffline.Get,
							busy:            busy,
							onSelectLocal: func() {
								mobile.PlayHaptic(cx, mobile.HapticLight)
								clearTokenInput()
								connect(localWorkspaceTarget, true, "")
							},
							onSelectRemote: func(origin string) {
								mobile.PlayHaptic(cx, mobile.HapticLight)
								clearTokenInput()
								draft.Set(origin)
								connect(origin, true, "")
							},
							onSubmitRemote: submit,
							onRetry:        retry,
							onForget:       forgetTarget,
							onClearMessage: func() {
								message.Set(nil)
							},
							onClearToken: clearTokenInput,
						}),
					},
				}
			},
			Else: func(*core.Scope) core.Node {
				connectionStyle := core.Style{Width: core.Pct(100), MaxWidth: core.Pt(520), AlignSelf: core.AlignCenter, Padding: core.All(padding), Gap: 24}
				return core.Scroll{
					Style: core.Style{FlexGrow: 1, PaddingEnv: core.EnvEdges{Bottom: core.EnvKeyboard}},
					Children: []core.Node{core.Show{
						When: recovering.Get,
						Then: func(*core.Scope) core.Node {
							return core.View{
								TestID: "workspace-recovery",
								Style:  connectionStyle.Merge(core.Style{Gap: 12}),
								Children: []core.Node{
									core.Text{Role: core.RoleHeader, Style: ui.TypeHeading, ContentFunc: label(locales.RemoteServer)},
									core.Text{Content: stored, Style: ui.TypeBody, StyleFunc: muted},
									core.Text{ContentFunc: status.Get, Style: ui.TypeBody, StyleFunc: muted},
									ui.Button{TextFunc: label(locales.Retry), OnPress: retryWorkspace, Disabled: busy, Variant: ui.ButtonSecondary, Style: buttonStyle, TextStyle: buttonText},
									ui.Button{TextFunc: label(locales.SwitchWorkspace), OnPress: openSettings, Variant: ui.ButtonGhost, Style: ghostStyle, TextStyle: buttonText},
								},
							}
						},
						Else: func(*core.Scope) core.Node {
							return core.View{
								Style: connectionStyle,
								Children: []core.Node{
									core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
										core.Show{When: canReturnNow, Then: func(*core.Scope) core.Node {
											return ui.Button{
												TextFunc: label(locales.BackToWorkspace), Variant: ui.ButtonGhost,
												Style: ghostStyle, TextStyle: buttonText,
												OnPress: backToWorkspace,
											}
										}},
										core.Text{Role: core.RoleHeader, Style: ui.TypeHeading, ContentFunc: func() string {
											if canReturnNow() {
												return locales.SwitchWorkspace(cx)
											}
											return locales.Connection(cx)
										}},
										core.Text{ContentFunc: label(locales.ConnectionSubtitle), Style: ui.TypeBody, StyleFunc: muted},
									}},
									section(locales.LocalWorkspace, locales.LocalHelp, func() bool { return storeOwner.Get() == localWorkspaceTarget },
										ui.Button{TextFunc: label(locales.OpenLocal), OnPress: func() {
											if !busy() {
												mobile.PlayHaptic(cx, mobile.HapticLight)
												clearTokenInput()
												connect(localWorkspaceTarget, true, "")
											}
										}, Disabled: busy, Style: buttonStyle, TextStyle: buttonText}),
									section(locales.RemoteServer, remoteHelp, func() bool {
										owner := storeOwner.Get()
										return owner != "" && owner != localWorkspaceTarget
									},
										ui.Input{Value: draft.Get, Disabled: busy, OnChange: func(value string) {
											if value != draft.Get() {
												clearTokenInput()
											}
											draft.Set(value)
											message.Set(nil)
										}, OnSubmit: func(value string) {
											if !busy() {
												draft.Set(value)
												submit()
											}
										}, PlaceholderFunc: label(locales.AddressPlaceholder), LabelFunc: label(locales.Address),
											KeyboardType: core.KeyboardURL, AutoCapitalize: core.AutoCapitalizeNone, NoAutoCorrect: true, ReturnKeyType: core.ReturnKeyGo,
											Style: core.Style{Height: core.Pt(controlHeight), FontSize: inputFontSize, CornerRadius: 6}, TestID: "server-address"},
										core.Show{When: func() bool { return needToken.Get() != "" }, Then: func(*core.Scope) core.Node {
											return ui.Input{Value: tokenDraft.Get, OnChange: tokenDraft.Set, Disabled: busy, Masked: true,
												OnSubmit: func(value string) { tokenDraft.Set(value); submit() }, NoAutoCorrect: true,
												AutoComplete: core.AutoCompleteOff, AutoCapitalize: core.AutoCapitalizeNone, ReturnKeyType: core.ReturnKeyGo,
												PlaceholderFunc: label(locales.TokenPlaceholder), LabelFunc: label(locales.TokenLabel),
												Style: core.Style{Height: core.Pt(controlHeight), FontSize: inputFontSize, CornerRadius: 6}, TestID: "server-token"}
										}},
										ui.Button{TextFunc: func() string {
											if needToken.Get() != "" {
												return locales.SignIn(cx)
											}
											return locales.Connect(cx)
										}, OnPress: submit, Disabled: busy, Variant: ui.ButtonSecondary, Style: buttonStyle, TextStyle: buttonText}),
									core.Show{When: func() bool { return showStatus() || showForget() }, Then: func(*core.Scope) core.Node {
										return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
											core.Show{When: showStatus, Then: func(*core.Scope) core.Node {
												return core.View{
													Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12},
													Children: []core.Node{
														core.Text{ContentFunc: status.Get, TestID: "connection-status",
															Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1}),
															StyleFunc: ui.Colored(func() core.Color {
																if phase.Get() == offline || message.Get() != nil {
																	return colors.Danger()
																}
																return colors.Muted()
															})},
														core.Show{When: func() bool { return phase.Get() == offline }, Then: func(*core.Scope) core.Node {
															return ui.Button{TextFunc: label(locales.Retry), OnPress: retry, Variant: ui.ButtonSecondary, Style: buttonStyle, TextStyle: buttonText}
														}},
													},
												}
											}},
											core.Show{When: showForget, Then: func(*core.Scope) core.Node {
												return ui.Button{TextFunc: func() string {
													if storeOwner.Get() == localWorkspaceTarget {
														return locales.ForgetLocal(cx)
													}
													return locales.Forget(cx)
												}, OnPress: forget, Variant: ui.ButtonGhost, TextStyle: buttonText,
													Style: ghostStyle.Merge(core.Style{Opacity: core.Alpha(0.65)})}
											}},
										}}
									}},
								},
							}
						},
					}},
				}
			},
		}},
	}
}

func offlineStatus(cx *core.Scope, target, detail string) string {
	text := locales.Offline(cx)
	if detail != "" {
		text += " (" + detail + ")"
	}
	if target == macDefaultOrigin {
		text += " " + locales.LocalOffline(cx)
	}
	return text
}
