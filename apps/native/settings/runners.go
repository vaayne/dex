package settings

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	tokens "github.com/vaayne/dex/apps/native/internal/theme"
	"github.com/vaayne/dex/apps/native/locales"
	"github.com/vaayne/dex/internal/apitypes"
)

var (
	runnerIDPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	pairingCodeRegexp = regexp.MustCompile(`^[A-Za-z0-9]{20,64}$`)
	installerTagRegex = regexp.MustCompile(`^v\d+\.\d+\.\d+(?:-[\w.-]+)?(?:\+[\w.-]+)?$`)
	sha256HexRegex    = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

// RunnerPairingCode holds the pairing code response returned by the server.
type RunnerPairingCode struct {
	Code            string
	TailcatAddress  string
	InstallerTag    string
	InstallerSHA256 string
}

// RunnersProps configures the native /settings/runners page.
type RunnersProps struct {
	Mobile          func() bool
	ProviderErrors  func() int
	OnOpenPath      func(path string)
	Runners         func() []apitypes.Runner
	Bots            func() []apitypes.Bot
	Settings        func() *apitypes.Settings
	ServerVersion   func() string
	Origin          func() string
	SSHConfig       func() *apitypes.SshConfigDiscovery
	Loading         func() bool
	LoadError       func() string
	OnRetry         func()
	OnCreateRunner  func(input apitypes.RunnerInput, done func(*apitypes.Runner, error))
	OnUpdateRunner  func(id string, input apitypes.RunnerInput, done func(*apitypes.Runner, error))
	OnDeleteRunner  func(id string, affectedBots []apitypes.Bot, targetRunnerID string, done func(error))
	OnTestRunner    func(id string, done func(*apitypes.RunnerTestResult, error))
	OnProbeRunner   func(input apitypes.RunnerProbeInput, done func(*apitypes.RunnerTestResult, error))
	OnIssueCode     func(id string, done func(*RunnerPairingCode, error))
	OnRevokeRunner  func(id string, done func(error))
	OnForgetHostKey func(id string, done func(error))
	OnLoadPreview   func(done func(*apitypes.PreviewSettings, error))
	OnSavePreview   func(domain string, done func(*apitypes.PreviewSettings, error))
}

func botRunnerID(b apitypes.Bot) string {
	if b.Workdir.RunnerId == "" {
		return "local"
	}
	return b.Workdir.RunnerId
}

func runnerUsersMap(bots []apitypes.Bot) map[string][]apitypes.Bot {
	out := make(map[string][]apitypes.Bot)
	for _, b := range bots {
		id := botRunnerID(b)
		out[id] = append(out[id], b)
	}
	return out
}

func formatSSHTarget(cfg apitypes.RunnerConfig) string {
	var b strings.Builder
	if cfg.User != nil && *cfg.User != "" {
		b.WriteString(*cfg.User)
		b.WriteByte('@')
	}
	if cfg.Host != nil {
		b.WriteString(*cfg.Host)
	}
	if cfg.Port != nil && *cfg.Port > 0 {
		fmt.Fprintf(&b, ":%d", *cfg.Port)
	}
	return b.String()
}

func runnerVersionMismatch(r apitypes.Runner, serverVersion string) bool {
	if r.Kind != apitypes.RunnerKindRunner || r.Runner == nil || !r.Runner.Online {
		return false
	}
	if serverVersion == "" || r.Runner.Version == nil || *r.Runner.Version == "" {
		return false
	}
	return *r.Runner.Version != serverVersion
}

func machineInstallCmd(origin, id string, issued *RunnerPairingCode, tailcat bool) string {
	if issued == nil || !pairingCodeRegexp.MatchString(issued.Code) {
		return ""
	}
	if tailcat {
		if issued.TailcatAddress == "" || issued.InstallerTag == "" || issued.InstallerTag == "v0.0.0-dev" {
			return ""
		}
		if !installerTagRegex.MatchString(issued.InstallerTag) || !sha256HexRegex.MatchString(issued.InstallerSHA256) {
			return ""
		}
		installURL := fmt.Sprintf("https://raw.githubusercontent.com/vaayne/dex/refs/tags/%s/internal/server/install-machine.sh", issued.InstallerTag)
		return fmt.Sprintf(
			`(set +x; d=$(mktemp -d) || exit 1; trap 'rm -rf "$d"' EXIT; curl -q -fsSL --proto "=https" -o "$d/install" '%s' </dev/null || { echo "Matching Dex installer unavailable" >&2; exit 1; }; if command -v sha256sum >/dev/null; then sum=$(sha256sum "$d/install"); else sum=$(shasum -a 256 "$d/install"); fi; [ "${sum%%%% *}" = '%s' ] || { echo "Dex installer checksum failed" >&2; exit 1; }; printf '%%s\n' '%s' '%s' | sh "$d/install" --tailcat '%s' '%s')`,
			installURL, issued.InstallerSHA256, issued.TailcatAddress, issued.Code, issued.InstallerTag, id,
		)
	}
	cleanOrigin := strings.TrimRight(strings.TrimSpace(origin), "/")
	if !strings.HasPrefix(cleanOrigin, "https://") && !strings.HasPrefix(cleanOrigin, "http://") {
		return ""
	}
	return fmt.Sprintf("curl -fsSL '%s/install-machine.sh' | sh -s -- '%s' '%s' '%s'", cleanOrigin, cleanOrigin, id, issued.Code)
}

func runnerKindLabel(k apitypes.RunnerKind) string {
	switch k {
	case apitypes.RunnerKindRunner:
		return "Machine"
	case apitypes.RunnerKindSsh:
		return "SSH"
	case apitypes.RunnerKindE2b:
		return "Sandbox"
	}
	return string(k)
}

// RunnersPage renders the native /settings/runners page covering Machines, SSH
// hosts, Sandbox runners, HTTPS previews, pairing codes, probes, and removal.
func RunnersPage(cx *core.Scope, props RunnersProps) core.Node {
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

	filter := core.NewSignal(cx, "all") // "all" | "online" | "attention"
	testingID := core.NewSignal(cx, "")
	probes := core.NewSignalFunc[map[string]*apitypes.RunnerTestResult](cx, map[string]*apitypes.RunnerTestResult{}, nil)

	// HTTPS previews state.
	previewsOpen := core.NewSignal(cx, false)
	previewsLoading := core.NewSignal(cx, false)
	previewsErr := core.NewSignal(cx, "")
	previewsDomain := core.NewSignal(cx, "")
	previewsSaved := core.NewSignal(cx, "")
	previewsLoaded := core.NewSignal(cx, false)
	previewsSaving := core.NewSignal(cx, false)

	// Add / Edit dialog state.
	dialogOpen := core.NewSignal(cx, false)
	editing := core.NewSignalFunc[*apitypes.Runner](cx, nil, nil)
	kind := core.NewSignal(cx, apitypes.RunnerKindRunner)
	name := core.NewSignal(cx, "")
	runnerID := core.NewSignal(cx, "")
	desc := core.NewSignal(cx, "")
	transport := core.NewSignal(cx, "https")
	// SSH fields
	sshHost := core.NewSignal(cx, "")
	sshUser := core.NewSignal(cx, "")
	sshPort := core.NewSignal(cx, "")
	sshIdentity := core.NewSignal(cx, "")
	sshWorkdir := core.NewSignal(cx, "")
	sshLoginShell := core.NewSignal(cx, true)
	// E2B fields
	e2bSecret := core.NewSignal(cx, "")
	e2bReplaceSecret := core.NewSignal(cx, true)
	e2bTemplate := core.NewSignal(cx, "")
	e2bAPIURL := core.NewSignal(cx, "")
	e2bWorkdir := core.NewSignal(cx, "")
	e2bAutoPause := core.NewSignal(cx, true)
	// Probe & pairing state
	draftProbe := core.NewSignalFunc[*apitypes.RunnerTestResult](cx, nil, nil)
	probing := core.NewSignal(cx, false)
	probeErr := core.NewSignal(cx, "")
	issuedCode := core.NewSignalFunc[*RunnerPairingCode](cx, nil, nil)
	issuingCode := core.NewSignal(cx, false)
	codeErr := core.NewSignal(cx, "")
	copiedMsg := core.NewSignal(cx, "")
	revokeOpen := core.NewSignal(cx, false)
	revoking := core.NewSignal(cx, false)
	savePending := core.NewSignal(cx, false)
	saveErr := core.NewSignal(cx, "")

	// Remove dialog state.
	removeTarget := core.NewSignalFunc[*apitypes.Runner](cx, nil, nil)
	reassignTo := core.NewSignal(cx, "")
	removePending := core.NewSignal(cx, false)
	removeErr := core.NewSignal(cx, "")

	getRunners := func() []apitypes.Runner {
		if props.Runners == nil {
			return nil
		}
		return props.Runners()
	}
	getBots := func() []apitypes.Bot {
		if props.Bots == nil {
			return nil
		}
		return props.Bots()
	}
	getSettings := func() *apitypes.Settings {
		if props.Settings == nil {
			return nil
		}
		return props.Settings()
	}
	getServerVersion := func() string {
		if props.ServerVersion == nil {
			return ""
		}
		return props.ServerVersion()
	}
	getOrigin := func() string {
		if props.Origin == nil {
			return ""
		}
		return props.Origin()
	}

	buildConfig := func(k apitypes.RunnerKind) *apitypes.RunnerConfig {
		switch k {
		case apitypes.RunnerKindRunner:
			t := transport.GetUntracked()
			return &apitypes.RunnerConfig{Transport: &t}
		case apitypes.RunnerKindSsh:
			cfg := &apitypes.RunnerConfig{
				Host:         strPtrIfNonEmpty(sshHost.GetUntracked()),
				User:         strPtrIfNonEmpty(sshUser.GetUntracked()),
				IdentityFile: strPtrIfNonEmpty(sshIdentity.GetUntracked()),
				WorkspaceDir: strPtrIfNonEmpty(sshWorkdir.GetUntracked()),
			}
			ls := sshLoginShell.GetUntracked()
			cfg.LoginShell = &ls
			if p, err := strconv.Atoi(strings.TrimSpace(sshPort.GetUntracked())); err == nil && p > 0 {
				cfg.Port = &p
			}
			return cfg
		case apitypes.RunnerKindE2b:
			ap := e2bAutoPause.GetUntracked()
			return &apitypes.RunnerConfig{
				Template:     strPtrIfNonEmpty(e2bTemplate.GetUntracked()),
				ApiUrl:       strPtrIfNonEmpty(e2bAPIURL.GetUntracked()),
				WorkspaceDir: strPtrIfNonEmpty(e2bWorkdir.GetUntracked()),
				AutoPause:    &ap,
			}
		}
		return nil
	}

	openAdd := func() {
		editing.Set(nil)
		kind.Set(apitypes.RunnerKindRunner)
		name.Set("")
		runnerID.Set("")
		desc.Set("")
		transport.Set("https")
		sshHost.Set("")
		sshUser.Set("")
		sshPort.Set("")
		sshIdentity.Set("")
		sshWorkdir.Set("")
		sshLoginShell.Set(true)
		e2bSecret.Set("")
		e2bReplaceSecret.Set(true)
		e2bTemplate.Set("")
		e2bAPIURL.Set("")
		e2bWorkdir.Set("")
		e2bAutoPause.Set(true)
		draftProbe.Set(nil)
		probeErr.Set("")
		issuedCode.Set(nil)
		codeErr.Set("")
		copiedMsg.Set("")
		saveErr.Set("")
		dialogOpen.Set(true)
	}

	openEdit := func(r apitypes.Runner) {
		saved := r
		editing.Set(&saved)
		kind.Set(r.Kind)
		name.Set(r.Name)
		runnerID.Set(r.Id)
		if r.Description != nil {
			desc.Set(*r.Description)
		} else {
			desc.Set("")
		}
		if r.Config.Transport != nil && *r.Config.Transport == "tailcat" {
			transport.Set("tailcat")
		} else {
			transport.Set("https")
		}
		sshHost.Set("")
		if r.Config.Host != nil {
			sshHost.Set(*r.Config.Host)
		}
		sshUser.Set("")
		if r.Config.User != nil {
			sshUser.Set(*r.Config.User)
		}
		sshPort.Set("")
		if r.Config.Port != nil && *r.Config.Port > 0 {
			sshPort.Set(strconv.Itoa(*r.Config.Port))
		}
		sshIdentity.Set("")
		if r.Config.IdentityFile != nil {
			sshIdentity.Set(*r.Config.IdentityFile)
		}
		sshWorkdir.Set("")
		if r.Config.WorkspaceDir != nil {
			sshWorkdir.Set(*r.Config.WorkspaceDir)
			e2bWorkdir.Set(*r.Config.WorkspaceDir)
		} else {
			e2bWorkdir.Set("")
		}
		sshLoginShell.Set(r.Config.LoginShell == nil || *r.Config.LoginShell)
		e2bSecret.Set("")
		e2bReplaceSecret.Set(!r.SecretSet)
		e2bTemplate.Set("")
		if r.Config.Template != nil {
			e2bTemplate.Set(*r.Config.Template)
		}
		e2bAPIURL.Set("")
		if r.Config.ApiUrl != nil {
			e2bAPIURL.Set(*r.Config.ApiUrl)
		}
		e2bAutoPause.Set(r.Config.AutoPause == nil || *r.Config.AutoPause)
		draftProbe.Set(nil)
		probeErr.Set("")
		issuedCode.Set(nil)
		codeErr.Set("")
		copiedMsg.Set("")
		saveErr.Set("")
		dialogOpen.Set(true)
	}

	runTest := func(id string) {
		if props.OnTestRunner == nil || testingID.GetUntracked() == id {
			return
		}
		testingID.Set(id)
		props.OnTestRunner(id, func(res *apitypes.RunnerTestResult, err error) {
			testingID.Set("")
			if err != nil {
				msg := err.Error()
				res = &apitypes.RunnerTestResult{Ok: false, Error: &msg}
			}
			next := make(map[string]*apitypes.RunnerTestResult, len(probes.GetUntracked())+1)
			maps.Copy(next, probes.GetUntracked())
			next[id] = res
			probes.Set(next)
		})
	}

	submitRunner := func() {
		if savePending.GetUntracked() {
			return
		}
		cur := editing.GetUntracked()
		k := kind.GetUntracked()
		trimmedName := strings.TrimSpace(name.GetUntracked())
		if trimmedName == "" {
			saveErr.Set("Enter a Runner name.")
			return
		}
		if cur == nil {
			if rid := strings.TrimSpace(runnerID.GetUntracked()); rid != "" && !runnerIDPattern.MatchString(rid) {
				saveErr.Set("ID must be 1–32 lowercase letters, digits, or hyphens.")
				return
			}
		}
		if k == apitypes.RunnerKindSsh && strings.TrimSpace(sshHost.GetUntracked()) == "" {
			saveErr.Set("Enter an SSH host.")
			return
		}
		d := desc.GetUntracked()
		input := apitypes.RunnerInput{
			Kind:        k,
			Name:        trimmedName,
			Config:      buildConfig(k),
			Description: &d,
		}
		if cur == nil {
			input.Id = strPtrIfNonEmpty(runnerID.GetUntracked())
		}
		if k == apitypes.RunnerKindE2b && e2bReplaceSecret.GetUntracked() {
			input.Secret = strPtrIfNonEmpty(e2bSecret.GetUntracked())
		}
		savePending.Set(true)
		saveErr.Set("")
		done := func(saved *apitypes.Runner, err error) {
			savePending.Set(false)
			if err != nil {
				saveErr.Set(err.Error())
				return
			}
			if k == apitypes.RunnerKindRunner && cur == nil && saved != nil {
				copied := *saved
				editing.Set(&copied)
				runnerID.Set(saved.Id)
				return
			}
			dialogOpen.Set(false)
		}
		if cur == nil {
			if props.OnCreateRunner == nil {
				done(nil, nil)
				return
			}
			props.OnCreateRunner(input, done)
			return
		}
		if props.OnUpdateRunner == nil {
			done(cur, nil)
			return
		}
		props.OnUpdateRunner(cur.Id, input, done)
	}

	probeCurrent := func() {
		if props.OnProbeRunner == nil || probing.GetUntracked() {
			return
		}
		k := kind.GetUntracked()
		cur := editing.GetUntracked()
		in := apitypes.RunnerProbeInput{
			Kind:   k,
			Config: buildConfig(k),
		}
		if cur != nil {
			id := cur.Id
			in.RunnerId = &id
		}
		if k == apitypes.RunnerKindE2b && e2bReplaceSecret.GetUntracked() {
			in.Secret = strPtrIfNonEmpty(e2bSecret.GetUntracked())
		}
		probing.Set(true)
		probeErr.Set("")
		draftProbe.Set(nil)
		props.OnProbeRunner(in, func(res *apitypes.RunnerTestResult, err error) {
			probing.Set(false)
			if err != nil {
				probeErr.Set(err.Error())
				return
			}
			draftProbe.Set(res)
		})
	}

	loadPreviews := func() {
		if props.OnLoadPreview == nil {
			return
		}
		previewsLoading.Set(true)
		previewsErr.Set("")
		props.OnLoadPreview(func(res *apitypes.PreviewSettings, err error) {
			previewsLoading.Set(false)
			if err != nil {
				previewsErr.Set(err.Error())
				return
			}
			previewsLoaded.Set(true)
			domain := ""
			if res != nil {
				domain = res.Domain
			}
			previewsSaved.Set(domain)
			previewsDomain.Set(domain)
		})
	}

	addButton := ui.Button{
		Text:    "Add Runner",
		Variant: ui.ButtonPrimary,
		TestID:  "settings-runners-add",
		OnPress: openAdd,
	}

	filterBar := core.Dynamic(func(_ *core.Scope) core.Node {
		btn := func(val, label, testID string) core.Node {
			active := filter.Get() == val
			variant := ui.ButtonSecondary
			if active {
				variant = ui.ButtonPrimary
			}
			return ui.Button{
				Text:    label,
				Variant: variant,
				TestID:  testID,
				OnPress: func() { filter.Set(val) },
			}
		}
		return core.View{
			Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6},
			Children: []core.Node{
				btn("all", "All", "settings-runners-filter-all"),
				btn("online", "Online", "settings-runners-filter-online"),
				btn("attention", "Needs attention", "settings-runners-filter-attention"),
			},
		}
	})

	listSection := core.Dynamic(func(cx *core.Scope) core.Node {
		runners := getRunners()
		if props.Loading != nil && props.Loading() && len(runners) == 0 {
			return core.View{
				Style:    core.Style{Padding: core.All(16), AlignItems: core.AlignCenter},
				Children: []core.Node{ui.Spinner{}},
			}
		}
		if props.LoadError != nil && props.LoadError() != "" && len(runners) == 0 {
			return insetCard(cx, sizes, core.View{
				Style: core.Style{Padding: core.All(16), Gap: 8},
				Children: []core.Node{
					core.Text{
						Content:   "Could not load Runners: " + props.LoadError(),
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
			})
		}

		users := runnerUsersMap(getBots())
		sv := getServerVersion()
		curFilter := filter.Get()
		allProbes := probes.Get()

		machineRows := make([]core.Node, 0)
		// Local machine always appears under All / Online.
		if curFilter != "attention" {
			localUsers := botNamesSummary(users["local"])
			sub := "This machine"
			if localUsers != "" {
				sub += " · " + localUsers
			}
			machineRows = append(machineRows, core.View{
				TestID: "settings-runner-row-local",
				Style: core.Style{
					Direction:      core.Row,
					Wrap:           core.Wrap,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Gap:            12,
					Padding:        core.Symmetric(12, 16),
				},
				Children: []core.Node{
					core.View{
						Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(160), Gap: 2}),
						Children: []core.Node{
							core.View{
								Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
								Children: []core.Node{
									core.Text{Content: "Local", Style: core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium}, StyleFunc: ui.Colored(colors.Text)},
									settingsBadge(cx, sizes, "Online", "up"),
								},
							},
							core.Text{Content: sub, Style: core.Style{FontSize: sizes.Caption}, StyleFunc: ui.Colored(colors.Muted)},
						},
					},
					ui.Button{
						Text:    "Desktop",
						Variant: ui.ButtonSecondary,
						TestID:  "settings-runner-desktop-local",
						OnPress: func() {
							if props.OnOpenPath != nil {
								props.OnOpenPath("/settings/runners?desktop=local")
							}
						},
					},
				},
			})
		}

		otherRows := make([]core.Node, 0)
		for _, item := range runners {
			r := item
			botSummary := botNamesSummary(users[r.Id])
			if r.Kind == apitypes.RunnerKindRunner {
				online := r.Runner != nil && r.Runner.Online
				mismatch := runnerVersionMismatch(r, sv)
				needsAttention := !online || mismatch
				if curFilter == "online" && !online {
					continue
				}
				if curFilter == "attention" && !needsAttention {
					continue
				}
				badgeText, badgeTone := "Offline", "neutral"
				if mismatch {
					badgeText, badgeTone = "Update available", "warn"
				} else if online {
					badgeText, badgeTone = "Online", "up"
				}
				metaParts := make([]string, 0, 4)
				if r.Runner != nil {
					if r.Runner.Os != nil && *r.Runner.Os != "" {
						metaParts = append(metaParts, *r.Runner.Os)
					}
					if r.Runner.Arch != nil && *r.Runner.Arch != "" {
						metaParts = append(metaParts, *r.Runner.Arch)
					}
					if r.Runner.Version != nil && *r.Runner.Version != "" {
						metaParts = append(metaParts, *r.Runner.Version)
					}
				}
				if botSummary != "" {
					metaParts = append(metaParts, botSummary)
				}
				if len(machineRows) > 0 {
					machineRows = append(machineRows, hairlineDivider(cx))
				}
				actions := make([]core.Node, 0, 3)
				if online && props.OnOpenPath != nil {
					actions = append(actions, ui.Button{
						Text:    "Desktop",
						Variant: ui.ButtonSecondary,
						TestID:  "settings-runner-desktop-" + r.Id,
						OnPress: func() { props.OnOpenPath("/settings/runners?desktop=" + r.Id) },
					})
				}
				actions = append(actions,
					ui.Button{
						Text:    "Edit",
						Variant: ui.ButtonGhost,
						TestID:  "settings-runner-edit-" + r.Id,
						OnPress: func() { openEdit(r) },
					},
				)
				machineRows = append(machineRows, core.View{
					TestID: "settings-runner-row-" + r.Id,
					Style: core.Style{
						Direction:      core.Row,
						Wrap:           core.Wrap,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifySpaceBetween,
						Gap:            12,
						Padding:        core.Symmetric(12, 16),
					},
					Children: []core.Node{
						core.View{
							Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(160), Gap: 2}),
							Children: []core.Node{
								core.View{
									Style: core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, Gap: 8},
									Children: []core.Node{
										core.Text{Content: r.Name, Style: core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium}, StyleFunc: ui.Colored(colors.Text)},
										settingsBadge(cx, sizes, badgeText, badgeTone),
									},
								},
								core.Text{Content: strings.Join(metaParts, " · "), Style: core.Style{FontSize: sizes.Caption}, StyleFunc: ui.Colored(colors.Muted)},
							},
						},
						core.View{Style: core.Style{Direction: core.Row, Gap: 6}, Children: actions},
					},
				})
				continue
			}

			if curFilter != "all" {
				continue
			}
			metaParts := []string{runnerKindLabel(r.Kind)}
			if r.Kind == apitypes.RunnerKindSsh {
				if target := formatSSHTarget(r.Config); target != "" {
					metaParts = append(metaParts, target)
				}
			}
			if pr := allProbes[r.Id]; pr != nil {
				if pr.Platform != nil && *pr.Platform != "" {
					metaParts = append(metaParts, *pr.Platform)
				}
				if pr.Arch != nil && *pr.Arch != "" {
					metaParts = append(metaParts, *pr.Arch)
				}
			}
			if botSummary != "" {
				metaParts = append(metaParts, botSummary)
			}
			titleNodes := []core.Node{
				core.Text{Content: r.Name, Style: core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium}, StyleFunc: ui.Colored(colors.Text)},
			}
			if pr := allProbes[r.Id]; pr != nil {
				if pr.Ok {
					titleNodes = append(titleNodes, settingsBadge(cx, sizes, "Connected", "up"))
				} else {
					titleNodes = append(titleNodes, settingsBadge(cx, sizes, "Failed", "danger"))
				}
			}
			if len(otherRows) > 0 {
				otherRows = append(otherRows, hairlineDivider(cx))
			}
			otherRows = append(otherRows, core.View{
				TestID: "settings-runner-row-" + r.Id,
				Style: core.Style{
					Direction:      core.Row,
					Wrap:           core.Wrap,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Gap:            12,
					Padding:        core.Symmetric(12, 16),
				},
				Children: []core.Node{
					core.View{
						Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(160), Gap: 2}),
						Children: []core.Node{
							core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, Gap: 8}, Children: titleNodes},
							core.Text{Content: strings.Join(metaParts, " · "), Style: core.Style{FontSize: sizes.Caption}, StyleFunc: ui.Colored(colors.Muted)},
						},
					},
					core.View{
						Style: core.Style{Direction: core.Row, Gap: 6},
						Children: []core.Node{
							ui.Button{
								TextFunc: func() string {
									if testingID.Get() == r.Id {
										return "Testing…"
									}
									return "Test"
								},
								Variant:  ui.ButtonSecondary,
								TestID:   "settings-runner-test-" + r.Id,
								Disabled: func() bool { return testingID.Get() == r.Id },
								OnPress:  func() { runTest(r.Id) },
							},
							ui.Button{
								Text:    "Edit",
								Variant: ui.ButtonGhost,
								TestID:  "settings-runner-edit-" + r.Id,
								OnPress: func() { openEdit(r) },
							},
						},
					},
				},
			})
		}

		sections := make([]core.Node, 0, 2)
		if len(machineRows) > 0 {
			sections = append(sections, settingsSectionBlock(cx, sizes, "Machines", "", insetCard(cx, sizes, machineRows...)))
		}
		if len(otherRows) > 0 {
			sections = append(sections, settingsSectionBlock(cx, sizes, "Other connections", "", insetCard(cx, sizes, otherRows...)))
		}
		if len(sections) == 0 {
			return core.Text{
				Content:   "No matching Runners.",
				Style:     core.Style{FontSize: sizes.Detail},
				StyleFunc: ui.Colored(colors.Muted),
			}
		}
		return core.View{Style: core.Style{Gap: 20}, Children: sections}
	})

	previewsSection := core.Dynamic(func(cx *core.Scope) core.Node {
		open := previewsOpen.Get()
		toggleText := "HTTPS previews"
		if open {
			toggleText = "Hide HTTPS previews"
		}
		rows := []core.Node{
			core.View{
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Gap:            8,
					Padding:        core.Symmetric(12, 16),
				},
				Children: []core.Node{
					core.Text{
						Content:   "Expose trusted local development servers over HTTPS.",
						Style:     core.Style{FontSize: sizes.Caption, FlexShrink: core.Shrink(1)},
						StyleFunc: ui.Colored(colors.Muted),
					},
					ui.Button{
						Text:    toggleText,
						Variant: ui.ButtonSecondary,
						TestID:  "settings-runners-previews-toggle",
						OnPress: func() {
							next := !previewsOpen.GetUntracked()
							previewsOpen.Set(next)
							if next && !previewsLoaded.GetUntracked() {
								loadPreviews()
							}
						},
					},
				},
			},
		}
		if open {
			rows = append(rows, hairlineDivider(cx))
			body := make([]core.Node, 0, 4)
			body = append(body, core.Text{
				Content:   "Set up wildcard DNS and TLS first. Save from the HTTPS console you use to sign in.",
				Style:     core.Style{FontSize: sizes.Caption},
				StyleFunc: ui.Colored(colors.Muted),
			})
			switch {
			case previewsLoading.Get() && !previewsLoaded.Get():
				body = append(body, ui.Spinner{})
			case previewsErr.Get() != "":
				body = append(body, core.Text{Content: previewsErr.Get(), Style: core.Style{FontSize: sizes.Caption}, StyleFunc: ui.Colored(colors.Danger)})
			case previewsLoaded.Get():
				body = append(body, core.View{
					Style: core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, Gap: 8},
					Children: []core.Node{
						ui.Input{
							Value:       previewsDomain.Get,
							OnChange:    previewsDomain.Set,
							Placeholder: "preview.example.com",
							Label:       "Preview domain",
							Disabled:    previewsSaving.Get,
							TestID:      "settings-runners-previews-input",
							Style:       core.Style{FlexGrow: 1, MinWidth: core.Pt(200)},
						},
						ui.Button{
							TextFunc: func() string {
								if previewsDomain.Get() == "" && previewsSaved.Get() != "" {
									return "Disable"
								}
								return "Save"
							},
							Variant:  ui.ButtonPrimary,
							TestID:   "settings-runners-previews-save",
							Disabled: func() bool { return previewsSaving.Get() || previewsDomain.Get() == previewsSaved.Get() },
							OnPress: func() {
								if props.OnSavePreview == nil {
									return
								}
								previewsSaving.Set(true)
								previewsErr.Set("")
								props.OnSavePreview(previewsDomain.GetUntracked(), func(res *apitypes.PreviewSettings, err error) {
									previewsSaving.Set(false)
									if err != nil {
										previewsErr.Set(err.Error())
										return
									}
									dom := ""
									if res != nil {
										dom = res.Domain
									}
									previewsSaved.Set(dom)
									previewsDomain.Set(dom)
								})
							},
						},
					},
				})
				statusText := "Disabled. Leave the domain empty to keep previews off."
				if previewsSaved.Get() != "" {
					statusText = "Enabled. Links expire after 30 minutes by default."
				}
				body = append(body, core.Text{Content: statusText, Style: core.Style{FontSize: sizes.Caption}, StyleFunc: ui.Colored(colors.Muted)})
			}
			rows = append(rows, core.View{Style: core.Style{Padding: core.All(16), Gap: 8}, Children: body})
		}
		return insetCard(cx, sizes, rows...)
	})

	runnerDialog := ui.Dialog{
		Open: dialogOpen.Get,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open && !savePending.GetUntracked() {
				dialogOpen.Set(false)
			}
		},
		TitleFunc: func() string {
			if cur := editing.Get(); cur != nil {
				return "Edit " + cur.Name
			}
			return "Add Runner"
		},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				cur := editing.Get()
				k := kind.Get()
				nodes := make([]core.Node, 0, 12)
				fieldBlock := func(label string, control core.Node) core.Node {
					return core.View{
						Style: core.Style{Gap: 4},
						Children: []core.Node{
							core.Text{Content: label, Style: core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium}, StyleFunc: ui.Colored(colors.Text)},
							control,
						},
					}
				}
				if cur == nil {
					kindBtn := func(val apitypes.RunnerKind, label, testID string) core.Node {
						variant := ui.ButtonSecondary
						if k == val {
							variant = ui.ButtonPrimary
						}
						return ui.Button{
							Text:     label,
							Variant:  variant,
							TestID:   testID,
							Disabled: savePending.Get,
							OnPress: func() {
								kind.Set(val)
								saveErr.Set("")
								draftProbe.Set(nil)
								probeErr.Set("")
							},
						}
					}
					nodes = append(nodes, core.View{
						Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6},
						Children: []core.Node{
							kindBtn(apitypes.RunnerKindRunner, "Machine", "settings-runner-kind-runner"),
							kindBtn(apitypes.RunnerKindSsh, "SSH Host", "settings-runner-kind-ssh"),
							kindBtn(apitypes.RunnerKindE2b, "Sandbox", "settings-runner-kind-e2b"),
						},
					})
				}

				nodes = append(nodes, fieldBlock("Name", ui.Input{
					Value:       name.Get,
					OnChange:    name.Set,
					Placeholder: "My Machine",
					Label:       "Runner name",
					TestID:      "settings-runner-name-input",
					Disabled:    savePending.Get,
				}))
				if cur == nil {
					nodes = append(nodes, fieldBlock("ID (optional)", ui.Input{
						Value:       runnerID.Get,
						OnChange:    runnerID.Set,
						Placeholder: "Auto-generated from name",
						Label:       "Runner ID",
						TestID:      "settings-runner-id-input",
						Disabled:    savePending.Get,
					}))
				}

				switch k {
				case apitypes.RunnerKindRunner:
					tBtn := func(val, label string) core.Node {
						variant := ui.ButtonSecondary
						if transport.Get() == val {
							variant = ui.ButtonPrimary
						}
						return ui.Button{Text: label, Variant: variant, Disabled: savePending.Get, OnPress: func() { transport.Set(val) }}
					}
					nodes = append(nodes, fieldBlock("Transport", core.View{
						Style:    core.Style{Direction: core.Row, Gap: 6},
						Children: []core.Node{tBtn("https", "HTTPS"), tBtn("tailcat", "Tailcat")},
					}))
					nodes = append(nodes, fieldBlock("Description (optional)", ui.Input{
						Value:    desc.Get,
						OnChange: desc.Set,
						Label:    "Description",
						TestID:   "settings-runner-desc-input",
						Disabled: savePending.Get,
					}))
					if cur != nil {
						nodes = append(nodes, hairlineDivider(cx))
						pairNodes := []core.Node{
							core.Text{Content: "Pair machine", Style: core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium}, StyleFunc: ui.Colored(colors.Text)},
							core.View{
								Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8},
								Children: []core.Node{
									ui.Button{
										TextFunc: func() string {
											if issuingCode.Get() {
												return "Generating…"
											}
											return "Generate pairing code"
										},
										Variant:  ui.ButtonSecondary,
										TestID:   "settings-runner-issue-code",
										Disabled: issuingCode.Get,
										OnPress: func() {
											if props.OnIssueCode == nil {
												return
											}
											issuingCode.Set(true)
											codeErr.Set("")
											copiedMsg.Set("")
											props.OnIssueCode(cur.Id, func(res *RunnerPairingCode, err error) {
												issuingCode.Set(false)
												if err != nil {
													codeErr.Set(err.Error())
													return
												}
												issuedCode.Set(res)
											})
										},
									},
									ui.Button{
										Text:     "Revoke pairing",
										Variant:  ui.ButtonGhost,
										TestID:   "settings-runner-revoke",
										Disabled: revoking.Get,
										OnPress:  func() { revokeOpen.Set(true) },
									},
								},
							},
						}
						if msg := codeErr.Get(); msg != "" {
							pairNodes = append(pairNodes, core.Text{Content: msg, Style: core.Style{FontSize: sizes.Caption}, StyleFunc: ui.Colored(colors.Danger)})
						}
						if issued := issuedCode.Get(); issued != nil {
							cmd := machineInstallCmd(getOrigin(), cur.Id, issued, transport.Get() == "tailcat")
							display := cmd
							if display == "" {
								display = "Pairing code: " + issued.Code
							}
							pairNodes = append(pairNodes,
								ui.Input{Value: func() string { return display }, Disabled: func() bool { return true }, TestID: "settings-runner-pairing-cmd", Label: "Install command"},
								core.View{
									Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
									Children: []core.Node{
										ui.Button{
											Text:    "Copy command",
											Variant: ui.ButtonSecondary,
											OnPress: func() {
												cx.SetClipboard(display)
												copiedMsg.Set("Copied.")
											},
										},
										core.Show{
											When: func() bool { return copiedMsg.Get() != "" },
											Then: func(_ *core.Scope) core.Node {
												return core.Text{ContentFunc: copiedMsg.Get, Style: core.Style{FontSize: sizes.Caption}, StyleFunc: ui.Colored(colors.Muted)}
											},
										},
									},
								},
							)
						}
						nodes = append(nodes, core.View{Style: core.Style{Gap: 8}, Children: pairNodes})
					}

				case apitypes.RunnerKindSsh:
					if cur == nil && props.SSHConfig != nil {
						if cfg := props.SSHConfig(); cfg != nil && len(cfg.Hosts) > 0 {
							existing := getRunners()
							opts := make([]ui.Option[string], 0, len(cfg.Hosts))
							for _, h := range cfg.Hosts {
								if !slices.ContainsFunc(existing, func(r apitypes.Runner) bool {
									return r.Kind == apitypes.RunnerKindSsh && r.Config.Host != nil && *r.Config.Host == h.Alias
								}) {
									opts = append(opts, ui.Option[string]{Value: h.Alias, Label: h.Alias})
								}
							}
							if len(opts) > 0 {
								nodes = append(nodes, fieldBlock("Import from ~/.ssh/config", ui.Select[string]{
									Options:     opts,
									Placeholder: "Choose an SSH host…",
									Label:       "Import SSH host",
									Value:       func() string { return "" },
									OnChange: func(alias string) {
										for _, h := range cfg.Hosts {
											if h.Alias == alias {
												if name.GetUntracked() == "" {
													name.Set(h.Alias)
												}
												sshHost.Set(h.Alias)
												if h.User != nil {
													sshUser.Set(*h.User)
												}
												if h.Port != nil && *h.Port > 0 {
													sshPort.Set(strconv.Itoa(*h.Port))
												}
												if h.IdentityFile != nil {
													sshIdentity.Set(*h.IdentityFile)
												}
												break
											}
										}
									},
								}))
							}
						}
					}
					nodes = append(nodes,
						fieldBlock("Host", ui.Input{Value: sshHost.Get, OnChange: sshHost.Set, Placeholder: "dev.example.com", Label: "SSH host", TestID: "settings-runner-ssh-host", Disabled: savePending.Get}),
						fieldBlock("User (optional)", ui.Input{Value: sshUser.Get, OnChange: sshUser.Set, Placeholder: "ubuntu", Label: "SSH user", Disabled: savePending.Get}),
						fieldBlock("Port (optional)", ui.Input{Value: sshPort.Get, OnChange: sshPort.Set, Placeholder: "22", Label: "SSH port", Disabled: savePending.Get}),
						fieldBlock("Identity file (optional)", ui.Input{Value: sshIdentity.Get, OnChange: sshIdentity.Set, Placeholder: "~/.ssh/id_ed25519", Label: "Identity file", Disabled: savePending.Get}),
						fieldBlock("Workspace dir (optional)", ui.Input{Value: sshWorkdir.Get, OnChange: sshWorkdir.Set, Label: "Workspace directory", Disabled: savePending.Get}),
						core.View{
							Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 8},
							Children: []core.Node{
								core.Text{Content: "Login shell ($SHELL -l)", Style: core.Style{FontSize: sizes.Detail}, StyleFunc: ui.Colored(colors.Text)},
								ui.Switch{Checked: sshLoginShell.Get, OnChange: sshLoginShell.Set, Label: "Login shell", Disabled: savePending.Get},
							},
						},
					)

				case apitypes.RunnerKindE2b:
					if cur != nil && cur.SecretSet && !e2bReplaceSecret.Get() {
						nodes = append(nodes, core.View{
							Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 8},
							Children: []core.Node{
								core.Text{Content: "API key saved.", Style: core.Style{FontSize: sizes.Caption}, StyleFunc: ui.Colored(colors.Muted)},
								ui.Button{Text: "Replace key", Variant: ui.ButtonSecondary, OnPress: func() { e2bReplaceSecret.Set(true) }},
							},
						})
					} else {
						nodes = append(nodes, fieldBlock("API key", ui.Input{Value: e2bSecret.Get, OnChange: e2bSecret.Set, Masked: true, Label: "E2B API key", Disabled: savePending.Get}))
					}
					nodes = append(nodes,
						fieldBlock("Template (optional)", ui.Input{Value: e2bTemplate.Get, OnChange: e2bTemplate.Set, Placeholder: "base", Label: "Template", Disabled: savePending.Get}),
						fieldBlock("API URL (optional)", ui.Input{Value: e2bAPIURL.Get, OnChange: e2bAPIURL.Set, Placeholder: "https://api.e2b.dev", Label: "API URL", Disabled: savePending.Get}),
						fieldBlock("Workspace dir (optional)", ui.Input{Value: e2bWorkdir.Get, OnChange: e2bWorkdir.Set, Label: "Workspace directory", Disabled: savePending.Get}),
						core.View{
							Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 8},
							Children: []core.Node{
								core.Text{Content: "Auto-pause when idle", Style: core.Style{FontSize: sizes.Detail}, StyleFunc: ui.Colored(colors.Text)},
								ui.Switch{Checked: e2bAutoPause.Get, OnChange: e2bAutoPause.Set, Label: "Auto-pause", Disabled: savePending.Get},
							},
						},
					)
				}

				if (k == apitypes.RunnerKindSsh || k == apitypes.RunnerKindE2b) && props.OnProbeRunner != nil {
					nodes = append(nodes, hairlineDivider(cx), core.View{
						Style: core.Style{Direction: core.Row, Wrap: core.Wrap, AlignItems: core.AlignCenter, Gap: 8},
						Children: []core.Node{
							ui.Button{
								TextFunc: func() string {
									if probing.Get() {
										return "Testing…"
									}
									return "Test connection"
								},
								Variant:  ui.ButtonSecondary,
								TestID:   "settings-runner-probe",
								Disabled: probing.Get,
								OnPress:  probeCurrent,
							},
						},
					})
					if msg := probeErr.Get(); msg != "" {
						nodes = append(nodes, core.Text{Content: msg, Style: core.Style{FontSize: sizes.Caption}, StyleFunc: ui.Colored(colors.Danger)})
					}
					if res := draftProbe.Get(); res != nil {
						if res.Ok {
							msg := "Connection succeeded."
							if res.Platform != nil && *res.Platform != "" {
								msg = "Connected (" + *res.Platform + ")."
							}
							nodes = append(nodes, settingsNote(cx, sizes, msg, false))
						} else {
							errText := "Connection failed."
							if res.Error != nil && *res.Error != "" {
								errText = *res.Error
							}
							nodes = append(nodes, core.Text{Content: errText, Style: core.Style{FontSize: sizes.Caption}, StyleFunc: ui.Colored(colors.Danger)})
							if res.HostKeyChanged != nil && *res.HostKeyChanged && cur != nil && props.OnForgetHostKey != nil {
								nodes = append(nodes, ui.Button{
									Text:    "Forget host key",
									Variant: ui.ButtonSecondary,
									OnPress: func() {
										props.OnForgetHostKey(cur.Id, func(err error) {
											if err != nil {
												probeErr.Set(err.Error())
											} else {
												draftProbe.Set(nil)
											}
										})
									},
								})
							}
						}
					}
				}

				if msg := saveErr.Get(); msg != "" {
					nodes = append(nodes, core.Text{Content: msg, Style: core.Style{FontSize: sizes.Caption}, StyleFunc: ui.Colored(colors.Danger)})
				}
				return core.View{Style: core.Style{Gap: 12}, Children: nodes}
			}),
		},
		Footer: []core.Node{
			core.Show{
				When: func() bool { return editing.Get() != nil },
				Then: func(_ *core.Scope) core.Node {
					return ui.Button{
						Text:     "Remove Runner",
						Variant:  ui.ButtonDanger,
						TestID:   "settings-runner-remove",
						Disabled: savePending.Get,
						OnPress: func() {
							if cur := editing.GetUntracked(); cur != nil {
								t := *cur
								reassignTo.Set("")
								removeErr.Set("")
								removeTarget.Set(&t)
							}
						},
					}
				},
			},
			ui.Button{
				Text:     locales.NavCancel(cx),
				Variant:  ui.ButtonSecondary,
				Disabled: savePending.Get,
				OnPress:  func() { dialogOpen.Set(false) },
			},
			ui.Button{
				TextFunc: func() string {
					if savePending.Get() {
						return "Saving…"
					}
					if editing.Get() == nil {
						return "Add Runner"
					}
					return "Save changes"
				},
				Variant:  ui.ButtonPrimary,
				TestID:   "settings-runner-save",
				Disabled: savePending.Get,
				OnPress:  submitRunner,
			},
		},
	}

	revokeDialog := ui.Dialog{
		Open: revokeOpen.Get,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open && !revoking.GetUntracked() {
				revokeOpen.Set(false)
			}
		},
		Title:       "Revoke pairing?",
		Description: "This disconnects the machine until you pair it again with a new code.",
		Footer: []core.Node{
			ui.Button{Text: locales.NavCancel(cx), Variant: ui.ButtonSecondary, Disabled: revoking.Get, OnPress: func() { revokeOpen.Set(false) }},
			ui.Button{
				Text:     "Revoke pairing",
				Variant:  ui.ButtonDanger,
				Disabled: revoking.Get,
				OnPress: func() {
					cur := editing.GetUntracked()
					if cur == nil || props.OnRevokeRunner == nil {
						revokeOpen.Set(false)
						return
					}
					revoking.Set(true)
					props.OnRevokeRunner(cur.Id, func(err error) {
						revoking.Set(false)
						revokeOpen.Set(false)
						if err != nil {
							codeErr.Set(err.Error())
						} else {
							issuedCode.Set(nil)
						}
					})
				},
			},
		},
	}

	removeDialog := ui.Dialog{
		Open: func() bool { return removeTarget.Get() != nil },
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open && !removePending.GetUntracked() {
				removeTarget.Set(nil)
			}
		},
		TitleFunc: func() string {
			if cur := removeTarget.Get(); cur != nil {
				return "Remove " + cur.Name + "?"
			}
			return "Remove Runner?"
		},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				cur := removeTarget.Get()
				if cur == nil {
					return nil
				}
				var hasProviders bool
				if cur.Kind == apitypes.RunnerKindRunner {
					if s := getSettings(); s != nil {
						hasProviders = slices.ContainsFunc(s.Providers, func(p apitypes.Provider) bool {
							return p.Api == "oar" && p.RunnerId != nil && *p.RunnerId == cur.Id
						})
					}
				}
				if hasProviders {
					return settingsNote(cx, sizes, "Remove the CLI providers that use this Machine first.", true)
				}
				users := runnerUsersMap(getBots())[cur.Id]
				nodes := []core.Node{
					core.Text{Content: "Dex deletes this Runner configuration.", Style: core.Style{FontSize: sizes.Detail}, StyleFunc: ui.Colored(colors.Muted)},
				}
				if len(users) > 0 {
					opts := []ui.Option[string]{{Value: "", Label: "Local"}}
					for _, r := range getRunners() {
						if r.Id != cur.Id {
							opts = append(opts, ui.Option[string]{Value: r.Id, Label: r.Name})
						}
					}
					nodes = append(nodes,
						settingsNote(cx, sizes, botNamesSummary(users)+" uses this Runner now.", true),
						ui.Select[string]{
							Options:  opts,
							Value:    reassignTo.Get,
							OnChange: reassignTo.Set,
							Label:    "Move bots to",
							TestID:   "settings-runner-reassign-select",
							Disabled: removePending.Get,
						},
					)
				}
				if msg := removeErr.Get(); msg != "" {
					nodes = append(nodes, core.Text{Content: msg, Style: core.Style{FontSize: sizes.Caption}, StyleFunc: ui.Colored(colors.Danger)})
				}
				return core.View{Style: core.Style{Gap: 12}, Children: nodes}
			}),
		},
		Footer: []core.Node{
			ui.Button{Text: locales.NavCancel(cx), Variant: ui.ButtonSecondary, Disabled: removePending.Get, OnPress: func() { removeTarget.Set(nil) }},
			ui.Button{
				TextFunc: func() string {
					if removePending.Get() {
						return "Removing…"
					}
					return "Remove Runner"
				},
				Variant: ui.ButtonDanger,
				TestID:  "settings-runner-confirm-remove",
				Disabled: func() bool {
					if removePending.Get() {
						return true
					}
					cur := removeTarget.Get()
					if cur != nil && cur.Kind == apitypes.RunnerKindRunner {
						if s := getSettings(); s != nil {
							return slices.ContainsFunc(s.Providers, func(p apitypes.Provider) bool {
								return p.Api == "oar" && p.RunnerId != nil && *p.RunnerId == cur.Id
							})
						}
					}
					return false
				},
				OnPress: func() {
					cur := removeTarget.GetUntracked()
					if cur == nil || removePending.GetUntracked() {
						return
					}
					if props.OnDeleteRunner == nil {
						removeTarget.Set(nil)
						dialogOpen.Set(false)
						return
					}
					users := runnerUsersMap(getBots())[cur.Id]
					removePending.Set(true)
					removeErr.Set("")
					props.OnDeleteRunner(cur.Id, users, reassignTo.GetUntracked(), func(err error) {
						removePending.Set(false)
						if err != nil {
							removeErr.Set(err.Error())
							return
						}
						removeTarget.Set(nil)
						dialogOpen.Set(false)
					})
				},
			},
		},
	}

	mobileAddButton := core.Show{
		When: isMobile,
		Then: func(_ *core.Scope) core.Node {
			return core.View{
				Style:    core.Style{Direction: core.Row, JustifyContent: core.JustifyEnd},
				Children: []core.Node{addButton},
			}
		},
	}

	return core.Group{
		settingsPageLayout(
			cx,
			sizes,
			"settings-runners-page",
			"/settings/runners",
			locales.SettingsRunners(cx),
			isMobile,
			providerErrors,
			props.OnOpenPath,
			addButton,
			mobileAddButton,
			filterBar,
			listSection,
			previewsSection,
		),
		runnerDialog,
		revokeDialog,
		removeDialog,
	}
}
