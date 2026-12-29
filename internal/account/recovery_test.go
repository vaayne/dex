package account

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserRecoversOnceAfterRestart(t *testing.T) {
	t.Parallel()
	ctx, dir := t.Context(), t.TempDir()
	open := func() *sql.DB {
		t.Helper()
		conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	initial := open()
	if err := InitializeInstallation(ctx, initial, ""); err != nil {
		t.Fatal(err)
	}
	token, err := sqlc.New(initial).GetAccessToken(ctx)
	if err != nil {
		t.Fatal(err)
	}
	code, err := CreateRecoveryCode(ctx, initial, token)
	if err != nil {
		t.Fatal(err)
	}
	if err = initial.Close(); err != nil {
		t.Fatal(err)
	}

	first, second := open(), open()
	type result struct {
		token string
		err   error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for _, conn := range []*sql.DB{first, second} {
		go func() {
			<-start
			replacement, _, err := Recover(ctx, conn, code)
			results <- result{replacement, err}
		}()
	}
	close(start)
	a, b := <-results, <-results
	if b.err == nil {
		a, b = b, a
	}
	if a.err != nil || !errors.Is(b.err, ErrDenied) {
		t.Fatalf("concurrent recovery: %v, %v", a.err, b.err)
	}
	q := sqlc.New(second)
	if _, err = Authenticate(ctx, q, token); !errors.Is(err, ErrDenied) {
		t.Fatalf("old token after recovery: %v", err)
	}
	if user, err := Authenticate(ctx, q, a.token); err != nil || user.ID != "owner" {
		t.Fatalf("replacement token for original owner: %v", err)
	}
}
