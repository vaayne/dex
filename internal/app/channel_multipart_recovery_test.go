package app_test

import (
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/notify"
)

func TestUserMultipartRetryResumesAfterRestart(t *testing.T) {
	t.Parallel()
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		t.Run(platform, func(t *testing.T) {
			t.Parallel()
			// Given a paired channel and an earlier delivery with usable context.
			const id, first, second = "multipart-restart", "首片标记", "末片标记"
			dir := t.TempDir()
			var d *dex
			var restart func()
			var attempts func() []deliveryAttempt
			var peer string
			var width int
			switch platform {
			case "telegram":
				f := newFakeTelegram(t)
				d = startTelegram(t, f, dir, 42)
				f.message(1, 42, 42, "establish route")
				f.next(t)
				f.mu.Lock()
				start := len(f.requests)
				f.failures["sendRichMessage"] = []platformFailure{{}, {Code: 429, Retry: 60}}
				f.mu.Unlock()
				peer, width = "telegram:42", 18000
				restart = func() { startTelegram(t, f, dir, 42) }
				attempts = func() []deliveryAttempt {
					f.mu.Lock()
					defer f.mu.Unlock()
					var got []deliveryAttempt
					for _, request := range f.requests[start:] {
						got = append(got, deliveryAttempt{body: request.RichHTML})
					}
					return got
				}
			case "feishu":
				f := newFakeFeishu(t)
				d = startFeishu(t, f, dir)
				pairFeishu(t, d, f)
				f.text(t, "multipart-route", "owner", "p2p", "establish route")
				f.waitReply(t, "echo: establish route")
				f.mu.Lock()
				start := len(f.sends)
				f.retryMessageOnce = second
				f.mu.Unlock()
				peer, width = "feishu:owner", 5500
				restart = func() { startFeishu(t, f, dir) }
				attempts = func() []deliveryAttempt {
					f.mu.Lock()
					defer f.mu.Unlock()
					var got []deliveryAttempt
					for _, send := range f.sends[start:] {
						got = append(got, deliveryAttempt{body: send.Content, id: send.UUID})
					}
					return got
				}
			case "wechat":
				f := newFakeWechat(t)
				d = startWechat(t, f, dir)
				connectWechat(t, d)
				f.batch("multipart-route", wxText(1, "owner", "establish route"))
				f.next(t)
				f.mu.Lock()
				start := len(f.requests)
				f.retryMessageOnce = second
				f.mu.Unlock()
				peer, width = "wechat:owner", 1200
				restart = func() { startWechat(t, f, dir) }
				attempts = func() []deliveryAttempt {
					f.mu.Lock()
					defer f.mu.Unlock()
					var got []deliveryAttempt
					for _, request := range f.requests[start:] {
						if request.Path != "/ilink/bot/sendmessage" {
							continue
						}
						data, err := json.Marshal(request.Body)
						if err != nil {
							t.Fatal(err)
						}
						var send wechatSent
						if err := json.Unmarshal(data, &send); err != nil {
							t.Fatal(err)
						}
						got = append(got, deliveryAttempt{body: wxSentText(send), id: send.Msg.ClientID})
					}
					return got
				}
			}

			// When the second part hits a one-minute rate limit, the first stays confirmed.
			conn := controlWriteDB(t, dir)
			body := first + strings.Repeat("甲", width) + "\n\n" + second + strings.Repeat("乙", width)
			const largeTail = (50 * 32768)
			if platform == "telegram" {
				body += "\n\n" + strings.Repeat("z", largeTail) + "尾部完整"
			}
			started := time.Now()
			enqueueChannelNotice(t, conn, d.mainSession(t), peer, id, body)
			eventually(t, "one-minute retry and a persisted first part", func() (bool, any) {
				var retryAt int64
				var state string
				err := conn.QueryRowContext(t.Context(), "SELECT status, retry_at FROM outbox_messages WHERE id=?", id).Scan(&state, &retryAt)
				if err != nil {
					t.Fatal(err)
				}
				n := count(t, conn, "SELECT count(*) FROM outbox_parts WHERE outbox_id=? AND part_index=0 AND delivered_at IS NOT NULL", id)
				return state == "pending" && n == 1 && retryAt >= started.Add(time.Minute).UnixMilli() &&
					retryAt <= time.Now().Add(time.Minute+time.Second).UnixMilli(), fmt.Sprintf("state=%s retry=%v confirmed=%d", state, time.UnixMilli(retryAt), n)
			})
			before := attempts()
			if len(before) != 2 || !strings.Contains(before[0].body, first) || !strings.Contains(before[1].body, second) {
				t.Fatalf("unexpected pre-restart attempts: %d", len(before))
			}
			d.stop()
			// Move the durable deadline into the past while the sender is stopped.
			if _, err := conn.ExecContext(t.Context(), "UPDATE outbox_messages SET retry_at=? WHERE id=?", time.Now().Add(-time.Second).UnixMilli(), id); err != nil {
				t.Fatal(err)
			}
			if platform == "telegram" {
				// Telegram also persists its platform-wide flood-control deadline.
				if _, err := conn.ExecContext(t.Context(), "UPDATE telegram_settings SET retry_at=0 WHERE bot_id='default'"); err != nil {
					t.Fatal(err)
				}
			}
			restart()
			// Then only the unconfirmed part is retried, with its original body and ID.
			eventually(t, "multipart notice marked sent", func() (bool, any) {
				n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE id=? AND status='sent'", id)
				return n == 1, n
			})
			got := attempts()
			if len(got) < 3 || got[1] != got[2] {
				t.Fatalf("expected only the second part to repeat with stable identity, got %d attempts", len(got))
			}
			if platform == "telegram" {
				var tail int
				for _, part := range got[2:] {
					if strings.Contains(part.body, first) || strings.Contains(part.body, "Full answer in Web.") {
						t.Fatal("restart resent the confirmed part or sent a preview")
					}
					tail += strings.Count(part.body, "z")
				}
				if len(got)-1 <= 50 || tail != largeTail || !strings.Contains(got[len(got)-1].body, "尾部完整") {
					t.Fatalf("large delivery not complete: parts=%d, tail bytes=%d", len(got)-1, tail)
				}
			} else if len(got) != 3 || got[1].id == "" || got[0].id == got[1].id {
				t.Fatalf("expected two stable, distinct part IDs across three attempts, got %d attempts", len(got))
			}
			if n := count(t, conn, "SELECT count(*) FROM outbox_parts WHERE outbox_id=?", id); n != 0 {
				t.Fatalf("sent notice retained %d staged parts", n)
			}
		})
	}
}

type deliveryAttempt struct{ body, id string }

func enqueueChannelNotice(t *testing.T, conn *sql.DB, session int64, peer, id, body string) {
	t.Helper()
	var route string
	if err := conn.QueryRowContext(t.Context(), "SELECT channel_context FROM outbox_messages WHERE kind='reply' AND peer=?", peer).Scan(&route); err != nil {
		t.Fatal(err)
	}
	tx, err := conn.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	_, err = notify.EnqueueInTx(t.Context(), sqlc.New(tx), notify.Message{ID: id, EventID: id, BotID: "default", SessionID: session, Kind: "proactive", Peer: peer, ChannelContext: route, Body: body, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
