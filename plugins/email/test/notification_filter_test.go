package emailtest

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestUserStoresDraftSentSpamAndTrashButNotifiesOnlyReceivedMail(t *testing.T) {
	// The Dex plugin VM budget is process-wide; keep full-host E2E cases sequential.
	fake, upstream := startFakeGmailServer(t)
	const account = "alice@example.test"
	fake.addAccount("alice-token", account)
	fake.seed(account, fakeMessage{ID: "base", Subject: "Base", Body: "Synthetic base"})

	dataDir := t.TempDir()
	d := startMailDex(t, dataDir, upstream)
	installMailPlugin(t, d)
	bot := createBot(t, d, "Filter Bot")
	conn := controlWriteDB(t, dataDir)
	sub := createMailSubscription(t, d, bot, account, "alice-token", true, true)
	eventually(t, "baseline ready", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		return cursor.Phase == "ready" && cursor.HistoryID == "1" && lastError == "", fmt.Sprintf("cursor=%+v err=%q", cursor, lastError)
	})

	// All categories sync into the cache; only incoming-like messages notify.
	fake.addMessageRecord(account,
		fakeMessage{ID: "draft1", Subject: "Draft", Body: "Synthetic draft body", Labels: []string{"DRAFT"}},
		fakeMessage{ID: "sent1", Subject: "Sent only", Body: "Synthetic sent body", Labels: []string{"SENT"}},
		fakeMessage{ID: "self1", Subject: "Self received", Body: "Synthetic self body", Labels: []string{"SENT", "INBOX"}},
		fakeMessage{ID: "spam1", Subject: "Spam", Body: "Synthetic spam body", Labels: []string{"SPAM"}},
		fakeMessage{ID: "trash1", Subject: "Trash", Body: "Synthetic trash body", Labels: []string{"TRASH"}},
		fakeMessage{ID: "recv1", Subject: "Received", Body: "Synthetic received body", Labels: []string{"INBOX"}},
	)
	forcePoll(t, conn, sub.Id)
	var cursor pollCursor
	eventually(t, "labeled messages synced and filtered", func() (bool, any) {
		var lastError string
		cursor, lastError = subscriptionCursor(t, conn, sub.Id)
		ids := cachedMetaIDs(t, dataDir, cursor.NS)
		events := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id)
		want := []string{"base", "draft1", "recv1", "self1", "sent1", "spam1", "trash1"}
		return cursor.Phase == "ready" && cursor.HistoryID == "2" && lastError == "" &&
				events == 2 && slices.Equal(ids, want),
			fmt.Sprintf("cursor=%+v err=%q events=%d ids=%v", cursor, lastError, events, ids)
	})
	if body := cachedBody(t, dataDir, cursor.NS, "draft1"); !strings.Contains(body, "Synthetic draft body") {
		t.Fatalf("draft body was not synced: %q", body)
	}
	if body := cachedBody(t, dataDir, cursor.NS, "sent1"); !strings.Contains(body, "Synthetic sent body") {
		t.Fatalf("sent body was not synced: %q", body)
	}

	var keys []string
	rows, err := conn.QueryContext(t.Context(), "SELECT change_key FROM events WHERE subscription_id = ? ORDER BY change_key", sub.Id)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(keys, []string{"mail:recv1", "mail:self1"}) {
		t.Fatalf("notified change keys = %v", keys)
	}
	for _, suppressed := range []string{"draft1", "sent1", "spam1", "trash1"} {
		if n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ? AND change_key = ?", sub.Id, "mail:"+suppressed); n != 0 {
			t.Fatalf("suppressed message %s produced %d events", suppressed, n)
		}
	}

	// Event links locate the bound account instead of an arbitrary /u/0 account.
	var link string
	if err := conn.QueryRowContext(t.Context(), "SELECT source_url FROM events WHERE subscription_id = ? AND change_key = 'mail:recv1'", sub.Id).Scan(&link); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(link, "authuser=alice%40example.test") || strings.Contains(link, "/u/0/") || !strings.HasPrefix(link, "https://mail.google.com/") {
		t.Fatalf("event link does not target the bound account: %q", link)
	}
}
