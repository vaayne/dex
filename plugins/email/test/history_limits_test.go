package emailtest

import (
	"fmt"
	"slices"
	"testing"
)

func TestUserDrainsLargeGmailHistoryWithinHostLimits(t *testing.T) {
	// The Dex plugin VM budget is process-wide; keep full-host E2E cases sequential.
	fake, upstream := startFakeGmailServer(t)
	const account = "alice@example.test"
	fake.addAccount("alice-token", account)
	fake.seed(account, fakeMessage{ID: "base0", Subject: "Base", Body: "Synthetic base"})

	dataDir := t.TempDir()
	d := startMailDex(t, dataDir, upstream)
	installMailPlugin(t, d)
	bot := createBot(t, d, "History Bot")
	conn := controlWriteDB(t, dataDir)
	sub := createMailSubscription(t, d, bot, account, "alice-token", true, true)
	eventually(t, "baseline ready", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		return cursor.Phase == "ready" && cursor.HistoryID == "1" && lastError == "", fmt.Sprintf("cursor=%+v err=%q", cursor, lastError)
	})

	// One history record carries 105 message additions. The plugin must keep
	// per-page progress so the host accepts batches of at most 100 events.
	bulk := make([]fakeMessage, 0, 105)
	for i := 1; i <= 105; i++ {
		bulk = append(bulk, fakeMessage{
			ID:      fmt.Sprintf("bulk%03d", i),
			Subject: fmt.Sprintf("Bulk %03d", i),
			Body:    fmt.Sprintf("Synthetic bulk body %03d", i),
		})
	}
	fake.addMessageRecord(account, bulk...)
	forcePoll(t, conn, sub.Id)
	var cursor pollCursor
	eventually(t, "all 105 bulk events committed", func() (bool, any) {
		var lastError string
		cursor, lastError = subscriptionCursor(t, conn, sub.Id)
		events := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id)
		return cursor.Phase == "ready" && cursor.HistoryID == "2" && lastError == "" && events == 105 &&
				len(cachedMetaIDs(t, dataDir, cursor.NS)) == 106,
			fmt.Sprintf("cursor=%+v err=%q events=%d cached=%d", cursor, lastError, events, len(cachedMetaIDs(t, dataDir, cursor.NS)))
	})
	if cursor.Progress != nil {
		t.Fatalf("progress was not cleared after the page completed: %+v", cursor.Progress)
	}
	if n := countRows(t, conn, "SELECT count(DISTINCT change_key) FROM events WHERE subscription_id = ?", sub.Id); n != 105 {
		t.Fatalf("distinct change keys = %d", n)
	}
	if n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ? AND change_key = 'mail:bulk105'", sub.Id); n != 1 {
		t.Fatalf("last bulk event count = %d", n)
	}

	// History response pagination keeps the page cursor across multiple pages.
	fake.setHistoryCap(1)
	_, _, pathsBefore := fake.snapshot()
	historyRequestsBefore := 0
	for _, path := range pathsBefore {
		if path == "GET /gmail/v1/users/me/history" {
			historyRequestsBefore++
		}
	}
	fake.addMessage(account, "page1", "Paged one", "Synthetic page one")
	fake.addMessage(account, "page2", "Paged two", "Synthetic page two")
	forcePoll(t, conn, sub.Id)
	eventually(t, "paged history events committed", func() (bool, any) {
		c, lastError := subscriptionCursor(t, conn, sub.Id)
		events := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id)
		ids := cachedMetaIDs(t, dataDir, c.NS)
		return c.Phase == "ready" && c.HistoryID == "4" && lastError == "" && events == 107 &&
				slices.Contains(ids, "page1") && slices.Contains(ids, "page2"),
			fmt.Sprintf("cursor=%+v err=%q events=%d", c, lastError, events)
	})
	_, _, pathsAfter := fake.snapshot()
	historyRequestsAfter := 0
	for _, path := range pathsAfter {
		if path == "GET /gmail/v1/users/me/history" {
			historyRequestsAfter++
		}
	}
	if historyRequestsAfter-historyRequestsBefore < 2 {
		t.Fatalf("history paging used %d new requests, want at least 2", historyRequestsAfter-historyRequestsBefore)
	}

	// A later poll with no changes must not duplicate any event.
	forcePoll(t, conn, sub.Id)
	eventually(t, "idle poll after bulk history", func() (bool, any) {
		c, lastError := subscriptionCursor(t, conn, sub.Id)
		return c.Phase == "ready" && c.HistoryID == "4" && lastError == "", fmt.Sprintf("cursor=%+v err=%q", c, lastError)
	})
	if n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id); n != 107 {
		t.Fatalf("idle poll changed event count: %d", n)
	}
}
