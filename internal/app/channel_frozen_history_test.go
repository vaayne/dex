package app_test

import (
	"crypto/sha256"
	"fmt"
	"testing"
)

func TestUserResumesFrozenFeishuTextAtTheSameDestination(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	f := newFakeFeishu(t)
	d := startFeishu(t, f, data)
	pairFeishu(t, d, f)
	main := d.mainSession(t)
	d.stop()

	// Given a stored text part, independent of the current Part writer.
	const frozen = `{"text":"Frozen plain text"}`
	conn := controlWriteDB(t, data)
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO outbox_messages
		(id, event_id, bot_id, channel_id, session_id, kind, peer, channel_context, body, rendered_message, created_at)
        SELECT 'history-text', 'history-text', 'default', id, ?, 'proactive', 'feishu:owner', json_object('channelId',id,'targetId',target_session_id,'bindingVersion',version,'accountId','app'), 'Do not render this text', ?, 1 FROM channels WHERE platform='feishu'`, main, frozen); err != nil {
		t.Fatal(err)
	}

	// When the controller restarts, then Feishu uses the saved text and the same delivery identity.
	startFeishu(t, f, data)
	f.waitReply(t, "Frozen plain text")
	digest := sha256.Sum256([]byte("history-text:0"))
	want := fmt.Sprintf("%x", digest[:24])
	f.mu.Lock()
	var uuid string
	if len(f.uuids) > 0 {
		uuid = f.uuids[len(f.uuids)-1]
	}
	f.mu.Unlock()
	if uuid != want {
		t.Fatalf("delivery identity = %q, want %q", uuid, want)
	}
	eventually(t, "unchanged frozen Feishu part marked delivered", func() (bool, any) {
		n := count(t, conn, `SELECT count(*) FROM outbox_messages WHERE id = 'history-text' AND status = 'sent'
			AND rendered_message = '{"text":"Frozen plain text"}' AND json_array_length(remote_ids) = 1`)
		return n == 1, n
	})
}

func TestUserResumesHistoricalTelegramRichAndWeChatText(t *testing.T) {
	t.Parallel()
	for _, platform := range []string{"telegram", "wechat"} {
		t.Run(platform, func(t *testing.T) {
			t.Parallel()
			// Given a paired peer and a frozen payload written with the old single-message format.
			const id = "history-single"
			dir := t.TempDir()
			var d *dex
			var peer, frozen string
			var read func() (body, identity string)
			var restart func()
			switch platform {
			case "telegram":
				f := newFakeTelegram(t)
				d = startTelegram(t, f, dir, 42)
				f.message(1, 42, 42, "establish route")
				f.next(t)
				peer, frozen = "telegram:42", `{"rich":{"version":1,"html":"<p>Saved <b>rich</b></p>"}}`
				restart = func() { startDex(t, dir, f.srv.URL) }
				read = func() (string, string) { return f.next(t).RichHTML, "" }
			case "wechat":
				f := newFakeWechat(t)
				d = startWechat(t, f, dir)
				connectWechat(t, d)
				f.batch("history-route", wxText(1, "owner", "establish route"))
				f.next(t)
				peer, frozen = "wechat:owner", `{"text":"Saved WeChat text"}`
				restart = func() { startWechat(t, f, dir) }
				read = func() (string, string) { got := f.next(t); return wxSentText(got), got.Msg.ClientID }
			}
			sessionID := d.mainSession(t)
			conn := controlWriteDB(t, dir)
			// The platform sees the send before Dex commits its receipt. A pending
			// route reply would also retry on restart, ahead of the frozen message.
			eventually(t, "route reply committed", func() (bool, any) {
				n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE kind='reply' AND peer=? AND status='sent'", peer)
				return n == 1, n
			})
			d.stop()
			r, err := conn.ExecContext(t.Context(), `INSERT INTO outbox_messages
				(id, event_id, bot_id, channel_id, session_id, kind, peer, channel_context, body, rendered_message, created_at)
				SELECT ?, ?, 'default', channel_id, ?, 'proactive', peer, channel_context, 'Do not render this body', ?, 1
				FROM outbox_messages WHERE kind='reply' AND peer=?`, id, id, sessionID, frozen, peer)
			if err != nil {
				t.Fatal(err)
			}
			if n, err := r.RowsAffected(); err != nil || n != 1 {
				t.Fatalf("historical fixture inserted %d rows: %v", n, err)
			}

			// When the app starts again, then it sends the saved body unchanged.
			restart()
			got, identity := read()
			want, receipts := "<p>Saved <b>rich</b></p>", 1
			if platform == "wechat" {
				want, receipts = "Saved WeChat text", 0
				if digest := sha256.Sum256([]byte(id + ":0")); identity != fmt.Sprintf("dex:%x", digest[:16]) {
					t.Fatalf("WeChat delivery identity changed: %q", identity)
				}
			}
			if got != want {
				t.Fatalf("saved part changed: got %q, want %q", got, want)
			}
			eventually(t, "historical single part marked sent without conversion", func() (bool, any) {
				n := count(t, conn, `SELECT count(*) FROM outbox_messages o WHERE id=? AND status='sent'
					AND rendered_message=? AND json_array_length(remote_ids)=?`, id, frozen, receipts)
				return n == 1, n
			})
		})
	}
}
