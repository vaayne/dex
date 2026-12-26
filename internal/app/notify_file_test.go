package app_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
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
	wx.batch("1", wxText(1, "owner", `notify_user {"content":"Report ready","publish":"report.txt","channel":"telegram"}`))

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

func TestUserNotifyFileFallsBackToDexArtifacts(t *testing.T) {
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
	d.send(t, d.mainSession(t), `notify_user {"content":"Notes ready","publish":"notes.txt","channel":"wechat"}`)

	// Then the destination tells the user where to find the file without assuming a public Dex address.
	eventually(t, "published notes", func() (bool, any) { got := listArtifacts(t, d, "default"); return len(got) == 1, got })
	published := artifactNamed(t, d, "default", "notes.txt")
	waitSend(t, "WeChat Artifacts instructions", func() []channelSend { return wxSends(t, wx) }, channelSend{Peer: "wechat:owner", Text: "Open Dex and select Artifacts to download the file.\nDex reference: " + published.URL + "\n\nNotes ready"})
	if published.Version != 1 {
		t.Fatalf("notification published %+v", published)
	}
	if _, body := readArtifactURL(t, d, published.URL); string(body) != "meeting notes" {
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
	d.send(t, main, `notify_user {"content":"Draft ready","publish":"draft.txt","topicKey":"report","channel":"telegram","final":false}`)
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

	// A route denied by an insert trigger must not enqueue text, retain bytes, or cancel the draft.
	writer := controlWriteDB(t, data)
	execSQL(t, writer, `CREATE TRIGGER test_deny_file_route AFTER INSERT ON outbox_messages
WHEN NEW.kind = 'file' AND NEW.body = 'broken.txt'
BEGIN UPDATE outbox_messages SET status = 'failed' WHERE id = NEW.id; END`)
	telegramSource(t, data, "broken.txt", []byte("broken update"))
	answer := taskTurn(t, d, main, `notify_user {"content":"Broken update","publish":"broken.txt","topicKey":"report","channel":"telegram","final":false}`)
	if !strings.Contains(answer, "native attachment route was denied") {
		t.Fatalf("expected route denial, got %q", answer)
	}
	if got := count(t, conn, `SELECT count(*) FROM outbox_messages
WHERE body IN ('Draft ready', 'draft.txt') AND status = 'pending'`); got != 2 {
		t.Fatalf("failed update affected %d pending draft parts, want 2", got)
	}
	if got := count(t, conn, `SELECT count(*) FROM outbox_messages WHERE body IN ('Broken update', 'broken.txt')`); got != 0 {
		t.Fatalf("failed update enqueued %d parts", got)
	}
	if got := count(t, conn, `SELECT count(*) FROM outbox_files WHERE name = 'broken.txt'`); got != 0 {
		t.Fatalf("failed update retained %d snapshots", got)
	}

	// When the report is ready, replace the unsent draft with a new file.
	telegramSource(t, data, "final.txt", []byte("final report"))
	d.send(t, main, `notify_user {"content":"Final ready","publish":"final.txt","topicKey":"report","channel":"telegram","urgent":true}`)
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

func TestUserNotifyEmptyFileUsesArtifactInsteadOfNativeAttachment(t *testing.T) {
	t.Parallel()
	// Given an empty workspace file and a native Telegram destination.
	data := t.TempDir()
	tg := newFakeTelegram(t)
	d := startTelegram(t, tg, data, 42)
	telegramSource(t, data, "empty.txt", nil)
	d.setModel(t, "tool")

	// When the bot sends the empty file, the text points to the published artifact.
	d.send(t, d.mainSession(t), `notify_user {"content":"Empty report","publish":"empty.txt","channel":"telegram"}`)
	tg.next(t) // A successful send is sufficient; Telegram may escape punctuation.
	if got := tgSends(tg); len(got) != 1 || !strings.Contains(got[0].Text, "Artifacts") || !strings.Contains(got[0].Text, "/versions/1") {
		t.Fatalf("empty file notification = %+v", got)
	}
	if _, body := readArtifact(t, d, "default", "empty.txt"); len(body) != 0 {
		t.Fatalf("empty artifact contains %q", body)
	}
	if got := count(t, sessionDB(t, d), `SELECT count(*) FROM outbox_messages WHERE kind = 'file'`); got != 0 {
		t.Fatalf("queued %d native files for an empty artifact", got)
	}
}

func TestUserBoundAutomationCanPublishButCannotBypassNotificationsOff(t *testing.T) {
	t.Parallel()
	// Given runs bound to Main, with Automation notifications off.
	data := t.TempDir()
	tg := newFakeTelegram(t)
	d := startTelegram(t, tg, data, 42)
	d.setModel(t, "tool")
	main := d.mainSession(t)
	telegramSource(t, data, "routine.txt", []byte("published result"))
	run := func(prompt string) {
		t.Helper()
		body := boundRoutine(main, prompt)
		body["notification"] = map[string]string{"mode": "none"}
		var routine automationInfo
		d.must(t, http.MethodPost, routinesPath, body, &routine, http.StatusCreated)
		result := d.runNow(t, routine.ID)
		settledRoutine(t, d, routine.ID, result.ID)
	}

	// The direct send is denied. The Automation can publish a Version and copy it.
	run(`notify_user {"content":"Do not send","artifactId":"blocked","version":1,"channel":"telegram"}`)
	if got := listArtifacts(t, d, "default"); len(got) != 0 {
		t.Fatalf("denied send published %+v", got)
	}
	run(`artifact_publish {"path":"routine.txt"}`)
	published := artifactNamed(t, d, "default", "routine.txt")
	run(`artifact_get {"id":"` + published.ID + `"}`)
	paths, err := filepath.Glob(filepath.Join(data, "agents", "default", "workspace", "uploads", "*", "routine.txt"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("Automation copy: %v (%v)", paths, err)
	}
	if body, err := os.ReadFile(paths[0]); err != nil || string(body) != "published result" {
		t.Fatalf("Automation copy: %q (%v)", body, err)
	}
	if got := count(t, sessionDB(t, d), `SELECT count(*) FROM outbox_messages WHERE kind IN ('proactive', 'file', 'automation')`); got != 0 {
		t.Fatalf("Automation created %d outbound messages with notifications off", got)
	}
}

func TestUserChildCanPublishFilesAndNotify(t *testing.T) {
	t.Parallel()
	// Given a parent with an authorized user destination and a child with workspace files.
	data := t.TempDir()
	tg := newFakeTelegram(t)
	d := startTelegram(t, tg, data, 42)
	telegramSource(t, data, "child.txt", []byte("child report"))
	parent := newParent(t, d)

	// When a child publishes, its turn continues and the parent receives the URL in its result.
	spawnChild(t, d, parent, "Publish report", `artifact_publish {"path":"child.txt"}`, "tool")
	conn := sessionDB(t, d)
	eventually(t, "parent receives artifact URL in child result", func() (bool, any) {
		rows := resultRows(t, conn, parent)
		return len(rows) == 1 && strings.Contains(rows[0].content, `/api/artifacts/`) && strings.Contains(rows[0].content, `/versions/1`), rows
	})

	// A delegated turn can also notify its own Web session.
	notice := spawnChild(t, d, parent, "Notify owner", `notify_user {"content":"Child report is ready"}`, "tool")
	waitResults(t, conn, parent, 2)
	waitTimelineNotice(t, d.watch(t, notice.conversation(t)), "Child report is ready", true)
	published := artifactNamed(t, d, "default", "child.txt")
	spawnChild(t, d, parent, "Copy report", `artifact_get {"id":"`+published.ID+`"}`, "tool")
	eventually(t, "parent receives the child's upload path", func() (bool, any) {
		rows := resultRows(t, conn, parent)
		return len(rows) == 3 && strings.Contains(rows[2].content, "uploads/"), rows
	})
}

func TestUserNotificationFileFollowsCompleteMultipartText(t *testing.T) {
	t.Parallel()
	for _, reject := range []bool{false, true} {
		name := "complete"
		if reject {
			name = "permanent failure"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given a native file and a notice with two Rich Message parts.
			dir := t.TempDir()
			f := newFakeTelegram(t)
			f.holdRich = func(_ context.Context, text string) {
				if strings.Contains(text, "末片标记") && len(f.mediaAttempts) != 0 {
					t.Error("file request arrived before the final text part")
				}
			}
			d := startTelegram(t, f, dir, 42)
			d.setModel(t, "tool")
			telegramSource(t, dir, "report.txt", []byte("attachment"))
			if reject {
				f.mu.Lock()
				f.failures["sendRichMessage"] = []platformFailure{{}, {Code: 400}}
				f.mu.Unlock()
			}

			// When the owner requests text and an attachment in one tool call.
			body := "- 首片标记\n" + strings.Repeat("- 甲\n", 255) + "- 末片标记"
			f.message(1, 42, 42, "notify_user "+taskJSON(t, map[string]string{"content": body, "publish": "report.txt"}))
			if first := f.next(t); !strings.Contains(first.Text, "首片标记") {
				t.Fatalf("first delivery missing its marker: %d bytes", len(first.Text))
			}

			// Then the file follows the final confirmed text, or is canceled with it.
			conn := controlWriteDB(t, dir)
			state, receipts := "sent", 2
			if reject {
				state, receipts = "failed", 1
			} else {
				if last := f.next(t); !strings.Contains(last.Text, "末片标记") {
					t.Fatalf("last delivery missing its marker: %d bytes", len(last.Text))
				}
				if media := nextTelegramMedia(t, f.mediaSent); media.Name != "report.txt" || media.Body != "attachment" {
					t.Fatalf("unexpected notification attachment: %+v", media)
				}
			}
			eventually(t, "notification and its attachment reach the expected terminal state", func() (bool, any) {
				matched := count(t, conn, `SELECT count(*) FROM outbox_messages n JOIN outbox_messages f ON f.id='file:'||n.id
					WHERE n.kind='proactive' AND f.kind='file' AND n.status=? AND f.status=? AND json_array_length(n.remote_ids)=?`, state, state, receipts)
				remaining := count(t, conn, "SELECT count(*) FROM outbox_files")
				return matched == 1 && remaining == 0, []int{matched, remaining}
			})
			wantFiles := 1
			if reject {
				wantFiles = 0
			}
			if got := len(f.mediaAttempts); got != wantFiles {
				t.Fatalf("attachment requests=%d, want %d", got, wantFiles)
			}
		})
	}
}

func TestUserNotifySendsThePublishedVersionWithItsType(t *testing.T) {
	t.Parallel()
	// Given Quiet Hours that hold a Telegram notice, and a CSV file in the workspace.
	data := t.TempDir()
	tg := newFakeTelegram(t)
	d := startTelegram(t, tg, data, 42)
	now := time.Now().UTC()
	d.must(t, http.MethodPut, "/api/settings/quiet-hours", map[string]string{
		"start": now.Add(-time.Hour).Format("15:04"), "end": now.Add(time.Hour).Format("15:04"), "timezone": "UTC",
	}, nil)
	d.setModel(t, "tool")
	main := d.mainSession(t)
	telegramSource(t, data, "report.csv", []byte("name,count\ndex,2\n"))

	// When the Bot publishes the file, then notifies with its artifactId and version.
	d.send(t, main, `notify_user {"content":"Report ready","publish":"report.csv","channel":"telegram","final":false}`)
	d.awaitIdle(t, main)

	// Then the queued file names that Version and keeps the type that the Version stored.
	published := artifactNamed(t, d, "default", "report.csv")
	var artifactID, mimeType string
	var version int
	if err := sessionDB(t, d).QueryRowContext(t.Context(), `SELECT artifact_id, artifact_version, mime_type FROM outbox_files`).Scan(&artifactID, &version, &mimeType); err != nil {
		t.Fatal(err)
	}
	// Byte sniffing gives text/plain. Only the stored type of the Version is text/csv.
	if artifactID != published.ID || version != 1 || published.Version != 1 || !strings.HasPrefix(mimeType, "text/csv") {
		t.Fatalf("queued file = %s v%d %q, published = %+v", artifactID, version, mimeType, published)
	}
}

func TestUserNotifyAttachesOnlyAPublishedVersion(t *testing.T) {
	t.Parallel()
	// Given a Web session without published Artifacts.
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	main := d.mainSession(t)

	// When the Bot attaches a file by path, by half of a Version reference, or by a missing Version.
	for _, tc := range []struct{ args, want string }{
		{`{"content":"Ready","path":"report.txt"}`, "path"},
		{`{"content":"Ready","artifactId":"missing"}`, "requires both artifactId and version"},
		{`{"content":"Ready","version":1}`, "requires both artifactId and version"},
		{`{"content":"Ready","artifactId":"missing","version":1}`, "publish the file with artifact_publish first"},
	} {
		got := taskTurn(t, d, main, "notify_user "+tc.args)
		// Then each call fails with a reason, and nothing is queued or published.
		if !strings.HasPrefix(got, "tool error:") || !strings.Contains(got, tc.want) {
			t.Fatalf("notify_user %s = %q, want an error with %q", tc.args, got, tc.want)
		}
	}
	if got := listArtifacts(t, d, "default"); len(got) != 0 {
		t.Fatalf("Artifacts = %+v", got)
	}
	if n := count(t, sessionDB(t, d), "SELECT count(*) FROM outbox_messages"); n != 0 {
		t.Fatalf("queued %d notices", n)
	}
}
