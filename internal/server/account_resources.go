package server

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/change"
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
		out.Instructions, out.MainInstructions, out.WorkInstructions = b.Instructions, b.MainInstructions, b.WorkInstructions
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
	if b == nil || strings.TrimSpace(b.Name) == "" || invalidAccountFallback(b.FallbackProvider, b.FallbackModelId) || b.ThinkingLevel != nil && !b.ThinkingLevel.Valid() {
		return nil, errInvalid
	}
	avatar, err := bot.CleanAvatar(deref(b.Avatar), "", false)
	if err != nil {
		return nil, err
	}
	user := accountID(ctx)
	fallbackProvider, fallbackModel := nullableText(b.FallbackProvider), nullableText(b.FallbackModelId)
	if (fallbackProvider.Valid || fallbackModel.Valid) && fallbackModel.String == "" {
		fallbackProvider, fallbackModel = sql.NullString{Valid: true}, sql.NullString{Valid: true}
	}
	var thinking string
	if b.ThinkingLevel != nil {
		thinking = string(*b.ThinkingLevel)
	}
	row, err := sqlc.New(h.AccountDB).AddAccountBot(ctx, sqlc.AddAccountBotParams{
		ID: uuid.NewV7().String(), OwnerID: user, Name: strings.TrimSpace(b.Name), Avatar: avatar,
		ModelProvider: deref(b.Provider), ModelID: deref(b.ModelId), ThinkingLevel: thinking,
		Instructions: deref(b.Instructions), MainInstructions: deref(b.MainInstructions), WorkInstructions: deref(b.WorkInstructions),
		CreatedAt: time.Now().UnixMilli(), FallbackProvider: fallbackProvider, FallbackModelID: fallbackModel,
	})
	if err != nil {
		return nil, err
	}
	h.Changes.PublishFor(user, change.TopicBots, change.TopicBoard)
	return api.CreateBot201JSONResponse(accountBot(row, user)), nil
}

func invalidAccountFallback(provider, model *string) bool {
	return (deref(provider) == "") != (deref(model) == "")
}

func nullableText(v *string) sql.NullString { return sql.NullString{String: deref(v), Valid: v != nil} }

func (h *accountHandler) UpdateBot(ctx context.Context, req api.UpdateBotRequestObject) (api.UpdateBotResponseObject, error) {
	b := req.Body
	if b == nil || strings.TrimSpace(b.Name) == "" || invalidAccountFallback(b.FallbackProvider, b.FallbackModelId) || b.ThinkingLevel != nil && !b.ThinkingLevel.Valid() {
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
	var runnerID, cwd string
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
			if !host {
				return nil, errInvalid
			}
			if runnerID != "" {
				runnerID = runner.LocalID
			}
			chat, err := h.AccountChat(user)
			if err != nil {
				return nil, err
			}
			cwd, err = chat.LocalBotProject(ctx, req.BotId, *workdir.Path)
			if err != nil {
				return nil, err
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
	row, err := q.EditAccountBot(ctx, sqlc.EditAccountBotParams{
		ID: req.BotId, UserID: user, Name: strings.TrimSpace(b.Name), Provider: b.Provider, Model: b.ModelId,
		Avatar:       avatar,
		Instructions: nullableText(b.Instructions), MainInstructions: nullableText(b.MainInstructions),
		WorkInstructions: nullableText(b.WorkInstructions), FallbackProvider: deref(b.FallbackProvider),
		FallbackModelID: deref(b.FallbackModelId), ThinkingLevel: thinking,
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
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	h.Changes.PublishFor(user, change.TopicBots, change.TopicBoard)
	return api.UpdateBot200JSONResponse(accountBot(row, user)), nil
}

func (h *accountHandler) GetSettings(ctx context.Context, _ api.GetSettingsRequestObject) (api.GetSettingsResponseObject, error) {
	q := sqlc.New(h.AccountDB)
	user := accountID(ctx)
	rows, err := q.OwnHTTPProviders(ctx, user)
	if err != nil {
		return nil, err
	}
	out := api.GetSettings200JSONResponse{Providers: []api.Provider{}, ProviderGroups: []api.ProviderGroup{}, Builtins: []api.ProviderInfo{}, Apis: map[string]string{}}
	for id, name := range settings.APIs {
		if id == "openai-completions" || id == "openai-responses" || id == "anthropic-messages" {
			out.Apis[id] = name
		}
	}
	for _, p := range rows {
		var models []string
		if p.Models != "" {
			models = strings.Split(p.Models, ",")
		}
		out.Providers = append(out.Providers, providerView(settings.Provider{ID: p.ID, API: p.Api, Name: p.Name, BaseURL: p.BaseUrl, Models: models, ModelCount: len(models), KeySet: p.HasKey != 0}))
	}
	personalCLI, err := q.ListAccountCLIProviders(ctx, user)
	if err != nil {
		return nil, err
	}
	for _, p := range personalCLI {
		models := strings.Split(p.Models, ",")
		out.Providers = append(out.Providers, providerView(settings.Provider{
			ID: p.ID, API: "oar", Name: p.Name, Args: p.Args, RunnerID: p.RunnerID, Models: models, ModelCount: len(models),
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
	if p == nil || !resourceSlug.MatchString(req.ProviderId) || p.ModelConfigs != nil ||
		deref(p.DirectoryId) != "" || deref(p.SessionToken) != "" || p.Connection != nil && *p.Connection != (engine.ProviderConnection{}) {
		return nil, errInvalid
	}
	for _, model := range derefSlice(p.Models) {
		if model == "" || strings.Contains(model, ",") || strings.TrimSpace(model) != model {
			return nil, errInvalid
		}
	}
	if p.Api == "oar" {
		return h.savePersonalCLIProvider(ctx, req)
	}
	if len(derefSlice(p.Models)) == 0 {
		return nil, errInvalid
	}
	raw := strings.TrimSpace(deref(p.BaseUrl))
	if !account.ValidHTTPProvider(p.Api, raw) || deref(p.Command) != "" || deref(p.Args) != "" || deref(p.RunnerId) != "" {
		return nil, errInvalid
	}
	key := strings.TrimSpace(deref(p.ApiKey))
	if strings.HasPrefix(key, "op://") {
		return nil, errInvalid
	}
	row, err := sqlc.New(h.AccountDB).SaveAccountProvider(ctx, sqlc.SaveAccountProviderParams{ID: req.ProviderId, OwnerID: accountID(ctx), Name: cmp.Or(strings.TrimSpace(deref(p.Name)), req.ProviderId), Api: p.Api, BaseUrl: raw, ApiKey: key, Models: strings.Join(*p.Models, ","), CreatedAt: time.Now().UnixMilli()})
	if constraint, ok := errors.AsType[*sqlite.Error](err); ok && constraint.Code() == sqlite3.SQLITE_CONSTRAINT_TRIGGER {
		return api.SetProviderdefaultJSONResponse{
			StatusCode: http.StatusConflict,
			Body:       api.Error{Error: "Revoke all grants before changing the provider endpoint or protocol."},
		}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.SetProvider200JSONResponse(providerView(settings.Provider{ID: row.ID, Name: row.Name, API: row.Api, BaseURL: row.BaseUrl, Models: *p.Models, KeySet: row.Column6 != 0, ModelCount: len(*p.Models)})), nil
}

func accountRunner(row sqlc.AccountRunnersRow) api.Runner {
	return api.Runner{Id: row.ID, Name: row.Name, Description: optional(row.Description), Kind: api.RunnerKindRunner, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
}
func (h *accountHandler) ListRunners(ctx context.Context, _ api.ListRunnersRequestObject) (api.ListRunnersResponseObject, error) {
	user := accountID(ctx)
	rows, err := sqlc.New(h.AccountDB).AccountRunners(ctx, user)
	if err != nil {
		return nil, err
	}
	out := api.ListRunners200JSONResponse{Runners: []api.Runner{}}
	for _, r := range rows {
		view := accountRunner(r)
		if h.Runners != nil {
			if client, err := h.Runners.PersonalConnection(ctx, user, r.ID); err == nil {
				info := client.Info()
				if h.Runners.CheckPersonalSession(ctx, user, r.ID, client) == nil {
					view.Runner = &api.RunnerStatus{
						Online: true, Os: optional(info.OS), Arch: optional(info.Arch), Version: optional(info.Version),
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
	return r != nil && r.Kind == api.RunnerKindRunner && strings.TrimSpace(r.Name) != "" && r.Secret == nil && r.Config == nil
}
func (h *accountHandler) CreateRunner(ctx context.Context, req api.CreateRunnerRequestObject) (api.CreateRunnerResponseObject, error) {
	r := req.Body
	if r != nil && memberTargetsLocalRunner(ctx, deref(r.Id)) {
		return nil, account.ErrDenied
	}
	if !validAccountRunner(r) {
		return nil, errInvalid
	}
	id := cmp.Or(deref(r.Id), strings.ReplaceAll(uuid.NewV7().String(), "-", ""))
	if !resourceSlug.MatchString(id) || len(id) > 32 || id == "local" {
		return nil, errInvalid
	}
	row, err := sqlc.New(h.AccountDB).AddAccountRunner(ctx, sqlc.AddAccountRunnerParams{OwnerID: accountID(ctx), ID: id, Name: strings.TrimSpace(r.Name), Description: deref(r.Description), Now: time.Now().UnixMilli()})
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
	if !validAccountRunner(r) || r.Id != nil && *r.Id != req.RunnerId {
		return nil, errInvalid
	}
	row, err := sqlc.New(h.AccountDB).EditAccountRunner(ctx, sqlc.EditAccountRunnerParams{UserID: accountID(ctx), ID: req.RunnerId, Name: strings.TrimSpace(r.Name), Description: nullableText(r.Description), Now: time.Now().UnixMilli()})
	if err != nil {
		return nil, err
	}
	return api.UpdateRunner200JSONResponse(accountRunner(sqlc.AccountRunnersRow(row))), nil
}
