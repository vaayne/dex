package account

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserHasPrivateMainAndEventSessions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	q := sqlc.New(conn)
	token, err := Create(ctx, conn, "owner", "Member", "user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Authenticate(ctx, q, token); !errors.Is(err, ErrDenied) {
		t.Fatalf("administrator received a usable member credential: %v", err)
	}
	token, err = Claim(ctx, conn, token)
	if err != nil {
		t.Fatal(err)
	}
	u, err := Authenticate(ctx, q, token)
	if err != nil || u.Role != "user" || u.DefaultBotID == "default" {
		t.Fatalf("personal account: %v %v", u, err)
	}
	if _, err = Create(ctx, conn, u.ID, "Another", "admin"); !errors.Is(err, ErrDenied) {
		t.Fatalf("non-admin created account: %v", err)
	}
	if _, err = conn.ExecContext(ctx, `UPDATE bots SET shareable=1 WHERE id=?`, u.DefaultBotID); err != nil {
		t.Fatal(err)
	}
	if err = (Grant{Actor: "owner", User: "owner", Kind: "bot", ID: u.DefaultBotID}).Set(ctx, conn, true); err != nil {
		t.Fatal(err)
	}
	for i, user := range []string{u.ID, "owner"} {
		for n, key := range []string{"main", "event:1"} {
			_, err = conn.ExecContext(ctx, `INSERT INTO sessions(id,user_id,bot_id,channel_key,execution_id,created_at) VALUES(?,?,?,?,?,1)`, i*2+n+1, user, u.DefaultBotID, key, n+1)
			if err != nil {
				t.Fatal(err)
			}
		}
		runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: user, BotID: u.DefaultBotID})
		if err != nil {
			t.Fatal(err)
		}
		session, err := q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{RuntimeID: runtime, ExecutionID: sql.NullInt64{Int64: 1, Valid: true}})
		if err != nil || session.UserID != user || session.ChannelKey != "main" {
			t.Fatalf("runtime lookup for %s: %v %v", user, session, err)
		}
	}
	if _, err = conn.ExecContext(ctx, "UPDATE users SET disabled_at=1 WHERE id=?", u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = Authenticate(ctx, q, token); !errors.Is(err, ErrDenied) {
		t.Fatalf("disabled account: %v", err)
	}
}

func TestUserClaimsAccountOnlyOnce(t *testing.T) {
	t.Parallel()
	ctx, path := t.Context(), filepath.Join(t.TempDir(), "control.sqlite")
	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	other, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	create := func() string {
		t.Helper()
		code, err := Create(ctx, conn, "owner", "Member", "user")
		if err != nil {
			t.Fatal(err)
		}
		return code
	}
	expired := create()
	if _, err = conn.ExecContext(ctx, "UPDATE account_claims SET expires_at=0"); err != nil {
		t.Fatal(err)
	}
	if _, err = Claim(ctx, conn, expired); !errors.Is(err, ErrDenied) {
		t.Fatalf("expired claim: %v", err)
	}
	code := create()
	if _, err = Claim(ctx, conn, expired); !errors.Is(err, ErrDenied) {
		t.Fatalf("replaced claim: %v", err)
	}
	type result struct {
		token string
		err   error
	}
	start, done := make(chan struct{}), make(chan result, 2)
	for _, c := range []*sql.DB{conn, other} {
		go func() {
			<-start
			token, err := Claim(ctx, c, code)
			done <- result{token, err}
		}()
	}
	close(start)
	winner, loser := <-done, <-done
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || !errors.Is(loser.err, ErrDenied) || loser.token != "" {
		t.Fatalf("concurrent claim: %v, %v", winner.err, loser.err)
	}
	if _, err = Authenticate(ctx, sqlc.New(conn), winner.token); err != nil {
		t.Fatal(err)
	}
	if _, err = Create(ctx, conn, "owner", "Member", "user"); !errors.Is(err, ErrDenied) {
		t.Fatalf("issued code for existing user: %v", err)
	}
}
