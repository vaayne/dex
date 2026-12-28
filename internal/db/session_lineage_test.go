package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserCannotLinkSessionToAnotherUser(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO users(id,name,role,default_bot_id,created_at)
		VALUES('member','Member','user','coder',1);
		INSERT INTO bots(id,name,model_provider,model_id,owner_id,created_at,shareable)
		VALUES('coder','Coder','','','owner',1,1);
	`); err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(conn)
	params := sqlc.EnsureSessionParams{UserID: "owner", BotID: "coder", ChannelKey: "main", CreatedAt: 1}
	owner, err := q.EnsureSession(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	params.UserID = "member"
	member, err := q.EnsureSession(ctx, params)
	if err != nil || member.ID == owner.ID || member.UserID != "member" {
		t.Fatalf("member's Main was reassigned: %+v, %v", member, err)
	}

	emptyParams := sqlc.EnsureEmptySessionParams{UserID: owner.UserID, BotID: owner.BotID, ChannelKey: "chat:empty", CreatedAt: 2}
	ownerEmpty, err := q.EnsureEmptySession(ctx, emptyParams)
	if err != nil {
		t.Fatal(err)
	}
	emptyParams.UserID = member.UserID
	memberEmpty, err := q.EnsureEmptySession(ctx, emptyParams)
	if err != nil || memberEmpty.ID == ownerEmpty.ID || memberEmpty.UserID != member.UserID {
		t.Fatalf("member's empty Session was reassigned: %+v, %v", memberEmpty, err)
	}
	emptyParams.ChannelKey = "chat:new"
	reused, err := q.EnsureEmptySession(ctx, emptyParams)
	if err != nil || reused.ID != memberEmpty.ID {
		t.Fatalf("member's empty Session was not reused: %+v, %v", reused, err)
	}

	fromOwner := sql.NullInt64{Int64: owner.ID, Valid: true}
	child := sqlc.CreateRelatedSessionParams{
		UserID: member.UserID, BotID: member.BotID, ChannelKey: "chat:member", ParentID: fromOwner, CreatedAt: 2,
	}
	if _, err := q.CreateRelatedSession(ctx, child); err == nil {
		t.Fatal("created a child under another user")
	}
	child.ParentID, child.ForkedFrom = sql.NullInt64{}, fromOwner
	if _, err := q.CreateRelatedSession(ctx, child); err == nil {
		t.Fatal("created a fork from another user")
	}

	child.ParentID = sql.NullInt64{Int64: member.ID, Valid: true}
	child.ForkedFrom = child.ParentID
	created, err := q.CreateRelatedSession(ctx, child)
	if err != nil || created.UserID != member.UserID || created.ForkedFrom != child.ForkedFrom {
		t.Fatalf("same-user child and fork: %+v, %v", created, err)
	}
	if _, err := conn.ExecContext(ctx, "UPDATE sessions SET user_id=? WHERE id=?", member.UserID, owner.ID); err == nil {
		t.Fatal("changed the original Session's user")
	}
	for _, query := range []string{
		"UPDATE sessions SET parent_id=? WHERE id=?",
		"UPDATE sessions SET forked_from=? WHERE id=?",
	} {
		if _, err := conn.ExecContext(ctx, query, owner.ID, created.ID); err == nil {
			t.Fatalf("cross-user Session link accepted via %s", query)
		}
	}
}

func TestUserUpgradeRefusesCrossUserSessionLineage(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 20261228160010); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots (id,name,model_provider,model_id,owner_id,created_at)
		  VALUES ('shared','Shared','','','owner',1);
		INSERT INTO users (id,name,role,default_bot_id,created_at)
		  VALUES ('member','Member','user','shared',1);
		INSERT INTO sessions (id,user_id,bot_id,channel_key,created_at)
		  VALUES (1,'owner','shared','main',1);
		INSERT INTO sessions (id,user_id,bot_id,channel_key,created_at,parent_id,forked_from)
		  VALUES (2,'member','shared','chat:bad',1,1,1);
	`); err != nil {
		t.Fatal(err)
	}

	if _, err := provider.Up(ctx); err == nil {
		t.Fatal("upgraded a library containing a cross-user reference")
	}
	c, err := sqlc.New(conn).GetSession(ctx, 2)
	if err != nil || c.UserID != "member" || c.ParentID.Int64 != 1 || c.ForkedFrom.Int64 != 1 {
		t.Fatalf("rejected migration changed the preview: %+v, %v", c, err)
	}
}
