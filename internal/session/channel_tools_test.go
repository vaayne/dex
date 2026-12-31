package session

import (
	"fmt"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserCanManageChannelsFromWebAndPairedPrivateSession(t *testing.T) {
	t.Parallel()
	// Given a live web input on Main.
	r := startNative(t, "echo")
	id, caller := taskParent(t, r)
	caller.RunInputIDs = []string{caller.SourceRequestID}
	if got, err := r.service.ChannelToolCaller(t.Context(), caller); err != nil || got != id {
		t.Fatalf("web input: session=%d error=%v", got, err)
	}
	// When the owner uses a private chat, alone or in a shared run, the tools stay available.
	for origin, receipt := range pairedToolInputs(t, r, id) {
		if _, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{
			ID: origin, SessionID: id, ChannelContext: receipt, Content: "manage channels", Attachments: "null", Origin: origin, Source: db.SourceUser, CreatedAt: 2,
		}); err != nil {
			t.Fatal(err)
		}
		caller.RunInputIDs = []string{caller.SourceRequestID, origin}
		if got, err := r.service.ChannelToolCaller(t.Context(), caller); err != nil || got != id {
			t.Errorf("mixed web and %s input: session=%d error=%v", origin, got, err)
		}
		private := caller
		private.SourceRequestID = origin
		private.RunInputIDs = []string{origin}
		if got, err := r.service.ChannelToolCaller(t.Context(), private); err != nil || got != id {
			t.Errorf("private %s input: session=%d error=%v", origin, got, err)
		}
	}
}

func pairedToolInputs(t *testing.T, r *nativeTest, id int64) map[string]string {
	t.Helper()
	if _, err := r.q.SetTelegramSettings(t.Context(), sqlc.SetTelegramSettingsParams{ChannelID: "bot", Token: "123:test", AllowedUsers: "7"}); err != nil {
		t.Fatal(err)
	}
	if err := r.q.SetFeishuSettings(t.Context(), sqlc.SetFeishuSettingsParams{ChannelID: "bot.feishu", AppID: "app", OwnerID: "ou_1", Brand: "feishu"}); err != nil {
		t.Fatal(err)
	}
	if err := r.q.SetWechatSettings(t.Context(), sqlc.SetWechatSettingsParams{ChannelID: "bot.wechat", WechatBotID: "wx", Owner: "wx"}); err != nil {
		t.Fatal(err)
	}
	inputs := make(map[string]string)
	for origin, account := range map[string]string{"telegram:7": "123", "feishu:ou_1": "app", "wechat:wx": "wx"} {
		inputs[origin] = fmt.Sprintf(`{"channelId":%q,"targetId":%d,"bindingVersion":1,"accountId":%q}`, testChannelID("bot", origin), id, account)
	}
	return inputs
}
