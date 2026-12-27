package app_test

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/host/service"
	"github.com/vaayne/dex/internal/host/sysops"
)

func TestUserOpensAccountDatabaseWithoutLegacyServices(t *testing.T) {
	t.Parallel()
	ctx, root := t.Context(), t.TempDir()
	token, err := account.Initialize(ctx, root, confirmTestRecovery)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = account.Initialize(ctx, root, confirmTestRecovery); !errors.Is(err, account.ErrDenied) {
		t.Fatalf("second enrollment: %v", err)
	}
	cfg := app.Config{DataDir: root, Home: t.TempDir(), Token: "legacy", ToolEnv: map[string]string{}}
	if legacy, err := app.Start(ctx, cfg); err == nil {
		_ = legacy.Close()
		t.Fatal("legacy app opened accounts")
	}
	cfg.AccountMode = true
	webDir := t.TempDir()
	for _, page := range []string{"bots", "settings", "integrations", "artifacts"} {
		if err := os.WriteFile(filepath.Join(webDir, page), []byte(page), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg.WebHandler = http.FileServerFS(os.DirFS(webDir))
	instance, err := app.Start(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	srv := httptest.NewServer(instance.Handler())
	defer srv.Close()
	for _, test := range []struct {
		key, path string
		status    int
	}{
		{token, "/bots", http.StatusOK},
		{token, "/settings", http.StatusOK},
		{token, "/integrations", http.StatusNotFound},
		{token, "/artifacts", http.StatusNotFound},
		{"legacy", "/api/bots", http.StatusUnauthorized},
		{token, "/api/bots", http.StatusOK},
		{token, "/api/settings/users", http.StatusOK},
		{token, "/api/bots/default/sessions/main", http.StatusOK},
		{token, "/api/tasks", http.StatusOK},
		{token, "/api/automations", http.StatusForbidden},
		{token, "/api/settings/preview", http.StatusForbidden},
		{token, "/api/models", http.StatusOK},
	} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+test.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+test.key)
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != test.status {
			t.Fatalf("%s: %d", test.path, res.StatusCode)
		}
	}
}

func TestUserEnrollmentBlocksLegacyStartupAndBackup(t *testing.T) {
	t.Parallel()
	ctx, root := t.Context(), t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(root, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	const seed = "INSERT INTO access_token VALUES (1,lower(hex(randomblob(24))))"
	if _, err = conn.ExecContext(ctx, seed); err != nil {
		t.Fatal(err)
	}
	if token, err := service.StoredToken(ctx, root); err != nil || token == "" {
		t.Fatalf("missing original token: %v", err)
	}
	if _, err = account.Initialize(ctx, root, confirmTestRecovery); err != nil {
		t.Fatal(err)
	}
	if _, err = conn.ExecContext(ctx, "DELETE FROM user_tokens"); err != nil {
		t.Fatal(err)
	}
	if _, err = account.Initialize(ctx, root, confirmTestRecovery); !errors.Is(err, account.ErrDenied) {
		t.Fatalf("enrollment reopened after token records were removed: %v", err)
	}
	backup, err := sysops.BackupDatabase(ctx, conn, root, "test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	restore := t.TempDir()
	if err = os.Rename(filepath.Join(sysops.BackupsDir(root), backup.Name), filepath.Join(restore, "control.sqlite")); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, restore} {
		if token, err := service.StoredToken(ctx, dir); err != nil || token != "" {
			t.Fatalf("legacy token after enrollment: %v", err)
		}
		// Use the old startup statements without running any new migrations.
		legacy, err := sql.Open("sqlite", filepath.Join(dir, "control.sqlite")+"?_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = legacy.Close() })
		const blocked = "account database requires an account-aware server"
		if err = sqlc.New(legacy).CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: "default", Name: "Dex"}); err == nil || !strings.Contains(err.Error(), blocked) {
			t.Fatalf("legacy startup: %v", err)
		}
		if _, err = legacy.ExecContext(ctx, seed); err == nil || !strings.Contains(err.Error(), blocked) {
			t.Fatalf("legacy token creation: %v", err)
		}
	}
}

func TestUserCannotEnrollWhileDexOwnsDataDirectory(t *testing.T) {
	t.Parallel()
	ctx, root := t.Context(), t.TempDir()
	instance, err := app.Start(ctx, app.Config{
		DataDir: root, Home: t.TempDir(), Token: "legacy", ToolEnv: map[string]string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if instance != nil {
			_ = instance.Close()
		}
	})
	if _, err = account.Initialize(ctx, root, confirmTestRecovery); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatalf("enrollment while Dex owns the directory: %v", err)
	}
	if err = instance.Close(); err != nil {
		t.Fatal(err)
	}
	instance = nil
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := account.Initialize(ctx, root, confirmTestRecovery)
			results <- err
		}()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatalf("expected one successful enrollment, got %v and %v", first, second)
	}
}

// The isolated tests discard the enrollment code unless they test recovery.
func confirmTestRecovery(string) error { return nil }
