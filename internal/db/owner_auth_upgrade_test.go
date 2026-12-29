package db_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestUpgradePreservesOwnerAuthenticationAfterRemovingPreviewSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, domain, console string
		requireAuth           bool
	}{
		{name: "both", domain: "preview.example.test", console: "https://dex.example.test", requireAuth: true},
		{name: "domain_only", domain: "preview.example.test", requireAuth: true},
		{name: "console_only", console: "https://dex.example.test", requireAuth: true},
		{name: "empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "control.sqlite")
			legacy, err := sql.Open("sqlite", "file:"+path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = legacy.Close() })
			migrations := migrationFS(t, func(name string) bool {
				return name <= "20261229110716_require_owner_auth.sql"
			})
			p, err := goose.NewProvider(goose.DialectSQLite3, legacy, migrations)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.UpTo(ctx, 20261229100000); err != nil {
				t.Fatal(err)
			}
			if _, err := legacy.ExecContext(ctx, `UPDATE system_settings
				SET preview_domain = ?, preview_console = ?, update_channel = 'prerelease' WHERE id = 1`, tc.domain, tc.console); err != nil {
				t.Fatal(err)
			}
			if _, err := p.Up(ctx); err != nil {
				t.Fatal(err)
			}
			var columns int
			if err := legacy.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('system_settings')
				WHERE name IN ('preview_domain', 'preview_console')`).Scan(&columns); err != nil || columns != 0 {
				t.Fatalf("legacy Preview columns = %d, want 0 (err=%v)", columns, err)
			}
			var auth bool
			var channel string
			if err := legacy.QueryRowContext(ctx, `SELECT require_owner_auth, update_channel
				FROM system_settings WHERE id = 1`).Scan(&auth, &channel); err != nil || auth != tc.requireAuth || channel != "prerelease" {
				t.Fatalf("upgraded settings: require auth=%t, channel=%q, err=%v; want %t, prerelease", auth, channel, err, tc.requireAuth)
			}

			_, err = p.Down(ctx)
			if tc.requireAuth {
				if err == nil || !strings.Contains(err.Error(), "owner_auth_downgrade_guard") {
					t.Fatalf("downgrade error = %v, want owner auth guard", err)
				}
				if err := legacy.QueryRowContext(ctx, "SELECT require_owner_auth FROM system_settings WHERE id = 1").Scan(&auth); err != nil || !auth {
					t.Fatalf("authentication requirement after rejected downgrade = %t, err=%v", auth, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var domain, console string
			if err := legacy.QueryRowContext(ctx, "SELECT preview_domain, preview_console FROM system_settings WHERE id = 1").Scan(&domain, &console); err != nil || domain != "" || console != "" {
				t.Fatalf("downgraded Preview settings = %q, %q, err=%v; want empty", domain, console, err)
			}
		})
	}
}
