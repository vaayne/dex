package settings

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/vaayne/dex/internal/api"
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
	wrong := p
	wrong.ID, wrong.API = "wrong", "anthropic-messages"
	if _, err := s.SetProvider(ctx, wrong); err != nil {
		t.Fatal(err)
	}
	if err := s.SetToolModel(ctx, "a", "decision", wrong.ID, "gpt-6-luna"); err == nil {
		t.Fatal("accepted a mismatched decision protocol")
	}
	// Changing an existing connection to Bedrock must revoke its decision grant.
	wrong = p
	var requests atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer endpoint.Close()
	wrong.ID, wrong.BaseURL = "protocol", endpoint.URL
	if _, err := s.SetProvider(ctx, wrong); err != nil {
		t.Fatal(err)
	}
	if err := s.SetToolModel(ctx, "a", "decision", wrong.ID, "gpt-6-luna"); err != nil {
		t.Fatal(err)
	}
	_, _, prior, err := s.ResolveToolModel(ctx, "a", "decision")
	if err != nil {
		t.Fatal(err)
	}
	wrong.API = "bedrock-converse-stream"
	wrong.Connection = engine.ProviderConnection{Region: "us-east-1", AccessKeyID: "fixture-id"}
	wrong.APIKey = "fixture-only"
	if _, err := s.SetProvider(ctx, wrong); err != nil {
		t.Fatal(err)
	}
	options, err := s.GlobalToolModels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range options {
		if m.Provider == wrong.ID && m.Slot == "decision" {
			t.Fatal("listed Bedrock as a decision provider")
		}
	}
	if _, _, _, err := s.ResolveToolModel(ctx, "a", "decision"); err == nil {
		t.Fatal("resolved Bedrock as a decision provider")
	}
	if _, err := s.ToolProvider(ctx, "a", "decision", prior); err == nil {
		t.Fatal("returned a mismatched credential")
	}
	if err := s.SetToolModel(ctx, "a", "decision", wrong.ID, "gpt-6-luna"); err == nil {
		t.Fatal("accepted Bedrock for a decision")
	}
	if requests.Load() != 0 {
		t.Fatal("contacted incompatible endpoint")
	}
	if err := s.SetToolModel(ctx, "a", "image", p.ID, "gpt-image-2"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.ResolveToolModel(ctx, "a", "image.edit"); err == nil {
		t.Fatal("preset expanded a generation-only declaration")
	}
	if err := s.SetToolModel(ctx, "a", "synthesis", p.ID, "gpt-4o-mini-tts"); err == nil {
		t.Fatal("chat declaration did not override a media preset")
	}
	if err := s.SetToolModel(ctx, "a", "transcription", p.ID, "gpt-4o-mini-transcribe"); err == nil {
		t.Fatal("accepted transcription with text input")
	}
	incompatible := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"openai":{"name":"OpenAI","npm":"@ai-sdk/openai","models":{"paint":{"type":"image","modalities":{"input":["text"],"output":["image/png"]}},"gpt-image-2":{"type":"image","modalities":{"input":["text"],"output":["image/jpeg"]}},"chat":{"name":"Chat","limit":{"context":8192}}}}}`))
	}))
	defer incompatible.Close()
	otherDir := t.TempDir()
	other, err := engine.New(engine.Config{DataDir: otherDir, Home: t.TempDir(), Vault: vaulttest.New(t, otherDir), FakeModel: true, ModelsDevURL: incompatible.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close(context.WithoutCancel(ctx)) }()
	other.Catalog.SyncModelsDev(ctx)
	changed := New(conn, other.Catalog, other, nil)
	if _, _, _, err := changed.ResolveToolModel(ctx, "a", "image.generate"); err == nil {
		t.Fatal("continued a grant for JPEG-only output")
	}
	if err := changed.SetToolModel(ctx, "a", "image", p.ID, "gpt-image-2"); err == nil {
		t.Fatal("accepted JPEG-only output")
	}
	for _, id := range []string{"a", "b"} {
		choices, err := changed.ToolModels(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(choices, func(m api.ToolModel) bool {
			return m.Slot == "image" && m.Provider == p.ID && m.ModelId == "gpt-image-2"
		})
		if id == "a" && (i < 0 || !choices[i].Selected || len(choices[i].Operations) != 0) {
			t.Fatal("missing unavailable image selection", choices)
		}
		if id == "b" && i >= 0 {
			t.Fatal("listed incompatible image for unbound Bot")
		}
	}
	// A live downgrade limits a previously saved dual grant.
	if err := s.SetToolModel(ctx, "a", "image", p.ID, "paint"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := changed.ResolveToolModel(ctx, "a", "image.edit"); err == nil {
		t.Fatal("retained edit after downgrade")
	}
	if _, _, _, err := changed.ResolveToolModel(ctx, "a", "image.generate"); err != nil {
		t.Fatal(err)
	}
	// Saving the reduced grant must also prevent a later expansion.
	if err := changed.SetToolModel(ctx, "a", "image", p.ID, "paint"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.ResolveToolModel(ctx, "a", "image.edit"); err == nil {
		t.Fatal("catalog granted edit access")
	}
	if _, _, _, err := s.ResolveToolModel(ctx, "a", "image.generate"); err != nil {
		t.Fatal(err)
	}
	// A saved edit-only grant cannot acquire generation from a dual directory entry.
	if err := s.q.SetToolModel(ctx, sqlc.SetToolModelParams{BotID: "a", Slot: "image", Provider: p.ID, ModelID: "paint", Capability: "image-edit", Revision: "edit-only"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.ResolveToolModel(ctx, "a", "image.generate"); err == nil {
		t.Fatal("expanded edit-only access")
	}
	if _, _, _, err := s.ResolveToolModel(ctx, "a", "image.edit"); err != nil {
		t.Fatal(err)
	}
	// Global changes affect only inheriting Bots. Restoring inheritance cannot revive a grant.
	if err := s.SetGlobalToolModel(ctx, "decision", p.ID, "gpt-6-luna"); err != nil {
		t.Fatal(err)
	}
	resolve := func(id string) string {
		t.Helper()
		_, _, v, err := s.ResolveToolModel(ctx, id, "decision")
		if err != nil || v == "" {
			t.Fatal(id, err)
		}
		return v
	}
	reject := func(id string) {
		t.Helper()
		if _, _, _, err := s.ResolveToolModel(ctx, id, "decision"); err == nil {
			t.Fatal("unexpected decision access", id)
		}
	}
	reject("")
	reject("missing")
	if err := s.InheritToolModel(ctx, "a", "decision"); err != nil {
		t.Fatal(err)
	}
	first := resolve("b")
	old := resolve("a")
	if _, err := s.ToolProvider(ctx, "b", "decision", old); err == nil {
		t.Fatal("cross-bot revision")
	}
	if err := s.SetToolModel(ctx, "a", "decision", "", ""); err != nil {
		t.Fatal(err)
	}
	reject("a")
	if err := s.InheritToolModel(ctx, "a", "decision"); err != nil {
		t.Fatal(err)
	}
	if resolve("a") == old {
		t.Fatal("restored a revoked global grant")
	}
	if err := s.SetToolModel(ctx, "a", "decision", p.ID, "gpt-6-luna"); err != nil {
		t.Fatal(err)
	}
	override := resolve("a")
	if err := s.SetGlobalToolModel(ctx, "decision", p.ID, "gpt-6-luna"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ToolProvider(ctx, "b", "decision", first); err == nil {
		t.Fatal("accepted a stale global revision")
	}
	if resolve("a") != override || resolve("b") == first {
		t.Fatal("unexpected revisions after a global update")
	}
	if err := s.SetGlobalToolModel(ctx, "decision", "", ""); err != nil {
		t.Fatal(err)
	}
	reject("b")
	if resolve("a") != override {
		t.Fatal("global change revoked override")
	}
	if err := bots.ReloadDirty(ctx, "b"); err != nil {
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
	checkReload := func() {
		t.Helper()
		if ids := bots.ReadyReloads(); len(ids) != 1 || ids[0] != "a" {
			t.Fatalf("expected only Bot a to reload, got %v", ids)
		}
		if err := bots.ReloadDirty(ctx, "a"); err != nil {
			t.Fatal(err)
		}
	}
	checkReload()
	p.APIKey = "replacement"
	if _, err := restarted.SetProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	checkReload()
	if _, err := restarted.ToolProvider(ctx, "a", "image.edit", revision); err == nil {
		t.Fatal("accepted stale instance")
	}
	second := p
	second.ID = "second"
	if _, err := restarted.SetProvider(ctx, second); err != nil {
		t.Fatal(err)
	}
	if err := restarted.SetGlobalToolModel(ctx, "image", second.ID, "paint"); err != nil {
		t.Fatal(err)
	}
	if err := bots.ReloadDirty(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	if err := restarted.DeleteProvider(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := restarted.ResolveToolModel(ctx, "a", "image.generate"); err == nil {
		t.Fatal("deleted override fell back to global")
	}
	checkReload()
	if _, err := restarted.SetProvider(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := restarted.ResolveToolModel(ctx, "a", "image.generate"); err == nil {
		t.Fatal("recreated provider inherited a grant")
	}
}
