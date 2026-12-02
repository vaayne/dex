package app_test

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestUserNotifyFileFollowsSelectedTelegramRoute(t *testing.T) {
	t.Parallel()
	// Given a WeChat input and an authorized Telegram notification target.
	data := t.TempDir()
	tg, wx := newFakeTelegram(t), newFakeWechat(t)
	d := startTelegramAndWechat(t, tg, wx, data, map[string]any{"token": fakeToken, "allowedUsers": []int64{42}})
	telegramSource(t, data, "report.txt", []byte("original report"))
	d.setModel(t, "tool")

	// When the model sends the text and file in one notification.
	wx.batch("1", wxText(1, "owner", `notify_user {"content":"Report ready","path":"report.txt","channel":"telegram"}`))

	// Then both parts go to Telegram, and the file is also in Artifacts.
	waitSend(t, "selected Telegram text", func() []channelSend { return tgSends(tg) }, channelSend{Peer: "telegram:42", Text: "Report ready"})
	if got := listArtifacts(t, d, "default"); len(got) != 1 || got[0].Name != "report.txt" {
		t.Fatalf("notification did not publish report.txt: %+v", got)
	}
	media := nextTelegramMedia(t, tg.mediaSent)
	if media.Chat != "42" || media.Name != "report.txt" || media.Body != "original report" {
		t.Fatalf("selected Telegram attachment = %+v", media)
	}
}

func TestUserNotifyFileFallsBackToArtifactURL(t *testing.T) {
	t.Parallel()
	// Given a WeChat destination without native outbound files.
	data := t.TempDir()
	tg, wx := newFakeTelegram(t), newFakeWechat(t)
	d := startTelegramAndWechat(t, tg, wx, data, map[string]any{"token": fakeToken, "allowedUsers": []int64{42}})
	telegramSource(t, data, "notes.txt", []byte("meeting notes"))
	wx.batch("1", wxText(1, "owner", "open conversation"))
	waitSend(t, "WeChat reply", func() []channelSend { return wxSends(t, wx) }, channelSend{Peer: "wechat:owner", Text: "echo: open conversation"})
	d.setModel(t, "tool")

	// When a Web turn sends a file to that destination.
	d.send(t, d.mainSession(t), `notify_user {"content":"Notes ready","path":"notes.txt","channel":"wechat"}`)

	// Then the destination receives the text and a working artifact URL.
	waitSend(t, "WeChat notification with URL", func() []channelSend { return wxSends(t, wx) }, channelSend{Peer: "wechat:owner", Text: "/api/bots/default/artifacts/notes.txt\n\nNotes ready"})
	if _, body := readArtifact(t, d, "default", "notes.txt"); string(body) != "meeting notes" {
		t.Fatalf("artifact bytes = %q", body)
	}
}

func TestUserNotifyFileKeepsQuietHoursAndReplacesPendingAttachment(t *testing.T) {
	t.Parallel()
	// Given Quiet Hours, a paired recipient, and a Web notification with a native file.
	data := t.TempDir()
	tg := newFakeTelegram(t)
	d := startTelegram(t, tg, data, 42)
	now := time.Now().UTC()
	d.must(t, http.MethodPut, "/api/settings/quiet-hours", map[string]string{
		"start": now.Add(-time.Hour).Format("15:04"), "end": now.Add(time.Hour).Format("15:04"), "timezone": "UTC",
	}, nil)
	d.setModel(t, "tool")
	main := d.mainSession(t)
	conn := sessionDB(t, d)
	telegramSource(t, data, "draft.txt", []byte("old report"))
	d.send(t, main, `notify_user {"content":"Draft ready","path":"draft.txt","topicKey":"report","channel":"telegram","final":false}`)
	d.awaitIdle(t, main)
	var draftID string
	eventually(t, "both parts of the draft wait until the same time", func() (bool, any) {
		var n int
		err := conn.QueryRowContext(t.Context(), `SELECT p.id, count(f.id) FROM outbox_messages p
JOIN outbox_messages f ON f.id = 'file:' || p.id
JOIN outbox_files s ON s.outbox_id = f.id
WHERE p.body = 'Draft ready' AND p.status = 'pending' AND f.status = 'pending'
  AND p.peer = f.peer AND p.channel_context = f.channel_context
  AND p.deliver_after = f.deliver_after AND p.deliver_after > ?`, now.UnixMilli()).Scan(&draftID, &n)
		return err == nil && n == 1, n
	})

	// A snapshot write failure must not enqueue text or cancel the draft.
	writer := controlWriteDB(t, data)
	execSQL(t, writer, `CREATE TRIGGER test_reject_snapshot BEFORE INSERT ON outbox_files
WHEN NEW.name = 'broken.txt' BEGIN SELECT RAISE(ABORT, 'test snapshot failure'); END`)
	telegramSource(t, data, "broken.txt", []byte("broken update"))
	answer := taskTurn(t, d, main, `notify_user {"content":"Broken update","path":"broken.txt","topicKey":"report","channel":"telegram","final":false}`)
	if !strings.Contains(answer, "test snapshot failure") {
		t.Fatalf("expected snapshot write error, got %q", answer)
	}
	if got := count(t, conn, `SELECT count(*) FROM outbox_messages
WHERE body IN ('Draft ready', 'draft.txt') AND status = 'pending'`); got != 2 {
		t.Fatalf("failed update affected %d pending draft parts, want 2", got)
	}
	if got := count(t, conn, `SELECT count(*) FROM outbox_messages WHERE body IN ('Broken update', 'broken.txt')`); got != 0 {
		t.Fatalf("failed update enqueued %d parts", got)
	}

	// When the report is ready, replace the unsent draft with a new file.
	telegramSource(t, data, "final.txt", []byte("final report"))
	d.send(t, main, `notify_user {"content":"Final ready","path":"final.txt","topicKey":"report","channel":"telegram","urgent":true}`)
	waitSend(t, "final report text", func() []channelSend { return tgSends(tg) }, channelSend{Peer: "telegram:42", Text: "Final ready"})
	if media := nextTelegramMedia(t, tg.mediaSent); media.Name != "final.txt" || media.Body != "final report" {
		t.Fatalf("final attachment = %+v", media)
	}

	// Then both draft rows are superseded and their unused snapshot is gone.
	var rows, snapshots int
	if err := conn.QueryRowContext(t.Context(), `SELECT
  (SELECT count(*) FROM outbox_messages WHERE id IN (?, 'file:' || ?) AND status = 'superseded'),
  (SELECT count(*) FROM outbox_files WHERE outbox_id = 'file:' || ?)`, draftID, draftID, draftID).Scan(&rows, &snapshots); err != nil || rows != 2 || snapshots != 0 {
		t.Fatalf("draft superseded rows=%d, snapshots=%d, err=%v", rows, snapshots, err)
	}
}

func TestUserChildCanPublishFileButCannotNotify(t *testing.T) {
	t.Parallel()
	// Given a parent with an authorized user destination and a child with workspace files.
	data := t.TempDir()
	tg := newFakeTelegram(t)
	d := startTelegram(t, tg, data, 42)
	telegramSource(t, data, "child.txt", []byte("child report"))
	telegramSource(t, data, "blocked.txt", []byte("not sent"))
	parent := newParent(t, d)

	// When a child publishes, its turn continues and the parent receives the URL in its result.
	spawnChild(t, d, parent, "Publish report", `notify_user {"path":"child.txt","publishOnly":true}`, "tool")
	conn := sessionDB(t, d)
	eventually(t, "parent receives artifact URL in child result", func() (bool, any) {
		rows := resultRows(t, conn, parent)
		return len(rows) == 1 && strings.Contains(rows[0].content, `/api/bots/default/artifacts/child.txt`), rows
	})

	// Then a send attempt from a child fails without publishing that file or notifying Telegram.
	spawnChild(t, d, parent, "Denied report", `notify_user {"path":"blocked.txt","publishOnly":false}`, "direct")
	eventually(t, "parent receives child denial", func() (bool, any) {
		rows := resultRows(t, conn, parent)
		return len(rows) == 2 && strings.Contains(rows[1].content, "publishOnly"), rows
	})
	if got := listArtifacts(t, d, "default"); len(got) != 1 || got[0].Name != "child.txt" {
		t.Fatalf("child artifacts = %+v", got)
	}
	if got := tgSends(tg); len(got) != 0 {
		t.Fatalf("child sent notifications: %+v", got)
	}
	d.must(t, http.MethodGet, artifactPath("default", "blocked.txt"), nil, nil, http.StatusNotFound)
}
