package server

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
	"github.com/vaayne/dex/internal/settings"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func accountBot(b sqlc.Bot, user string) api.Bot {
	out := api.Bot{ID: b.ID, Name: b.Name, Avatar: b.Avatar}
	if b.OwnerID == user {
		out.Instructions = b.Instructions
		out.Provider, out.ModelID = b.ModelProvider, b.ModelID
		out.FallbackProvider, out.FallbackModelID = b.FallbackProvider, b.FallbackModelID
		out.ThinkingLevel = b.ThinkingLevel
		out.Workdir = bot.Workdir{RunnerID: b.RunnerID, Path: b.Cwd}
		if b.ContextWindow.Valid {
			out.ContextWindow = new(int(b.ContextWindow.Int64))
		}
	}
	return out
}

func (h *accountHandler) CreateBot(ctx context.Context, req api.CreateBotRequestObject) (api.CreateBotResponseObject, error) {
	b := req.Body
	if b == nil || invalidAccountBotName(b.Name) || invalidAccountFallback(b.FallbackProvider, b.FallbackModelId) || b.ThinkingLevel != nil && !b.ThinkingLevel.Valid() {
		return nil, errInvalid
	}
	avatar, err := bot.CleanAvatar(deref(b.Avatar), "", false)
	if err != nil {
		return nil, err
	}
	user := accountID(ctx)
	q := sqlc.New(h.AccountDB)
	var thinking string
	if b.ThinkingLevel != nil {
		thinking = string(*b.ThinkingLevel)
	}
	modelProvider, err := h.validateAccountBotModel(ctx, q, user, deref(b.Provider), deref(b.ModelId), thinking)
	if err != nil {
		return nil, err
	}
	resolvedFallback, err := h.validateAccountBotModel(ctx, q, user, deref(b.FallbackProvider), deref(b.FallbackModelId), "")
	if err != nil {
		return nil, err
	}
	modelID := deref(b.ModelId)
	if b.FallbackProvider != nil && resolvedFallback != "" {
		b.FallbackProvider = &resolvedFallback
	}
	fallbackProvider, fallbackModel := nullableText(b.FallbackProvider), nullableText(b.FallbackModelId)
	if (fallbackProvider.Valid || fallbackModel.Valid) && fallbackModel.String == "" {
		fallbackProvider, fallbackModel = sql.NullString{Valid: true}, sql.NullString{Valid: true}
	} else if b.Provider == nil && b.ModelId == nil {
		if def, dErr := q.GetBot(ctx, requester(ctx).defaultBotID); dErr == nil && def.ModelProvider != "" {
			if _, pErr := q.GetProvider(ctx, def.ModelProvider); errors.Is(pErr, sql.ErrNoRows) {
				if !fallbackProvider.Valid && !fallbackModel.Valid {
					fallbackProvider, fallbackModel = sql.NullString{Valid: true}, sql.NullString{Valid: true}
				}
			} else if pErr == nil {
				modelProvider, modelID = def.ModelProvider, def.ModelID
				if b.ThinkingLevel == nil {
					thinking = def.ThinkingLevel
				}
			}
		}
	}
	if modelID == "" && fallbackModel.Valid && fallbackModel.String != "" {
		return nil, errInvalid
	}
	row, err := q.AddAccountBot(ctx, sqlc.AddAccountBotParams{
		ID: uuid.NewV7().String(), OwnerID: user, Name: strings.TrimSpace(b.Name), Avatar: avatar,
		ModelProvider: modelProvider, ModelID: modelID, ThinkingLevel: thinking,
		Instructions: deref(b.Instructions),
		CreatedAt:    time.Now().UnixMilli(), FallbackProvider: fallbackProvider, FallbackModelID: fallbackModel,
	})
	if err != nil {
		return nil, err
	}
	h.Changes.PublishFor(user, change.TopicBots, change.TopicBoard)
	return api.CreateBot201JSONResponse(accountBot(row, user)), nil
}

func invalidAccountBotName(name string) bool {
	n := utf8.RuneCountInString(strings.TrimSpace(name))
	return n < 1 || n > 40
}

func (h *accountHandler) validateAccountBotModel(ctx context.Context, q *sqlc.Queries, user, provider, modelID, effort string) (string, error) {
	if provider == "" && modelID == "" {
		return "", nil
	}
	if provider == "" || modelID == "" {
		return "", errInvalid
	}
	if h.AccountChat != nil {
		if groups, gErr := settings.ReadAccountProviderGroups(ctx, q, user); gErr == nil && slices.ContainsFunc(groups, func(g db.ProviderGroup) bool {
			return slices.Contains(g.Members, provider)
		}) {
			chat, chatErr := h.AccountChat(user)
			if chatErr != nil {
				return "", chatErr
			}
			available, mErr := chat.AvailableModels(ctx)
			if mErr != nil {
				return "", mErr
			}
			resolved, rErr := settings.ResolveModelChoice(groups, available, provider, modelID, effort)
			if rErr != nil {
				return "", fmt.Errorf("%w: %w", errInvalid, rErr)
			}
			return resolved, nil
		}
	}
	models, err := q.ChatProviders(ctx, user)
	if err != nil {
		return "", err
	}
	for _, p := range models {
		if p.ID != provider {
			continue
		}
		if p.Models != "" {
			if slices.Contains(strings.Split(p.Models, ","), modelID) {
				return provider, nil
			}
			continue
		}
		if h.AccountChat != nil {
			chat, chatErr := h.AccountChat(user)
			if chatErr != nil {
				return "", chatErr
			}
			if err := chat.ModelReady(provider); err != nil {
				return "", err
			}
		}
		return provider, nil
	}
	p, err := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: user, ID: provider})
	if errors.Is(err, sql.ErrNoRows) {
		return "", errInvalid
	}
	if err != nil {
		return "", err
	}
	if p.Api == "oar" && (p.Models == "" || slices.Contains(strings.Split(p.Models, ","), modelID)) {
		return provider, nil
	}
	return "", errInvalid
}

func invalidAccountFallback(provider, model *string) bool {
	return (deref(provider) == "") != (deref(model) == "")
}

func nullableText(v *string) sql.NullString { return sql.NullString{String: deref(v), Valid: v != nil} }

func (h *accountHandler) UpdateBot(ctx context.Context, req api.UpdateBotRequestObject) (api.UpdateBotResponseObject, error) {
	b := req.Body
	if b == nil || invalidAccountBotName(b.Name) || invalidAccountFallback(b.FallbackProvider, b.FallbackModelId) || b.ThinkingLevel != nil && !b.ThinkingLevel.Valid() {
		return nil, errInvalid
	}
	user := accountID(ctx)
	q := sqlc.New(h.AccountDB)
	current, err := q.GetBot(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	if current.OwnerID != user {
		return nil, bot.ErrNotFound
	}
	if strings.TrimSpace(b.ModelId) == "" {
		b.Provider = ""
		b.ModelId = ""
	}
	if b.Provider != current.ModelProvider || b.ModelId != current.ModelID {
		var effort string
		if b.ThinkingLevel != nil {
			effort = string(*b.ThinkingLevel)
		}
		resolved, err := h.validateAccountBotModel(ctx, q, user, b.Provider, b.ModelId, effort)
		if err != nil {
			return nil, err
		}
		b.Provider = resolved
	}
	if (b.FallbackProvider != nil || b.FallbackModelId != nil) && (deref(b.FallbackProvider) != current.FallbackProvider || deref(b.FallbackModelId) != current.FallbackModelID) {
		resolved, err := h.validateAccountBotModel(ctx, q, user, deref(b.FallbackProvider), deref(b.FallbackModelId), "")
		if err != nil {
			return nil, err
		}
		if b.FallbackProvider != nil && resolved != "" {
			b.FallbackProvider = &resolved
		}
	}
	var avatar sql.NullString
	if b.Avatar != nil {
		var hasUpload bool
		if *b.Avatar == bot.AvatarUpload {
			_, err := q.GetBotAvatarImage(ctx, current.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			hasUpload = err == nil
		}
		value, err := bot.CleanAvatar(*b.Avatar, current.Avatar, hasUpload)
		if err != nil {
			return nil, err
		}
		avatar = sql.NullString{String: value, Valid: true}
	}
	var setWorkdir bool
	var hostRunner *sqlc.Runner
	var runnerID, cwd, enrollment, workspace string
	if len(b.Workdir) != 0 {
		var workdir struct {
			RunnerID *string `json:"runnerId"`
			Path     *string `json:"path"`
		}
		if err := json.Unmarshal(b.Workdir, &workdir); err != nil || workdir.RunnerID == nil || workdir.Path == nil {
			return nil, errInvalid
		}
		runnerID = strings.TrimSpace(*workdir.RunnerID)
		host := runnerID == "" || strings.EqualFold(runnerID, runner.LocalID)
		if host && requester(ctx).role != "admin" && (runnerID != "" || *workdir.Path != "" || current.RunnerID != "" || current.Cwd != "") {
			return nil, account.ErrDenied
		}
		if *workdir.RunnerID != current.RunnerID || *workdir.Path != current.Cwd {
			if host {
				chat, err := h.AccountChat(user)
				if err != nil {
					return nil, err
				}
				cwd, err = chat.LocalBotProject(ctx, req.BotId, *workdir.Path)
				if err != nil {
					return nil, err
				}
				runnerID = ""
			} else if ownsHost, err := h.ownedHostRunner(ctx, runnerID); err != nil {
				return nil, err
			} else if ownsHost {
				row, err := q.GetRunner(ctx, runnerID)
				if err != nil {
					return nil, err
				}
				if err := runner.CheckRunnerAccess(ctx, q, req.BotId, runnerID); err != nil {
					return nil, err
				}
				if strings.TrimSpace(*workdir.Path) != "" {
					handle, err := h.Envs.Open(ctx, req.BotId, runnerID)
					if err != nil {
						return nil, err
					}
					defer func() { _ = handle.Close(context.WithoutCancel(ctx)) }()
					cwd, err = runner.ResolveProjectPath(ctx, handle, *workdir.Path)
					if err != nil {
						return nil, err
					}
				}
				hostRunner = &row
			} else {
				if h.Runners == nil {
					return nil, runner.ErrUnavailable
				}
				enrollment, err = runner.PersonalEnrollment(ctx, q, user, runnerID)
				if errors.Is(err, sql.ErrNoRows) || errors.Is(err, runner.ErrRunnerCredential) {
					row, getErr := q.GetRunner(ctx, runnerID)
					if errors.Is(getErr, sql.ErrNoRows) {
						return nil, errInvalid
					}
					if getErr != nil {
						return nil, getErr
					}
					if errors.Is(err, runner.ErrRunnerCredential) && row.OwnerID == user && row.Kind == "runner" && row.CleanupRequired == 0 && strings.TrimSpace(*workdir.Path) == "" {
						enrollment = ""
						err = nil
					} else {
						return nil, account.ErrDenied
					}
				}
				if err != nil {
					return nil, err
				}
				if enrollment != "" {
					if strings.TrimSpace(*workdir.Path) != "" {
						cwd, err = h.Runners.ResolvePersonalProject(ctx, user, runnerID, enrollment, *workdir.Path)
						if err != nil {
							return nil, err
						}
					}
					key := sqlc.AccountRunnerWorkspaceParams{UserID: user, BotID: current.ID, RunnerID: runnerID, RunnerEnrollment: enrollment}
					if _, err := q.AccountRunnerWorkspace(ctx, key); errors.Is(err, sql.ErrNoRows) {
						runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: user, BotID: current.ID})
						if err != nil {
							return nil, err
						}
						if user == "owner" {
							workspace, err = h.Runners.PreparePersonalWorkspace(ctx, user, runnerID, enrollment, runtime)
						} else {
							workspace, err = h.Runners.CreatePersonalWorkspace(ctx, user, runnerID, enrollment, runtime)
						}
						if err != nil && (!errors.Is(err, runner.ErrUnavailable) || strings.TrimSpace(*workdir.Path) != "") {
							return nil, err
						}
					} else if err != nil {
						return nil, err
					}
				}
			}
			setWorkdir = true
		}
	}
	var thinking sql.NullString
	if b.ThinkingLevel != nil {
		thinking = sql.NullString{String: string(*b.ThinkingLevel), Valid: true}
	}
	var window sql.NullInt64
	if len(b.ContextWindow) != 0 {
		value, err := parseContextWindow(b.ContextWindow)
		if err != nil {
			return nil, err
		}
		if value != nil {
			window = sql.NullInt64{Int64: int64(*value), Valid: true}
		}
	}
	tx, err := h.AccountDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q = q.WithTx(tx)
	if err := q.LockBotWriter(ctx); err != nil {
		return nil, err
	}
	for _, selection := range [...]struct{ provider, model, currentProvider, currentModel string }{
		{b.Provider, b.ModelId, current.ModelProvider, current.ModelID},
		{deref(b.FallbackProvider), deref(b.FallbackModelId), current.FallbackProvider, current.FallbackModelID},
	} {
		if selection.model == "" || (selection.provider == selection.currentProvider && selection.model == selection.currentModel) {
			continue
		}
		provider, err := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: user, ID: selection.provider})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if provider.Models != "" && !slices.Contains(strings.Split(provider.Models, ","), selection.model) {
			return nil, fmt.Errorf("%w: unknown model %q", errInvalid, selection.model)
		}
	}
	if setWorkdir {
		if runnerID != current.RunnerID {
			curBot, err := q.GetBot(ctx, current.ID)
			if err != nil {
				return nil, err
			}
			if curBot.RunnerSandboxID != "" {
				return nil, engine.ErrSandboxLoss
			}
			unknown, err := q.CountDefaultSessionUnknownProcesses(ctx, current.ID)
			if err != nil {
				return nil, err
			}
			if unknown != 0 {
				return nil, fmt.Errorf("%w: %d Process results are unknown; inspect the earlier Runner", bot.ErrRunnerBusy, unknown)
			}
			n, err := q.CountDefaultSessionWork(ctx, current.ID)
			if err != nil {
				return nil, err
			}
			if n > 0 {
				return nil, fmt.Errorf("%w: wait for %d items to end, or stop them", bot.ErrRunnerBusy, n)
			}
		}
		if enrollment != "" {
			current, err := runner.PersonalEnrollment(ctx, q, user, runnerID)
			if err != nil || current != enrollment {
				return nil, account.ErrDenied
			}
			if workspace != "" {
				if err := q.SetAccountRunnerWorkspace(ctx, sqlc.SetAccountRunnerWorkspaceParams{UserID: user, BotID: req.BotId, RunnerID: runnerID, RunnerEnrollment: enrollment, Cwd: workspace}); err != nil {
					return nil, err
				}
			}
		} else if _, err := q.AccountAdminEpoch(ctx, user); err != nil {
			return nil, account.ErrDenied
		}
		if hostRunner != nil {
			row, err := q.GetRunner(ctx, runnerID)
			if err != nil || row.OwnerID != user || row.CreatedAt != hostRunner.CreatedAt || row.UpdatedAt != hostRunner.UpdatedAt {
				return nil, account.ErrDenied
			}
		}
	}
	row, err := q.EditAccountBot(ctx, sqlc.EditAccountBotParams{
		ID: req.BotId, UserID: user, Name: strings.TrimSpace(b.Name), Provider: b.Provider, Model: b.ModelId,
		Avatar:           avatar,
		Instructions:     nullableText(b.Instructions),
		FallbackProvider: deref(b.FallbackProvider),
		FallbackModelID:  deref(b.FallbackModelId), ThinkingLevel: thinking,
		SetContextWindow: len(b.ContextWindow) != 0, ContextWindow: window,
		SetWorkdir: setWorkdir, RunnerID: runnerID, Cwd: cwd,
	})
	if err != nil {
		return nil, err
	}
	if avatar.Valid && avatar.String != bot.AvatarUpload {
		if err := q.DeleteBotAvatarImage(ctx, row.ID); err != nil {
			return nil, err
		}
	}
	if setWorkdir && runnerID != current.RunnerID {
		if err := q.ClearDefaultSessionCwd(ctx, current.ID); err != nil {
			return nil, err
		}
		if err := q.ClearDefaultAutomationCwd(ctx, current.ID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	h.Changes.PublishFor(user, change.TopicBots, change.TopicBoard)
	return api.UpdateBot200JSONResponse(accountBot(row, user)), nil
}

type providerDiscoveryResult struct {
	owner     string
	createdAt int64
	message   string
}

func (h *accountHandler) GetSettings(ctx context.Context, _ api.GetSettingsRequestObject) (api.GetSettingsResponseObject, error) {
	q := sqlc.New(h.AccountDB)
	user := accountID(ctx)
	rows, err := q.OwnHTTPProviders(ctx, user)
	if err != nil {
		return nil, err
	}
	protocols := ai.Protocols()
	out := api.GetSettings200JSONResponse{Providers: []api.Provider{}, ProviderGroups: []api.ProviderGroup{}, Builtins: []api.ProviderInfo{}, Apis: map[string]string{}, Protocols: &protocols}
	if requester(ctx).role == "admin" {
		dir := h.Settings.Directory()
		out.Directory = &dir
		maps.Copy(out.Apis, settings.APIs)
	} else {
		for id, name := range settings.APIs {
			if id == "openai-completions" || id == "openai-responses" || id == "anthropic-messages" {
				out.Apis[id] = name
			}
		}
	}
	for _, p := range rows {
		if p.ID == "faux" && p.BaseUrl == engine.FauxProviderURL {
			continue
		}
		var models []string
		if p.Models != "" {
			models = strings.Split(p.Models, ",")
		}
		var failure string
		if result, exists := h.providerErrors.Load(p.ID); exists && len(models) == 0 {
			if discovery, ok := result.(providerDiscoveryResult); ok && discovery.owner == user && discovery.createdAt == p.CreatedAt {
				failure = discovery.message
			}
		}
		if failure == "" && len(models) == 0 && h.AccountChat != nil {
			if chat, chatErr := h.AccountChat(user); chatErr == nil {
				failure = chat.ProviderDiscoveryFailure(p.ID)
			}
		}
		if builtin, ok := engine.EmbeddedBuiltinProvider(p.ID); ok && p.Api == builtin.API && p.BaseUrl == builtin.BaseURL {
			info := api.ProviderInfo{Id: p.ID, Name: builtin.Name}
			if p.HasKey != 0 {
				info.Source = new("settings")
			}
			out.Builtins = append(out.Builtins, info)
		}
		conn := settings.DecodeConnection(p.Connection)
		setup := (ai.ProviderConfig{LegacyRoute: p.LegacyRoute, BaseURL: p.BaseUrl}).SetupAPI()
		out.Providers = append(out.Providers, providerView(settings.Provider{
			ID: p.ID, API: p.Api, APIMode: conn.APIMode, SetupAPI: string(setup), LegacyRoute: p.LegacyRoute,
			DirectoryID: p.DirectoryID, Connection: conn.ProviderConnection, SessionTokenSet: p.HasSessionToken != 0,
			Name: p.Name, BaseURL: p.BaseUrl, Models: models, ModelConfigs: settings.ParseModelConfigs(p.ModelConfigs),
			ModelCount: len(models), KeySet: p.HasKey != 0, Error: failure,
		}))
	}
	personalCLI, err := q.ListAccountCLIProviders(ctx, user)
	if err != nil {
		return nil, err
	}
	for _, p := range personalCLI {
		var models []string
		if p.Models != "" {
			models = strings.Split(p.Models, ",")
		}
		var failure string
		if h.AccountChat != nil {
			if chat, chatErr := h.AccountChat(user); chatErr == nil {
				failure = chat.ProviderDiscoveryFailure(p.ID)
			}
		}
		out.Providers = append(out.Providers, providerView(settings.Provider{
			ID: p.ID, API: "oar", Name: p.Name, Args: p.Args, RunnerID: p.RunnerID, Models: models, ModelCount: len(models), Error: failure,
		}))
	}
	prefs, err := q.GetAccountPreferences(ctx, user)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(prefs.ProviderGroups), &out.ProviderGroups); err != nil {
		return nil, err
	}
	if prefs.ContextWindow.Valid {
		out.ContextWindow = new(int(prefs.ContextWindow.Int64))
	}
	out.QuietHours = api.QuietHours{Start: prefs.QuietHoursStart, End: prefs.QuietHoursEnd, Timezone: prefs.QuietHoursTimezone}
	return out, nil
}

var resourceSlug = regexp.MustCompile("^[a-z0-9-]{1,40}$")

func (h *accountHandler) SetProvider(ctx context.Context, req api.SetProviderRequestObject) (api.SetProviderResponseObject, error) {
	p := req.Body
	if p == nil || !resourceSlug.MatchString(req.ProviderId) {
		return nil, errInvalid
	}
	enhanced := deref(p.DirectoryId) != "" || deref(p.ApiMode) != "" || deref(p.SessionToken) != "" ||
		(p.Connection != nil && *p.Connection != (engine.ProviderConnection{})) ||
		p.ModelConfigs != nil ||
		p.Api == "azure-openai" || p.Api == "bedrock-converse-stream" || p.Api == "google-generative-ai"
	if enhanced && requester(ctx).role != "admin" {
		return nil, errInvalid
	}
	if !enhanced && requester(ctx).role == "admin" && p.Api != "oar" {
		saved, err := sqlc.New(h.AccountDB).GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: accountID(ctx), ID: req.ProviderId})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil && (saved.DirectoryID != "" || saved.SessionToken != "" ||
			(saved.Connection != "" && saved.Connection != "{}") || saved.ModelConfigs != "" ||
			saved.Api == "azure-openai" || saved.Api == "bedrock-converse-stream" || saved.Api == "google-generative-ai") {
			enhanced = true
		}
	}
	models := make([]string, 0, len(derefSlice(p.Models)))
	for _, model := range derefSlice(p.Models) {
		model = strings.TrimSpace(model)
		if model == "" || strings.Contains(model, ",") {
			return nil, errInvalid
		}
		if !slices.Contains(models, model) {
			models = append(models, model)
		}
	}
	if p.Api == "oar" {
		return h.savePersonalCLIProvider(ctx, req)
	}
	if enhanced {
		return h.saveAdminEnhancedProvider(ctx, req, models)
	}
	legacy := p.Api == ""
	if _, _, builtin := ai.LegacyProvider(req.ProviderId); builtin && !legacy {
		_, err := sqlc.New(h.AccountDB).GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: accountID(ctx), ID: req.ProviderId})
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: choose an ID that is not built in", errInvalid)
		}
		if err != nil {
			return nil, err
		}
	}
	if deref(p.Command) != "" || deref(p.Args) != "" || deref(p.RunnerId) != "" {
		return nil, errInvalid
	}
	user, q := accountID(ctx), sqlc.New(h.AccountDB)
	provider := engine.ProviderSettings{
		API: p.Api, BaseURL: strings.TrimSpace(deref(p.BaseUrl)), APIKey: strings.TrimSpace(deref(p.ApiKey)),
	}
	if legacy {
		defaults, ok := engine.EmbeddedBuiltinProvider(req.ProviderId)
		if !ok || provider.BaseURL != "" && provider.BaseURL != defaults.BaseURL {
			return nil, fmt.Errorf("%w: choose a known built-in provider", errInvalid)
		}
		provider.ID, provider.API, provider.BaseURL, provider.Name = defaults.ID, defaults.API, defaults.BaseURL, defaults.Name
		if len(models) == 0 {
			models = defaults.Models
		}
	}
	discover := len(models) == 0
	if discover {
		saved, err := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: user, ID: req.ProviderId})
		switch {
		case err == nil:
			if provider.APIKey == "" && saved.ApiKey != "" && (saved.Api != provider.API || saved.BaseUrl != provider.BaseURL) {
				return nil, fmt.Errorf("%w: enter a new API key for the changed connection", errInvalid)
			}
			provider.ID = saved.ID
		case !errors.Is(err, sql.ErrNoRows):
			return nil, err
		}
	}
	listed, probeErr := account.ProbeProvider(ctx, q, h.Settings.Catalog(), h.AccountProviderTransport, user, provider, discover)
	if errors.Is(probeErr, account.ErrProviderEndpoint) {
		return nil, fmt.Errorf("%w: %w", errInvalid, probeErr)
	}
	if probeErr != nil && !errors.Is(probeErr, account.ErrProviderDiscovery) {
		return nil, probeErr
	}
	for _, model := range listed {
		if model.ID == "" || strings.Contains(model.ID, ",") {
			return nil, errInvalid
		}
		models = append(models, model.ID)
	}
	storedModels := strings.Join(models, ",")
	if discover && requester(ctx).role == "admin" {
		storedModels = ""
	}
	row, err := q.SaveAccountProvider(ctx, sqlc.SaveAccountProviderParams{
		ID: req.ProviderId, OwnerID: user, Name: cmp.Or(strings.TrimSpace(deref(p.Name)), provider.Name, req.ProviderId),
		Api: provider.API, BaseUrl: provider.BaseURL, ApiKey: provider.APIKey, Models: storedModels, CreatedAt: time.Now().UnixMilli(),
	})
	if constraint, ok := errors.AsType[*sqlite.Error](err); ok && constraint.Code() == sqlite3.SQLITE_CONSTRAINT_TRIGGER {
		return api.SetProviderdefaultJSONResponse{
			StatusCode: http.StatusConflict,
			Body:       api.Error{Error: "Revoke all grants before changing the provider endpoint or protocol."},
		}, nil
	}
	if err != nil {
		return nil, err
	}
	saved := settings.Provider{ID: row.ID, Name: row.Name, API: row.Api, BaseURL: row.BaseUrl, Models: models, KeySet: row.Column7 != 0, ModelCount: len(models)}
	if probeErr != nil {
		saved.Error = probeErr.Error()
		h.providerErrors.Store(row.ID, providerDiscoveryResult{owner: user, createdAt: row.CreatedAt, message: saved.Error})
	} else {
		h.providerErrors.Delete(row.ID)
	}
	h.refreshAccountProviders(ctx, user)
	h.Changes.PublishFor(user, change.TopicSettings)
	return api.SetProvider200JSONResponse(providerView(saved)), nil
}

func (h *accountHandler) saveAdminEnhancedProvider(ctx context.Context, req api.SetProviderRequestObject, models []string) (api.SetProviderResponseObject, error) {
	p := req.Body
	if deref(p.Command) != "" || deref(p.Args) != "" || deref(p.RunnerId) != "" {
		return nil, errInvalid
	}
	var conn engine.ProviderConnection
	if p.Connection != nil {
		conn = *p.Connection
	}
	var modelConfigs map[string]engine.ModelConfig
	if p.ModelConfigs != nil && len(*p.ModelConfigs) > 0 {
		modelConfigs = make(map[string]engine.ModelConfig, len(*p.ModelConfigs))
		for id, cfg := range *p.ModelConfigs {
			modelConfigs[id] = engine.ModelConfig{
				ContextWindow:   cfg.ContextWindow,
				MaxOutputTokens: cfg.MaxOutputTokens,
				Reasoning:       cfg.Reasoning,
				Input:           convert[ai.ModelInputModality](cfg.Input),
			}
		}
	}
	user, q := accountID(ctx), sqlc.New(h.AccountDB)
	savedRow, err := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: user, ID: req.ProviderId})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	previous := settings.DecodeConnection(savedRow.Connection)
	prov := settings.Provider{
		ID:           req.ProviderId,
		Name:         strings.TrimSpace(deref(p.Name)),
		API:          p.Api,
		APIMode:      strings.TrimSpace(deref(p.ApiMode)),
		DirectoryID:  strings.TrimSpace(deref(p.DirectoryId)),
		BaseURL:      strings.TrimSpace(deref(p.BaseUrl)),
		APIKey:       strings.TrimSpace(deref(p.ApiKey)),
		SessionToken: strings.TrimSpace(deref(p.SessionToken)),
		Connection:   conn,
		Models:       models,
		ModelConfigs: modelConfigs,
	}
	if err := settings.SelectProtocol(h.Settings.Directory(), &prov, savedRow, previous); err != nil {
		return nil, err
	}
	switch prov.API {
	case "openai-completions", "openai-responses", "anthropic-messages", "azure-openai", "bedrock-converse-stream", "google-generative-ai":
	default:
		return nil, errInvalid
	}
	if savedRow.LegacyRoute != "" && prov.APIMode == previous.APIMode && prov.API == savedRow.Api && prov.BaseURL == savedRow.BaseUrl && prov.Connection == previous.ProviderConnection {
		prov.LegacyRoute = savedRow.LegacyRoute
	}
	if prov.LegacyRoute == "" {
		prov.BaseURL, err = prov.HTTPConfig().Endpoint()
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errInvalid, err)
		}
	}
	sameTarget := savedRow.ID != "" && prov.API == savedRow.Api && prov.BaseURL == savedRow.BaseUrl &&
		prov.Connection == previous.ProviderConnection && prov.LegacyRoute == savedRow.LegacyRoute
	if sameTarget {
		if prov.APIKey == "" {
			prov.APIKey = savedRow.ApiKey
			prov.SessionToken = cmp.Or(prov.SessionToken, savedRow.SessionToken)
		}
	} else if savedRow.ApiKey != "" && prov.APIKey == "" {
		return nil, fmt.Errorf("%w: enter a new API key for the changed connection", errInvalid)
	}
	if prov.APIKey == "" {
		return nil, errInvalid
	}
	if err := prov.HTTPConfig().ValidateCredentials(); err != nil {
		return nil, fmt.Errorf("%w: %w", errInvalid, err)
	}
	encodedConn, err := settings.EncodeConnection(prov.Connection, prov.APIMode)
	if err != nil {
		return nil, err
	}
	cleanedConfigs, err := settings.CleanModelConfigs(prov.API, models, prov.ModelConfigs)
	if err != nil {
		return nil, err
	}
	encodedConfigs, err := settings.MarshalModelConfigs(cleanedConfigs)
	if err != nil {
		return nil, err
	}
	row, err := q.SaveAdminAccountProvider(ctx, sqlc.SaveAdminAccountProviderParams{
		ID: req.ProviderId, OwnerID: user, Name: cmp.Or(prov.Name, savedRow.Name, req.ProviderId),
		Api: prov.API, BaseUrl: prov.BaseURL, ApiKey: prov.APIKey, Models: strings.Join(models, ","),
		CreatedAt: time.Now().UnixMilli(), DirectoryID: prov.DirectoryID,
		Connection: encodedConn, SessionToken: prov.SessionToken,
		ModelConfigs: encodedConfigs, LegacyRoute: prov.LegacyRoute, BuiltinID: prov.LegacyRoute,
	})
	if err != nil {
		return nil, err
	}
	savedConn := settings.DecodeConnection(row.Connection)
	saved := settings.Provider{
		ID: row.ID, Name: row.Name, API: row.Api, APIMode: savedConn.APIMode, BaseURL: row.BaseUrl,
		Models: models, ModelConfigs: settings.ParseModelConfigs(row.ModelConfigs),
		KeySet: row.Column7 != 0, ModelCount: len(models), DirectoryID: row.DirectoryID,
		LegacyRoute: row.LegacyRoute, Connection: savedConn.ProviderConnection,
		SessionTokenSet: row.Column10 != 0,
	}
	h.providerErrors.Delete(row.ID)
	h.refreshAccountProviders(ctx, user)
	h.Changes.PublishFor(user, change.TopicSettings)
	return api.SetProvider200JSONResponse(providerView(saved)), nil
}

func accountRunner(row sqlc.AccountRunnersRow) api.Runner {
	return api.Runner{Id: row.ID, Name: row.Name, Description: optional(row.Description), Kind: api.RunnerKindRunner, Runner: &api.RunnerStatus{}, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
}
func (h *accountHandler) ListRunners(ctx context.Context, _ api.ListRunnersRequestObject) (api.ListRunnersResponseObject, error) {
	user := accountID(ctx)
	rows, err := sqlc.New(h.AccountDB).AccountRunners(ctx, user)
	if err != nil {
		return nil, err
	}
	out := api.ListRunners200JSONResponse{Runners: []api.Runner{}}
	if requester(ctx).role == "admin" {
		host, err := h.Settings.OwnedHostRunners(ctx, user)
		if err != nil {
			return nil, err
		}
		for _, row := range host {
			view, err := h.runnerView(row)
			if err != nil {
				return nil, err
			}
			out.Runners = append(out.Runners, view)
		}
	}
	for _, r := range rows {
		view := accountRunner(r)
		if h.Runners != nil {
			if client, err := h.Runners.PersonalConnection(ctx, user, r.ID); err == nil {
				info := client.Info()
				if h.Runners.CheckPersonalSession(ctx, user, r.ID, client) == nil {
					view.Runner = &api.RunnerStatus{
						Online: true, Os: optional(info.OS), Arch: optional(info.Arch), Version: optional(info.Version),
						CanSelfUpdate: new(info.CanSelfUpdate), SelfUpdateReason: optional(info.SelfUpdateReason),
						ReportsResources: new(info.HasCapability(outbound.CapResources)), Generation: new(client.Generation()),
					}
				}
			}
		}
		out.Runners = append(out.Runners, view)
	}
	return out, nil
}
func validAccountRunner(r *api.RunnerInput) bool {
	return r != nil && r.Kind == api.RunnerKindRunner && strings.TrimSpace(r.Name) != "" && r.Secret == nil && (r.Config == nil || *r.Config == (api.RunnerConfig{})) &&
		utf8.RuneCountInString(strings.TrimSpace(deref(r.Description))) <= 500
}
func (h *accountHandler) CreateRunner(ctx context.Context, req api.CreateRunnerRequestObject) (api.CreateRunnerResponseObject, error) {
	r := req.Body
	if r != nil && memberTargetsLocalRunner(ctx, deref(r.Id)) {
		return nil, account.ErrDenied
	}
	if r != nil && (r.Kind == api.RunnerKindSsh || r.Kind == api.RunnerKindE2b) {
		if requester(ctx).role != "admin" {
			return nil, account.ErrDenied
		}
		in, err := runnerInput(*r)
		if err != nil {
			return nil, err
		}
		row, err := h.Settings.CreateOwnedRunner(ctx, accountID(ctx), in)
		if err != nil {
			return nil, err
		}
		view, err := h.runnerView(row)
		return api.CreateRunner201JSONResponse(view), err
	}
	if !validAccountRunner(r) {
		return nil, errInvalid
	}
	id := cmp.Or(deref(r.Id), strings.ReplaceAll(uuid.NewV7().String(), "-", ""))
	if !resourceSlug.MatchString(id) || len(id) > 32 || id == "local" {
		return nil, errInvalid
	}
	row, err := sqlc.New(h.AccountDB).AddAccountRunner(ctx, sqlc.AddAccountRunnerParams{OwnerID: accountID(ctx), ID: id, Name: strings.TrimSpace(r.Name), Description: strings.TrimSpace(deref(r.Description)), Now: time.Now().UnixMilli()})
	if err != nil {
		return nil, err
	}
	return api.CreateRunner201JSONResponse(accountRunner(sqlc.AccountRunnersRow(row))), nil
}
func (h *accountHandler) UpdateRunner(ctx context.Context, req api.UpdateRunnerRequestObject) (api.UpdateRunnerResponseObject, error) {
	r := req.Body
	if memberTargetsLocalRunner(ctx, req.RunnerId) || r != nil && memberTargetsLocalRunner(ctx, deref(r.Id)) {
		return nil, account.ErrDenied
	}
	if err := h.checkManagedRunnerAccess(ctx, req.RunnerId, false); err != nil {
		return nil, err
	}
	if host, err := h.ownedHostRunner(ctx, req.RunnerId); err != nil {
		return nil, err
	} else if host {
		return h.handler.UpdateRunner(ctx, req)
	}
	if !validAccountRunner(r) || r.Id != nil && *r.Id != req.RunnerId {
		return nil, errInvalid
	}
	var desc *string
	if r.Description != nil {
		trimmed := strings.TrimSpace(*r.Description)
		desc = &trimmed
	}
	row, err := sqlc.New(h.AccountDB).EditAccountRunner(ctx, sqlc.EditAccountRunnerParams{UserID: accountID(ctx), ID: req.RunnerId, Name: strings.TrimSpace(r.Name), Description: nullableText(desc), Now: time.Now().UnixMilli()})
	if err != nil {
		return nil, err
	}
	h.runnerChanged(ctx, req.RunnerId)
	return api.UpdateRunner200JSONResponse(accountRunner(sqlc.AccountRunnersRow(row))), nil
}
