package settings

import (
	"fmt"
	"maps"
	"net/url"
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

const defaultGroupThreshold = 95

var providerIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
var nonSlugPattern = regexp.MustCompile(`[^a-z0-9]+`)

type httpPreset struct {
	name string
	api  string
	url  string
}

var httpProviderPresets = []httpPreset{
	{name: "Ollama", api: "openai-completions", url: "http://127.0.0.1:11434/v1"},
	{name: "LM Studio", api: "openai-completions", url: "http://127.0.0.1:1234/v1"},
	{name: "OpenAI", api: "openai-responses", url: "https://api.openai.com/v1"},
	{name: "Anthropic", api: "anthropic-messages", url: "https://api.anthropic.com"},
}

// ProvidersProps configures the native /settings/providers page.
type ProvidersProps struct {
	Mobile                  func() bool
	ProviderErrors          func() int
	OnOpenPath              func(path string)
	Settings                func() *apitypes.Settings
	Bots                    func() []apitypes.Bot
	Runners                 func() []apitypes.Runner
	QuotaText               func(providerID string) (string, bool)
	Loading                 func() bool
	LoadError               func() string
	OnRetry                 func()
	OnRefreshRunners        func()
	OnSaveProvider          func(providerID string, input apitypes.ProviderInput, done func(*apitypes.Provider, error))
	OnDeleteProvider        func(providerID string, affectedBots []apitypes.Bot, replacement *apitypes.Model, done func(error))
	OnListProviderModels    func(input apitypes.ProviderModelsInput, done func([]apitypes.ProviderModel, error))
	OnListReplacementModels func(excludeProviderID string, done func([]apitypes.Model, error))
	OnSaveProviderGroups    func(groups []apitypes.ProviderGroup, done func(error))
}

func slugProviderID(name string) string {
	s := strings.Trim(nonSlugPattern.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-")
	}
	return s
}

func validateProviderURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "Enter a full URL, for example http://127.0.0.1:1234/v1."
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "Use an http or https URL."
	}
	if u.User != nil {
		return "Remove the user name from the URL. Put the credential in the key."
	}
	return ""
}

func providerUsersMap(bots []apitypes.Bot) map[string][]apitypes.Bot {
	users := make(map[string][]apitypes.Bot)
	for _, bot := range bots {
		seen := make(map[string]bool, 2)
		if bot.ModelId != "" && bot.Provider != "" {
			seen[bot.Provider] = true
		}
		if bot.FallbackModelId != "" && bot.FallbackProvider != "" {
			seen[bot.FallbackProvider] = true
		}
		for pid := range seen {
			users[pid] = append(users[pid], bot)
		}
	}
	return users
}

func botNamesSummary(bots []apitypes.Bot) string {
	if len(bots) == 0 {
		return ""
	}
	names := make([]string, 0, len(bots))
	for _, b := range bots {
		if b.Name != "" {
			names = append(names, b.Name)
		} else if b.Id != nil {
			names = append(names, *b.Id)
		}
	}
	return strings.Join(names, ", ")
}

func runnerDisplayName(runners []apitypes.Runner, id string) string {
	if id == "" || id == "local" {
		return "Local"
	}
	for _, r := range runners {
		if r.Id == id && r.Name != "" {
			return r.Name
		}
	}
	return id
}

func cloneProviderGroups(in []apitypes.ProviderGroup) []apitypes.ProviderGroup {
	out := make([]apitypes.ProviderGroup, len(in))
	for i, g := range in {
		var th *int
		if g.Threshold != nil {
			v := *g.Threshold
			th = &v
		}
		out[i] = apitypes.ProviderGroup{
			Runtime:   g.Runtime,
			Members:   slices.Clone(g.Members),
			Threshold: th,
		}
	}
	return out
}

func providerGroupsEqual(a, b []apitypes.ProviderGroup) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Runtime != b[i].Runtime || !slices.Equal(a[i].Members, b[i].Members) {
			return false
		}
		at, bt := defaultGroupThreshold, defaultGroupThreshold
		if a[i].Threshold != nil {
			at = *a[i].Threshold
		}
		if b[i].Threshold != nil {
			bt = *b[i].Threshold
		}
		if at != bt {
			return false
		}
	}
	return true
}

func strPtrIfNonEmpty(s string) *string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// ProvidersPage renders the native /settings/providers page covering provider
// connections, provider groups, add/edit dialogs, model discovery, and removal.
func ProvidersPage(cx *core.Scope, props ProvidersProps) core.Node {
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

	retryingID := core.NewSignal(cx, "")
	retryErr := core.NewSignal(cx, "")

	// Add / Edit dialog state.
	dialogOpen := core.NewSignal(cx, false)
	editing := core.NewSignalFunc[*apitypes.Provider](cx, nil, nil)
	kind := core.NewSignal(cx, "custom") // "builtin" | "custom" | "oar"
	builtinID := core.NewSignal(cx, "")
	name := core.NewSignal(cx, "")
	id := core.NewSignal(cx, "")
	idEdited := core.NewSignal(cx, false)
	api := core.NewSignal(cx, "openai-completions")
	baseURL := core.NewSignal(cx, "")
	runtimeArgs := core.NewSignal(cx, "")
	command := core.NewSignal(cx, "")
	runnerID := core.NewSignal(cx, "")
	apiKey := core.NewSignal(cx, "")
	replaceKey := core.NewSignal(cx, true)
	allModels := core.NewSignal(cx, true)
	selectedModels := core.NewSignalFunc[[]string](cx, nil, nil)
	fetchedModels := core.NewSignalFunc[[]apitypes.ProviderModel](cx, nil, nil)
	fetchingModels := core.NewSignal(cx, false)
	fetchErr := core.NewSignal(cx, "")
	savePending := core.NewSignal(cx, false)
	saveErr := core.NewSignal(cx, "")
	tried := core.NewSignal(cx, false)

	// Remove dialog state.
	removeTarget := core.NewSignalFunc[*apitypes.Provider](cx, nil, nil)
	replacementOptions := core.NewSignalFunc[[]apitypes.Model](cx, nil, nil)
	replacementLoading := core.NewSignal(cx, false)
	replacementErr := core.NewSignal(cx, "")
	replacementKey := core.NewSignal(cx, "")
	removePending := core.NewSignal(cx, false)
	removeErr := core.NewSignal(cx, "")

	// Provider groups draft state.
	groupDrafts := core.NewSignalFunc[[]apitypes.ProviderGroup](cx, nil, nil)
	groupsDirty := core.NewSignal(cx, false)
	groupsSaving := core.NewSignal(cx, false)
	groupsErr := core.NewSignal(cx, "")

	getSettings := func() *apitypes.Settings {
		if props.Settings == nil {
			return nil
		}
		return props.Settings()
	}
	getBots := func() []apitypes.Bot {
		if props.Bots == nil {
			return nil
		}
		return props.Bots()
	}
	getRunners := func() []apitypes.Runner {
		if props.Runners == nil {
			return nil
		}
		return props.Runners()
	}

	httpAPIs := func(s *apitypes.Settings) []string {
		if s == nil {
			return []string{"openai-completions", "openai-responses", "anthropic-messages"}
		}
		var out []string
		for k := range s.Apis {
			if k != "oar" {
				out = append(out, k)
			}
		}
		slices.Sort(out)
		if len(out) == 0 {
			return []string{"openai-completions", "openai-responses", "anthropic-messages"}
		}
		return out
	}

	openAdd := func() {
		s := getSettings()
		apis := httpAPIs(s)
		defaultAPI := apis[0]
		if slices.Contains(apis, "openai-completions") {
			defaultAPI = "openai-completions"
		}
		editing.Set(nil)
		kind.Set("custom")
		builtinID.Set("")
		if s != nil {
			connected := make(map[string]bool, len(s.Providers))
			for _, p := range s.Providers {
				connected[p.Id] = true
			}
			for _, b := range s.Builtins {
				if !connected[b.Id] {
					builtinID.Set(b.Id)
					break
				}
			}
		}
		name.Set("")
		id.Set("")
		idEdited.Set(false)
		api.Set(defaultAPI)
		baseURL.Set("")
		runtimeArgs.Set("")
		command.Set("")
		runnerID.Set("")
		apiKey.Set("")
		replaceKey.Set(true)
		allModels.Set(true)
		selectedModels.Set(nil)
		fetchedModels.Set(nil)
		fetchErr.Set("")
		saveErr.Set("")
		tried.Set(false)
		if props.OnRefreshRunners != nil {
			props.OnRefreshRunners()
		}
		dialogOpen.Set(true)
	}

	openEdit := func(p apitypes.Provider) {
		saved := p
		editing.Set(&saved)
		switch p.Api {
		case "oar":
			kind.Set("oar")
			if props.OnRefreshRunners != nil {
				props.OnRefreshRunners()
			}
		case "":
			kind.Set("builtin")
			builtinID.Set(p.Id)
		default:
			kind.Set("custom")
			api.Set(p.Api)
		}
		name.Set(p.Name)
		id.Set(p.Id)
		idEdited.Set(true)
		baseURL.Set(p.BaseUrl)
		if p.Args != nil {
			runtimeArgs.Set(*p.Args)
		} else {
			runtimeArgs.Set("")
		}
		if p.Command != nil {
			command.Set(*p.Command)
		} else {
			command.Set("")
		}
		if p.RunnerId != nil && *p.RunnerId != "local" {
			runnerID.Set(*p.RunnerId)
		} else {
			runnerID.Set("")
		}
		apiKey.Set("")
		replaceKey.Set(!p.KeySet)
		allModels.Set(len(p.Models) == 0)
		selectedModels.Set(slices.Clone(p.Models))
		fetchedModels.Set(nil)
		fetchErr.Set("")
		saveErr.Set("")
		tried.Set(false)
		dialogOpen.Set(true)
	}

	closeDialog := func() {
		if savePending.GetUntracked() {
			return
		}
		dialogOpen.Set(false)
	}

	openRemove := func(p apitypes.Provider) {
		target := p
		removeTarget.Set(&target)
		replacementKey.Set("")
		replacementOptions.Set(nil)
		replacementErr.Set("")
		removeErr.Set("")
		if props.OnListReplacementModels != nil {
			replacementLoading.Set(true)
			props.OnListReplacementModels(p.Id, func(models []apitypes.Model, err error) {
				if cur := removeTarget.GetUntracked(); cur == nil || cur.Id != p.Id {
					return
				}
				replacementLoading.Set(false)
				if err != nil {
					replacementErr.Set(err.Error())
					return
				}
				replacementOptions.Set(models)
			})
		}
	}

	validationError := func() string {
		s := getSettings()
		cur := editing.Get()
		k := kind.Get()
		switch k {
		case "builtin":
			if cur == nil && builtinID.Get() == "" {
				return "Choose a built-in provider."
			}
			if (cur == nil || !cur.KeySet || replaceKey.Get()) && strings.TrimSpace(apiKey.Get()) == "" {
				return "A built-in provider needs an API key."
			}
		case "custom":
			if cur == nil {
				pid := strings.TrimSpace(id.Get())
				if !providerIDPattern.MatchString(pid) {
					return "ID must be 1–40 lowercase letters, digits, or hyphens."
				}
				if s != nil {
					for _, b := range s.Builtins {
						if b.Id == pid {
							return "This ID is already used by a built-in provider."
						}
					}
					for _, existing := range s.Providers {
						if existing.Id == pid {
							return "A provider with this ID already exists."
						}
					}
				}
			}
			if strings.TrimSpace(name.Get()) == "" {
				return "Enter a display name."
			}
			if msg := validateProviderURL(baseURL.Get()); msg != "" {
				return msg
			}
			if !allModels.Get() && len(selectedModels.Get()) == 0 {
				return "Select at least one model or enable all models."
			}
		case "oar":
			if cur == nil {
				pid := strings.TrimSpace(id.Get())
				if !providerIDPattern.MatchString(pid) {
					return "ID must be 1–40 lowercase letters, digits, or hyphens."
				}
			}
			if strings.TrimSpace(name.Get()) == "" {
				return "Enter a display name."
			}
			rt := strings.TrimSpace(runtimeArgs.Get())
			if rt == "" || strings.HasPrefix(rt, "-") || strings.ContainsAny(rt, " \t\r\n") {
				return "Enter a valid runtime ID (for example claude, codex, gemini)."
			}
			if !allModels.Get() && len(selectedModels.Get()) == 0 {
				return "Select at least one model or enable all models."
			}
		}
		return ""
	}

	submitProvider := func() {
		if savePending.GetUntracked() {
			return
		}
		tried.Set(true)
		if msg := validationError(); msg != "" {
			saveErr.Set(msg)
			return
		}
		if props.OnSaveProvider == nil {
			dialogOpen.Set(false)
			return
		}
		cur := editing.GetUntracked()
		k := kind.GetUntracked()
		targetID := strings.TrimSpace(id.GetUntracked())
		if k == "builtin" {
			targetID = builtinID.GetUntracked()
			if cur != nil {
				targetID = cur.Id
			}
		}
		input := apitypes.ProviderInput{}
		switch k {
		case "builtin":
			input.Api = ""
		case "custom":
			input.Api = api.GetUntracked()
			input.Name = strPtrIfNonEmpty(name.GetUntracked())
			input.BaseUrl = strPtrIfNonEmpty(baseURL.GetUntracked())
			if !allModels.GetUntracked() {
				mods := slices.Clone(selectedModels.GetUntracked())
				input.Models = &mods
			} else {
				empty := []string{}
				input.Models = &empty
			}
			if cur != nil && cur.ModelConfigs != nil {
				cfg := make(map[string]apitypes.ModelConfig, len(*cur.ModelConfigs))
				maps.Copy(cfg, *cur.ModelConfigs)
				input.ModelConfigs = &cfg
			}
		case "oar":
			input.Api = "oar"
			input.Name = strPtrIfNonEmpty(name.GetUntracked())
			input.Args = strPtrIfNonEmpty(runtimeArgs.GetUntracked())
			input.Command = strPtrIfNonEmpty(command.GetUntracked())
			if cur == nil {
				if rid := strings.TrimSpace(runnerID.GetUntracked()); rid != "" {
					input.RunnerId = &rid
				}
			} else if cur.RunnerId != nil && *cur.RunnerId != "" {
				rid := *cur.RunnerId
				input.RunnerId = &rid
			}
			if !allModels.GetUntracked() {
				mods := slices.Clone(selectedModels.GetUntracked())
				input.Models = &mods
			} else {
				empty := []string{}
				input.Models = &empty
			}
		}
		if k != "oar" && replaceKey.GetUntracked() {
			if key := strings.TrimSpace(apiKey.GetUntracked()); key != "" {
				input.ApiKey = &key
			}
		}
		savePending.Set(true)
		saveErr.Set("")
		props.OnSaveProvider(targetID, input, func(res *apitypes.Provider, err error) {
			savePending.Set(false)
			if err != nil {
				apiKey.Set("")
				saveErr.Set(err.Error())
				return
			}
			apiKey.Set("")
			replaceKey.Set(false)
			if res != nil && res.Error != nil && *res.Error != "" {
				saved := *res
				editing.Set(&saved)
				saveErr.Set(*res.Error)
				return
			}
			dialogOpen.Set(false)
		})
	}

	fetchProviderModels := func() {
		if props.OnListProviderModels == nil || fetchingModels.GetUntracked() {
			return
		}
		k := kind.GetUntracked()
		req := apitypes.ProviderModelsInput{}
		cur := editing.GetUntracked()
		if k == "oar" {
			req.Api = "oar"
			req.Args = strPtrIfNonEmpty(runtimeArgs.GetUntracked())
			req.Command = strPtrIfNonEmpty(command.GetUntracked())
			if rid := strings.TrimSpace(runnerID.GetUntracked()); rid != "" {
				req.RunnerId = &rid
			}
		} else {
			req.Api = api.GetUntracked()
			req.BaseUrl = strPtrIfNonEmpty(baseURL.GetUntracked())
			if key := strings.TrimSpace(apiKey.GetUntracked()); key != "" {
				req.ApiKey = &key
			}
			if cur != nil {
				pid := cur.Id
				req.ProviderId = &pid
			}
		}
		fetchingModels.Set(true)
		fetchErr.Set("")
		props.OnListProviderModels(req, func(list []apitypes.ProviderModel, err error) {
			fetchingModels.Set(false)
			if err != nil {
				fetchErr.Set(err.Error())
				return
			}
			fetchedModels.Set(list)
		})
	}

	addButton := ui.Button{
		Text:    "Add provider",
		Variant: ui.ButtonPrimary,
		TestID:  "settings-providers-add",
		Disabled: func() bool {
			return getSettings() == nil
		},
		OnPress: openAdd,
	}

	listSection := core.Dynamic(func(cx *core.Scope) core.Node {
		s := getSettings()
		if props.Loading != nil && props.Loading() && s == nil {
			return core.View{
				Style:    core.Style{Padding: core.All(16), AlignItems: core.AlignCenter},
				Children: []core.Node{ui.Spinner{}},
			}
		}
		if props.LoadError != nil && props.LoadError() != "" && s == nil {
			return insetCard(cx, sizes, core.View{
				Style: core.Style{Padding: core.All(16), Gap: 8},
				Children: []core.Node{
					core.Text{
						Content:   "Could not load settings: " + props.LoadError(),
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
		if s == nil || len(s.Providers) == 0 {
			return core.Text{
				TestID:    "settings-providers-empty",
				Content:   "No providers yet.",
				Style:     core.Style{FontSize: sizes.Detail},
				StyleFunc: ui.Colored(colors.Muted),
			}
		}
		users := providerUsersMap(getBots())
		runners := getRunners()

		issues := make([]apitypes.Provider, 0, len(s.Providers))
		connected := make([]apitypes.Provider, 0, len(s.Providers))
		for _, p := range s.Providers {
			if p.Error != nil && *p.Error != "" {
				issues = append(issues, p)
			} else {
				connected = append(connected, p)
			}
		}
		ordered := slices.Concat(issues, connected)
		rows := make([]core.Node, 0, len(ordered)*2)
		for i, item := range ordered {
			p := item
			if i > 0 {
				rows = append(rows, hairlineDivider(cx))
			}
			isCLI := p.Api == "oar"
			subtitle := ""
			if isCLI {
				rid := ""
				if p.RunnerId != nil {
					rid = *p.RunnerId
				}
				subtitle = "CLI · " + runnerDisplayName(runners, rid)
			} else {
				count := 0
				if p.ModelCount != nil {
					count = *p.ModelCount
				}
				word := "models"
				if count == 1 {
					word = "model"
				}
				subtitle = fmt.Sprintf("API · %d %s", count, word)
			}
			botSummary := botNamesSummary(users[p.Id])
			meta := subtitle
			if botSummary != "" {
				meta += " · " + botSummary
			}
			trailing := make([]core.Node, 0, 2)
			if isCLI && (p.Error == nil || *p.Error == "") && props.QuotaText != nil {
				if qText, alert := props.QuotaText(p.Id); qText != "" {
					tone := "neutral"
					if alert {
						tone = "warn"
					}
					trailing = append(trailing, settingsBadge(cx, sizes, qText, tone))
				}
			}
			trailing = append(trailing, ui.Button{
				Text:    "Edit",
				Variant: ui.ButtonGhost,
				TestID:  "settings-provider-edit-" + p.Id,
				OnPress: func() { openEdit(p) },
			})

			rowNodes := []core.Node{
				core.View{
					Role:   core.RoleButton,
					TestID: "settings-provider-row-" + p.Id,
					Style: core.Style{
						Direction:      core.Row,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifySpaceBetween,
						Gap:            12,
						Padding:        core.Symmetric(12, 16),
					},
					StyleFunc: func() core.Style {
						return core.Style{Hover: &core.Style{Background: colors.Hover()}}
					},
					OnPress: func(core.PressEvent) { openEdit(p) },
					Children: []core.Node{
						core.View{
							Style: ui.FillRest.Merge(core.Style{MinWidth: core.Pt(0), Gap: 2}),
							Children: []core.Node{
								core.Text{
									Content:   p.Name,
									MaxLines:  1,
									Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium, TextOverflow: core.EllipsizeTail},
									StyleFunc: ui.Colored(colors.Text),
								},
								core.Text{
									Content:   meta,
									MaxLines:  1,
									Style:     core.Style{FontSize: sizes.Caption, TextOverflow: core.EllipsizeTail},
									StyleFunc: ui.Colored(colors.Muted),
								},
							},
						},
						core.View{
							Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
							Children: trailing,
						},
					},
				},
			}
			if p.Error != nil && *p.Error != "" {
				rowNodes = append(rowNodes, core.View{
					Style: core.Style{
						Direction:      core.Row,
						Wrap:           core.Wrap,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifySpaceBetween,
						Gap:            8,
						Padding:        core.Symmetric(8, 16),
					},
					StyleFunc: func() core.Style {
						return core.Style{Background: ui.Alpha(colors.Danger(), 0.10)}
					},
					Children: []core.Node{
						core.Text{
							Content:   "Listing failed: " + *p.Error,
							Style:     core.Style{FontSize: sizes.Caption, FlexShrink: core.Shrink(1)},
							StyleFunc: ui.Colored(colors.Danger),
						},
						ui.Button{
							TextFunc: func() string {
								if retryingID.Get() == p.Id {
									return "Listing…"
								}
								return "Retry"
							},
							Variant:  ui.ButtonGhost,
							TestID:   "settings-provider-retry-" + p.Id,
							Disabled: func() bool { return retryingID.Get() == p.Id },
							OnPress: func() {
								if props.OnSaveProvider == nil {
									return
								}
								retryingID.Set(p.Id)
								retryErr.Set("")
								input := apitypes.ProviderInput{
									Api:          p.Api,
									Name:         &p.Name,
									Command:      p.Command,
									Args:         p.Args,
									RunnerId:     p.RunnerId,
									ModelConfigs: p.ModelConfigs,
								}
								if p.BaseUrl != "" {
									input.BaseUrl = &p.BaseUrl
								}
								if len(p.Models) > 0 {
									mods := slices.Clone(p.Models)
									input.Models = &mods
								}
								props.OnSaveProvider(p.Id, input, func(_ *apitypes.Provider, err error) {
									retryingID.Set("")
									if err != nil {
										retryErr.Set(err.Error())
									}
								})
							},
						},
					},
				})
			}
			rows = append(rows, core.View{Children: rowNodes})
		}

		children := make([]core.Node, 0, 2)
		if msg := retryErr.Get(); msg != "" {
			children = append(children, core.Text{
				Content:   "Could not retry listing: " + msg,
				Style:     core.Style{FontSize: sizes.Caption},
				StyleFunc: ui.Colored(colors.Danger),
			})
		}
		children = append(children, insetCard(cx, sizes, rows...))
		return core.View{Style: core.Style{Gap: 12}, Children: children}
	})

	groupsSection := core.Dynamic(func(cx *core.Scope) core.Node {
		s := getSettings()
		if s == nil {
			return nil
		}
		byRuntime := make(map[string][]apitypes.Provider)
		for _, p := range s.Providers {
			if p.Api == "oar" && p.Args != nil && *p.Args != "" {
				byRuntime[*p.Args] = append(byRuntime[*p.Args], p)
			}
		}
		runtimes := make([]string, 0, len(byRuntime))
		for rt, accs := range byRuntime {
			hasSaved := slices.ContainsFunc(s.ProviderGroups, func(g apitypes.ProviderGroup) bool { return g.Runtime == rt })
			if len(accs) >= 2 || hasSaved {
				runtimes = append(runtimes, rt)
			}
		}
		if len(runtimes) == 0 {
			return nil
		}
		slices.Sort(runtimes)

		baseDrafts := s.ProviderGroups
		if groupsDirty.Get() {
			baseDrafts = groupDrafts.Get()
		}
		findGroup := func(rt string) apitypes.ProviderGroup {
			for _, g := range baseDrafts {
				if g.Runtime == rt {
					return g
				}
			}
			th := defaultGroupThreshold
			return apitypes.ProviderGroup{Runtime: rt, Members: nil, Threshold: &th}
		}
		updateGroup := func(next apitypes.ProviderGroup) {
			cur := cloneProviderGroups(baseDrafts)
			replaced := false
			for i := range cur {
				if cur[i].Runtime == next.Runtime {
					cur[i] = next
					replaced = true
					break
				}
			}
			if !replaced {
				cur = append(cur, next)
			}
			groupsDirty.Set(true)
			groupDrafts.Set(cur)
		}

		incomplete := false
		for _, rt := range runtimes {
			g := findGroup(rt)
			if len(g.Members) == 1 {
				incomplete = true
			}
		}
		changed := groupsDirty.Get() && !providerGroupsEqual(baseDrafts, s.ProviderGroups)

		blocks := make([]core.Node, 0, len(runtimes)*2+2)
		for i, rt := range runtimes {
			if i > 0 {
				blocks = append(blocks, hairlineDivider(cx))
			}
			runtime := rt
			accounts := byRuntime[runtime]
			group := findGroup(runtime)
			thVal := defaultGroupThreshold
			if group.Threshold != nil {
				thVal = *group.Threshold
			}
			accountName := func(pid string) string {
				for _, a := range accounts {
					if a.Id == pid {
						return a.Name
					}
				}
				return pid
			}
			memberRows := make([]core.Node, 0, len(group.Members))
			for idx, mid := range group.Members {
				pos := idx
				memberID := mid
				memberRows = append(memberRows, core.View{
					Style: core.Style{
						Direction:      core.Row,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifySpaceBetween,
						Gap:            8,
					},
					Children: []core.Node{
						core.Text{
							Content:   fmt.Sprintf("%d. %s", pos+1, accountName(memberID)),
							Style:     core.Style{FontSize: sizes.Detail, FlexGrow: 1},
							StyleFunc: ui.Colored(colors.Text),
						},
						core.View{
							Style: core.Style{Direction: core.Row, Gap: 4},
							Children: []core.Node{
								ui.Button{
									Text:     "Up",
									Variant:  ui.ButtonGhost,
									TestID:   fmt.Sprintf("settings-group-%s-up-%s", runtime, memberID),
									Disabled: func() bool { return pos == 0 || groupsSaving.Get() },
									OnPress: func() {
										m := slices.Clone(group.Members)
										m[pos-1], m[pos] = m[pos], m[pos-1]
										next := group
										next.Members = m
										updateGroup(next)
									},
								},
								ui.Button{
									Text:     "Down",
									Variant:  ui.ButtonGhost,
									TestID:   fmt.Sprintf("settings-group-%s-down-%s", runtime, memberID),
									Disabled: func() bool { return pos == len(group.Members)-1 || groupsSaving.Get() },
									OnPress: func() {
										m := slices.Clone(group.Members)
										m[pos+1], m[pos] = m[pos], m[pos+1]
										next := group
										next.Members = m
										updateGroup(next)
									},
								},
								ui.Button{
									Text:     "Remove",
									Variant:  ui.ButtonGhost,
									Disabled: groupsSaving.Get,
									OnPress: func() {
										m := slices.Delete(slices.Clone(group.Members), pos, pos+1)
										next := group
										next.Members = m
										updateGroup(next)
									},
								},
							},
						},
					},
				})
			}

			remainingOpts := make([]ui.Option[string], 0, len(accounts))
			for _, a := range accounts {
				if !slices.Contains(group.Members, a.Id) {
					remainingOpts = append(remainingOpts, ui.Option[string]{Value: a.Id, Label: a.Name})
				}
			}

			rtChildren := []core.Node{
				core.Text{
					Content:   runtime,
					Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Semibold},
					StyleFunc: ui.Colored(colors.Text),
				},
			}
			rtChildren = append(rtChildren, memberRows...)
			if len(remainingOpts) > 0 {
				rtChildren = append(rtChildren, ui.Select[string]{
					Options:     remainingOpts,
					Placeholder: "Add account to group…",
					Label:       "Add account to " + runtime,
					TestID:      "settings-group-add-" + runtime,
					Disabled:    groupsSaving.Get,
					Value:       func() string { return "" },
					OnChange: func(pid string) {
						if pid == "" {
							return
						}
						next := group
						next.Members = append(slices.Clone(group.Members), pid)
						updateGroup(next)
					},
				})
			}
			rtChildren = append(rtChildren, core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
				Children: []core.Node{
					core.Text{
						Content:   "Quota threshold (%)",
						Style:     core.Style{FontSize: sizes.Caption},
						StyleFunc: ui.Colored(colors.Muted),
					},
					ui.Input{
						Value:    func() string { return strconv.Itoa(thVal) },
						Disabled: groupsSaving.Get,
						TestID:   "settings-group-threshold-" + runtime,
						Style:    core.Style{Width: core.Pt(80)},
						OnChange: func(raw string) {
							n, err := strconv.Atoi(strings.TrimSpace(raw))
							if err != nil {
								return
							}
							n = min(max(n, 1), 100)
							next := group
							next.Threshold = &n
							updateGroup(next)
						},
					},
				},
			})
			blocks = append(blocks, core.View{
				Style:    core.Style{Padding: core.All(16), Gap: 8},
				Children: rtChildren,
			})
		}

		footerChildren := make([]core.Node, 0, 2)
		if msg := groupsErr.Get(); msg != "" {
			footerChildren = append(footerChildren, core.Text{
				Content:   "Could not save provider groups: " + msg,
				Style:     core.Style{FontSize: sizes.Caption},
				StyleFunc: ui.Colored(colors.Danger),
			})
		}
		footerChildren = append(footerChildren, ui.Button{
			TextFunc: func() string {
				if groupsSaving.Get() {
					return "Saving…"
				}
				return "Save provider groups"
			},
			Variant:  ui.ButtonPrimary,
			TestID:   "settings-provider-groups-save",
			Disabled: func() bool { return groupsSaving.Get() || !changed || incomplete },
			OnPress: func() {
				if props.OnSaveProviderGroups == nil || groupsSaving.GetUntracked() || incomplete {
					return
				}
				payload := make([]apitypes.ProviderGroup, 0, len(baseDrafts))
				for _, g := range baseDrafts {
					if len(g.Members) >= 2 {
						payload = append(payload, g)
					}
				}
				groupsSaving.Set(true)
				groupsErr.Set("")
				props.OnSaveProviderGroups(payload, func(err error) {
					groupsSaving.Set(false)
					if err != nil {
						groupsErr.Set(err.Error())
						return
					}
					groupsDirty.Set(false)
				})
			},
		})
		blocks = append(blocks, hairlineDivider(cx), core.View{
			Style:    core.Style{Padding: core.All(16), Gap: 8},
			Children: footerChildren,
		})

		return settingsSectionBlock(
			cx,
			sizes,
			"Provider groups",
			"Select a member's model to use this order on each new turn.",
			insetCard(cx, sizes, blocks...),
		)
	})

	providerDialog := ui.Dialog{
		Open: dialogOpen.Get,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				closeDialog()
			}
		},
		TitleFunc: func() string {
			if cur := editing.Get(); cur != nil {
				return "Edit " + cur.Name
			}
			return "Add provider"
		},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				cur := editing.Get()
				k := kind.Get()
				s := getSettings()
				nodes := make([]core.Node, 0, 10)

				fieldBlock := func(label string, control core.Node) core.Node {
					return core.View{
						Style: core.Style{Gap: 4},
						Children: []core.Node{
							core.Text{
								Content:   label,
								Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium},
								StyleFunc: ui.Colored(colors.Text),
							},
							control,
						},
					}
				}

				if cur == nil {
					kindBtn := func(val, label, testID string) core.Node {
						active := k == val
						variant := ui.ButtonSecondary
						if active {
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
								fetchErr.Set("")
								fetchedModels.Set(nil)
							},
						}
					}
					nodes = append(nodes, core.View{
						Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6},
						Children: []core.Node{
							kindBtn("custom", "Custom HTTP", "settings-provider-kind-custom"),
							kindBtn("builtin", "Built-in", "settings-provider-kind-builtin"),
							kindBtn("oar", "CLI (OAR)", "settings-provider-kind-oar"),
						},
					})
				}

				switch k {
				case "builtin":
					if cur == nil {
						connected := make(map[string]bool)
						if s != nil {
							for _, p := range s.Providers {
								connected[p.Id] = true
							}
						}
						opts := make([]ui.Option[string], 0)
						if s != nil {
							for _, b := range s.Builtins {
								if !connected[b.Id] {
									opts = append(opts, ui.Option[string]{Value: b.Id, Label: b.Name})
								}
							}
						}
						nodes = append(nodes, fieldBlock("Provider", ui.Select[string]{
							Options:     opts,
							Value:       builtinID.Get,
							OnChange:    builtinID.Set,
							Placeholder: "Select built-in provider",
							Label:       "Built-in provider",
							TestID:      "settings-provider-builtin-select",
							Disabled:    savePending.Get,
						}))
					}
					if cur != nil && cur.KeySet && !replaceKey.Get() {
						nodes = append(nodes, core.View{
							Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 8},
							Children: []core.Node{
								core.Text{Content: "API key saved.", Style: core.Style{FontSize: sizes.Caption}, StyleFunc: ui.Colored(colors.Muted)},
								ui.Button{Text: "Replace key", Variant: ui.ButtonSecondary, OnPress: func() { replaceKey.Set(true) }},
							},
						})
					} else {
						nodes = append(nodes, fieldBlock("API key", ui.Input{
							Value:       apiKey.Get,
							OnChange:    apiKey.Set,
							Masked:      true,
							Placeholder: "Paste API key",
							Label:       "API key",
							TestID:      "settings-provider-key-input",
							Disabled:    savePending.Get,
						}))
					}

				case "custom":
					if cur == nil {
						presetNodes := make([]core.Node, 0, len(httpProviderPresets))
						for _, preset := range httpProviderPresets {
							pr := preset
							presetNodes = append(presetNodes, ui.Button{
								Text:     pr.name,
								Variant:  ui.ButtonGhost,
								TestID:   "settings-provider-preset-" + slugProviderID(pr.name),
								Disabled: savePending.Get,
								OnPress: func() {
									name.Set(pr.name)
									if !idEdited.GetUntracked() {
										id.Set(slugProviderID(pr.name))
									}
									api.Set(pr.api)
									baseURL.Set(pr.url)
									saveErr.Set("")
								},
							})
						}
						nodes = append(nodes, core.View{
							Style:    core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 4},
							Children: presetNodes,
						})
					}
					nodes = append(nodes, fieldBlock("Display name", ui.Input{
						Value:       name.Get,
						Placeholder: "My Provider",
						Label:       "Display name",
						TestID:      "settings-provider-name-input",
						Disabled:    savePending.Get,
						OnChange: func(v string) {
							name.Set(v)
							if cur == nil && !idEdited.GetUntracked() {
								id.Set(slugProviderID(v))
							}
						},
					}))
					if cur == nil {
						nodes = append(nodes, fieldBlock("Provider ID", ui.Input{
							Value:       id.Get,
							Placeholder: "my-provider",
							Label:       "Provider ID",
							TestID:      "settings-provider-id-input",
							Disabled:    savePending.Get,
							OnChange: func(v string) {
								idEdited.Set(true)
								id.Set(v)
							},
						}))
					}
					apiOpts := make([]ui.Option[string], 0, 4)
					for _, a := range httpAPIs(s) {
						apiOpts = append(apiOpts, ui.Option[string]{Value: a, Label: a})
					}
					nodes = append(nodes, fieldBlock("API protocol", ui.Select[string]{
						Options:  apiOpts,
						Value:    api.Get,
						OnChange: api.Set,
						Label:    "API protocol",
						TestID:   "settings-provider-api-select",
						Disabled: savePending.Get,
					}))
					nodes = append(nodes, fieldBlock("Base URL", ui.Input{
						Value:       baseURL.Get,
						OnChange:    baseURL.Set,
						Placeholder: "http://127.0.0.1:1234/v1",
						Label:       "Base URL",
						TestID:      "settings-provider-url-input",
						Disabled:    savePending.Get,
					}))
					if cur != nil && cur.KeySet && !replaceKey.Get() {
						nodes = append(nodes, core.View{
							Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 8},
							Children: []core.Node{
								core.Text{Content: "API key saved.", Style: core.Style{FontSize: sizes.Caption}, StyleFunc: ui.Colored(colors.Muted)},
								ui.Button{Text: "Replace key", Variant: ui.ButtonSecondary, OnPress: func() { replaceKey.Set(true) }},
							},
						})
					} else {
						nodes = append(nodes, fieldBlock("API key (optional)", ui.Input{
							Value:       apiKey.Get,
							OnChange:    apiKey.Set,
							Masked:      true,
							Placeholder: "Paste API key",
							Label:       "API key",
							TestID:      "settings-provider-key-input",
							Disabled:    savePending.Get,
						}))
					}

				case "oar":
					nodes = append(nodes, fieldBlock("Display name", ui.Input{
						Value:       name.Get,
						Placeholder: "Claude Code",
						Label:       "Display name",
						TestID:      "settings-provider-name-input",
						Disabled:    savePending.Get,
						OnChange: func(v string) {
							name.Set(v)
							if cur == nil && !idEdited.GetUntracked() {
								id.Set(slugProviderID(v))
							}
						},
					}))
					if cur == nil {
						nodes = append(nodes, fieldBlock("Provider ID", ui.Input{
							Value:       id.Get,
							Placeholder: "claude-local",
							Label:       "Provider ID",
							TestID:      "settings-provider-id-input",
							Disabled:    savePending.Get,
							OnChange: func(v string) {
								idEdited.Set(true)
								id.Set(v)
							},
						}))
					}
					nodes = append(nodes, fieldBlock("Runtime ID", ui.Input{
						Value:       runtimeArgs.Get,
						OnChange:    runtimeArgs.Set,
						Placeholder: "claude",
						Label:       "Runtime ID",
						TestID:      "settings-provider-runtime-input",
						Disabled:    savePending.Get,
					}))
					runnerOpts := []ui.Option[string]{{Value: "", Label: "Local"}}
					for _, r := range getRunners() {
						if string(r.Kind) == "runner" {
							runnerOpts = append(runnerOpts, ui.Option[string]{Value: r.Id, Label: r.Name})
						}
					}
					nodes = append(nodes, fieldBlock("Runner", ui.Select[string]{
						Options:  runnerOpts,
						Value:    runnerID.Get,
						OnChange: runnerID.Set,
						Label:    "Runner",
						TestID:   "settings-provider-runner-select",
						Disabled: func() bool { return savePending.Get() || cur != nil },
					}))
					nodes = append(nodes, fieldBlock("Command (optional)", ui.Input{
						Value:       command.Get,
						OnChange:    command.Set,
						Placeholder: "Default runtime executable",
						Label:       "Command",
						TestID:      "settings-provider-command-input",
						Disabled:    savePending.Get,
					}))
				}

				// Model selection section for Custom HTTP & CLI (OAR).
				if k == "custom" || k == "oar" {
					nodes = append(nodes, hairlineDivider(cx))
					nodes = append(nodes, core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 8},
						Children: []core.Node{
							core.Text{
								Content:   "Enable all models",
								Style:     core.Style{FontSize: sizes.Detail, FontWeight: ui.Medium},
								StyleFunc: ui.Colored(colors.Text),
							},
							ui.Switch{
								Checked:  allModels.Get,
								OnChange: allModels.Set,
								Label:    "Enable all models",
								TestID:   "settings-provider-all-models",
								Disabled: savePending.Get,
							},
						},
					})
					if props.OnListProviderModels != nil {
						nodes = append(nodes, core.View{
							Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8},
							Children: []core.Node{
								ui.Button{
									TextFunc: func() string {
										if fetchingModels.Get() {
											return "Fetching…"
										}
										return "Fetch models"
									},
									Variant:  ui.ButtonSecondary,
									TestID:   "settings-provider-fetch-models",
									Disabled: func() bool { return fetchingModels.Get() || savePending.Get() },
									OnPress:  fetchProviderModels,
								},
								core.Show{
									When: func() bool { return fetchErr.Get() != "" },
									Then: func(_ *core.Scope) core.Node {
										return core.Text{
											ContentFunc: fetchErr.Get,
											Style:       core.Style{FontSize: sizes.Caption, FlexShrink: core.Shrink(1)},
											StyleFunc:   ui.Colored(colors.Danger),
										}
									},
								},
							},
						})
					}
					if list := fetchedModels.Get(); len(list) > 0 && !allModels.Get() {
						chosen := selectedModels.Get()
						toggleNodes := make([]core.Node, 0, len(list))
						for _, m := range list {
							model := m
							checked := slices.Contains(chosen, model.Id)
							toggleNodes = append(toggleNodes, core.View{
								Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Gap: 8},
								Children: []core.Node{
									core.Text{
										Content:   model.Id,
										MaxLines:  1,
										Style:     core.Style{FontSize: sizes.Caption, FlexGrow: 1, TextOverflow: core.EllipsizeTail},
										StyleFunc: ui.Colored(colors.Text),
									},
									ui.Switch{
										Checked: func() bool { return checked },
										Label:   "Enable " + model.Id,
										OnChange: func(on bool) {
											next := slices.Clone(selectedModels.GetUntracked())
											if on && !slices.Contains(next, model.Id) {
												next = append(next, model.Id)
											} else if !on {
												next = slices.DeleteFunc(next, func(item string) bool { return item == model.Id })
											}
											selectedModels.Set(next)
										},
									},
								},
							})
						}
						nodes = append(nodes, ui.ScrollView{
							Style:    core.Style{MaxHeight: core.Pt(180)},
							Children: []core.Node{core.View{Style: core.Style{Gap: 6}, Children: toggleNodes}},
						})
					}
				}

				if msg := saveErr.Get(); msg != "" {
					nodes = append(nodes, core.Text{
						Content:   msg,
						Style:     core.Style{FontSize: sizes.Caption},
						StyleFunc: ui.Colored(colors.Danger),
					})
				} else if tried.Get() {
					if msg := validationError(); msg != "" {
						nodes = append(nodes, core.Text{
							Content:   msg,
							Style:     core.Style{FontSize: sizes.Caption},
							StyleFunc: ui.Colored(colors.Danger),
						})
					}
				}

				return core.View{
					Style:    core.Style{Gap: 12},
					Children: nodes,
				}
			}),
		},
		Footer: []core.Node{
			core.Show{
				When: func() bool { return editing.Get() != nil },
				Then: func(_ *core.Scope) core.Node {
					return ui.Button{
						Text:     "Remove provider",
						Variant:  ui.ButtonDanger,
						TestID:   "settings-provider-remove",
						Disabled: savePending.Get,
						OnPress: func() {
							if cur := editing.GetUntracked(); cur != nil {
								openRemove(*cur)
							}
						},
					}
				},
			},
			ui.Button{
				Text:     locales.NavCancel(cx),
				Variant:  ui.ButtonSecondary,
				Disabled: savePending.Get,
				OnPress:  closeDialog,
			},
			ui.Button{
				TextFunc: func() string {
					if savePending.Get() {
						return "Saving…"
					}
					return "Save provider"
				},
				Variant:  ui.ButtonPrimary,
				TestID:   "settings-provider-save",
				Disabled: savePending.Get,
				OnPress:  submitProvider,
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
			return "Remove provider?"
		},
		Description: "Dex forgets the provider and its saved key. Past answers keep their model label.",
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				cur := removeTarget.Get()
				if cur == nil {
					return nil
				}
				users := providerUsersMap(getBots())[cur.Id]
				nodes := make([]core.Node, 0, 3)
				if len(users) > 0 {
					opts := []ui.Option[string]{{Value: "", Label: "No model. Choose one later."}}
					for _, m := range replacementOptions.Get() {
						label := m.Provider + " · " + m.Name
						if m.GroupRuntime != nil && *m.GroupRuntime != "" {
							label = *m.GroupRuntime + " group · " + m.Name
						}
						opts = append(opts, ui.Option[string]{
							Value: m.Provider + "\x00" + m.Id,
							Label: label,
						})
					}
					nodes = append(nodes, settingsNote(cx, sizes, botNamesSummary(users)+" uses this provider now.", true))
					if replacementLoading.Get() {
						nodes = append(nodes, ui.Spinner{})
					} else if msg := replacementErr.Get(); msg != "" {
						nodes = append(nodes, core.Text{Content: msg, Style: core.Style{FontSize: sizes.Caption}, StyleFunc: ui.Colored(colors.Danger)})
					} else {
						nodes = append(nodes, ui.Select[string]{
							Options:  opts,
							Value:    replacementKey.Get,
							OnChange: replacementKey.Set,
							Label:    "Replacement model",
							TestID:   "settings-provider-replacement-select",
							Disabled: removePending.Get,
						})
					}
				}
				if msg := removeErr.Get(); msg != "" {
					nodes = append(nodes, core.Text{Content: msg, Style: core.Style{FontSize: sizes.Caption}, StyleFunc: ui.Colored(colors.Danger)})
				}
				return core.View{Style: core.Style{Gap: 12}, Children: nodes}
			}),
		},
		Footer: []core.Node{
			ui.Button{
				Text:     locales.NavCancel(cx),
				Variant:  ui.ButtonSecondary,
				Disabled: removePending.Get,
				OnPress:  func() { removeTarget.Set(nil) },
			},
			ui.Button{
				TextFunc: func() string {
					if removePending.Get() {
						return "Removing…"
					}
					return "Remove provider"
				},
				Variant: ui.ButtonDanger,
				TestID:  "settings-provider-confirm-remove",
				Disabled: func() bool {
					if removePending.Get() {
						return true
					}
					cur := removeTarget.Get()
					if cur == nil {
						return false
					}
					return len(providerUsersMap(getBots())[cur.Id]) > 0 && replacementLoading.Get()
				},
				OnPress: func() {
					cur := removeTarget.GetUntracked()
					if cur == nil || removePending.GetUntracked() {
						return
					}
					if props.OnDeleteProvider == nil {
						removeTarget.Set(nil)
						dialogOpen.Set(false)
						return
					}
					users := providerUsersMap(getBots())[cur.Id]
					var replacement *apitypes.Model
					if key := replacementKey.GetUntracked(); key != "" {
						p, mid, ok := strings.Cut(key, "\x00")
						if ok {
							for _, m := range replacementOptions.GetUntracked() {
								if m.Provider == p && m.Id == mid {
									copied := m
									replacement = &copied
									break
								}
							}
						}
					}
					removePending.Set(true)
					removeErr.Set("")
					props.OnDeleteProvider(cur.Id, users, replacement, func(err error) {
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
			"settings-providers-page",
			"/settings/providers",
			locales.SettingsProviders(cx),
			isMobile,
			providerErrors,
			props.OnOpenPath,
			addButton,
			mobileAddButton,
			listSection,
			groupsSection,
		),
		providerDialog,
		removeDialog,
	}
}
