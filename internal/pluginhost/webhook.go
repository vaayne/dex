package pluginhost

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/event"
	"github.com/recally-io/dex/internal/vmbudget"
)

var errStale = errors.New("source changed during delivery")

func isBudgetError(err error) bool { return errors.Is(err, vmbudget.ErrFull) }

type webhookRequest struct {
	Method     string              `json:"method"`
	Headers    map[string][]string `json:"headers"`
	Body       *string             `json:"body"`
	BodyBase64 string              `json:"bodyBase64"`
	Config     api.PluginConfig    `json:"config"`
	Secrets    map[string]string   `json:"secrets"`
}

type webhookEffect struct {
	Response struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
	} `json:"response"`
	Events []triggerEvent `json:"events"`
}

type triggerEvent struct {
	ID         string         `json:"id"`
	Type       string         `json:"type"`
	ChangeKey  string         `json:"changeKey"`
	Objects    []event.Object `json:"objects"`
	Revision   string         `json:"revision"`
	Title      string         `json:"title"`
	Content    string         `json:"content"`
	SourceURL  string         `json:"sourceUrl"`
	OccurredAt string         `json:"occurredAt"`
}

// ServeWebhook handles public deliveries. The plugin authenticates the sender.
func (s *Service) ServeWebhook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("sourceId")
	if _, err := uuid.Parse(id); err != nil || !s.available() {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	state, err := s.q.GetWebhookSourceState(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.failHook(w, r, state, "Cannot load Source", err)
		return
	}
	manifest, err := parseManifest([]byte(state.Manifest))
	if err != nil {
		s.failHook(w, r, state, "Cannot load plugin manifest", err)
		return
	}
	limit := int64(manifest.Trigger.Webhook.MaxBody)
	if r.ContentLength > limit {
		http.Error(w, "delivery is too large", http.StatusRequestEntityTooLarge)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		status := http.StatusBadRequest
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			status = http.StatusRequestEntityTooLarge
		}
		http.Error(w, "cannot read delivery", status)
		return
	}
	if !vmbudget.Available() {
		http.Error(w, vmbudget.ErrFull.Error(), http.StatusServiceUnavailable)
		return
	}
	script, input, err := s.snapshot(ctx, state, manifest, r, body)
	if errors.Is(err, errStale) {
		s.staleHook(w, r, id)
		return
	}
	if err != nil {
		s.failHook(w, r, state, "Cannot prepare Source input", err)
		return
	}
	data, err := json.Marshal(input)
	if err != nil {
		s.failHook(w, r, state, "Cannot encode Source input", err)
		return
	}
	result, err := s.execute(callContext(ctx, manifest.Name, input.Secrets), script, callWebhook, data)
	if isBudgetError(err) {
		http.Error(w, vmbudget.ErrFull.Error(), http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		s.failHook(w, r, state, err.Error(), nil)
		return
	}

	var effect webhookEffect
	if len(result) > 384<<10 || json.Unmarshal(result, &effect, json.RejectUnknownMembers(true)) != nil || !effect.valid() {
		s.failHook(w, r, state, "Invalid webhook result", nil)
		return
	}
	if effect.Response.Status < 300 {
		var entries []event.Event
		if len(effect.Events) == 1 {
			entry, err := effect.Events[0].normalize(state.PluginSource, manifest)
			if err != nil {
				s.failHook(w, r, state, err.Error(), nil)
				return
			}
			entries = append(entries, entry)
		}
		_, err := s.events.AcceptBatch(ctx, entries, func(ctx context.Context, q *sqlc.Queries) error {
			return s.finishDelivery(ctx, q, state, "")
		})
		if errors.Is(err, errStale) {
			s.staleHook(w, r, id)
			return
		}
		if err != nil {
			s.failHook(w, r, state, "Cannot commit webhook result", nil)
			return
		}
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(effect.Response.Status)
	if effect.Response.Body != "" {
		_, _ = io.WriteString(w, effect.Response.Body)
	}
}

func (s *Service) snapshot(ctx context.Context, state sqlc.GetWebhookSourceStateRow, manifest api.PluginManifest, r *http.Request, body []byte) ([]byte, webhookRequest, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	row := state.PluginSource
	current, err := s.q.GetWebhookSourceState(ctx, row.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, webhookRequest{}, errStale
	}
	if err != nil {
		return nil, webhookRequest{}, err
	}
	if current.PluginGeneration != state.PluginGeneration || current.PluginSource.Generation != row.Generation {
		return nil, webhookRequest{}, errStale
	}
	archive, err := s.q.GetPluginPackage(ctx, sqlc.GetPluginPackageParams{Name: row.PluginName, Digest: state.Digest})
	if err != nil {
		return nil, webhookRequest{}, err
	}
	_, script, err := packageFiles(archive)
	if err != nil {
		return nil, webhookRequest{}, err
	}
	wide, err := decodeConfig(state.PluginConfig)
	if err != nil {
		return nil, webhookRequest{}, err
	}
	narrow, err := decodeConfig(row.Config)
	if err != nil {
		return nil, webhookRequest{}, err
	}
	config := mergeConfig(wide, narrow)
	if err := checkConfig(manifest, config); err != nil {
		return nil, webhookRequest{}, err
	}
	input := webhookRequest{Method: r.Method, Headers: make(map[string][]string, len(r.Header)), BodyBase64: base64.StdEncoding.EncodeToString(body), Config: config, Secrets: make(map[string]string)}
	if utf8.Valid(body) {
		input.Body = new(string(body))
	}
	for key, values := range r.Header {
		clean := make([]string, len(values))
		for i, value := range values {
			clean[i] = strings.ToValidUTF8(value, "\uFFFD")
		}
		input.Headers[strings.ToLower(key)] = clean
	}
	if len(manifest.Config.Secrets) != 0 {
		stored, err := s.sourceSecrets(row.ID)
		if err != nil {
			return nil, webhookRequest{}, err
		}
		for _, key := range manifest.Config.Secrets {
			if value, ok := stored[key]; ok {
				input.Secrets[key] = value
			}
		}
	}
	return script, input, nil
}

func (effect webhookEffect) valid() bool {
	status := effect.Response.Status
	return status >= 200 && status <= 599 && effect.Events != nil && len(effect.Events) <= 1 &&
		(status < 300 || len(effect.Events) == 0) && len(effect.Response.Body) <= 64<<10 &&
		(effect.Response.Body == "" || status != 204 && status != 205 && status != 304)
}

func (e triggerEvent) normalize(source sqlc.PluginSource, manifest api.PluginManifest) (event.Event, error) {
	rule, ok := manifest.Trigger.Events[e.Type]
	if !ok {
		rule, ok = manifest.Trigger.Events["*"]
	}
	if !validKey(e.Type) || !ok {
		return event.Event{}, errors.New("webhook result has an undeclared event type")
	}
	if len(e.Objects) == 0 || len(e.Objects) > 16 {
		return event.Event{}, errors.New("webhook result must have 1 to 16 objects")
	}
	wildcard := slices.Equal(manifest.Trigger.Objects, []string{"*"})
	for _, object := range e.Objects {
		if !wildcard && !slices.Contains(manifest.Trigger.Objects, object.Type) {
			return event.Event{}, errors.New("webhook result has an undeclared object type")
		}
	}
	at, err := time.Parse(time.RFC3339, e.OccurredAt)
	if err != nil {
		return event.Event{}, errors.New("webhook event must give an RFC 3339 occurrence time")
	}
	if e.SourceURL != "" {
		u, err := url.Parse(e.SourceURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" {
			return event.Event{}, errors.New("webhook event must use an HTTPS Source URL")
		}
	}
	// A webhook handler acts as its Source. It cannot supply an author class.
	create, resolve := slices.Contains(rule.May, api.CreateTask), slices.Contains(rule.May, api.ResolveWait)
	return event.Event{
		Namespace: source.PluginName + "/" + source.ID, ReceiptKey: e.ID, ChangeKey: e.ChangeKey, Type: e.Type, Objects: e.Objects,
		Revision: e.Revision, Title: cmp.Or(strings.TrimSpace(e.Title), e.Type), Content: e.Content, SourceURL: e.SourceURL,
		OccurredAt: at.UnixMilli(), AuthorAssociation: "SOURCE", TaskBotID: source.TaskBotID,
		CreateTask: create && source.TaskBotID != "", ResolveWait: resolve,
		HoldUnmatched: (create || resolve) && source.HoldUnmatched != 0, HoldConflicts: create || resolve,
	}, nil
}

func (s *Service) finishDelivery(ctx context.Context, q *sqlc.Queries, state sqlc.GetWebhookSourceStateRow, lastError string) error {
	n, err := q.FinishPluginDelivery(ctx, sqlc.FinishPluginDeliveryParams{
		ID: state.PluginSource.ID, SourceGeneration: state.PluginSource.Generation, PluginGeneration: state.PluginGeneration,
		LastRun: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true}, LastError: lastError,
	})
	if err == nil && n == 0 {
		return errStale
	}
	return err
}

func (s *Service) failHook(w http.ResponseWriter, r *http.Request, state sqlc.GetWebhookSourceStateRow, message string, cause error) {
	if cause != nil {
		slog.ErrorContext(r.Context(), "plugin host", "source", state.PluginSource.ID, "error", cause)
	}
	if state.PluginSource.ID != "" {
		// This diagnostic is outside the Event transaction. It contains no plugin text or delivery data.
		if err := s.finishDelivery(r.Context(), s.q, state, message); err != nil && !errors.Is(err, errStale) && r.Context().Err() == nil {
			slog.ErrorContext(r.Context(), "record plugin error", "source", state.PluginSource.ID, "error", err)
		}
	}
	http.Error(w, "webhook failed", http.StatusInternalServerError)
}

func (s *Service) staleHook(w http.ResponseWriter, r *http.Request, id string) {
	if _, err := s.q.GetWebhookSourceState(r.Context(), id); errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	http.Error(w, errStale.Error(), http.StatusServiceUnavailable)
}
