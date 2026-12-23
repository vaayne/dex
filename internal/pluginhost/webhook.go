package pluginhost

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/event"
	"github.com/vaayne/dex/internal/vmbudget"
)

var errStale = errors.New("source changed during delivery")

func isBudgetError(err error) bool { return errors.Is(err, vmbudget.ErrFull) }

type webhookRequest struct {
	Method      string              `json:"method"`
	Headers     map[string][]string `json:"headers"`
	Body        *string             `json:"body"`
	BodyBase64  string              `json:"bodyBase64"`
	Config      api.PluginConfig    `json:"config"`
	Credentials map[string]string   `json:"credentials"`
}

type webhookEffect struct {
	ReceiptKey string `json:"receiptKey"`
	Response   struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
	} `json:"response"`
	Events []triggerEvent `json:"events"`
}

type triggerEvent struct {
	Type       string                    `json:"type"`
	ChangeKey  string                    `json:"changeKey"`
	Objects    []event.Object            `json:"objects"`
	Revision   string                    `json:"revision"`
	Title      string                    `json:"title"`
	Summary    string                    `json:"summary"`
	URL        string                    `json:"url"`
	OccurredAt string                    `json:"occurredAt"`
	Artifacts  []event.ArtifactReference `json:"artifacts"`
	// Author is upstream data for the Timeline. It grants no right.
	Author *struct {
		Login       string `json:"login"`
		Association string `json:"association"`
	} `json:"author"`
}

const (
	// maxEvents is the Event batch limit of internal/event.
	maxEvents = 100
	// maxResult bounds the JSON that a handler returns.
	maxResult = 4 << 20
)

// callInput is a consistent snapshot of one Source for one VM call.
type callInput struct {
	script  []byte
	config  api.PluginConfig
	secrets map[string]string
}

// ServeWebhook handles public deliveries. The plugin authenticates the sender.
func (s *Service) ServeWebhook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil || !s.available() {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	state, err := s.q.GetSourceState(ctx, id)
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
	if manifest.Sources == nil || manifest.Sources.Webhook == nil {
		http.NotFound(w, r)
		return
	}
	limit := int64(manifest.Sources.Webhook.MaxBody)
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
	if !vmbudget.PluginAvailable() {
		http.Error(w, vmbudget.ErrFull.Error(), http.StatusServiceUnavailable)
		return
	}
	in, err := s.prepare(ctx, state, manifest)
	if errors.Is(err, errStale) {
		s.staleHook(w, r, id)
		return
	}
	if err != nil {
		s.failHook(w, r, state, "Cannot prepare Source input", err)
		return
	}
	data, err := json.Marshal(webhookInput(r, body, in))
	if err != nil {
		s.failHook(w, r, state, "Cannot encode Source input", err)
		return
	}
	// A public request must not make Dex call other hosts, so a webhook has no dex.fetch.
	vmCtx := artifactContext(callContext(ctx, manifest.Name, in.secrets, nil), s.sourceArtifactCall(state, manifest))
	result, err := s.execute(vmCtx, in.script, callWebhook, data, webhookTimeout)
	if isBudgetError(err) {
		http.Error(w, vmbudget.ErrFull.Error(), http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		s.failHook(w, r, state, err.Error(), nil)
		return
	}

	var effect webhookEffect
	if len(result) > maxResult || json.Unmarshal(result, &effect, json.RejectUnknownMembers(true)) != nil || !effect.valid() {
		s.failHook(w, r, state, "Invalid webhook result", nil)
		return
	}
	if effect.Response.Status < 300 {
		entries, err := normalizeAll(effect.Events, state.Source, effect.ReceiptKey)
		if err != nil {
			s.failHook(w, r, state, err.Error(), nil)
			return
		}
		if err := s.checkEventArtifacts(ctx, manifest, entries); err != nil {
			s.failHook(w, r, state, err.Error(), nil)
			return
		}
		if matchesHMAC(in.secrets["webhookSecret"], r.Header.Get("X-Hub-Signature-256"), body) {
			s.trustGitHub(state, entries, githubSignedWebhook)
		}
		_, err = s.events.AcceptBatch(ctx, entries, func(ctx context.Context, q *sqlc.Queries) error {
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

// prepare reads the package, the merged config, and the declared secrets of a Source. It
// returns errStale if the Source or plugin changed after state was read.
func (s *Service) prepare(ctx context.Context, state sqlc.GetSourceStateRow, manifest api.PluginManifest) (callInput, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	row := state.Source
	current, err := s.q.GetSourceState(ctx, row.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return callInput{}, errStale
	}
	if err != nil {
		return callInput{}, err
	}
	if current.Digest != state.Digest || current.PluginGeneration != state.PluginGeneration || current.Source.Generation != row.Generation {
		return callInput{}, errStale
	}
	script, err := s.q.GetPluginPackage(ctx, sqlc.GetPluginPackageParams{Name: row.PluginName, Digest: state.Digest})
	if err != nil {
		return callInput{}, err
	}
	config, err := decodeConfig(row.Config)
	if err != nil {
		return callInput{}, err
	}
	if manifest.Sources == nil {
		return callInput{}, errStale
	}
	if err := checkConfig(manifest.Sources.Config.Schema, config); err != nil {
		return callInput{}, errors.New("invalid Source configuration")
	}
	in := callInput{script: script, config: config, secrets: map[string]string{}}
	if len(manifest.Sources.Config.Secrets) != 0 {
		stored, err := s.sourceSecrets(ctx, row.ID)
		if err != nil {
			return callInput{}, err
		}
		for _, key := range manifest.Sources.Config.Secrets {
			if value, ok := stored[key]; ok {
				in.secrets[key] = value
			}
		}
	}
	return in, nil
}

func webhookInput(r *http.Request, body []byte, in callInput) webhookRequest {
	input := webhookRequest{Method: r.Method, Headers: make(map[string][]string, len(r.Header)), BodyBase64: base64.StdEncoding.EncodeToString(body), Config: in.config, Credentials: credentialHandles(in.secrets)}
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
	return input
}

func (effect webhookEffect) valid() bool {
	status := effect.Response.Status
	return status >= 200 && status <= 599 && effect.Events != nil && len(effect.Events) <= maxEvents &&
		(status < 300 || len(effect.Events) == 0) && len(effect.Response.Body) <= 64<<10 &&
		(effect.Response.Body == "" || status != 204 && status != 205 && status != 304)
}

// normalizeAll checks every Event before any write, so one invalid Event rejects the whole result.
func normalizeAll(events []triggerEvent, source sqlc.Source, deliveryKey string) ([]event.Event, error) {
	if deliveryKey != "" && (!validKey(deliveryKey) || strings.ContainsRune(deliveryKey, 0)) {
		return nil, errors.New("invalid delivery receipt key")
	}
	entries := make([]event.Event, len(events))
	for i, e := range events {
		entry, err := e.normalize(source, deliveryKey)
		if err != nil {
			return nil, fmt.Errorf("event %d: %w", i, err)
		}
		entries[i] = entry
	}
	return entries, nil
}

func (e triggerEvent) normalize(source sqlc.Source, deliveryKey string) (event.Event, error) {
	if !validType(e.Type) || e.Type == "*" || !validKey(e.ChangeKey) || strings.ContainsRune(e.ChangeKey, 0) {
		return event.Event{}, errors.New("event requires a type and stable change key")
	}
	if len(e.Objects) == 0 || len(e.Objects) > 16 {
		return event.Event{}, errors.New("plugin result must have 1 to 16 objects")
	}
	for _, object := range e.Objects {
		if !validKey(object.Type) || !validKey(object.Key) {
			return event.Event{}, errors.New("plugin event contains an invalid object")
		}
	}
	at, err := time.Parse(time.RFC3339, e.OccurredAt)
	if err != nil || at.UnixMilli() <= 0 {
		return event.Event{}, errors.New("plugin event must give an RFC 3339 occurrence time")
	}
	if e.URL != "" {
		u, err := url.Parse(e.URL)
		if len(e.URL) > 2048 || err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
			return event.Event{}, errors.New("plugin event must use an HTTPS Source URL up to 2048 bytes")
		}
	}
	if len(e.Revision) > 512 {
		return event.Event{}, errors.New("plugin event revision exceeds the size limit")
	}
	title := strings.TrimSpace(e.Title)
	if title == "" {
		title = e.Type
	}
	summary := strings.TrimSpace(e.Summary)
	if utf8.RuneCountInString(title) > 200 || utf8.RuneCountInString(summary) > 2000 {
		return event.Event{}, errors.New("plugin event title or summary exceeds the size limit")
	}
	login, association := "", ""
	if e.Author != nil {
		if utf8.RuneCountInString(e.Author.Login) > 128 || utf8.RuneCountInString(e.Author.Association) > 128 {
			return event.Event{}, errors.New("plugin event author fields exceed the size limit")
		}
		login, association = e.Author.Login, e.Author.Association
	}
	key := e.ChangeKey
	if deliveryKey != "" {
		key = deliveryKey + "\x00" + key
	}
	digest := sha256.Sum256([]byte(key))
	return event.Event{
		SourceID: source.ID, BotID: source.BotID, ReceiptKey: hex.EncodeToString(digest[:]),
		ChangeKey: e.ChangeKey, Type: e.Type, Objects: e.Objects, Revision: e.Revision,
		Title: title, Summary: summary, URL: e.URL, OccurredAt: at.UnixMilli(),
		AuthorLogin: login, AuthorAssociation: association, Artifacts: e.Artifacts,
	}, nil
}

func matchesHMAC(secret, signature string, body []byte) bool {
	value, ok := strings.CutPrefix(signature, "sha256=")
	if secret == "" || !ok || len(value) != sha256.Size*2 {
		return false
	}
	expected, err := hex.DecodeString(value)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return hmac.Equal(expected, mac.Sum(nil))
}

type githubEvidence uint8

const (
	githubSignedWebhook githubEvidence = iota + 1
	githubReviewRead
)

// Only an exact built-in package and host-verified upstream evidence can supply trusted Monitor events.
func (s *Service) trustGitHub(state sqlc.GetSourceStateRow, entries []event.Event, evidence githubEvidence) {
	if !s.isBuiltin(state, "github") {
		return
	}
	for i := range entries {
		e := &entries[i]
		if e.Revision == "" {
			continue
		}
		switch e.Type {
		case "review.submitted":
			e.TrustedMonitor = (evidence == githubSignedWebhook || evidence == githubReviewRead) && e.AuthorLogin != "" && slices.Contains([]string{"OWNER", "MEMBER", "COLLABORATOR"}, e.AuthorAssociation)
		case "check_suite.completed", "check_suite.passed":
			e.TrustedMonitor = evidence == githubSignedWebhook && e.AuthorLogin != "" && e.AuthorAssociation == "APP"
		}
	}
}

func (s *Service) finishDelivery(ctx context.Context, q *sqlc.Queries, state sqlc.GetSourceStateRow, lastError string) error {
	n, err := q.FinishPluginDelivery(ctx, sqlc.FinishPluginDeliveryParams{
		ID: state.Source.ID, SourceGeneration: state.Source.Generation, PluginGeneration: state.PluginGeneration,
		LastRun: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true}, LastError: lastError,
	})
	if err == nil && n == 0 {
		return errStale
	}
	return err
}

func (s *Service) failHook(w http.ResponseWriter, r *http.Request, state sqlc.GetSourceStateRow, message string, cause error) {
	if cause != nil {
		slog.ErrorContext(r.Context(), "plugin host", "source", state.Source.ID, "error", cause)
	}
	if state.Source.ID != "" {
		// This diagnostic is outside the Event transaction. It contains no plugin text or delivery data.
		if err := s.finishDelivery(r.Context(), s.q, state, message); err != nil && !errors.Is(err, errStale) && r.Context().Err() == nil {
			slog.ErrorContext(r.Context(), "record plugin error", "source", state.Source.ID, "error", err)
		}
	}
	http.Error(w, "webhook failed", http.StatusInternalServerError)
}

func (s *Service) staleHook(w http.ResponseWriter, r *http.Request, id string) {
	if _, err := s.q.GetSourceState(r.Context(), id); errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	http.Error(w, errStale.Error(), http.StatusServiceUnavailable)
}
