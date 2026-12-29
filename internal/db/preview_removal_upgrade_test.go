package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestUpgradeDropsPreviewSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, domain, console string
	}{
		{name: "both", domain: "preview.example.test", console: "https://dex.example.test"},
		{name: "domain_only", domain: "preview.example.test"},
		{name: "console_only", console: "https://dex.example.test"},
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
				return name <= "20261229110716_drop_preview_settings.sql"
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
				WHERE name IN ('preview_domain', 'preview_console', 'require_owner_auth')`).Scan(&columns); err != nil || columns != 0 {
				t.Fatalf("retired columns = %d, want 0 (err=%v)", columns, err)
			}
			var channel string
			if err := legacy.QueryRowContext(ctx, `SELECT update_channel FROM system_settings WHERE id = 1`).Scan(&channel); err != nil || channel != "prerelease" {
				t.Fatalf("upgraded update channel = %q, err=%v; want prerelease", channel, err)
			}

			if _, err := p.Down(ctx); err != nil {
				t.Fatal(err)
			}
			var domain, console string
			if err := legacy.QueryRowContext(ctx, "SELECT preview_domain, preview_console FROM system_settings WHERE id = 1").Scan(&domain, &console); err != nil || domain != "" || console != "" {
				t.Fatalf("downgraded Preview settings = %q, %q, err=%v; want empty", domain, console, err)
			}
		})
	}
}
