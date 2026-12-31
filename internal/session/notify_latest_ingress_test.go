package session

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

func TestUserImplicitNotificationUsesOnlyTheLatestAuthorizedChannelInput(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	convID, webCall := taskParent(t, r)
	// Given Telegram owners 42 and 43 on account 123, a WeChat owner, and Telegram 42 as the default.
	if _, err := r.q.SetTelegramSettings(ctx, sqlc.SetTelegramSettingsParams{ChannelID: "bot", Token: "123:fixture", AllowedUsers: "42,43"}); err != nil {
		t.Fatal(err)
	}
	if err := r.q.SetWechatSettings(ctx, sqlc.SetWechatSettingsParams{ChannelID: "bot.wechat", WechatBotID: "wx", Owner: "owner"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.SetPrimaryNotificationTarget(ctx, sqlc.SetPrimaryNotificationTargetParams{ID: "bot", PrimaryNotificationTarget: sql.NullString{String: "123/telegram:42", Valid: true}}); err != nil {
		t.Fatal(err)
	}
	// Staged input reaches the shared write path with its adapter check.
	r.service.ConfigureChannelStaging(
		func(context.Context, *sqlc.Queries, string, bool) (StagedSource, error) { return StagedSource{}, nil },
		func(context.Context, *sqlc.Queries, string, string, Message) error { return nil },
		func(context.Context, *sqlc.Queries, string) error { return nil },
	)
	accept := func(peer, source, account, sender string, m Message) {
		t.Helper()
		m.Content = source
		m.ChannelContext = ChannelContext{AccountID: account, SenderID: sender, MessageID: source}
		if err := testAcceptMessage(ctx, r.service, peer, source, m); err != nil {
			t.Fatalf("accept %s: %v", source, err)
		}
	}
	calls := 0
	notifyKey := func(call engine.TaskContext, key, channel string) (string, error) {
		call.Key = key
		return r.service.ToolNotifyUser(ctx, call, NotifyUserArgs{Content: key, Channel: channel, Final: new(false)})
	}
	notify := func(call engine.TaskContext, channel string) (string, error) {
		calls++
		return notifyKey(call, fmt.Sprintf("bot/notify-%d", calls), channel)
	}
	route := func(id string) (string, ChannelContext) {
		t.Helper()
		row, err := r.q.GetOutboxMessage(ctx, id)
		if err != nil {
			t.Fatalf("outbox %s: %v", id, err)
		}
		var identity ChannelContext
		if err := json.Unmarshal([]byte(row.ChannelContext), &identity); err != nil {
			t.Fatal(err)
		}
		return row.Peer, identity
	}
	want := func(what string, call engine.TaskContext, peer, account, sender string) string {
		t.Helper()
		id, err := notify(call, "")
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		identity := ChannelContext{BindingVersion: 1, ChannelID: testChannelID("bot", peer), TargetID: convID, AccountID: account, SenderID: sender}
		if gotPeer, gotIdentity := route(id); gotPeer != peer || gotIdentity != identity {
			t.Fatalf("%s: route=%s %+v, want %s %+v", what, gotPeer, gotIdentity, peer, identity)
		}
		return id
	}

	// With no channel input, the static default remains the route.
	want("no history", webCall, "telegram:42", "123", "")

	// Another Bot's channel input, Web input, and system wakes do not switch this Bot.
	if err := r.q.CreateBotIfMissing(ctx, sqlc.CreateBotIfMissingParams{ID: "other", Name: "Other"}); err != nil {
		t.Fatal(err)
	}
	other, err := r.q.EnsureSession(ctx, sqlc.EnsureSessionParams{BotID: "other", ChannelKey: MainKey, Title: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []sqlc.CreateSubmissionParams{
		{ID: "other-bot", SessionID: other.ID, Origin: "wechat:owner", Source: db.SourceUser, ChannelContext: `{"accountId":"wx"}`},
		{ID: "web-later", SessionID: convID, Origin: "web", Source: db.SourceUser},
		{ID: "wake-later", SessionID: convID, Origin: "telegram:43", Source: db.SourceWake},
		{ID: "result-later", SessionID: convID, Origin: "", Source: db.SourceChild},
	} {
		sub.Content, sub.Attachments, sub.CreatedAt = "later", "null", r.service.now().UnixMilli()
		if _, err := r.q.CreateSubmission(ctx, sub); err != nil {
			t.Fatal(err)
		}
	}
	want("non-channel input", webCall, "telegram:42", "123", "")

	// When owner 43 writes, the exact peer, account, and sender become the route.
	accept("telegram:43", "telegram:123:43:1", "123", "43", Message{})
	tgCall := webCall
	tgCall.SourceRequestID = sourceID(t, r, "telegram:123:43:1")
	want("Telegram peer 43", webCall, "telegram:43", "123", "43")

	// A command received at exactly the same time cannot replace that message.
	input, err := r.q.GetSubmission(ctx, tgCall.SourceRequestID)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.q.CreateChannelCommand(ctx, sqlc.CreateChannelCommandParams{
		ChannelID: "bot", SourceKey: "tied-command", Peer: "telegram:42", ChannelKey: MainKey,
		Command: "/help", ChannelContext: `{"channelId":"bot","targetId":1,"bindingVersion":1,"accountId":"123"}`, ReceivedAt: input.ReceivedAt,
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.q.CompleteChannelCommand(ctx, sqlc.CompleteChannelCommandParams{SourceKey: "tied-command", Answer: "help"}); err != nil {
		t.Fatal(err)
	}
	want("command tie", webCall, "telegram:43", "123", "43")

	// When the owner switches to WeChat, an older album stored later does not switch back.
	accept("wechat:owner", "wechat:wx:1", "wx", "owner", Message{})
	accept("telegram:42", "telegram:123:42:album", "123", "42", Message{AlbumSource: "album", ReceivedAt: 1})
	replayed := want("WeChat after a late album", webCall, "wechat:owner", "wx", "owner")
	replayKey := fmt.Sprintf("bot/notify-%d", calls)

	// An explicit channel wins and keeps its pairing check.
	id, err := notify(webCall, "telegram:42")
	if err != nil {
		t.Fatal(err)
	}
	if peer, _ := route(id); peer != "telegram:42" {
		t.Fatalf("explicit route=%s", peer)
	}
	if _, err := notify(webCall, "telegram:99"); err == nil {
		t.Fatal("explicit unpaired target was accepted")
	}

	// When the WeChat owner is revoked, nothing falls back to Telegram or the static default.
	if err := r.q.SetWechatSettings(ctx, sqlc.SetWechatSettingsParams{ChannelID: "bot.wechat", WechatBotID: "wx", Owner: ""}); err != nil {
		t.Fatal(err)
	}
	var before int
	if err := r.conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE channel <> 'web'`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	webID, err := notify(webCall, "")
	if err != nil {
		t.Fatalf("Web source after revocation: %v", err)
	}
	if _, err := notify(tgCall, ""); !errors.Is(err, errLatestChannelUnauthorized) {
		t.Fatalf("channel source after revocation: %v", err)
	}
	var after, notices int
	if err := r.conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE channel <> 'web'`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if err := r.conn.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE channel = 'web' AND id = ?`, webID).Scan(&notices); err != nil {
		t.Fatal(err)
	}
	if after != before || notices != 1 {
		t.Fatalf("revoked route queued %d channel rows and %d Web notices", after-before, notices)
	}
	if peer, _ := route(replayed); peer != "wechat:owner" {
		t.Fatalf("revocation changed a stored route to %s", peer)
	}

	// A tool replay keeps its first receipt even after the route changes.
	again, err := notifyKey(webCall, replayKey, "")
	if err != nil || again != replayed {
		t.Fatalf("replay=%q, want %q: %v", again, replayed, err)
	}

	// A storage failure in the authorization check is not treated as a revocation.
	failure := errors.New("authorization storage unavailable")
	r.service.ConfigureChannelPolicy(ChannelPolicy{
		CheckInputIn: func(context.Context, *sqlc.Queries, string, string, ChannelContext) error { return failure },
		Route:        testChannelRoute,
	})
	if _, err := notify(webCall, ""); !errors.Is(err, failure) {
		t.Fatalf("check failure: %v, want the storage error", err)
	}
}

func sourceID(t *testing.T, r *nativeTest, source string) string {
	t.Helper()
	var id string
	if err := r.conn.QueryRowContext(t.Context(), `SELECT id FROM submissions WHERE source_key = ?`, source).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
