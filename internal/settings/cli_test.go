package settings

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/vault/vaulttest"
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
	p := Provider{ID: "test-oar", API: "oar", Args: "demo", Models: []string{"fixed"}}
	saved, err := service.SetProvider(ctx, p)
	if err != nil || saved.Command != "dex-oar" || saved.Args != "demo" || saved.ModelCount != 1 || saved.Error != "" {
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
	if _, err := service.SetProvider(ctx, p); !errors.Is(err, ErrInvalid) {
		t.Fatalf("change protocol: %v", err)
	}
}
