package app_test

import (
	"encoding/json/v2"
	"net/http"
	"strings"
	"testing"
)

func TestUserFeishuPostAcceptLostResponseReusesSameUUID(t *testing.T) {
	t.Parallel()
	// Given a Feishu channel where the first final send is accepted remotely but its response is lost.
	dir := t.TempDir()
	f := newFakeFeishu(t)
	d := startFeishu(t, f, dir)
	pairFeishu(t, d, f)
	conn := controlWriteDB(t, dir)

	f.mu.Lock()
	f.uuids = nil
	f.lostAccepts = 1
	f.mu.Unlock()

	// The final summary must use the same UUID on every attempt.
	long := strings.Repeat("lost-resp ", 500) + "TAIL_MARKER"
	f.text(t, "lost-resp-1", "owner", "p2p", long)
	eventually(t, "feishu outbox delivered after lost response retry", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE status='sent' AND peer='feishu:owner' AND kind='reply'")
		return n == 1, n
	})

	// Then the retried POST reused the exact same delivery UUID so Feishu can deduplicate within its window.
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.uuids) < 2 {
		t.Fatalf("expected at least 2 POST attempts with UUIDs, got %v", f.uuids)
	}
	seen := map[string]int{}
	reused := false
	for _, u := range f.uuids {
		seen[u]++
		if seen[u] >= 2 {
			reused = true
		}
	}
	if !reused {
		t.Fatalf("retry did not reuse delivery UUID: all=%v", f.uuids)
	}
}

func TestUserFeishuCardFallbackTransientFailureReusesTextUUID(t *testing.T) {
	t.Parallel()
	// Given a Feishu channel that rejects interactive cards (230001) and fails the first text fallback transiently.
	f := newFakeFeishu(t)
	d := startFeishu(t, f, t.TempDir())
	pairFeishu(t, d, f)

	f.mu.Lock()
	f.rejectCards = true
	f.textFailures = 1
	f.uuids = nil
	f.mu.Unlock()

	f.text(t, "fallback-retry-1", "owner", "p2p", "card fallback retry")
	f.waitReply(t, "echo: card fallback retry")

	// Then the retried text fallback used the exact same delivery UUID.
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.textAttempts < 2 {
		t.Fatalf("expected >= 2 text fallback attempts, got %d", f.textAttempts)
	}
	if len(f.uuids) < 2 {
		t.Fatalf("expected UUIDs on retries, got %v", f.uuids)
	}
	// The card and both text attempts share one delivery UUID.
	if len(f.uuids) != 3 || f.uuids[0] != f.uuids[1] || f.uuids[1] != f.uuids[2] {
		t.Fatalf("text fallback retry changed UUID: %v", f.uuids)
	}
}

func TestUserFeishuCredentialRotationRevokesPendingOutbox(t *testing.T) {
	t.Parallel()
	// Given a pending Feishu outbox reply blocked by platform errors.
	dir := t.TempDir()
	f := newFakeFeishu(t)
	d := startFeishu(t, f, dir)
	pairFeishu(t, d, f)
	conn := controlWriteDB(t, dir)

	f.mu.Lock()
	f.fail = true
	f.mu.Unlock()

	f.text(t, "revoke-pending-1", "owner", "p2p", "secret before rotation")
	eventually(t, "pending feishu outbox row", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE status='pending' AND peer='feishu:owner'")
		return n == 1, n
	})

	// When Feishu credentials are deleted (or rotated to a new app), the pending outbox row is revoked atomically.
	d.must(t, http.MethodDelete, d.channel(t, "default", "feishu")+"/feishu", nil, nil)
	eventually(t, "revoked feishu outbox row", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE status='failed' AND peer='feishu:owner'")
		return n == 1, n
	})

	// And even after re-enabling sends, the revoked message is never delivered.
	f.mu.Lock()
	f.fail = false
	msgs := append([]string(nil), f.messages...)
	f.mu.Unlock()
	for _, msg := range msgs {
		if strings.Contains(msg, "secret before rotation") {
			t.Fatalf("revoked message was sent: %q", msg)
		}
	}
}

func TestUserFeishuRestartsWithTheFrozenCardAndUUID(t *testing.T) {
	t.Parallel()
	for _, legacy := range []bool{false, true} {
		name := "schema 2.0"
		if legacy {
			name = "legacy text-only row"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given a paired channel and an interactive send that the service rejects with 503.
			dir := t.TempDir()
			f := newFakeFeishu(t)
			d := startFeishu(t, f, dir)
			pairFeishu(t, d, f)
			f.mu.Lock()
			f.fail = true
			first := len(f.sends)
			f.mu.Unlock()
			f.text(t, "frozen-card", "owner", "p2p", "归档\n\n**1. 阶段**\n\n正文结束")
			conn := controlWriteDB(t, dir)
			var stored string
			eventually(t, "Feishu card frozen before the failed request", func() (bool, any) {
				err := conn.QueryRowContext(t.Context(), "SELECT rendered_message FROM outbox_messages WHERE kind='reply' AND status='pending' AND attempts>0").Scan(&stored)
				return err == nil && stored != "", err
			})
			d.stop()
			var part struct {
				Card string `json:"card"`
				Text string `json:"text"`
			}
			if err := json.Unmarshal([]byte(stored), &part); err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			failed := append([]feishuSend(nil), f.sends[first:]...)
			f.fail = false
			f.mu.Unlock()
			if len(failed) == 0 || part.Card == "" || !strings.Contains(part.Card, `"schema":"2.0"`) {
				t.Fatalf("no frozen 2.0 card: %s", stored)
			}
			for _, send := range failed {
				if send.Kind != "interactive" || send.UUID != failed[0].UUID || send.Content != part.Card || send.Bytes > 29000 {
					t.Fatalf("503 changed frozen payload: %+v", send)
				}
			}
			if legacy {
				execSQL(t, conn, "UPDATE outbox_messages SET rendered_message=json_remove(rendered_message,'$.card') WHERE kind='reply'")
			}
			execSQL(t, conn, "UPDATE outbox_messages SET retry_at=0 WHERE kind='reply'")
			// When Dex restarts, the stored row is resent without using the live renderer.
			startFeishu(t, f, dir)
			eventually(t, "Feishu confirms the resumed row", func() (bool, any) {
				n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE kind='reply' AND status='sent'")
				return n == 1, n
			})
			// Then new rows resend the exact card; old values still send with the same UUID.
			f.mu.Lock()
			defer f.mu.Unlock()
			resumed := f.sends[len(f.sends)-1]
			if resumed.UUID != failed[0].UUID || resumed.Kind != "interactive" {
				t.Fatalf("resumed protocol: %+v", resumed)
			}
			if legacy {
				if strings.Contains(resumed.Content, `"schema":"2.0"`) || !strings.Contains(resumed.Content, "正文结束") {
					t.Fatalf("legacy content: %q", resumed.Content)
				}
			} else if resumed.Content != part.Card || resumed.Bytes != failed[0].Bytes {
				t.Fatal("card changed across restart")
			}
		})
	}
}

func TestUserFeishuDoesNotChangeFormatOnCardSizeRejection(t *testing.T) {
	t.Parallel()
	// Given a platform-side size rejection rather than an unsupported-card error.
	f := newFakeFeishu(t)
	dir := t.TempDir()
	d := startFeishu(t, f, dir)
	pairFeishu(t, d, f)
	f.mu.Lock()
	f.rejectCardCode = 230025
	start := len(f.sends)
	f.mu.Unlock()
	// When the platform refuses the card, Dex records failure and does not send text.
	f.text(t, "size-rejection", "owner", "p2p", "card only")
	conn := controlWriteDB(t, dir)
	eventually(t, "size rejection recorded without fallback", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE kind='reply' AND status='failed'")
		return n == 1, n
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	sends := f.sends[start:]
	if len(sends) != 1 || sends[0].Kind != "interactive" {
		t.Fatalf("size rejection changed format: %+v", sends)
	}
}
