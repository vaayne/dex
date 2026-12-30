package settings

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/vault/vaulttest"
)

func TestUserToolModels(t *testing.T) {
	// Given two Bots and a local directory with dedicated media models.
	ctx := t.Context()
	dir := t.TempDir()
	catalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"openai":{"name":"OpenAI","api":"https://example.org","npm":"@ai-sdk/openai","models":{"gpt-image-2":{"name":"Chat","limit":{"context":8192},"modalities":{"input":["text","image"],"output":["text"]}},"paint":{"type":"image","modalities":{"input":["text","image"],"output":["image"]}},"listen":{"type":"transcription","modalities":{"input":["audio"],"output":["text"]}},"say":{"type":"speech","modalities":{"input":["text"],"output":["audio"]}},"chat":{"name":"Chat","limit":{"context":8192},"modalities":{"input":["text","image"],"output":["text"]}}}}}`))
	}))
	defer catalog.Close()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	bots, err := engine.New(engine.Config{DataDir: dir, Home: t.TempDir(), Vault: vaulttest.New(t, dir), FakeModel: true, ModelsDevURL: catalog.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bots.Close(context.WithoutCancel(ctx)) }()
	s := New(conn, bots.Catalog, bots, nil)
	bots.Catalog.SyncModelsDev(ctx)
	for _, id := range []string{"a", "b"} {
		if _, err := s.q.CreateBot(ctx, sqlc.CreateBotParams{ID: id, Name: id}); err != nil {
			t.Fatal(err)
		}
	}
	p := Provider{ID: "local-test", Name: "Local", DirectoryID: "openai", API: "openai-completions", BaseURL: catalog.URL, APIKey: "test", Models: []string{"chat"}}
	if _, err := s.SetProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := s.SetToolModel(ctx, "a", "image", p.ID, "gpt-image-2"); err == nil {
		t.Fatal("chat declaration did not override a media preset")
	}
	// Simulate a grant saved before paint supported editing.
	if err := s.q.SetToolModel(ctx, sqlc.SetToolModelParams{BotID: "a", Slot: "image", Provider: p.ID, ModelID: "paint", Capability: "image-generation", Revision: "prior"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.ResolveToolModel(ctx, "a", "image.edit"); err == nil {
		t.Fatal("catalog granted edit access")
	}
	if _, _, _, err := s.ResolveToolModel(ctx, "a", "image.generate"); err != nil {
		t.Fatal(err)
	}
	// When the owner saves, clears and restores each choice, previous grants expire.
	for _, tc := range []struct{ slot, model, op string }{{"decision", "gpt-6-luna", "decision"}, {"image", "paint", "image.generate"}, {"transcription", "listen", "audio.transcribe"}, {"synthesis", "say", "audio.synthesize"}} {
		if err := s.SetToolModel(ctx, "a", tc.slot, p.ID, "chat"); err == nil {
			t.Fatal("accepted chat")
		}
		if err := s.SetToolModel(ctx, "a", tc.slot, p.ID, tc.model); err != nil {
			t.Fatal(tc, err)
		}
		id, m, v, err := s.ResolveToolModel(ctx, "a", tc.op)
		if err != nil || id != p.ID || m != tc.model || v == "" {
			t.Fatal(tc, id, m, v, err)
		}
		if _, _, _, err := s.ResolveToolModel(ctx, "b", tc.op); err == nil {
			t.Fatal("cross-bot access")
		}
		if err := s.SetToolModel(ctx, "a", tc.slot, "", ""); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := s.ResolveToolModel(ctx, "a", tc.op); err == nil {
			t.Fatal("cleared binding")
		}
		if err := s.SetToolModel(ctx, "a", tc.slot, p.ID, tc.model); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ToolProvider(ctx, "a", tc.op, v); err == nil {
			t.Fatal("stale revision")
		}
	}
	// Then a new service can use both image operations, until the instance changes.
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	conn, err = db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	restarted := New(conn, bots.Catalog, bots, nil)
	_, _, revision, err := restarted.ResolveToolModel(ctx, "a", "image.edit")
	if err != nil {
		t.Fatal(err)
	}
	config, err := restarted.ToolProvider(ctx, "a", "image.edit", revision)
	if err != nil || config.ID != p.ID || config.ModelConfigs["paint"].Operation != "image-edit" {
		t.Fatal("edit configuration unavailable", err)
	}
	p.APIKey = "replacement"
	if _, err := restarted.SetProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.ToolProvider(ctx, "a", "image.edit", revision); err == nil {
		t.Fatal("accepted stale instance")
	}
	if err := restarted.DeleteProvider(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.SetProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := restarted.ResolveToolModel(ctx, "a", "image.generate"); err == nil {
		t.Fatal("recreated provider inherited a grant")
	}
}
