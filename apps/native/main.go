package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/widget"
	"github.com/vaayne/dex/apps/native/internal/webview"
	"github.com/vaayne/dex/apps/native/locales"
	"github.com/vaayne/dex/internal/cliproc"
)

const savedOriginKey = "dex.origin"
const localWorkspaceTarget = webview.LocalTarget

type workspaceMount struct {
	id     uint64
	client *workspaceClient
}

type connectionPhase uint8

const (
	editAddress connectionPhase = iota
	switchWorkspace
	checkingServer
	clearingSignIn
	offline
	online
)

var mainWindowConstraints = core.WindowConstraints{MinWidth: 760, MinHeight: 520}

func main() {
	if len(os.Args) > 1 && os.Args[1] == cliproc.CLIMCPBridge {
		if err := runCLIMCPBridge(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	widget.OnAction(dispatchWidgetAction)
	options := []nsgo.Option{
		nsgo.WindowSize(1120, 760),
		nsgo.WindowConstraints(mainWindowConstraints),
	}
	if runtime.GOOS == "darwin" {
		options = append(options, nsgo.WindowTitleBar(core.TitleBarHidden, macTitleBarHeight))
	}
	nsgo.Run(root, append(options, webview.Options()...)...)
}

func runCLIMCPBridge() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return cliproc.RunCLIMCPCommand(ctx, os.Stdin, os.Stdout, os.Args[2:])
}

func root(cx *core.Scope) core.Node {
	isMobile := touchPlatform(cx)
	cx.SetTheme(dexTheme())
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
	activeMount := core.NewSignal(cx, workspaceMount{})
	nextMount := func(client *workspaceClient) {
		cur := activeMount.GetUntracked()
		activeMount.Set(workspaceMount{id: cur.id + 1, client: client})
	}
	var local localWorkspace
	var localHandler http.Handler
	android := androidPlatform(cx)
	lastSharedOrigin, hasLastShared := store.GetItem(lastSharedOriginKey)
	if android && !hasLastShared && stored != "" {
		// Migrate legacy pre-MULTI_PROFILE installs so first switch clears unknown shared cookies.
		lastSharedOrigin = stored
		_ = store.SetItem(lastSharedOriginKey, lastSharedOrigin)
	}
	sharedCleanupOrigin := func(origin string) string {
		if origin == localWorkspaceTarget {
			return "https://local.dex.internal"
		}
		return origin
	}
	allowSharedFallback := core.NewSignal(cx, false)
	host := workspaceHost{target: initial, status: startNativeStatus()}
	appearance, setAppearance := nativeAppearance(cx)
	var shell *workspaceShell
	var shellBack, shellCanBack func() bool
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

	clearOriginSignIn := func(target string, isCurrent bool, inPlace bool, done func(supported bool)) {
		if inPlace {
			switcherBusy.Set(true)
			switcherClearing.Set(true)
		} else {
			canReturn.Set(false)
			nextMount(nil)
			phase.Set(clearingSignIn)
		}
		message.Set(nil)
		cleared := func(supported bool, err error) {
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
						nextMount(nil)
					}
					done(supported)
				})
			}()
		}
		webview.ClearProfile(cx, sharedCleanupOrigin(target), isCurrent, cleared)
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
					if needToken.GetUntracked() != target {
						tokenDraft.Set("")
					}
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
						switcherOffline.Set(false)
						if requestedSettings {
							requestedSettings = false
							switcherOpen.Set(false)
							addingServer.Set(false)
							switcherBusy.Set(false)
							phase.Set(editAddress)
							return
						}
						commitOnline := func(usedShared bool) {
							allowSharedFallback.Set(usedShared)
							if android && usedShared {
								lastSharedOrigin = target
								_ = store.SetItem(lastSharedOriginKey, target)
							}
							clearTokenInput()
							switcherOpen.Set(false)
							addingServer.Set(false)
							switcherBusy.Set(false)
							switcherClearing.Set(false)
							nextMount(client)
							phase.Set(online)
						}
						// Unified Android shared-storage cleanup gate: covers online A->B, authRequired,
						// offline recovery, and editing the address to reach a different origin/port.
						if android && lastSharedOrigin != "" && lastSharedOrigin != target {
							oldOrigin := lastSharedOrigin
							if inPlace {
								switcherClearing.Set(true)
							} else {
								phase.Set(clearingSignIn)
							}
							nextMount(nil)
							webview.ClearSiteData(cx, sharedCleanupOrigin(oldOrigin), func(err error) {
								if err != nil {
									message.Set(locales.ClearFailed)
									switcherBusy.Set(false)
									switcherClearing.Set(false)
									showForm()
									return
								}
								commitOnline(true)
							})
							return
						}
						// Safe to mount on first install, same-origin reconnect, or legacy upgrade on the
						// same origin. MULTI_PROFILE devices report "isolated" and clear lastSharedOrigin.
						commitOnline(android)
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
		current := attempt.Get()
		if current != localWorkspaceTarget && strings.TrimSpace(draft.Get()) != current {
			submit()
			return
		}
		mobile.PlayHaptic(cx, mobile.HapticLight)
		token := ""
		if needToken.Get() == current {
			token = strings.TrimSpace(tokenDraft.Get())
		}
		connect(current, confirmAttempt, token)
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
			clearOriginSignIn(target, false, true, func(supported bool) {
				removeFromSaved()
				if android && supported && lastSharedOrigin == target {
					lastSharedOrigin = ""
					store.RemoveItem(lastSharedOriginKey)
				}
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
			if android && lastSharedOrigin == target {
				lastSharedOrigin = ""
				store.RemoveItem(lastSharedOriginKey)
			}
			stored = ""
			nextMount(nil)
			clearTokenInput()
			setTarget("")
			attempt.Set("")
			draft.Set("")
			phase.Set(editAddress)
		}
		if target == localWorkspaceTarget {
			nextMount(nil)
			phase.Set(clearingSignIn)
			leaveLocal(reset)
		} else {
			clearOriginSignIn(target, true, false, func(_ bool) { reset() })
		}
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
		cur := activeMount.GetUntracked()
		if phase.Get() != online || cur.client == nil || cur.client.local != nil {
			return
		}
		target := cur.client.origin
		nextMount(nil)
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
		cur := activeMount.GetUntracked()
		if cur.client != nil {
			nextMount(cur.client)
		}
		phase.Set(online)
	}
	canTakeBack := func() bool {
		return canReturnNow() || switcherOpen.Get() || (phase.Get() == online && shellCanBack != nil && shellCanBack())
	}
	backHandler := func() bool {
		if canReturnNow() {
			backToWorkspace()
			return true
		}
		if switcherOpen.Get() {
			if !busy() {
				switcherOpen.Set(false)
			}
			return true
		}
		return phase.Get() == online && shellBack != nil && shellBack()
	}
	cx.OnBackPressWith(backHandler, core.BackOptions{Takes: canTakeBack})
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
	// Quick Ask keeps its own panel WebView; main workspace passes AllowViewer (default).
	if mac {
		workspace := core.NewMemoFunc(cx, func() quickAskWorkspace {
			if phase.Get() != online {
				return quickAskWorkspace{needsAuth: needToken.Get() != ""}
			}
			cur := activeMount.Get()
			if cur.client == nil {
				return quickAskWorkspace{}
			}
			return quickAskWorkspace{mountID: cur.id, client: cur.client, onAuthExpired: requireSignIn}
		}, nil)
		panel := openQuickAsk(cx, workspace.Get, appearance, quickAskHandlers{
			showWindow: showWindow,
			openMainTarget: func(mountID uint64, route string, draft *sessionDraftEvent) {
				cur := activeMount.GetUntracked()
				if phase.GetUntracked() != online || cur.id != mountID || cur.client == nil {
					return
				}
				host.openMainTarget(route, draft)
			},
			saveArtifact: func(mountID uint64, msg hostMessage) {
				cur := activeMount.GetUntracked()
				if phase.GetUntracked() != online || cur.id != mountID || cur.client == nil || shell == nil {
					return
				}
				shell.saveArtifact(msg.BotID, msg.ArtifactID, msg.Version, msg.Name)
			},
			previewArtifact: func(mountID uint64, artifactID string, version int) {
				cur := activeMount.GetUntracked()
				if phase.GetUntracked() != online || cur.id != mountID || cur.client == nil || shell == nil {
					return
				}
				shell.previewArtifact(artifactID, version)
			},
		})
		setupMacDesktop(cx, func() bool { return phase.Get() == online }, func(command string) {
			if shell != nil {
				shell.sendCommand(command)
			}
		}, openSettings, panel.Toggle)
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
	return core.View{
		Style: core.Style{FlexGrow: 1},
		StyleFunc: func() core.Style {
			style := core.Style{PaddingEnv: core.EnvAll(core.EnvSafeArea), Background: cx.Palette().Background}
			if mac && desktop.ShowsMaterial(cx) {
				style.Background = 0
			}
			if isMobile {
				if phase.Get() == online {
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
							mount := activeMount.Get()
							if mount.client == nil {
								return nil
							}
							id := mount.id
							target := storeOwner.GetUntracked()
							active := func() bool { return phase.Get() == online && id == activeMount.GetUntracked().id }
							authExpired := func() {
								if active() {
									requireSignIn()
								}
							}
							s := &workspaceShell{
								ctx: view.Context(), client: mount.client, host: &host, local: &local, notices: &notices,
								switcherOpen: switcherOpen, switchWorkspace: openSettings,
								allowSharedFallback: allowSharedFallback.GetUntracked(),
								onStorageMode: func(mode string) {
									if !active() || !android {
										return
									}
									switch mode {
									case "isolated":
										if lastSharedOrigin == target {
											lastSharedOrigin = ""
											store.RemoveItem(lastSharedOriginKey)
										}
									case "shared":
										lastSharedOrigin = target
										_ = store.SetItem(lastSharedOriginKey, target)
									}
								},
								authExpired: authExpired, appearance: appearance, setAppearance: setAppearance,
								webCanGoBack: core.NewSignal(view, false), artifactViewer: newArtifactViewer(view),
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
							s.artifactAction = newViewAction(view, s)
							s.store = startWorkspaceStore(view, mount.client, &host, &notices, authExpired)
							host.nativeStore = s.store
							shell = s
							shellCanBack = func() bool { return s.artifactViewer.open() || mac || s.webCanGoBack.Get() }
							shellBack = func() bool {
								if s.artifactViewer.open() {
									s.artifactViewer.close()
									return true
								}
								if mac || s.webCanGoBack.Get() {
									s.sendBack()
									return true
								}
								return false
							}
							view.Cleanup(func() {
								if shell == s {
									shell = nil
									host.nativeStore = nil
									shellBack, shellCanBack = nil, nil
								}
							})
							body := s.workspace(view)
							if !isMobile {
								return body
							}
							var edge *core.Responder
							if view.Env().OS() == core.OSIOS {
								edge = edgeBack(view, canTakeBack, backHandler)
							}
							return mobileWorkspaceContent(view, edge, body, canTakeBack)
						}),
						workspaceSwitcherDialog(cx, workspaceSwitcherProps{
							open:            switcherOpen,
							addingServer:    addingServer,
							storeOwner:      storeOwner,
							savedWorkspaces: savedWorkspaces,
							attempt:         attempt,
							draft:           draft,
							needToken:       needToken,
							appearance:      appearance,
							mac:             mac,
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
							onSubmitRemote: func(address, token string) {
								if busy() {
									return
								}
								target, ok := webview.CanonicalOrigin(address, mac)
								if !ok {
									message.Set(locales.InvalidAddress)
									return
								}
								draft.Set(target)
								if token != "" && needToken.GetUntracked() == target {
									tokenDraft.Set(token)
								}
								submit()
							},
							onRetry:  retry,
							onForget: forgetTarget,
							onClearMessage: func() {
								message.Set(nil)
							},
							onClearToken: clearTokenInput,
						}),
					},
				}
			},
			Else: func(view *core.Scope) core.Node {
				connectState := func() string {
					curPhase := phase.Get()
					saved := savedListWithLocal(savedWorkspaces.Get())
					if recovering.Get() {
						return webview.MarshalShellState(nativeShellState{
							Surface:         "connect",
							Phase:           phaseName(curPhase),
							Mac:             mac,
							CurrentTarget:   storeOwner.Get(),
							AttemptTarget:   attempt.Get(),
							SavedWorkspaces: saved,
							NeedTokenTarget: needToken.Get(),
							StatusText:      status.Get(),
							IsError:         true,
							CanRetry:        !busy(),
							CanReturn:       canReturnNow(),
							Busy:            busy(),
							DefaultAddress:  stored,
							Appearance:      appearanceName(appearance.Get()),
						})
					}
					return webview.MarshalShellState(nativeShellState{
						Surface:         "connect",
						Phase:           phaseName(curPhase),
						Mac:             mac,
						CurrentTarget:   storeOwner.Get(),
						AttemptTarget:   attempt.Get(),
						SavedWorkspaces: saved,
						NeedTokenTarget: needToken.Get(),
						StatusText:      status.Get(),
						IsError:         curPhase == offline || message.Get() != nil,
						CanRetry:        curPhase == offline && !busy(),
						CanReturn:       canReturnNow(),
						Busy:            busy(),
						DefaultAddress:  draft.Get(),
						Appearance:      appearanceName(appearance.Get()),
					})
				}
				handleConnect := func(raw string) {
					var msg nativeShellMessage
					if json.Unmarshal([]byte(raw), &msg) != nil {
						return
					}
					switch msg.Op {
					case "connect":
						if busy() {
							return
						}
						target, ok := webview.CanonicalOrigin(msg.Address, mac)
						if !ok {
							message.Set(locales.InvalidAddress)
							return
						}
						draft.Set(target)
						if msg.Token != "" && needToken.GetUntracked() == target {
							tokenDraft.Set(msg.Token)
						}
						submit()
					case "selectWorkspace":
						if busy() {
							return
						}
						if msg.Target == localWorkspaceTarget {
							mobile.PlayHaptic(cx, mobile.HapticLight)
							clearTokenInput()
							connect(localWorkspaceTarget, true, "")
						} else if origin, ok := webview.CanonicalOrigin(msg.Target, mac); ok && origin == msg.Target {
							mobile.PlayHaptic(cx, mobile.HapticLight)
							clearTokenInput()
							draft.Set(origin)
							connect(origin, true, "")
						}
					case "forgetWorkspace":
						if msg.Target != "" && msg.Target != localWorkspaceTarget {
							if origin, ok := webview.CanonicalOrigin(msg.Target, mac); ok && origin == msg.Target {
								forgetTarget(origin)
							}
						}
					case "retry":
						if recovering.GetUntracked() {
							retryWorkspace()
						} else {
							retry()
						}
					case "returnToWorkspace":
						if canReturnNow() {
							backToWorkspace()
						}
					}
				}
				return core.View{
					Style: ui.FillRest,
					Children: []core.Node{
						webview.ShellView(view, "workspace-connect-shell", connectState, handleConnect),
					},
				}
			},
		}},
	}
}

func mobileWorkspaceContent(cx *core.Scope, edge *core.Responder, body core.Node, canTakeBack func() bool) core.Node {
	return core.View{TestID: "mobile-content", Responder: edge, Style: ui.FillRest, StyleFunc: func() core.Style {
		style := core.Style{}
		// Commit when Back ownership changes so Android gets the new state.
		if cx.Env().OS() == core.OSAndroid && canTakeBack() {
			style.ZIndex = 1
		}
		if cx.Env().KeyboardHeight() > 0 {
			style.PaddingEnv.Bottom = core.EnvKeyboard
		}
		return style
	}, Children: []core.Node{body}}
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
