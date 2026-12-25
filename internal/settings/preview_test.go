package settings

import (
	"context"
	"net/netip"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
)

func TestUserPreviewRejectsUnsupportedAndOfflineRunners(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)
	mgr := runner.NewManager(runner.ManagerConfig{DataDir: dir, Queries: q})
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })
	s := New(conn, nil, nil, mgr)
	// Given a saved administrator domain and no live grants after startup.
	if err := q.SetPreviewSettings(ctx, sqlc.SetPreviewSettingsParams{PreviewDomain: "preview.example.test", PreviewConsole: "https://dex.example.test"}); err != nil {
		t.Fatal(err)
	}
	if err := s.LoadPreview(ctx, netip.MustParseAddrPort("127.0.0.1:18888"), false); err == nil {
		t.Fatal("opened without token")
	}
	if err := s.LoadPreview(ctx, netip.MustParseAddrPort("127.0.0.1:18888"), true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.expose(ctx, "bot", "local", 5173, 30); err != nil {
		t.Fatal(err)
	}
	// When an unavailable environment is selected, never use Local as a fallback.
	for _, kind := range []string{"ssh", "e2b", "runner"} {
		if _, err := q.CreateRunner(ctx, sqlc.CreateRunnerParams{ID: kind, Name: kind, Kind: kind, Config: "{}"}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.expose(ctx, "bot", kind, 5173, 30); err == nil {
			t.Errorf("accepted %s", kind)
		}
	}
}
