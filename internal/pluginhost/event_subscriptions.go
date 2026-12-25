package pluginhost

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"math"
	"strings"
	"unicode/utf8"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/event"
)

func (s *Service) ListEventSubscriptions(ctx context.Context, _ api.ListEventSubscriptionsRequestObject) (api.ListEventSubscriptionsResponseObject, error) {
	out := api.EventSubscriptionList{Events: []api.EventSubscription{}}
	if s == nil {
		return api.ListEventSubscriptions200JSONResponse(out), nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.q.ListEventSubscriptions(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		subscription, err := s.subscriptionView(ctx, row)
		if err != nil {
			return nil, err
		}
		out.Events = append(out.Events, subscription)
	}
	return api.ListEventSubscriptions200JSONResponse(out), nil
}

func (s *Service) GetEventSubscription(ctx context.Context, req api.GetEventSubscriptionRequestObject) (api.GetEventSubscriptionResponseObject, error) {
	view, err := s.EventSubscription(ctx, req.SubscriptionId)
	return api.GetEventSubscription200JSONResponse(view), err
}

func (s *Service) EventSubscription(ctx context.Context, id string) (api.EventSubscription, error) {
	if s == nil {
		return api.EventSubscription{}, sql.ErrNoRows
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	row, err := s.q.GetEventSubscription(ctx, id)
	if err != nil {
		return api.EventSubscription{}, err
	}
	return s.subscriptionView(ctx, row)
}

func (s *Service) subscriptionView(ctx context.Context, row sqlc.EventSubscription) (api.EventSubscription, error) {
	config, err := decodeConfig(row.Config)
	if err != nil {
		return api.EventSubscription{}, err
	}
	view := api.EventSubscription{
		Id: row.ID, Plugin: row.PluginName, BotId: row.BotID, Name: row.Name, Config: config,
		Enabled: row.Enabled != 0, ConfiguredSecrets: []string{},
		Processing: api.EventSubscriptionProcessing{Mode: api.EventSubscriptionProcessingMode(row.Mode)},
	}
	if row.PluginName == "rss" {
		count, err := s.q.ArticleCount(ctx, row.ID)
		if err != nil {
			return view, err
		}
		view.ArticleCount = new(int(count))
	}
	if row.Mode == "scheduled" {
		view.Processing.IntervalSeconds = new(int(row.IntervalSeconds))
	}
	if row.LastRun.Valid {
		view.LastRun = new(row.LastRun.Int64)
	}
	view.LastError = optionalText(row.LastError)
	conv, err := s.q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{BotID: row.BotID, ChannelKey: "event:" + row.ID})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return view, err
	}
	view.SessionId = conv.ID
	if row.NotifyBotID.Valid {
		view.Processing.NotifyBotId = new(row.NotifyBotID.String)
		conv, err = s.deliverySession(ctx, row)
		if err != nil {
			return view, err
		}
	}
	plugin, err := s.q.GetInstalledPlugin(ctx, row.PluginName)
	if err != nil {
		return view, err
	}
	pkg := s.plugin(row.PluginName)
	if pkg == nil || pkg.view.Manifest.Events == nil {
		return view, nil
	}
	m := pkg.view.Manifest
	if m.Events.Webhook != nil {
		view.HookPath = new("/hooks/events/" + row.ID)
	}
	secrets, err := s.subscriptionSecrets(ctx, row.ID)
	if err != nil {
		return view, err
	}
	view.ConfiguredSecrets = configuredSecrets(m.Events.Config.Secrets, secrets)
	batch, err := s.q.GetOpenEventSubscriptionBatch(ctx, row.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return view, err
	}
	switch {
	case row.Mode != "collect" && (row.Enabled == 0 || plugin.Enabled == 0):
		view.ProcessingStatus = new(api.EventSubscriptionProcessingStatus("paused"))
	case batch.LastError != "":
		view.ProcessingStatus = new(api.EventSubscriptionProcessingStatus("failed"))
		view.ProcessingReason = new(batch.LastError)
	case row.Mode != "collect" && s.EventSessionModelReady != nil && s.EventSessionModelReady(ctx, conv.BotID, conv.ID) != nil:
		view.ProcessingStatus = new(api.EventSubscriptionProcessingStatus("paused"))
		view.ProcessingReason = new("Sorting requires an available native API model. Intake continues.")
	}
	return view, nil
}

func (s *Service) CreateEventSubscription(ctx context.Context, req api.CreateEventSubscriptionRequestObject) (api.CreateEventSubscriptionResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("Event subscription settings are required")
	}
	body := req.Body
	input := api.EventSubscriptionSettings{Name: body.Name, Enabled: body.Enabled, Config: body.Config, Processing: body.Processing}
	var items []feedEntry
	if body.Plugin == "rss" && s.builtins["rss"] != nil && input.Name == "" {
		name, err := s.feedName(ctx, input.Config, &items)
		if err != nil {
			return nil, err
		}
		input.Name = name
	}
	view, err := s.saveSubscription(ctx, body.Plugin, body.BotId, "", input, body.ActivateBuiltin != nil && *body.ActivateBuiltin, items)
	return api.CreateEventSubscription201JSONResponse(view), err
}

func (s *Service) UpdateEventSubscription(ctx context.Context, req api.UpdateEventSubscriptionRequestObject) (api.UpdateEventSubscriptionResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("Event subscription settings are required")
	}
	view, err := s.saveSubscription(ctx, "", "", req.SubscriptionId, *req.Body, false, nil)
	return api.UpdateEventSubscription200JSONResponse(view), err
}

func processingSettings(settings *api.EventSubscriptionProcessing) (string, int64, error) {
	if settings == nil {
		return "collect", 0, nil
	}
	mode := string(settings.Mode)
	switch mode {
	case "collect", "realtime":
		if settings.IntervalSeconds == nil {
			return mode, 0, nil
		}
	case "scheduled":
		if interval := settings.IntervalSeconds; interval != nil && *interval >= 1 && *interval <= math.MaxInt32 {
			return mode, int64(*interval), nil
		}
	}
	return "", 0, invalid("select collect, realtime, or scheduled processing with a positive interval in seconds")
}

func (s *Service) saveSubscription(ctx context.Context, plugin, botID, id string, settings api.EventSubscriptionSettings, activateBuiltin bool, items []feedEntry) (api.EventSubscription, error) {
	var baseline []sqlc.SaveArticleParams
	var newID string
	if id == "" {
		newID = uuid.NewV4().String()
		if items != nil {
			var err error
			baseline, err = s.articles(ctx, sqlc.EventSubscription{ID: newID, BotID: botID}, items)
			if err != nil {
				return api.EventSubscription{}, err
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out api.EventSubscription
	var previous sqlc.EventSubscription
	var pluginEnabled int64
	enableBuiltin := activateBuiltin && settings.Enabled
	if id != "" {
		row, err := s.q.GetEventSubscription(ctx, id)
		if err != nil {
			return out, err
		}
		previous = row
		plugin, botID = row.PluginName, row.BotID
		enableBuiltin = row.Enabled == 0 && settings.Enabled && s.builtins[plugin] != nil
	}
	if activateBuiltin {
		if s.builtins[plugin] == nil {
			return out, invalid("only built-in plugins support automatic activation")
		}
	} else {
		installed, err := s.q.GetInstalledPlugin(ctx, plugin)
		if err != nil {
			return out, err
		}
		pluginEnabled = installed.Enabled
		if id == "" && installed.Enabled == 0 {
			return out, invalid("enable the plugin in Plugins before adding an Event")
		}
	}
	pkg := s.plugin(plugin)
	if pkg == nil || pkg.view.Manifest.Events == nil {
		return out, invalid("plugin has no loaded Events module")
	}
	m := pkg.view.Manifest
	settings.Name = strings.TrimSpace(settings.Name)
	if settings.Name == "" || utf8.RuneCountInString(settings.Name) > 160 || botID == "" {
		return out, invalid("enter a subscription name up to 160 characters and select a Bot")
	}
	if err := checkConfig(m.Events.Config.Schema, settings.Config); err != nil {
		return out, invalid(err.Error())
	}
	var emailAccount mailAccount
	if pkg == s.builtins["email"] {
		account, err := mailConfig(settings.Config)
		if err != nil {
			return out, err
		}
		emailAccount = account
		if id != "" {
			var prior mailAccount
			if json.Unmarshal([]byte(previous.Config), &prior) != nil || prior != account {
				return out, invalid("Create a new subscription to change the mail account or servers.")
			}
		}
	}
	if pkg == s.builtins["rss"] {
		if _, err := configuredFeedURL(settings.Config); err != nil {
			return out, invalid(err.Error())
		}
	}
	if id == "" && pkg == s.builtins["rss"] {
		rows, err := s.q.ListPluginEventSubscriptions(ctx, plugin)
		if err != nil {
			return out, err
		}
		for _, r := range rows {
			cfg, err := decodeConfig(r.Config)
			if err != nil {
				return out, err
			}
			if r.BotID == botID && cfg["url"] == settings.Config["url"] {
				return out, invalid("this Bot already subscribes to the feed")
			}
		}
	}
	mode, interval, err := processingSettings(settings.Processing)
	if err != nil {
		return out, err
	}
	var target sql.NullString
	if settings.Processing != nil && settings.Processing.NotifyBotId != nil {
		dest := *settings.Processing.NotifyBotId
		if pkg != s.builtins["rss"] || mode != "realtime" || dest == "" {
			return out, invalid("select a Bot for immediate feed notifications")
		}
		if dest != botID {
			target = sql.NullString{String: dest, Valid: true}
		}
	} else if mode == "realtime" {
		if pkg == s.builtins["rss"] && previous.Mode == "collect" {
			return out, invalid("select a Bot for immediate feed notifications")
		}
		// Older editors have no target field. Preserve their existing delivery route.
		target = previous.NotifyBotID
	}
	config, err := json.Marshal(settings.Config)
	if err != nil {
		return out, err
	}
	var quietBoundary *mailBoundary
	if pkg == s.builtins["email"] && id != "" {
		wasNotifying := previous.Enabled != 0 && previous.Mode != "collect"
		notifying := settings.Enabled && mode != "collect"
		if !wasNotifying && notifying {
			if pluginEnabled == 0 && !enableBuiltin {
				return out, invalid("enable the email plugin before turning on notifications")
			}
			boundary, err := s.probeMailBoundary(ctx, previous, pluginEnabled, emailAccount)
			if err != nil {
				return out, err
			}
			quietBoundary = &boundary
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if target.Valid {
		if err := q.LockBotWriter(ctx); err != nil {
			return out, err
		}
		exists, err := q.BotExists(ctx, target.String)
		if err != nil {
			return out, err
		}
		if !exists {
			return out, invalid("select an existing notification Bot")
		}
	}
	var subscription sqlc.EventSubscription
	if id == "" {
		if err := q.LockBotWriter(ctx); err != nil {
			return out, err
		}
		exists, err := q.BotExists(ctx, botID)
		if err != nil {
			return out, err
		}
		if !exists {
			return out, invalid("select an existing Bot")
		}
		// A failed save must not resume other subscriptions.
		if activateBuiltin {
			if items != nil {
				installed, err := q.GetInstalledPlugin(ctx, plugin)
				if err == nil && installed.Enabled == 0 {
					return out, invalid("enable the plugin before subscribing")
				}
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return out, err
				}
			}
			if _, err := q.EnsureInstalledPlugin(ctx, plugin); err != nil {
				return out, err
			}
		}
		id = newID
		subscription, err = q.CreateEventSubscription(ctx, sqlc.CreateEventSubscriptionParams{
			ID: id, PluginName: plugin, Name: settings.Name, Enabled: flag(settings.Enabled),
			Config: string(config), BotID: botID, Mode: mode, IntervalSeconds: interval, NotifyBotID: target,
		})
		if err != nil {
			return out, err
		}
		if items != nil && settings.Enabled {
			keys := make([]string, 0, len(items))
			for _, item := range items {
				keys = append(keys, item.Key)
			}
			cursor, err := json.Marshal(keys)
			if err != nil {
				return out, err
			}
			subscription.PollCursor = sql.NullString{String: string(cursor), Valid: true}
			subscription.LastRun = sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}
			if err := affected(q.FinishPluginPoll(ctx, sqlc.FinishPluginPollParams{ID: id, SubscriptionGeneration: subscription.Generation, PollCursor: subscription.PollCursor, LastRun: subscription.LastRun})); err != nil {
				return out, err
			}
			for _, article := range baseline {
				if err := q.SaveArticle(ctx, article); err != nil {
					return out, err
				}
			}
		}
		if _, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{
			BotID: botID, ChannelKey: "event:" + id, Title: settings.Name, CreatedAt: s.now().UnixMilli(),
		}); err != nil {
			return out, err
		}
	} else {
		mailChanged := pkg == s.builtins["email"] && (previous.Mode == "collect") != (mode == "collect")
		feedChanged := pkg == s.builtins["rss"] && (target != previous.NotifyBotID || previous.Mode == "collect" && mode == "realtime" || previous.Mode == "realtime" && mode == "collect")
		if mailChanged || feedChanged {
			// Never retry a frozen batch under another Bot or replay a collection gap.
			if err := q.RetireNotificationBatch(ctx, sqlc.RetireNotificationBatchParams{SubscriptionID: id, Now: sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}}); err != nil {
				return out, err
			}
			if err := q.SkipCollectedHistory(ctx, sql.NullString{String: id, Valid: true}); err != nil {
				return out, err
			}
		}
		subscription, err = q.UpdateEventSubscription(ctx, sqlc.UpdateEventSubscriptionParams{
			ID: id, BotID: botID, Name: settings.Name, Enabled: flag(settings.Enabled), Config: string(config),
			Mode: mode, IntervalSeconds: interval, NotifyBotID: target,
		})
		if err != nil {
			return out, err
		}
		if quietBoundary != nil {
			// A collect poll can advance the cursor during the IMAP probe.
			cursor, err := quietMailCursor(subscription.PollCursor, *quietBoundary)
			if err != nil {
				return out, err
			}
			if err := affected(q.SetEventSubscriptionPollCursor(ctx, sqlc.SetEventSubscriptionPollCursorParams{ID: id, PollCursor: cursor})); err != nil {
				return out, err
			}
		}
	}
	if target.Valid {
		if _, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: target.String, ChannelKey: db.EventChannel(id, botID, target.String), Title: settings.Name, CreatedAt: s.now().UnixMilli()}); err != nil {
			return out, err
		}
	}
	// Only a new enabled subscription or an explicit off-to-on edit can resume other Bots.
	if enableBuiltin {
		if err := affected(q.SetPluginEnabled(ctx, sqlc.SetPluginEnabledParams{Name: plugin, Enabled: 1})); err != nil {
			return out, err
		}
	}
	if err := tx.Commit(); err != nil {
		return out, err
	}
	if enableBuiltin && m.Tools != nil {
		s.notifyTools(ctx, plugin)
	}
	return s.subscriptionView(ctx, subscription)
}

// probeMailBoundary drops the caller's write lock for IMAP and returns with it held.
func (s *Service) probeMailBoundary(ctx context.Context, previous sqlc.EventSubscription, pluginEnabled int64, account mailAccount) (mailBoundary, error) {
	secrets, err := s.subscriptionSecrets(ctx, previous.ID)
	if err != nil {
		return mailBoundary{}, err
	}
	password := secrets["password"]
	if password == "" {
		return mailBoundary{}, invalid("set the mailbox password before enabling notifications")
	}
	boundary, err := func() (mailBoundary, error) {
		s.mu.Unlock()
		defer s.mu.Lock()
		return s.readMailBoundary(ctx, account, password)
	}()
	if err != nil {
		return mailBoundary{}, invalid("cannot read the mailbox before enabling notifications")
	}
	current, err := s.q.GetEventSubscription(ctx, previous.ID)
	if err != nil {
		return mailBoundary{}, err
	}
	if current.Generation != previous.Generation || current.Enabled != previous.Enabled || current.Mode != previous.Mode ||
		current.PluginName != previous.PluginName || current.BotID != previous.BotID || current.Config != previous.Config {
		return mailBoundary{}, ErrConflict
	}
	installed, err := s.q.GetInstalledPlugin(ctx, current.PluginName)
	if err != nil {
		return mailBoundary{}, err
	}
	secrets, err = s.subscriptionSecrets(ctx, current.ID)
	if err != nil {
		return mailBoundary{}, err
	}
	if installed.Enabled != pluginEnabled || secrets["password"] != password {
		return mailBoundary{}, ErrConflict
	}
	return boundary, nil
}

func (s *Service) DeleteEventSubscription(ctx context.Context, req api.DeleteEventSubscriptionRequestObject) (api.DeleteEventSubscriptionResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.commitWithCredentials(ctx, map[string]*string{credentialName(req.SubscriptionId): nil}, func(q *sqlc.Queries) error {
		return affected(q.DeleteEventSubscription(ctx, req.SubscriptionId))
	})
	return api.DeleteEventSubscription204Response{}, err
}

func (s *Service) SetEventSubscriptionSecret(ctx context.Context, req api.SetEventSubscriptionSecretRequestObject) (api.SetEventSubscriptionSecretResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, err := s.q.GetEventSubscription(ctx, req.SubscriptionId)
	if err != nil {
		return nil, err
	}
	pkg := s.plugin(row.PluginName)
	if pkg == nil || pkg.view.Manifest.Events == nil {
		return nil, invalid("plugin has no loaded Events module")
	}
	m := pkg.view.Manifest
	err = s.setCredential(ctx, credentialName(row.ID), m.Events.Config.Secrets, req.Secret, req.Body, func(q *sqlc.Queries) error {
		return q.BumpPluginEventSubscription(ctx, row.ID)
	})
	return api.SetEventSubscriptionSecret204Response{}, err
}

func (s *Service) GetEventSubscriptionPreferences(ctx context.Context, req api.GetEventSubscriptionPreferencesRequestObject) (api.GetEventSubscriptionPreferencesResponseObject, error) {
	if s == nil {
		return nil, sql.ErrNoRows
	}
	row, err := s.q.GetEventSubscription(ctx, req.SubscriptionId)
	return api.GetEventSubscriptionPreferences200JSONResponse{Text: row.Preferences}, err
}

func (s *Service) SetEventSubscriptionPreferences(ctx context.Context, req api.SetEventSubscriptionPreferencesRequestObject) (api.SetEventSubscriptionPreferencesResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil || utf8.RuneCountInString(req.Body.Text) > 8000 || strings.ContainsRune(req.Body.Text, 0) {
		return nil, invalid("preferences must contain at most 8000 characters")
	}
	err := affected(s.q.SetEventSubscriptionPreferences(ctx, sqlc.SetEventSubscriptionPreferencesParams{ID: req.SubscriptionId, Preferences: req.Body.Text}))
	return api.SetEventSubscriptionPreferences200JSONResponse(*req.Body), err
}

func optionalText(value string) *string {
	if value == "" {
		return nil
	}
	return new(value)
}

func eventDeliveryData(e event.Event) api.EventDeliveryData {
	out := api.EventDeliveryData{
		ChangeKey: e.ChangeKey, OccurredAt: e.OccurredAt, Type: e.Type,
		Revision: optionalText(e.Revision), Title: optionalText(e.Title), Summary: optionalText(e.Summary), Url: optionalText(e.URL),
	}
	out.Objects = make([]struct {
		Key  string `json:"key"`
		Type string `json:"type"`
	}, 0, len(e.Objects))
	for _, object := range e.Objects {
		out.Objects = append(out.Objects, struct {
			Key  string `json:"key"`
			Type string `json:"type"`
		}{Key: object.Key, Type: object.Type})
	}
	if e.AuthorLogin != "" || e.AuthorAssociation != "" {
		out.Author = &struct {
			Association *string `json:"association,omitempty"`
			Login       *string `json:"login,omitempty"`
		}{Association: optionalText(e.AuthorAssociation), Login: optionalText(e.AuthorLogin)}
	}
	return out
}

func (s *Service) ListEventDeliveries(ctx context.Context, req api.ListEventDeliveriesRequestObject) (api.ListEventDeliveriesResponseObject, error) {
	if _, err := s.EventSubscriptionSession(ctx, req.SubscriptionId); err != nil {
		return nil, err
	}
	before, limit := int64(math.MaxInt64), 50
	if req.Params.BeforeSeq != nil {
		before = *req.Params.BeforeSeq
	}
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	if limit < 1 || limit > 100 || before < 1 {
		return nil, invalid("invalid delivery history page")
	}
	rows, err := s.q.ListEventSubscriptionEventHistory(ctx, sqlc.ListEventSubscriptionEventHistoryParams{
		SubscriptionID: sql.NullString{String: req.SubscriptionId, Valid: true}, BeforeSeq: before, MaxRows: int64(limit + 1),
	})
	if err != nil {
		return nil, err
	}
	out := api.EventDeliveryPage{Events: []api.EventDelivery{}}
	if len(rows) > limit {
		out.NextBeforeSeq = new(rows[limit-1].ReceivedSeq.Int64)
		rows = rows[:limit]
	}
	for _, row := range rows {
		var objects []event.Object
		if err := json.Unmarshal([]byte(row.Objects), &objects); err != nil {
			return nil, err
		}
		item := eventDeliveryData(event.Event{
			ChangeKey: row.ChangeKey.String, Type: row.EventType, Objects: objects, Revision: row.Revision,
			Title: row.Title, Summary: row.Summary, URL: row.SourceUrl, OccurredAt: row.OccurredAt,
			AuthorLogin: row.AuthorLogin, AuthorAssociation: row.AuthorAssociation,
		})
		out.Events = append(out.Events, api.EventDelivery{
			Id: row.ID, Namespace: row.Namespace, ReceiveSeq: row.ReceivedSeq.Int64, ReceivedAt: row.ReceivedAt,
			ChangeKey: item.ChangeKey, Type: item.Type, Objects: item.Objects, Revision: item.Revision,
			Title: item.Title, Summary: item.Summary, Url: item.Url, OccurredAt: item.OccurredAt, Author: item.Author,
		})
	}
	return api.ListEventDeliveries200JSONResponse(out), nil
}

func (s *Service) PreviewEventSubscription(ctx context.Context, req api.PreviewEventSubscriptionRequestObject) (api.PreviewEventSubscriptionResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	row, err := s.readSubscriptionState(ctx, req.SubscriptionId)
	if err != nil {
		return nil, err
	}
	m := row.pkg.view.Manifest
	if m.Events == nil || m.Events.Poll == nil {
		return nil, invalid("Event preview requires a poll handler")
	}
	effect, err := s.runPoll(ctx, row, row.Subscription.PollCursor, true)
	if err != nil {
		return nil, err
	}
	entries, err := normalizeAll(effect.Events, row.Subscription, "")
	if err != nil {
		return nil, invalid(err.Error())
	}
	out := api.EventSubscriptionPreview{Events: make([]api.EventDeliveryData, 0, len(entries))}
	for _, e := range entries {
		out.Events = append(out.Events, eventDeliveryData(e))
	}
	return api.PreviewEventSubscription200JSONResponse(out), nil
}

// EventSubscriptionSession resolves an existing Event Session, including one whose subscription was deleted.
func (s *Service) EventSubscriptionSession(ctx context.Context, id string) (api.EventSubscriptionSession, error) {
	if s == nil {
		return api.EventSubscriptionSession{}, sql.ErrNoRows
	}
	if _, err := uuid.Parse(id); err != nil {
		return api.EventSubscriptionSession{}, sql.ErrNoRows
	}
	row, err := s.q.GetEventSubscription(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return api.EventSubscriptionSession{}, err
	}
	if row.NotifyBotID.Valid {
		conv, err := s.deliverySession(ctx, row)
		return api.EventSubscriptionSession{BotId: conv.BotID, SessionId: conv.ID}, err
	}
	conv, err := s.q.GetEventSubscriptionEventSession(ctx, id)
	return api.EventSubscriptionSession{BotId: conv.BotID, SessionId: conv.ID, ReadOnly: row.ID == ""}, err
}

func (s *Service) deliverySession(ctx context.Context, row sqlc.EventSubscription) (sqlc.Session, error) {
	return s.q.GetSessionByKey(ctx, sqlc.GetSessionByKeyParams{BotID: row.NotifyBotID.String, ChannelKey: db.EventChannel(row.ID, row.BotID, row.NotifyBotID.String)})
}
