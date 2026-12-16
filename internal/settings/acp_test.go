package settings

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/acpproc/acptest"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/vault/vaulttest"
)

func TestUserManagesLocalACPProvider(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	dataDir := t.TempDir()
	bots, err := engine.New(engine.Config{DataDir: dataDir, Vault: vaulttest.New(t, dataDir), Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bots.Close(context.WithoutCancel(ctx)) })
	q := sqlc.New(conn)
	service := New(q, bots.Catalog, nil, nil)
	fixture := t.TempDir()
	good := filepath.Join(fixture, "good-agent")
	bad := filepath.Join(fixture, "bad-agent")
	missing := filepath.Join(fixture, "missing-agent")
	login := filepath.Join(fixture, "login-agent")
	unsupported := filepath.Join(fixture, "unsupported-agent")
	for path, script := range map[string]string{
		good:        acptest.Probe(acptest.V2, `"result":{"sessionId":"probe","configOptions":[{"configId":"model","type":"select","currentValue":"one","options":[{"value":"one","name":"Model One"}]}]}`),
		bad:         acptest.Probe(`"result":{"protocolVersion":1,"agentCapabilities":{}}`, ""),
		unsupported: acptest.Probe(`"error":{"code":-32022,"message":"private version detail"}`, ""),
		login:       acptest.Probe(acptest.V2, `"error":{"code":-32000,"message":"private login detail"}`),
	} {
		if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	input := func(command string) Provider {
		return Provider{ID: "local-cli", API: "acp", Command: command, Args: "acp"}
	}

	// Given a CLI that supports ACP v2 sessions, listing models saves nothing.
	listed, err := service.ListProviderModels(ctx, input(good))
	if err != nil || len(listed) != 1 || listed[0] != (engine.ListedModel{ID: "one", Name: "Model One"}) {
		t.Fatalf("list ACP models: %v, %v", listed, err)
	}
	if view, err := service.Get(ctx); err != nil || len(view.Providers) != 0 {
		t.Fatalf("unsaved provider list = %+v, %v", view.Providers, err)
	}

	// When the user saves the CLI, any previous HTTP credentials are removed.
	if _, err := service.SetProvider(ctx, Provider{
		ID: "local-cli", API: "openai-completions", BaseURL: "https://example.test", APIKey: "old-key", Models: []string{"http"},
	}); err != nil {
		t.Fatal(err)
	}
	p := input(" " + good + " ")
	p.BaseURL, p.APIKey = "not a URL", "unused-key"
	saved, err := service.SetProvider(ctx, p)
	if err != nil || saved.Error != "" || saved.ModelCount != 1 || saved.Name != p.ID || saved.Command != good || saved.KeySet || saved.BaseURL != "" {
		t.Fatalf("save ACP provider: %+v, %v", saved, err)
	}
	if !bots.Catalog.IsACP(p.ID) {
		t.Fatal("saved provider is not registered as ACP")
	}
	models, err := bots.Catalog.Available(ctx)
	if err != nil || !slices.ContainsFunc(models, func(m engine.ModelInfo) bool {
		return m.Provider == p.ID && m.ID == "one" && m.Name == "Model One"
	}) {
		t.Fatalf("ACP model not available: %v, %v", models, err)
	}
	if _, err := service.SpeechEndpoint(ctx, p.ID); err == nil {
		t.Fatal("speech accepted an ACP provider")
	}

	// Then replacing only the command runs discovery again and shows the cause of failures.
	const upgrade = "The CLI must support ACP v2 with sessions or ACP v1 with session resume or load. Update the CLI or its ACP adapter."
	for _, test := range []struct{ command, want string }{
		{bad, upgrade}, {unsupported, upgrade}, {login, "Log in to the CLI on the Dex host."}, {missing, "executable"},
	} {
		listed, err := service.ListProviderModels(ctx, input(test.command))
		if len(listed) != 0 || err == nil || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), "private") {
			t.Fatalf("list models for %s: %v, %v", test.command, listed, err)
		}
		saved, err := service.SetProvider(ctx, input(test.command))
		if err != nil || !strings.Contains(saved.Error, test.want) || saved.ModelCount != 0 {
			t.Fatalf("provider failure for %s: %+v, %v", test.command, saved, err)
		}
		view, err := service.Get(ctx)
		if err != nil || len(view.Providers) != 1 || view.Providers[0].Error != saved.Error || view.Providers[0].Command != test.command {
			t.Fatalf("saved provider failure: %+v, %v", view.Providers, err)
		}
	}
	for _, command := range []string{"", "bin/agy", "agy --arg", "ag\x00y"} {
		if _, err := service.SetProvider(ctx, input(command)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("save command %q: %v", command, err)
		}
		if _, err := service.ListProviderModels(ctx, input(command)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("list models for command %q: %v", command, err)
		}
	}
	p = input(missing)
	p.Models = []string{"fixed"}
	if saved, err := service.SetProvider(ctx, p); err != nil || saved.Error != "" || saved.ModelCount != 1 {
		t.Fatalf("save static model without probing: %+v, %v", saved, err)
	}
	if err := service.DeleteProvider(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if bots.Catalog.IsACP(p.ID) {
		t.Fatal("deleted provider is still registered as ACP")
	}
	if err := service.CheckModel(ctx, p.ID, "fixed"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("deleted provider still has a model: %v", err)
	}
	if preset, err := service.SetProvider(ctx, Provider{ID: "agy", API: "acp", Models: []string{"fixed"}}); err != nil || preset.Command != "agy" {
		t.Fatalf("save agy with a default command: %+v, %v", preset, err)
	}
}

func TestUserConfiguresOARRuntime(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	bots, err := engine.New(engine.Config{DataDir: dir, Vault: vaulttest.New(t, dir), Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer bots.Close(context.WithoutCancel(ctx))
	service := New(sqlc.New(conn), bots.Catalog, nil, nil)

	// Given a static model, saving needs no CLI installation.
	p := Provider{ID: "test-oar", API: "oar", Args: "demo", Models: []string{"fixed"}}
	saved, err := service.SetProvider(ctx, p)
	if err != nil || saved.Command != "oar" || saved.Args != "demo" || saved.ModelCount != 1 || saved.Error != "" {
		t.Fatalf("save OAR provider: %+v, %v", saved, err)
	}

	// When the user enters a flag or an invalid runtime, reject it before discovery.
	for _, args := range []string{"", "-v", "demo extra", " demo", "demo\n", "a\u0085b", "a\x00b"} {
		p.Args = args
		if _, err := service.SetProvider(ctx, p); !errors.Is(err, ErrInvalid) {
			t.Fatalf("save runtime %q: %v", args, err)
		}
		if _, err := service.ListProviderModels(ctx, p); !errors.Is(err, ErrInvalid) {
			t.Fatalf("list runtime %q: %v", args, err)
		}
	}

	p.Args = "pi"
	if _, err := service.SetProvider(ctx, p); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "new") {
		t.Fatalf("change saved OAR runtime: %v", err)
	}

	// Then the saved CLI cannot switch protocols.
	p.API, p.Command, p.Args = "acp", "other", ""
	if _, err := service.SetProvider(ctx, p); !errors.Is(err, ErrConflict) {
		t.Fatalf("change protocol: %v", err)
	}
}
