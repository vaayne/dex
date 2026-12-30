package settings

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/vault/vaulttest"
)

func TestUserRefreshesToolCatalog(t *testing.T) {
	// Given two Bots and a local directory with dedicated media models.
	ctx := t.Context()
	dir := t.TempDir()
	catalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"openai":{"name":"OpenAI","api":"https://example.org","npm":"@ai-sdk/openai","models":{"gpt-4o-mini-transcribe":{"type":"transcription","modalities":{"input":["text"],"output":["text"]}},"gpt-image-2":{"type":"image","modalities":{"input":["text"],"output":["image/png"]}},"gpt-4o-mini-tts":{"name":"Chat","limit":{"context":8192},"modalities":{"input":["text","image"],"output":["text"]}},"paint":{"type":"image","modalities":{"input":["text","image"],"output":["image"]}},"listen":{"type":"transcription","modalities":{"input":["audio"],"output":["text"]}},"say":{"type":"speech","modalities":{"input":["text"],"output":["audio"]}},"chat":{"name":"Chat","limit":{"context":8192},"modalities":{"input":["text","image"],"output":["text"]}}}}}`))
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
	for _, id := range []string{"a", "b"} {
		if _, err := bots.Create(ctx, id, engine.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	p := Provider{ID: "local-test", Name: "Local", DirectoryID: "openai", API: "openai-completions", BaseURL: catalog.URL, APIKey: "test", Models: []string{"chat"}}
	if _, err := s.SetProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := s.SetToolModel(ctx, "a", "image", p.ID, "gpt-image-2"); err != nil {
		t.Fatal(err)
	}
	_, _, revision, err := s.ResolveToolModel(ctx, "a", "image.generate")
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range []string{
		`{"name":"Pure Chat","limit":{"context":8192},"modalities":{"input":["text","image"],"output":["text"]}}`,
		`{"type":"image","modalities":{"input":["text"],"output":["image/jpeg"]}}`,
		`{"type":"image","modalities":{"input":["text","image"],"output":["image"]}}`,
	} {
		source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"openai":{"name":"OpenAI","npm":"@ai-sdk/openai","models":{"gpt-image-2":` + decl + `,"chat":{"name":"Chat","limit":{"context":8192}}}}}`))
		}))
		defer source.Close()
		freshDir := t.TempDir()
		fresh, err := engine.New(engine.Config{DataDir: freshDir, Home: t.TempDir(), Vault: vaulttest.New(t, freshDir), FakeModel: true, ModelsDevURL: source.URL})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = fresh.Close(context.WithoutCancel(ctx)) }()
		fresh.Catalog.SyncModelsDev(ctx)
		refreshed := New(conn, fresh.Catalog, fresh, nil)
		if _, _, _, err := refreshed.ResolveToolModel(ctx, "a", "image.edit"); err == nil {
			t.Fatal("expanded edit permission")
		}
		if _, err := refreshed.ToolProvider(ctx, "a", "image.edit", revision); err == nil {
			t.Fatal("old revision got edit provider")
		}
		_, err = refreshed.ToolProvider(ctx, "a", "image.generate", revision)
		if strings.Contains(decl, `"output":["image"]`) {
			if err != nil {
				t.Fatal("lost existing permission", err)
			}
			if err := refreshed.SetToolModel(ctx, "a", "image", p.ID, "gpt-image-2"); err != nil {
				t.Fatal(err)
			}
			if _, _, v, err := refreshed.ResolveToolModel(ctx, "a", "image.edit"); err != nil || v == revision {
				t.Fatal("reselect did not authorize edit")
			}
		} else {
			if err == nil {
				t.Fatal("incompatible declaration retained generation")
			}
			if err := refreshed.SetToolModel(ctx, "a", "image", p.ID, "gpt-image-2"); err == nil {
				t.Fatal("incompatible declaration selectable")
			}
		}
	}
}
