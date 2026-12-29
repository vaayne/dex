package db_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserMigratesThreePartBotInstructionsIntoSingleField(t *testing.T) {
	t.Parallel()
	// Given a pre-migration database with Bots covering all combinations of Shared, Main, Work, and long content.
	ctx, path := t.Context(), filepath.Join(t.TempDir(), "control.sqlite")
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.UpTo(ctx, 20261228190000); err != nil {
		t.Fatal(err)
	}

	longShared := strings.Repeat("S", 35000)
	longMain := strings.Repeat("M", 35000)
	longWork := strings.Repeat("W", 35000)
	var allUnicodeSpaces strings.Builder
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if unicode.IsSpace(r) {
			allUnicodeSpaces.WriteRune(r)
		}
	}

	cases := []struct {
		id     string
		shared string
		main   string
		work   string
		want   string
	}{
		{id: "all-three", shared: "  shared-line\nline2", main: "main-line", work: "work-line  ", want: "  shared-line\nline2\n\nmain-line\n\nwork-line  "},
		{id: "no-dedup", shared: "same", main: "same", work: "same", want: "same\n\nsame\n\nsame"},
		{id: "shared-main", shared: "shared", main: "main", work: "", want: "shared\n\nmain"},
		{id: "shared-work", shared: "shared", main: "", work: "work", want: "shared\n\nwork"},
		{id: "main-work", shared: "", main: "main", work: "work", want: "main\n\nwork"},
		{id: "shared-only", shared: "shared", main: "", work: "", want: "shared"},
		{id: "main-only", shared: "", main: "main", work: "", want: "main"},
		{id: "work-only", shared: "", main: "", work: "work", want: "work"},
		{id: "blank-middle", shared: "shared", main: " \t\r\n ", work: "work", want: "shared\n\nwork"},
		{id: "unicode-blank-middle", shared: "A", main: "\u3000", work: "A", want: "A\n\nA"},
		{id: "all-unicode-spaces", shared: "\u3000保留原文\u3000", main: allUnicodeSpaces.String(), work: "结尾", want: "\u3000保留原文\u3000\n\n结尾"},
		{id: "all-empty", shared: "", main: "", work: "", want: ""},
		{id: "all-blank", shared: "  ", main: "\n\u00a0", work: "\t\u3000", want: ""},
		{id: "long-content", shared: longShared, main: longMain, work: longWork, want: longShared + "\n\n" + longMain + "\n\n" + longWork},
	}

	for i, tc := range cases {
		if _, err = conn.ExecContext(ctx,
			`INSERT INTO bots(id,name,model_provider,model_id,instructions,main_instructions,work_instructions,created_at) VALUES (?,?,?,?,?,?,?,?)`,
			tc.id, tc.id, "faux", "echo", tc.shared, tc.main, tc.work, int64(i+1),
		); err != nil {
			t.Fatalf("insert %s: %v", tc.id, err)
		}
	}
	if err = conn.Close(); err != nil {
		t.Fatal(err)
	}

	// When Dex opens the database, upgrades it, and restarts a second time.
	for start := range 2 {
		upgraded, err := db.Open(ctx, path)
		if err != nil {
			t.Fatalf("open %d: %v", start, err)
		}
		q := sqlc.New(upgraded)
		for _, tc := range cases {
			got, err := q.GetBot(ctx, tc.id)
			if err != nil {
				t.Fatalf("open %d get %s: %v", start, tc.id, err)
			}
			if got.Instructions != tc.want {
				t.Fatalf("open %d bot %s: len=%d want len=%d", start, tc.id, len(got.Instructions), len(tc.want))
			}
		}
		var result string
		if err = upgraded.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil || result != "ok" {
			t.Fatalf("open %d integrity: %s %v", start, result, err)
		}
		if err = upgraded.QueryRowContext(ctx, "PRAGMA foreign_key_check").Scan(); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("open %d foreign keys: %v", start, err)
		}
		if err = upgraded.Close(); err != nil {
			t.Fatalf("close %d: %v", start, err)
		}
	}
}
