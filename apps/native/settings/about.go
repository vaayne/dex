package settings

import (
	"fmt"
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	tokens "github.com/vaayne/dex/apps/native/internal/theme"
	"github.com/vaayne/dex/apps/native/locales"
	"github.com/vaayne/dex/internal/apitypes"
)

// AppInfo carries Wasm-safe native app metadata and updater state for the About page.
type AppInfo struct {
	Version   string
	Build     string
	Platform  string
	Managed   string
	Store     string
	Available string
	LastCheck int64
	Phase     string
	Progress  *int
}

// AboutProps configures the native /settings/about page.
type AboutProps struct {
	Mobile            func() bool
	ProviderErrors    func() int
	OnOpenPath        func(path string)
	AppInfo           func() *AppInfo
	OnCheckAppUpdates func()
	IsLocal           func() bool
	Health            func() *apitypes.Health
	Status            func() *apitypes.SystemStatus
	Loading           func() bool
	LoadError         func() string
	OnRetry           func()
	OnSetChannel      func(channel apitypes.SystemUpdateChannel, done func(error))
	OnCheckUpdate     func(done func(error))
	OnUpgrade         func(version string, force bool, done func(error))
	OnRestart         func(force bool, done func(error))
	OnCancelOp        func(done func(error))
	OnBackup          func(done func(error))
	OnLoadLogs        func(done func(*apitypes.SystemLogs, error))
}

func formatBytes(bytes int64) string {
	if bytes < 1024 {
		return strconv.FormatInt(bytes, 10) + " B"
	}
	if bytes < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(bytes)/1024.0)
	}
	return fmt.Sprintf("%.1f MB", float64(bytes)/(1024.0*1024.0))
}

func formatTime(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	return time.UnixMilli(ms).Local().Format("2006-01-02 15:04:05")
}

func formatLogTime(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).Local().Format("15:04:05")
}

func formatAppVersion(info *AppInfo) string {
	if info.Version != "" {
		if info.Build != "" && info.Build != info.Version {
			return info.Version + " (" + info.Build + ")"
		}
		return info.Version
	}
	if info.Managed == "development" {
		return "Development"
	}
	return "—"
}

func appUpdateChannelLabel(info *AppInfo) string {
	switch info.Managed {
	case "self":
		return "Direct release"
	case "page":
		if info.Store != "" {
			return info.Store
		}
		return "Release page"
	case "store":
		if info.Store != "" {
			return info.Store
		}
		return "App Store"
	case "development":
		return "Development build"
	case "channel":
		return "Distribution channel"
	default:
		return "Unavailable"
	}
}

func appUpdateNoteText(info *AppInfo) string {
	switch info.Managed {
	case "development":
		return "This is a development build. Self-update is available only on release builds."
	case "store":
		if info.Store != "" {
			return info.Store + " manages updates for this app."
		}
		return "Your app store manages updates for this app."
	case "channel":
		return "This build is updated through its distribution channel."
	default:
		return "In-app updates are not available for this build."
	}
}

func capabilityReasonText(reason *string) string {
	if reason == nil {
		return "In-place self-upgrade is not available on this host."
	}
	switch *reason {
	case "dev":
		return "This server is running a development build. Self-upgrade is available only on release binaries."
	case "package":
		return "This binary is managed by a package manager. Upgrade it through that package manager instead."
	case "not-writable":
		return "The executable directory is not writable by this process. Replace the binary manually or move it to a user-writable path."
	default:
		return "In-place self-upgrade is not available on this host."
	}
}

func isActiveServerOp(state apitypes.SystemStatusState) bool {
	return state == apitypes.SystemStatusStateDownloading ||
		state == apitypes.SystemStatusStateWaitingIdle ||
		state == apitypes.SystemStatusStateRestarting
}

func serverStateBadge(state apitypes.SystemStatusState, reconnecting, unreachable bool) (string, string) {
	if reconnecting || state == apitypes.SystemStatusStateRestarting {
		return "Restarting…", "warn"
	}
	if unreachable {
		return "Unavailable", "danger"
	}
	switch state {
	case apitypes.SystemStatusStateDownloading:
		return "Downloading…", "info"
	case apitypes.SystemStatusStateWaitingIdle:
		return "Waiting for active runs", "warn"
	case apitypes.SystemStatusStateChecking:
		return "Checking…", "neutral"
	case apitypes.SystemStatusStateError:
		return "Attention needed", "danger"
	case apitypes.SystemStatusStateIdle:
		return "Running", "up"
	case apitypes.SystemStatusStateRestarting:
		return "Restarting…", "warn"
	}
	return "Running", "up"
}

// AboutPage renders the native /settings/about page covering app info, server
// status/updates, backups, recent logs, data directory facts, and safety notes.
func AboutPage(cx *core.Scope, props AboutProps) core.Node {
	colors := ui.ColorsOf(cx)
	isMobile := func() bool {
		if props.Mobile != nil {
			return props.Mobile()
		}
		return ui.Touch(cx)
	}
	sizes := tokens.Pointer()
	if core.Untracked(cx, isMobile) {
		sizes = tokens.Touch()
	}
	providerErrors := func() int {
		if props.ProviderErrors == nil {
			return 0
		}
		return props.ProviderErrors()
	}
	isLocal := func() bool {
		return props.IsLocal != nil && props.IsLocal()
	}

	checkingUpdate := core.NewSignal(cx, false)
	actionBusy := core.NewSignal(cx, false)
	actionErr := core.NewSignal(cx, "")
	backupBusy := core.NewSignal(cx, false)
	backupErr := core.NewSignal(cx, "")
	showNotes := core.NewSignal(cx, false)
	confirmRestart := core.NewSignal(cx, false)
	confirmUpgrade := core.NewSignal(cx, false)
	showLogs := core.NewSignal(cx, false)
	logsLoading := core.NewSignal(cx, false)
	logsErr := core.NewSignal(cx, "")
	logsEntries := core.NewSignalFunc[[]apitypes.SystemLogEntry](cx, nil, nil)

	loadLogs := func() {
		if props.OnLoadLogs == nil {
			return
		}
		logsLoading.Set(true)
		logsErr.Set("")
		props.OnLoadLogs(func(res *apitypes.SystemLogs, err error) {
			logsLoading.Set(false)
			if err != nil {
				logsErr.Set(err.Error())
				return
			}
			if res != nil {
				logsEntries.Set(res.Entries)
			} else {
				logsEntries.Set(nil)
			}
		})
	}

	factRow := func(label string, value core.Node) core.Node {
		return core.View{
			Style: core.Style{
				Direction:      core.Row,
				Wrap:           core.Wrap,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifySpaceBetween,
				Gap:            12,
				Padding:        core.Symmetric(12, 16),
			},
			Children: []core.Node{
				core.Text{
					Content:   label,
					Style:     core.Style{FontSize: sizes.Caption, FontWeight: ui.Medium},
					StyleFunc: ui.Colored(colors.Muted),
				},
				value,
			},
		}
	}

	appSection := core.Dynamic(func(cx *core.Scope) core.Node {
		if props.AppInfo == nil {
			return nil
		}
		info := props.AppInfo()
		if info == nil {
			return nil
		}
		versionChildren := []core.Node{
			core.Text{
				Content:   formatAppVersion(info),
				Style:     core.Style{FontSize: sizes.Caption},
				StyleFunc: ui.Colored(colors.Text),
			},
		}
		if info.Available != "" {
			versionChildren = append(versionChildren, settingsBadge(cx, sizes, "Update available: "+info.Available, "up"))
		}
		rows := []core.Node{
			factRow("Version", core.View{
				Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
				Children: versionChildren,
			}),
		}
		if info.Platform != "" {
			rows = append(rows, hairlineDivider(cx), factRow("Platform", core.Text{
				Content:   info.Platform,
				Style:     core.Style{FontSize: sizes.Caption},
				StyleFunc: ui.Colored(colors.Muted),
			}))
		}
		rows = append(rows, hairlineDivider(cx), factRow("Updates", core.Text{
			Content:   appUpdateChannelLabel(info),
			Style:     core.Style{FontSize: sizes.Caption},
			StyleFunc: ui.Colored(colors.Muted),
		}))
		canCheck := info.Managed == "self" || info.Managed == "page"
		if canCheck {
			busy := info.Phase == "downloading" || info.Phase == "installing"
			label := "Check for app updates"
			switch info.Phase {
			case "installing":
				label = "Installing…"
			case "downloading":
				if info.Progress != nil {
					label = fmt.Sprintf("Downloading update (%d%%)…", *info.Progress)
				} else {
					label = "Downloading update…"
				}
			}
			footerChildren := []core.Node{
				ui.Button{
					Text:     label,
					Variant:  ui.ButtonSecondary,
					Disabled: func() bool { return busy },
					TestID:   "settings-about-check-app",
					OnPress: func() {
						if props.OnCheckAppUpdates != nil {
							props.OnCheckAppUpdates()
						}
					},
				},
			}
			if info.LastCheck > 0 {
				footerChildren = append(footerChildren, core.Text{
					Content:   "Checked " + formatTime(info.LastCheck),
					Style:     core.Style{FontSize: sizes.Caption},
					StyleFunc: ui.Colored(colors.Muted),
				})
			}
			rows = append(rows, hairlineDivider(cx), core.View{
				Style: core.Style{
					Direction:      core.Row,
					Wrap:           core.Wrap,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Gap:            8,
					Padding:        core.Symmetric(12, 16),
				},
				Children: footerChildren,
			})
		}
		children := []core.Node{insetCard(cx, sizes, rows...)}
		if !canCheck {
			children = append(children, settingsNote(cx, sizes, appUpdateNoteText(info), false))
		}
		return settingsSectionBlock(cx, sizes, "This app", "", core.View{
			Style:    core.Style{Gap: 12},
			Children: children,
		})
	})

	serverSection := core.Dynamic(func(cx *core.Scope) core.Node {
		var sys *apitypes.SystemStatus
		if props.Status != nil {
			sys = props.Status()
		}
		var health *apitypes.Health
		if props.Health != nil {
			health = props.Health()
		}
		loading := props.Loading != nil && props.Loading()
		loadErr := ""
		if props.LoadError != nil {
			loadErr = props.LoadError()
		}
		if loading && sys == nil && health == nil {
			return settingsSectionBlock(cx, sizes, "This server", "", core.View{
				Style:    core.Style{Padding: core.All(16), AlignItems: core.AlignCenter},
				Children: []core.Node{ui.Spinner{}},
			})
		}
		var state apitypes.SystemStatusState
		if sys != nil {
			state = sys.State
		} else {
			state = apitypes.SystemStatusStateIdle
		}
		reconnecting := state == apitypes.SystemStatusStateRestarting || (loadErr != "" && sys != nil && isActiveServerOp(sys.State))
		if loadErr != "" && !reconnecting && sys == nil && health == nil {
			return settingsSectionBlock(cx, sizes, "This server", "", insetCard(cx, sizes, core.View{
				Style: core.Style{Padding: core.All(16), Gap: 8},
				Children: []core.Node{
					core.Text{
						Content:   "Could not reach the server: " + loadErr,
						Style:     core.Style{FontSize: sizes.Detail},
						StyleFunc: ui.Colored(colors.Danger),
					},
					ui.Button{
						Text:    locales.Retry(cx),
						Variant: ui.ButtonSecondary,
						OnPress: func() {
							if props.OnRetry != nil {
								props.OnRetry()
							}
						},
					},
				},
			}))
		}

		badgeText, badgeTone := serverStateBadge(state, reconnecting, loadErr != "" && !reconnecting)
		version := "—"
		var startedAt int64
		if sys != nil {
			version = sys.Version
			startedAt = sys.StartedAt
		} else if health != nil {
			version = health.Version
			startedAt = health.StartedAt
		}

		busyOp := reconnecting || checkingUpdate.Get() || state == apitypes.SystemStatusStateChecking || isActiveServerOp(state)
		rows := []core.Node{
			factRow("Server", settingsBadge(cx, sizes, badgeText, badgeTone)),
			hairlineDivider(cx),
			factRow("Version", core.Text{
				Content:   version,
				Style:     core.Style{FontSize: sizes.Caption},
				StyleFunc: ui.Colored(colors.Text),
			}),
			hairlineDivider(cx),
			factRow("Started", core.Text{
				Content:   formatTime(startedAt),
				Style:     core.Style{FontSize: sizes.Caption},
				StyleFunc: ui.Colored(colors.Muted),
			}),
		}

		if !isLocal() && sys != nil {
			channelBtn := func(ch apitypes.SystemUpdateChannel, label, testID string) core.Node {
				active := sys.UpdateChannel == ch
				variant := ui.ButtonSecondary
				if active {
					variant = ui.ButtonPrimary
				}
				return ui.Button{
					Text:     label,
					Variant:  variant,
					TestID:   testID,
					Disabled: func() bool { return busyOp },
					OnPress: func() {
						if active || props.OnSetChannel == nil {
							return
						}
						actionErr.Set("")
						props.OnSetChannel(ch, func(err error) {
							if err != nil {
								actionErr.Set(err.Error())
							}
						})
					},
				}
			}
			rows = append(rows, hairlineDivider(cx), factRow("Update channel", core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6},
				Children: []core.Node{
					channelBtn(apitypes.Stable, "Stable", "settings-about-channel-stable"),
					channelBtn(apitypes.Prerelease, "Prerelease (RC)", "settings-about-channel-prerelease"),
				},
			}))
		}

		local := isLocal()
		canRestart := sys != nil && sys.Capability.CanRestart
		if !local || canRestart {
			actionNodes := make([]core.Node, 0, 4)
			if !local {
				checkText := "Check for server updates"
				if checkingUpdate.Get() {
					checkText = "Checking…"
				}
				actionNodes = append(actionNodes, ui.Button{
					Text:     checkText,
					Variant:  ui.ButtonSecondary,
					TestID:   "settings-about-check-server",
					Disabled: func() bool { return busyOp },
					OnPress: func() {
						if props.OnCheckUpdate == nil {
							return
						}
						checkingUpdate.Set(true)
						actionErr.Set("")
						props.OnCheckUpdate(func(err error) {
							checkingUpdate.Set(false)
							if err != nil {
								actionErr.Set(err.Error())
							}
						})
					},
				})
				if sys != nil && sys.UpdateAvailable && sys.Latest != nil && sys.Capability.Supported {
					actionNodes = append(actionNodes, ui.Button{
						Text:     "Upgrade to " + sys.Latest.Tag,
						Variant:  ui.ButtonPrimary,
						TestID:   "settings-about-upgrade",
						Disabled: func() bool { return busyOp || actionBusy.Get() },
						OnPress:  func() { confirmUpgrade.Set(true) },
					})
				}
			}
			if canRestart {
				actionNodes = append(actionNodes, ui.Button{
					Text:     "Restart server",
					Variant:  ui.ButtonSecondary,
					TestID:   "settings-about-restart",
					Disabled: func() bool { return busyOp || actionBusy.Get() },
					OnPress:  func() { confirmRestart.Set(true) },
				})
			}
			if !local && sys != nil && sys.LastCheckedAt != nil && *sys.LastCheckedAt > 0 {
				actionNodes = append(actionNodes, core.Text{
					Content:   "Checked " + formatTime(*sys.LastCheckedAt),
					Style:     core.Style{FontSize: sizes.Caption},
					StyleFunc: ui.Colored(colors.Muted),
				})
			}
			rows = append(rows, hairlineDivider(cx), core.View{
				Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(12, 16)},
				Children: actionNodes,
			})
		}

		children := make([]core.Node, 0, 6)
		if reconnecting {
			children = append(children, settingsNote(cx, sizes, "Server is restarting. Waiting for it to come back online…", true))
		}
		if !reconnecting && sys != nil && sys.State == apitypes.SystemStatusStateDownloading {
			target := "update"
			if sys.TargetVersion != nil && *sys.TargetVersion != "" {
				target = *sys.TargetVersion
			} else if sys.Latest != nil {
				target = sys.Latest.Tag
			}
			progress := "Downloading " + target
			if sys.DownloadDone != nil && *sys.DownloadDone > 0 {
				if sys.DownloadTotal != nil && *sys.DownloadTotal > 0 {
					progress += fmt.Sprintf(" (%s / %s)", formatBytes(*sys.DownloadDone), formatBytes(*sys.DownloadTotal))
				} else {
					progress += fmt.Sprintf(" (%s)", formatBytes(*sys.DownloadDone))
				}
			}
			children = append(children, core.View{
				Style: core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 8},
				Children: []core.Node{
					settingsNote(cx, sizes, progress, false),
					ui.Button{
						Text:     "Cancel",
						Variant:  ui.ButtonSecondary,
						Disabled: actionBusy.Get,
						OnPress: func() {
							if props.OnCancelOp == nil {
								return
							}
							actionBusy.Set(true)
							props.OnCancelOp(func(err error) {
								actionBusy.Set(false)
								if err != nil {
									actionErr.Set(err.Error())
								}
							})
						},
					},
				},
			})
		}
		if !reconnecting && sys != nil && sys.State == apitypes.SystemStatusStateWaitingIdle {
			msg := "Waiting for active runs to finish before restarting."
			isUpgrade := sys.PendingAction != nil && *sys.PendingAction == apitypes.Upgrade
			if isUpgrade {
				ver := "new version"
				if sys.TargetVersion != nil && *sys.TargetVersion != "" {
					ver = *sys.TargetVersion
				}
				msg = "Upgrade to " + ver + " is staged and backed up. Waiting for active runs to finish."
			}
			children = append(children, core.View{
				Style: core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 8},
				Children: []core.Node{
					settingsNote(cx, sizes, msg, true),
					core.View{
						Style: core.Style{Direction: core.Row, Gap: 8},
						Children: []core.Node{
							ui.Button{
								Text:     "Cancel",
								Variant:  ui.ButtonSecondary,
								Disabled: actionBusy.Get,
								OnPress: func() {
									if props.OnCancelOp == nil {
										return
									}
									actionBusy.Set(true)
									props.OnCancelOp(func(err error) {
										actionBusy.Set(false)
										if err != nil {
											actionErr.Set(err.Error())
										}
									})
								},
							},
							ui.Button{
								Text:     "Force now",
								Variant:  ui.ButtonDanger,
								Disabled: actionBusy.Get,
								OnPress: func() {
									actionBusy.Set(true)
									done := func(err error) {
										actionBusy.Set(false)
										if err != nil {
											actionErr.Set(err.Error())
										}
									}
									switch {
									case isUpgrade && props.OnUpgrade != nil:
										ver := ""
										if sys.TargetVersion != nil {
											ver = *sys.TargetVersion
										}
										props.OnUpgrade(ver, true, done)
									case props.OnRestart != nil:
										props.OnRestart(true, done)
									default:
										actionBusy.Set(false)
									}
								},
							},
						},
					},
				},
			})
		}
		if sys != nil && sys.LastError != nil && *sys.LastError != "" {
			children = append(children, core.Text{
				Content:   "Last server operation failed: " + *sys.LastError,
				Style:     core.Style{FontSize: sizes.Caption},
				StyleFunc: ui.Colored(colors.Danger),
			})
		}
		if msg := actionErr.Get(); msg != "" {
			children = append(children, core.Text{
				Content:   msg,
				Style:     core.Style{FontSize: sizes.Caption},
				StyleFunc: ui.Colored(colors.Danger),
			})
		}
		children = append(children, insetCard(cx, sizes, rows...))
		if local {
			children = append(children, settingsNote(cx, sizes, "This workspace runs inside the app and updates with it.", false))
		} else if sys != nil && !sys.Capability.Supported {
			children = append(children, settingsNote(cx, sizes, capabilityReasonText(sys.Capability.Reason), false))
		}
		if !local && sys != nil && sys.Latest != nil {
			latest := sys.Latest
			headerNodes := []core.Node{
				core.Text{
					Content:   fmt.Sprintf("Latest on %s: %s", sys.UpdateChannel, latest.Tag),
					Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium},
					StyleFunc: ui.Colored(colors.Text),
				},
			}
			if latest.Prerelease {
				headerNodes = append(headerNodes, settingsBadge(cx, sizes, "Prerelease", "neutral"))
			}
			if sys.UpdateAvailable {
				headerNodes = append(headerNodes, settingsBadge(cx, sizes, "Update available", "up"))
			} else {
				headerNodes = append(headerNodes, settingsBadge(cx, sizes, "Current", "neutral"))
			}
			cardChildren := []core.Node{
				core.View{
					Style: core.Style{
						Direction:      core.Row,
						Wrap:           core.Wrap,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifySpaceBetween,
						Gap:            8,
						Padding:        core.Symmetric(12, 16),
					},
					Children: []core.Node{
						core.View{
							Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, Gap: 8},
							Children: headerNodes,
						},
						core.Show{
							When: func() bool { return latest.Notes != nil && *latest.Notes != "" },
							Then: func(_ *core.Scope) core.Node {
								label := "Release notes"
								if showNotes.Get() {
									label = "Hide notes"
								}
								return ui.Button{
									Text:    label,
									Variant: ui.ButtonGhost,
									OnPress: func() { showNotes.Set(!showNotes.GetUntracked()) },
								}
							},
						},
					},
				},
			}
			if showNotes.Get() && latest.Notes != nil && *latest.Notes != "" {
				cardChildren = append(cardChildren, hairlineDivider(cx), core.View{
					Style: core.Style{Padding: core.All(12)},
					Children: []core.Node{
						core.Text{
							Content:   *latest.Notes,
							Style:     core.Style{FontSize: sizes.Caption},
							StyleFunc: ui.Colored(colors.Text),
						},
					},
				})
			}
			children = append(children, insetCard(cx, sizes, cardChildren...))
		}
		return settingsSectionBlock(cx, sizes, "This server", "", core.View{
			Style:    core.Style{Gap: 12},
			Children: children,
		})
	})

	backupsSection := core.Dynamic(func(cx *core.Scope) core.Node {
		var sys *apitypes.SystemStatus
		if props.Status != nil {
			sys = props.Status()
		}
		reconnecting := sys != nil && sys.State == apitypes.SystemStatusStateRestarting
		rows := []core.Node{
			core.View{
				Style: core.Style{
					Direction:      core.Row,
					Wrap:           core.Wrap,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Gap:            8,
					Padding:        core.Symmetric(12, 16),
				},
				Children: []core.Node{
					core.Text{
						Content:   "Saved in backups/ inside the data directory.",
						Style:     core.Style{FontSize: sizes.Caption},
						StyleFunc: ui.Colored(colors.Muted),
					},
					ui.Button{
						TextFunc: func() string {
							if backupBusy.Get() {
								return "Backing up…"
							}
							return "Back up now"
						},
						Variant:  ui.ButtonSecondary,
						TestID:   "settings-about-backup",
						Disabled: func() bool { return reconnecting || backupBusy.Get() },
						OnPress: func() {
							if props.OnBackup == nil {
								return
							}
							backupBusy.Set(true)
							backupErr.Set("")
							props.OnBackup(func(err error) {
								backupBusy.Set(false)
								if err != nil {
									backupErr.Set(err.Error())
								}
							})
						},
					},
				},
			},
		}
		if sys != nil && len(sys.Backups) > 0 {
			limit := min(8, len(sys.Backups))
			for _, item := range sys.Backups[:limit] {
				rows = append(rows, hairlineDivider(cx), core.View{
					Style: core.Style{
						Direction:      core.Row,
						Wrap:           core.Wrap,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifySpaceBetween,
						Gap:            8,
						Padding:        core.Symmetric(8, 16),
					},
					Children: []core.Node{
						core.Text{
							Content:   item.Name,
							MaxLines:  1,
							Style:     core.Style{FontSize: sizes.Caption, TextOverflow: core.EllipsizeTail},
							StyleFunc: ui.Colored(colors.Text),
						},
						core.Text{
							Content:   formatBytes(item.SizeBytes) + " · " + formatTime(item.CreatedAt),
							Style:     core.Style{FontSize: sizes.Caption},
							StyleFunc: ui.Colored(colors.Muted),
						},
					},
				})
			}
		} else {
			rows = append(rows, hairlineDivider(cx), core.View{
				Style: core.Style{Padding: core.Symmetric(12, 16)},
				Children: []core.Node{
					core.Text{
						Content:   "No backups yet.",
						Style:     core.Style{FontSize: sizes.Caption},
						StyleFunc: ui.Colored(colors.Muted),
					},
				},
			})
		}
		children := make([]core.Node, 0, 2)
		if msg := backupErr.Get(); msg != "" {
			children = append(children, core.Text{
				Content:   "Could not create backup: " + msg,
				Style:     core.Style{FontSize: sizes.Caption},
				StyleFunc: ui.Colored(colors.Danger),
			})
		}
		children = append(children, insetCard(cx, sizes, rows...))
		return settingsSectionBlock(cx, sizes, "Database backups", "Upgrades back up control.sqlite before replacing the binary.", core.View{
			Style:    core.Style{Gap: 12},
			Children: children,
		})
	})

	logsSection := core.Dynamic(func(cx *core.Scope) core.Node {
		headerActions := make([]core.Node, 0, 2)
		if showLogs.Get() {
			headerActions = append(headerActions, ui.Button{
				TextFunc: func() string {
					if logsLoading.Get() {
						return "Refreshing…"
					}
					return "Refresh"
				},
				Variant:  ui.ButtonGhost,
				Disabled: logsLoading.Get,
				OnPress:  loadLogs,
			})
		}
		toggleText := "Show logs"
		if showLogs.Get() {
			toggleText = "Hide logs"
		}
		headerActions = append(headerActions, ui.Button{
			Text:    toggleText,
			Variant: ui.ButtonSecondary,
			TestID:  "settings-about-toggle-logs",
			OnPress: func() {
				next := !showLogs.GetUntracked()
				showLogs.Set(next)
				if next {
					loadLogs()
				}
			},
		})
		rows := []core.Node{
			core.View{
				Style: core.Style{
					Direction:      core.Row,
					Wrap:           core.Wrap,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Gap:            8,
					Padding:        core.Symmetric(12, 16),
				},
				Children: []core.Node{
					core.Text{
						Content:   "Up to the latest 200 entries from this process.",
						Style:     core.Style{FontSize: sizes.Caption},
						StyleFunc: ui.Colored(colors.Muted),
					},
					core.View{
						Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
						Children: headerActions,
					},
				},
			},
		}
		if showLogs.Get() {
			rows = append(rows, hairlineDivider(cx))
			if logsLoading.Get() && len(logsEntries.Get()) == 0 {
				rows = append(rows, core.View{
					Style:    core.Style{Padding: core.All(16), AlignItems: core.AlignCenter},
					Children: []core.Node{ui.Spinner{}},
				})
			} else if msg := logsErr.Get(); msg != "" {
				rows = append(rows, core.View{
					Style: core.Style{Padding: core.All(16), Gap: 8},
					Children: []core.Node{
						core.Text{
							Content:   "Could not load logs: " + msg,
							Style:     core.Style{FontSize: sizes.Caption},
							StyleFunc: ui.Colored(colors.Danger),
						},
						ui.Button{Text: locales.Retry(cx), Variant: ui.ButtonSecondary, OnPress: loadLogs},
					},
				})
			} else if entries := logsEntries.Get(); len(entries) == 0 {
				rows = append(rows, core.View{
					Style: core.Style{Padding: core.All(16)},
					Children: []core.Node{
						core.Text{
							Content:   "No log entries recorded yet.",
							Style:     core.Style{FontSize: sizes.Caption},
							StyleFunc: ui.Colored(colors.Muted),
						},
					},
				})
			} else {
				logLines := make([]core.Node, 0, len(entries))
				for _, entry := range entries {
					levelColor := colors.Muted
					switch entry.Level {
					case "ERROR":
						levelColor = colors.Danger
					case "WARN":
						levelColor = colors.Warn
					}
					msg := entry.Message
					if entry.Attrs != nil && *entry.Attrs != "" {
						msg += " " + *entry.Attrs
					}
					logLines = append(logLines, core.View{
						Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
						Children: []core.Node{
							core.Text{
								Content:   formatLogTime(entry.Time),
								Style:     core.Style{FontSize: sizes.Caption, FlexShrink: core.NoShrink},
								StyleFunc: ui.Colored(colors.Muted),
							},
							core.Text{
								Content:   entry.Level,
								Style:     core.Style{FontSize: sizes.Caption, FontWeight: ui.Semibold, FlexShrink: core.NoShrink},
								StyleFunc: ui.Colored(levelColor),
							},
							core.Text{
								Content:   msg,
								Style:     core.Style{FontSize: sizes.Caption, FlexShrink: core.Shrink(1)},
								StyleFunc: ui.Colored(colors.Text),
							},
						},
					})
				}
				rows = append(rows, ui.ScrollView{
					TestID: "settings-about-logs-list",
					Style:  core.Style{MaxHeight: core.Pt(320), Padding: core.All(12)},
					Children: []core.Node{
						core.View{
							Style:    core.Style{Gap: 4},
							Children: logLines,
						},
					},
				})
			}
		}
		return settingsSectionBlock(cx, sizes, "Recent logs", "Server logs are held in memory.", insetCard(cx, sizes, rows...))
	})

	filesSection := core.Dynamic(func(cx *core.Scope) core.Node {
		var health *apitypes.Health
		if props.Health != nil {
			health = props.Health()
		}
		if health == nil {
			return settingsSectionBlock(cx, sizes, "Files", "", core.Text{
				Content:   "The paths show when the server answers.",
				Style:     core.Style{FontSize: sizes.Caption},
				StyleFunc: ui.Colored(colors.Muted),
			})
		}
		fileRows := []struct{ label, value string }{
			{"Data directory", health.DataDir},
			{"Sessions and settings", "control.sqlite"},
			{"Transcripts and runs", "bots/default/state.sqlite"},
			{"Workspace", "bots/default/workspace"},
			{"Memory", "memory"},
		}
		nodes := make([]core.Node, 0, len(fileRows)*2)
		for i, r := range fileRows {
			if i > 0 {
				nodes = append(nodes, hairlineDivider(cx))
			}
			nodes = append(nodes, factRow(r.label, core.Text{
				Content:   r.value,
				Style:     core.Style{FontSize: sizes.Caption},
				StyleFunc: ui.Colored(colors.Muted),
			}))
		}
		return settingsSectionBlock(cx, sizes, "Files", "", core.View{
			Style: core.Style{Gap: 8},
			Children: []core.Node{
				insetCard(cx, sizes, nodes...),
				core.Text{
					Content:   "Set DEX_DATA_DIR to use a different directory.",
					Style:     core.Style{FontSize: sizes.Caption},
					StyleFunc: ui.Colored(colors.Muted),
				},
			},
		})
	})

	safetyBullets := []string{
		"• Without an access token, any program that can reach the port can use dex.",
		"• The bot runs read, write, edit and bash on this computer without a sandbox.",
		"• Allowed Telegram users reach the same bot, tools and memory.",
		"• Keys and tokens are write-only in the API and plain text in the data directory.",
	}
	bulletNodes := make([]core.Node, 0, len(safetyBullets))
	for _, b := range safetyBullets {
		bulletNodes = append(bulletNodes, core.Text{
			Content:   b,
			Style:     core.Style{FontSize: sizes.Detail},
			StyleFunc: ui.Colored(colors.Muted),
		})
	}
	safetySection := settingsSectionBlock(cx, sizes, "Safety", "", core.View{
		Style: core.Style{Gap: 12},
		Children: []core.Node{
			settingsNote(cx, sizes, "Host tools run without a sandbox. Keep dex on 127.0.0.1 unless you set an access token.", true),
			insetCard(cx, sizes, core.View{
				Style:    core.Style{Padding: core.All(16), Gap: 6},
				Children: bulletNodes,
			}),
		},
	})

	designSection := settingsSectionBlock(cx, sizes, "This design", "", core.Text{
		Content:   "Built with shadcn/ui components and design inspiration from Beautiful UI by slev12397 (MIT).",
		Style:     core.Style{FontSize: sizes.Caption},
		StyleFunc: ui.Colored(colors.Muted),
	})

	restartDialog := ui.Dialog{
		Open: confirmRestart.Get,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open && !actionBusy.GetUntracked() {
				confirmRestart.Set(false)
			}
		},
		Title:       "Restart dex server?",
		Description: "Dex will wait until active runs finish (or restart immediately if idle) and reconnect this page automatically.",
		Footer: []core.Node{
			ui.Button{
				Text:     locales.NavCancel(cx),
				Variant:  ui.ButtonSecondary,
				Disabled: actionBusy.Get,
				OnPress:  func() { confirmRestart.Set(false) },
			},
			ui.Button{
				Text:     "Restart",
				Variant:  ui.ButtonPrimary,
				Disabled: actionBusy.Get,
				TestID:   "settings-about-confirm-restart",
				OnPress: func() {
					if props.OnRestart == nil || actionBusy.GetUntracked() {
						confirmRestart.Set(false)
						return
					}
					actionBusy.Set(true)
					actionErr.Set("")
					props.OnRestart(false, func(err error) {
						actionBusy.Set(false)
						confirmRestart.Set(false)
						if err != nil {
							actionErr.Set(err.Error())
						}
					})
				},
			},
		},
	}

	upgradeDialog := ui.Dialog{
		Open: confirmUpgrade.Get,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open && !actionBusy.GetUntracked() {
				confirmUpgrade.Set(false)
			}
		},
		TitleFunc: func() string {
			if props.Status != nil {
				if sys := props.Status(); sys != nil && sys.Latest != nil {
					return "Upgrade dex to " + sys.Latest.Tag + "?"
				}
			}
			return "Upgrade dex?"
		},
		Description: "Dex will download and verify the release archive, back up control.sqlite automatically, wait until active runs settle, replace the executable, and restart in place.",
		Footer: []core.Node{
			ui.Button{
				Text:     locales.NavCancel(cx),
				Variant:  ui.ButtonSecondary,
				Disabled: actionBusy.Get,
				OnPress:  func() { confirmUpgrade.Set(false) },
			},
			ui.Button{
				TextFunc: func() string {
					if props.Status != nil {
						if sys := props.Status(); sys != nil && sys.Latest != nil {
							return "Upgrade to " + sys.Latest.Tag
						}
					}
					return "Upgrade"
				},
				Variant:  ui.ButtonPrimary,
				Disabled: actionBusy.Get,
				TestID:   "settings-about-confirm-upgrade",
				OnPress: func() {
					if props.OnUpgrade == nil || actionBusy.GetUntracked() {
						confirmUpgrade.Set(false)
						return
					}
					ver := ""
					if sys := props.Status(); sys != nil && sys.Latest != nil {
						ver = sys.Latest.Tag
					}
					actionBusy.Set(true)
					actionErr.Set("")
					props.OnUpgrade(ver, false, func(err error) {
						actionBusy.Set(false)
						confirmUpgrade.Set(false)
						if err != nil {
							actionErr.Set(err.Error())
						}
					})
				},
			},
		},
	}

	return core.Group{
		settingsPageLayout(
			cx,
			sizes,
			"settings-about-page",
			"/settings/about",
			locales.SettingsAbout(cx),
			isMobile,
			providerErrors,
			props.OnOpenPath,
			nil,
			appSection,
			serverSection,
			backupsSection,
			logsSection,
			filesSection,
			safetySection,
			designSection,
		),
		restartDialog,
		upgradeDialog,
	}
}
