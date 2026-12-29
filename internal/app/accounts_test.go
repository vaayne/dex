package app_test

import (
	"context"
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
	"github.com/vaayne/dex/internal/host/sysops"
)

func TestUserOpensAccountDatabaseWithoutLegacyServices(t *testing.T) {
	t.Parallel()
	ctx, root := t.Context(), t.TempDir()
	token, err := installationTokenForTest(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	cfg := app.Config{DataDir: root, Home: t.TempDir(), ToolEnv: map[string]string{}}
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
	conn, err := db.Open(ctx, filepath.Join(root, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	memberCode, err := account.Create(ctx, conn, "owner", "Member", "user")
	if err != nil {
		t.Fatal(err)
	}
	memberToken, err := account.Claim(ctx, conn, memberCode)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		key, path string
		status    int
	}{
		{token, "/bots", http.StatusOK},
		{token, "/settings", http.StatusOK},
		{token, "/integrations", http.StatusOK},
		{token, "/artifacts", http.StatusOK},
		{"legacy", "/api/bots", http.StatusUnauthorized},
		{token, "/api/bots", http.StatusOK},
		{token, "/api/settings/users", http.StatusOK},
		{token, "/api/bots/default/sessions/main", http.StatusOK},
		{token, "/api/tasks", http.StatusOK},
		{token, "/api/automations", http.StatusOK},
		{token, "/api/settings/preview", http.StatusOK},
		{memberToken, "/api/settings/preview", http.StatusForbidden},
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

func TestUserBackupKeepsAccountsAndBlocksOlderStartup(t *testing.T) {
	t.Parallel()
	ctx, root := t.Context(), t.TempDir()
	token, err := installationTokenForTest(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, filepath.Join(root, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	backup, err := sysops.BackupDatabase(ctx, conn, root, "test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	restore := t.TempDir()
	if err := os.Rename(filepath.Join(sysops.BackupsDir(root), backup.Name), filepath.Join(restore, "control.sqlite")); err != nil {
		t.Fatal(err)
	}
	restored, err := db.Open(ctx, filepath.Join(restore, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	q := sqlc.New(restored)
	if owner, err := account.Authenticate(ctx, q, token); err != nil || owner.ID != "owner" {
		t.Fatalf("admin credential after restore: %v", err)
	}
	const blocked = "account database requires an account-aware server"
	if err := q.CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: "default", Name: "Dex"}); err == nil || !strings.Contains(err.Error(), blocked) {
		t.Fatalf("older startup after restore: %v", err)
	}
}

func TestUserCannotStartDexTwiceInTheSameDirectory(t *testing.T) {
	t.Parallel()
	ctx, root := t.Context(), t.TempDir()
	cfg := app.Config{DataDir: root, Home: t.TempDir()}
	instance, err := app.Start(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	if _, err := app.Start(ctx, cfg); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatalf("second startup in the same directory: %v", err)
	}
}

func installationTokenForTest(ctx context.Context, dir string) (_ string, err error) {
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	if err := account.InitializeInstallation(ctx, conn, ""); err != nil {
		return "", err
	}
	return sqlc.New(conn).GetAccessToken(ctx)
}
