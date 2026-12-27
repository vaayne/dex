package app_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
)

func TestUserOpensAccountDatabaseWithoutLegacyServices(t *testing.T) {
	t.Parallel()
	ctx, root := t.Context(), t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(root, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	token, err := account.Initialize(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = account.Initialize(ctx, conn); !errors.Is(err, account.ErrDenied) {
		t.Fatalf("second enrollment: %v", err)
	}
	if err = conn.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := app.Config{DataDir: root, Home: t.TempDir(), Token: "legacy", ToolEnv: map[string]string{}}
	if legacy, err := app.Start(ctx, cfg); err == nil {
		_ = legacy.Close()
		t.Fatal("legacy app opened accounts")
	}
	cfg.AccountMode = true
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
