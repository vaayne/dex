package settings

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/vault/vaulttest"
)

func TestUserModelChecksDistinguishPendingDiscoveryFromInvalidModels(t *testing.T) {
	// Given saved dynamic and static providers in real business SQLite.
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"remote"}]}`))
	}))
	defer endpoint.Close()
	defer unblock()
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	q := sqlc.New(conn)
	for _, row := range []sqlc.UpsertProviderParams{
		{ID: "dynamic", Api: "openai-completions", BaseUrl: endpoint.URL},
		{ID: "static", Api: "openai-completions", BaseUrl: endpoint.URL, Models: "fixed"},
	} {
		if err := q.UpsertProvider(t.Context(), row); err != nil {
			t.Fatal(err)
		}
	}
	dataDir := t.TempDir()
	bots, err := engine.New(engine.Config{DataDir: dataDir, Vault: vaulttest.New(t, dataDir), Home: t.TempDir(), FakeModel: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bots.Close(context.WithoutCancel(t.Context())) })
	service := New(conn, bots.Catalog, nil, nil)
	discovery, err := service.RegisterStartupProviders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("discovery did not start")
	}
	// When Settings validates a not-yet-discovered model, the result is retryable.
	if err := service.CheckModel(t.Context(), "dynamic", "remote"); !errors.Is(err, engine.ErrModelsPending) || errors.Is(err, ErrInvalid) {
		t.Fatalf("pending model check: %v", err)
	}
	if _, err := service.ResolveSession(t.Context(), session.Settings{Provider: "dynamic", ModelID: "remote"}); !errors.Is(err, engine.ErrModelsPending) {
		t.Fatalf("pending session check: %v", err)
	}
	// Static and builtin checks remain usable while unrelated discovery is held.
	for _, selection := range [][2]string{{"static", "fixed"}, {"faux", "echo"}} {
		if err := service.CheckModel(t.Context(), selection[0], selection[1]); err != nil {
			t.Fatalf("available model check: %v", err)
		}
	}
	// Then completed discovery validates the model and rejects a truly unknown one.
	unblock()
	if _, err := discovery.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := service.CheckModel(t.Context(), "dynamic", "remote"); err != nil {
		t.Fatal(err)
	}
	if err := service.CheckModel(t.Context(), "dynamic", "unknown"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown model: %v", err)
	}
	t.Log("artifact: pending checks are retryable; available static/faux models validate immediately")
}

func TestProviderSettingsRejectAudioBeforeSaving(t *testing.T) {
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	dir := t.TempDir()
	bots, err := engine.New(engine.Config{DataDir: dir, Vault: vaulttest.New(t, dir), Home: t.TempDir(), FakeModel: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bots.Close(context.WithoutCancel(ctx)) })
	service := New(conn, bots.Catalog, nil, nil)
	p := Provider{ID: "local-audio", API: "openai-completions", BaseURL: "http://127.0.0.1/v1", Models: []string{"voice"}}
	for _, op := range []ai.Operation{ai.Transcription, ai.SpeechSynthesis} {
		p.ModelConfigs = map[string]engine.ModelConfig{"voice": {Operation: op}}
		if _, err := service.SetProvider(ctx, p); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "chat model") {
			t.Fatalf("save %s: %v", op, err)
		}
	}
	if _, err := sqlc.New(conn).GetProvider(ctx, p.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("rejected provider persisted: %v", err)
	}
}
