package settings

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/vault/vaulttest"
)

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
	p := Provider{ID: "test-oar", API: "oar", Args: "codex", Models: []string{"fixed"}}
	saved, err := service.SetProvider(ctx, p)
	if err != nil || saved.Command != "oar" || saved.Args != "codex" || saved.ModelCount != 1 || saved.Error != "" {
		t.Fatalf("save Codex provider: %+v, %v", saved, err)
	}

	// An empty runtime defaults to Codex; every other supported runtime is
	// accepted on its own provider, and unknown runtimes are rejected before discovery.
	p.Args = ""
	if saved, err = service.SetProvider(ctx, p); err != nil || saved.Args != "codex" {
		t.Fatalf("default runtime: %+v, %v", saved, err)
	}
	antigravity := Provider{ID: "test-antigravity", API: "oar", Args: "antigravity", Models: []string{"fixed"}}
	if saved, err = service.SetProvider(ctx, antigravity); err != nil || saved.Args != "antigravity" || saved.Command != "oar" {
		t.Fatalf("save Antigravity provider: %+v, %v", saved, err)
	}
	for _, args := range []string{"pi", "-v", "codex extra", " codex", "codex\n", "a\x00b"} {
		p.ID, p.Args = "test-rejected", args
		if _, err := service.SetProvider(ctx, p); !errors.Is(err, ErrInvalid) {
			t.Fatalf("save runtime %q: %v", args, err)
		}
		if _, err := service.ListProviderModels(ctx, p); !errors.Is(err, ErrInvalid) {
			t.Fatalf("list runtime %q: %v", args, err)
		}
	}

	// Then the saved CLI cannot switch protocols.
	p.ID, p.API, p.Command, p.Args = "test-oar", "acp", "other", "codex"
	if _, err := service.SetProvider(ctx, p); !errors.Is(err, ErrInvalid) {
		t.Fatalf("change protocol: %v", err)
	}
}

func TestUserKeepsSupportedOARProvidersOnStartup(t *testing.T) {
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
	q := sqlc.New(conn)
	service := New(q, bots.Catalog, nil, nil)
	for _, provider := range []Provider{
		{ID: "saved-antigravity", API: "oar", Args: "antigravity", Models: []string{"m"}},
		{ID: "saved-pi", API: "oar", Args: "pi", Command: "oar", Models: []string{"m"}},
	} {
		if _, err := service.SetProvider(ctx, provider); err != nil {
			if provider.Args != "pi" {
				t.Fatalf("save %s: %v", provider.ID, err)
			}
			if err := q.UpsertProvider(ctx, sqlc.UpsertProviderParams{
				ID: provider.ID, Name: provider.ID, Api: provider.API, Command: "oar", Args: provider.Args,
				Models: "m", CreatedAt: 1,
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	discovery, err := service.RegisterStartupProviders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := discovery.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := q.ListProviders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	if !slices.Contains(ids, "saved-antigravity") || slices.Contains(ids, "saved-pi") {
		t.Fatalf("startup providers = %v, want Antigravity kept and pi removed", ids)
	}
}
