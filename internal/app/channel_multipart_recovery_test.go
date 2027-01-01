package app_test

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/notify"
)

func TestUserFeishuMultipartRetryResumesAfterRestart(t *testing.T) {
	t.Parallel()
	const id, first, second = "multipart-restart", "首片标记", "末片标记"
	dir := t.TempDir()
	f := newFakeFeishu(t)
	d := startFeishu(t, f, dir)
	pairFeishu(t, d, f)
	f.text(t, "multipart-route", "owner", "p2p", "establish route")
	f.waitReply(t, "echo: establish route")
	f.mu.Lock()
	start := len(f.sends)
	f.retryMessageOnce = second
	f.mu.Unlock()
	attempts := func() []feishuSend {
		f.mu.Lock()
		defer f.mu.Unlock()
		return slices.Clone(f.sends[start:])
	}

	// When the second part hits a one-minute rate limit, the first stays confirmed.
	// Reserve the writer before EnqueueInTx reads receipts: the route reply may still be committing.
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "control.sqlite")+"?_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	body := first + strings.Repeat("甲", 5500) + "\n\n" + second + strings.Repeat("乙", 5500)

	started := time.Now()
	enqueueChannelNotice(t, conn, d.mainSession(t), "feishu:owner", id, body)
	eventually(t, "one-minute retry and a persisted first part", func() (bool, any) {
		var retryAt int64
		var state string
		err := conn.QueryRowContext(t.Context(), "SELECT status, retry_at FROM outbox_messages WHERE id=?", id).Scan(&state, &retryAt)
		if err != nil {
			t.Fatal(err)
		}
		n := count(t, conn, "SELECT json_array_length(remote_ids) FROM outbox_messages WHERE id=?", id)
		return state == "pending" && n == 1 && retryAt >= started.Add(time.Minute).UnixMilli() &&
			retryAt <= time.Now().Add(time.Minute+time.Second).UnixMilli(), fmt.Sprintf("state=%s retry=%v confirmed=%d", state, time.UnixMilli(retryAt), n)
	})
	before := attempts()
	if len(before) != 2 || !strings.Contains(before[0].Content, first) || !strings.Contains(before[1].Content, second) {
		t.Fatalf("unexpected pre-restart attempts: %d", len(before))
	}
	d.stop()
	// Move the durable deadline into the past while the sender is stopped.
	if _, err := conn.ExecContext(t.Context(), "UPDATE outbox_messages SET retry_at=? WHERE id=?", time.Now().Add(-time.Second).UnixMilli(), id); err != nil {
		t.Fatal(err)
	}

	startFeishu(t, f, dir)
	// Then only the unconfirmed part is retried, with its original body and ID.
	eventually(t, "multipart notice marked sent", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE id=? AND status='sent'", id)
		return n == 1, n
	})
	got := attempts()
	if len(got) != 3 || got[1] != got[2] || got[1].UUID == "" || got[0].UUID == got[1].UUID {
		t.Fatalf("expected only the second part to repeat with stable body and ID, got %d attempts", len(got))
	}

}

func enqueueChannelNotice(t *testing.T, conn *sql.DB, session int64, peer, id, body string) {
	t.Helper()
	var channelID, route string
	if err := conn.QueryRowContext(t.Context(), "SELECT channel_id, channel_context FROM outbox_messages WHERE kind='reply' AND peer=?", peer).Scan(&channelID, &route); err != nil {
		t.Fatal(err)
	}
	tx, err := conn.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	// Reserve the writer before EnqueueInTx reads receipts, as the production writeTransaction does.
	if _, err := tx.ExecContext(t.Context(), "UPDATE sessions SET id = id WHERE 0"); err != nil {
		t.Fatal(err)
	}
	_, err = notify.EnqueueInTx(t.Context(), sqlc.New(tx), notify.Message{ID: id, EventID: id, BotID: "default", SessionID: session, Kind: "proactive", Peer: peer, ChannelID: channelID, ChannelContext: route, Body: body, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
