package settings

import (
	"context"
	"errors"
	"path/filepath"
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

	// An empty runtime defaults to Codex; every other CLI runtime is rejected before discovery.
	p.Args = ""
	if saved, err = service.SetProvider(ctx, p); err != nil || saved.Args != "codex" {
		t.Fatalf("default runtime: %+v, %v", saved, err)
	}
	for _, args := range []string{"pi", "antigravity", "-v", "codex extra", " codex", "codex\n", "a\x00b"} {
		p.Args = args
		if _, err := service.SetProvider(ctx, p); !errors.Is(err, ErrInvalid) {
			t.Fatalf("save runtime %q: %v", args, err)
		}
		if _, err := service.ListProviderModels(ctx, p); !errors.Is(err, ErrInvalid) {
			t.Fatalf("list runtime %q: %v", args, err)
		}
	}

	// Then the saved CLI cannot switch protocols.
	p.API, p.Command, p.Args = "acp", "other", "codex"
	if _, err := service.SetProvider(ctx, p); !errors.Is(err, ErrInvalid) {
		t.Fatalf("change protocol: %v", err)
	}
}
