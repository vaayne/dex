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
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/event"
)

func (s *Service) ListSources(ctx context.Context, _ api.ListSourcesRequestObject) (api.ListSourcesResponseObject, error) {
	out := api.SourceList{Sources: []api.Source{}}
	if s == nil {
		return api.ListSources200JSONResponse(out), nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.q.ListSources(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		source, err := s.sourceView(ctx, row)
		if err != nil {
			return nil, err
		}
		out.Sources = append(out.Sources, source)
	}
	return api.ListSources200JSONResponse(out), nil
}

func (s *Service) GetSource(ctx context.Context, req api.GetSourceRequestObject) (api.GetSourceResponseObject, error) {
	view, err := s.Source(ctx, req.SourceId)
	return api.GetSource200JSONResponse(view), err
}

func (s *Service) Source(ctx context.Context, id string) (api.Source, error) {
	if s == nil {
		return api.Source{}, sql.ErrNoRows
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	row, err := s.q.GetSource(ctx, id)
	if err != nil {
		return api.Source{}, err
	}
	return s.sourceView(ctx, row)
}

func (s *Service) sourceView(ctx context.Context, row sqlc.Source) (api.Source, error) {
	config, err := decodeConfig(row.Config)
	if err != nil {
		return api.Source{}, err
	}
	view := api.Source{
		Id: row.ID, Plugin: row.PluginName, BotId: row.BotID, Name: row.Name, Config: config,
		Enabled: row.Enabled != 0, ConfiguredSecrets: []string{},
		Processing: api.SourceProcessing{Mode: api.SourceProcessingMode(row.Mode)},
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
	plugin, err := s.q.GetInstalledPlugin(ctx, row.PluginName)
	if err != nil {
		return view, err
	}
	m, err := parseManifest([]byte(plugin.Manifest))
	if err != nil {
		return view, err
	}
	if m.Sources == nil {
		return view, nil
	}
	if m.Sources.Webhook != nil {
		view.HookPath = new("/hooks/sources/" + row.ID)
	}
	secrets, err := s.sourceSecrets(ctx, row.ID)
	if err != nil {
		return view, err
	}
	view.ConfiguredSecrets = configuredSecrets(m.Sources.Config.Secrets, secrets)
	batch, err := s.q.GetOpenSourceBatch(ctx, row.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return view, err
	}
	switch {
	case row.Mode != "collect" && (row.Enabled == 0 || plugin.SourcesEnabled == 0):
		view.ProcessingStatus = new(api.SourceProcessingStatus("paused"))
	case batch.LastError != "":
		view.ProcessingStatus = new(api.SourceProcessingStatus("failed"))
		view.ProcessingReason = new(batch.LastError)
	case row.Mode != "collect" && s.EventSessionModelReady != nil && s.EventSessionModelReady(ctx, row.BotID, conv.ID) != nil:
		view.ProcessingStatus = new(api.SourceProcessingStatus("paused"))
		view.ProcessingReason = new("Sorting requires an available native API model. Intake continues.")
	}
	return view, nil
}

func (s *Service) CreateSource(ctx context.Context, req api.CreateSourceRequestObject) (api.CreateSourceResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("Source settings are required")
	}
	body := req.Body
	input := api.SourceSettings{Name: body.Name, Enabled: body.Enabled, Config: body.Config, Processing: body.Processing}
	view, err := s.saveSource(ctx, body.Plugin, body.BotId, "", input)
	return api.CreateSource201JSONResponse(view), err
}

func (s *Service) UpdateSource(ctx context.Context, req api.UpdateSourceRequestObject) (api.UpdateSourceResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, invalid("Source settings are required")
	}
	view, err := s.saveSource(ctx, "", "", req.SourceId, *req.Body)
	return api.UpdateSource200JSONResponse(view), err
}

func processingSettings(settings *api.SourceProcessing) (string, int64, error) {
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

func (s *Service) saveSource(ctx context.Context, plugin, botID, id string, settings api.SourceSettings) (api.Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out api.Source
	if id != "" {
		row, err := s.q.GetSource(ctx, id)
		if err != nil {
			return out, err
		}
		plugin, botID = row.PluginName, row.BotID
	}
	row, err := s.q.GetInstalledPlugin(ctx, plugin)
	if err != nil {
		return out, err
	}
	m, err := parseManifest([]byte(row.Manifest))
	if err != nil {
		return out, err
	}
	if m.Sources == nil {
		return out, invalid("plugin has no Sources module")
	}
	settings.Name = strings.TrimSpace(settings.Name)
	if settings.Name == "" || utf8.RuneCountInString(settings.Name) > 160 || botID == "" {
		return out, invalid("enter a Source name up to 160 characters and select a Bot")
	}
	if err := checkConfig(m.Sources.Config.Schema, settings.Config); err != nil {
		return out, invalid(err.Error())
	}
	if pkg, ok := s.builtins["rss"]; ok && row.Name == "rss" && pkg.view.Digest == row.Digest {
		if _, err := configuredFeedURL(settings.Config); err != nil {
			return out, invalid(err.Error())
		}
	}
	mode, interval, err := processingSettings(settings.Processing)
	if err != nil {
		return out, err
	}
	config, err := json.Marshal(settings.Config)
	if err != nil {
		return out, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	var source sqlc.Source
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
		id = uuid.NewV4().String()
		source, err = q.CreateSource(ctx, sqlc.CreateSourceParams{
			ID: id, PluginName: plugin, Name: settings.Name, Enabled: flag(settings.Enabled),
			Config: string(config), BotID: botID, Mode: mode, IntervalSeconds: interval,
		})
		if err != nil {
			return out, err
		}
		if _, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{
			BotID: botID, ChannelKey: "event:" + id, Title: settings.Name, CreatedAt: s.now().UnixMilli(),
		}); err != nil {
			return out, err
		}
	} else {
		source, err = q.UpdateSource(ctx, sqlc.UpdateSourceParams{
			ID: id, BotID: botID, Name: settings.Name, Enabled: flag(settings.Enabled), Config: string(config),
			Mode: mode, IntervalSeconds: interval,
		})
		if err != nil {
			return out, err
		}
	}
	if err := tx.Commit(); err != nil {
		return out, err
	}
	return s.sourceView(ctx, source)
}

func (s *Service) DeleteSource(ctx context.Context, req api.DeleteSourceRequestObject) (api.DeleteSourceResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.commitWithCredentials(ctx, map[string]*string{credentialName(req.SourceId): nil}, func(q *sqlc.Queries) error {
		return affected(q.DeleteSource(ctx, req.SourceId))
	})
	return api.DeleteSource204Response{}, err
}

func (s *Service) SetSourceSecret(ctx context.Context, req api.SetSourceSecretRequestObject) (api.SetSourceSecretResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, err := s.q.GetSource(ctx, req.SourceId)
	if err != nil {
		return nil, err
	}
	plugin, err := s.q.GetInstalledPlugin(ctx, row.PluginName)
	if err != nil {
		return nil, err
	}
	m, err := parseManifest([]byte(plugin.Manifest))
	if err != nil {
		return nil, err
	}
	if m.Sources == nil {
		return nil, invalid("plugin has no Sources module")
	}
	err = s.setCredential(ctx, credentialName(row.ID), m.Sources.Config.Secrets, req.Secret, req.Body, func(q *sqlc.Queries) error {
		return q.BumpPluginSource(ctx, row.ID)
	})
	return api.SetSourceSecret204Response{}, err
}

func (s *Service) GetSourcePreferences(ctx context.Context, req api.GetSourcePreferencesRequestObject) (api.GetSourcePreferencesResponseObject, error) {
	if s == nil {
		return nil, sql.ErrNoRows
	}
	row, err := s.q.GetSource(ctx, req.SourceId)
	return api.GetSourcePreferences200JSONResponse{Text: row.Preferences}, err
}

func (s *Service) SetSourcePreferences(ctx context.Context, req api.SetSourcePreferencesRequestObject) (api.SetSourcePreferencesResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil || utf8.RuneCountInString(req.Body.Text) > 8000 || strings.ContainsRune(req.Body.Text, 0) {
		return nil, invalid("preferences must contain at most 8000 characters")
	}
	err := affected(s.q.SetSourcePreferences(ctx, sqlc.SetSourcePreferencesParams{ID: req.SourceId, Preferences: req.Body.Text}))
	return api.SetSourcePreferences200JSONResponse(*req.Body), err
}

func optionalText(value string) *string {
	if value == "" {
		return nil
	}
	return new(value)
}

func sourceEventData(e event.Event) api.SourceEventData {
	out := api.SourceEventData{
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
	if len(e.Artifacts) != 0 {
		refs := make([]api.PluginArtifactReference, 0, len(e.Artifacts))
		for _, ref := range e.Artifacts {
			refs = append(refs, api.PluginArtifactReference{Id: ref.ID, Version: ref.Version, Title: ref.Title})
		}
		out.Artifacts = &refs
	}
	if e.AuthorLogin != "" || e.AuthorAssociation != "" {
		out.Author = &struct {
			Association *string `json:"association,omitempty"`
			Login       *string `json:"login,omitempty"`
		}{Association: optionalText(e.AuthorAssociation), Login: optionalText(e.AuthorLogin)}
	}
	return out
}

func (s *Service) ListSourceEvents(ctx context.Context, req api.ListSourceEventsRequestObject) (api.ListSourceEventsResponseObject, error) {
	if _, err := s.SourceSession(ctx, req.SourceId); err != nil {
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
		return nil, invalid("invalid Source history page")
	}
	rows, err := s.q.ListSourceEventHistory(ctx, sqlc.ListSourceEventHistoryParams{
		SourceID: sql.NullString{String: req.SourceId, Valid: true}, BeforeSeq: before, MaxRows: int64(limit + 1),
	})
	if err != nil {
		return nil, err
	}
	out := api.SourceEventPage{Events: []api.SourceEvent{}}
	if len(rows) > limit {
		out.NextBeforeSeq = new(rows[limit-1].ReceivedSeq.Int64)
		rows = rows[:limit]
	}
	for _, row := range rows {
		var objects []event.Object
		if err := json.Unmarshal([]byte(row.Objects), &objects); err != nil {
			return nil, err
		}
		var artifacts []event.ArtifactReference
		if err := json.Unmarshal([]byte(row.Artifacts), &artifacts); err != nil {
			return nil, err
		}
		item := sourceEventData(event.Event{
			Artifacts: artifacts,
			ChangeKey: row.ChangeKey.String, Type: row.EventType, Objects: objects, Revision: row.Revision,
			Title: row.Title, Summary: row.Summary, URL: row.SourceUrl, OccurredAt: row.OccurredAt,
			AuthorLogin: row.AuthorLogin, AuthorAssociation: row.AuthorAssociation,
		})
		out.Events = append(out.Events, api.SourceEvent{
			Artifacts: item.Artifacts,
			Id:        row.ID, Namespace: row.Namespace, ReceiveSeq: row.ReceivedSeq.Int64, ReceivedAt: row.ReceivedAt,
			ChangeKey: item.ChangeKey, Type: item.Type, Objects: item.Objects, Revision: item.Revision,
			Title: item.Title, Summary: item.Summary, Url: item.Url, OccurredAt: item.OccurredAt, Author: item.Author,
		})
	}
	return api.ListSourceEvents200JSONResponse(out), nil
}

func (s *Service) PreviewSource(ctx context.Context, req api.PreviewSourceRequestObject) (api.PreviewSourceResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	row, err := s.q.GetSourceState(ctx, req.SourceId)
	if err != nil {
		return nil, err
	}
	m, err := parseManifest([]byte(row.Manifest))
	if err != nil {
		return nil, err
	}
	if m.Sources == nil || m.Sources.Poll == nil {
		return nil, invalid("Source preview requires a poll handler")
	}
	effect, err := s.runPoll(ctx, row, m, row.Source.PollCursor, true)
	if err != nil {
		return nil, err
	}
	entries, err := normalizeAll(effect.Events, row.Source, "")
	if err != nil {
		return nil, invalid(err.Error())
	}
	if err := s.checkEventArtifacts(ctx, m, entries); err != nil {
		return nil, invalid(err.Error())
	}
	out := api.SourcePreview{Events: make([]api.SourceEventData, 0, len(entries))}
	for _, e := range entries {
		out.Events = append(out.Events, sourceEventData(e))
	}
	return api.PreviewSource200JSONResponse(out), nil
}

// SourceSession resolves an existing Event Session, including one whose Source was deleted.
func (s *Service) SourceSession(ctx context.Context, id string) (api.SourceSession, error) {
	if s == nil {
		return api.SourceSession{}, sql.ErrNoRows
	}
	if _, err := uuid.Parse(id); err != nil {
		return api.SourceSession{}, sql.ErrNoRows
	}
	row, err := s.q.GetSource(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return api.SourceSession{}, err
	}
	conv, err := s.q.GetSourceEventSession(ctx, id)
	return api.SourceSession{BotId: conv.BotID, SessionId: conv.ID, ReadOnly: row.ID == ""}, err
}
