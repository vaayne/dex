package emailtest

import (
	"database/sql"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
)

func TestUserRecoversInterruptedAndFailedGmailSyncAndRebuildsExpiredHistory(t *testing.T) {
	// The Dex plugin VM budget is process-wide; keep full-host E2E cases sequential.
	fake, upstream := startFakeGmailServer(t)
	const account = "alice@example.test"
	fake.addAccount("alice-token", account)
	fake.addAccount("bob-token", "bob@example.test")
	fake.seed(account, fakeMessage{ID: "base1", Subject: "Base one", Body: "Synthetic base one"})
	fake.seed(account, fakeMessage{ID: "base2", Subject: "Base two", Body: "Synthetic base two"})

	dataDir := t.TempDir()
	d := startMailDex(t, dataDir, upstream)
	installMailPlugin(t, d)
	bot := createBot(t, d, "Recovery Bot")
	conn := controlWriteDB(t, dataDir)
	sub := createMailSubscription(t, d, bot, account, "alice-token", true, true)

	eventually(t, "initial baseline", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		ids := cachedMetaIDs(t, dataDir, cursor.NS)
		return cursor.Phase == "ready" && cursor.HistoryID == "2" && lastError == "" && len(ids) == 2, fmt.Sprintf("cursor=%+v ids=%v err=%q", cursor, ids, lastError)
	})
	baseCursor, _ := subscriptionCursor(t, conn, sub.Id)
	oldNS := baseCursor.NS
	if n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id); n != 0 {
		t.Fatalf("baseline emitted %d events", n)
	}

	// A failed host event commit after the cache write leaves the cursor behind.
	fake.addMessage(account, "m-fail", "Interrupted notification", "Synthetic interrupted body")
	if _, err := conn.ExecContext(t.Context(), `CREATE TRIGGER inject_mail_event_failure BEFORE INSERT ON events
		WHEN NEW.change_key = 'mail:m-fail' BEGIN SELECT RAISE(ABORT, 'injected event commit failure'); END`); err != nil {
		t.Fatal(err)
	}
	forcePoll(t, conn, sub.Id)
	eventually(t, "cache write before failed event commit", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		return cachedMessageExists(dataDir, cursor.NS, "m-fail") && cursor.HistoryID == "2" && lastError != "" &&
				countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id) == 0,
			fmt.Sprintf("cursor=%+v lastError=%q", cursor, lastError)
	})
	if _, err := conn.ExecContext(t.Context(), `DROP TRIGGER inject_mail_event_failure`); err != nil {
		t.Fatal(err)
	}
	forcePoll(t, conn, sub.Id)
	eventually(t, "replayed event commit after interruption", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ? AND change_key = 'mail:m-fail'", sub.Id)
		return cursor.Phase == "ready" && cursor.HistoryID == "3" && lastError == "" && n == 1,
			fmt.Sprintf("cursor=%+v lastError=%q n=%d", cursor, lastError, n)
	})
	if !cachedMessageExists(dataDir, oldNS, "m-fail") {
		t.Fatal("cache disappeared during replay")
	}

	// Restart after the interrupted poll recovered: the cursor and cache persist
	// and the recovered notification is not replayed.
	d.stop()
	d = startMailDex(t, dataDir, upstream)
	forcePoll(t, conn, sub.Id)
	eventually(t, "post-restart poll keeps the recovered event once", func() (bool, any) {
		var polled sql.NullInt64
		var lastError string
		if err := conn.QueryRowContext(t.Context(), "SELECT polled_at, coalesce(last_error, '') FROM event_subscriptions WHERE id = ?", sub.Id).Scan(&polled, &lastError); err != nil {
			t.Fatal(err)
		}
		cursor, _ := subscriptionCursor(t, conn, sub.Id)
		n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ? AND change_key = 'mail:m-fail'", sub.Id)
		total := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id)
		return polled.Valid && polled.Int64 > 0 && lastError == "" && cursor.Phase == "ready" && cursor.HistoryID == "3" && n == 1 && total == 1,
			fmt.Sprintf("polled=%v cursor=%+v err=%q n=%d total=%d", polled, cursor, lastError, n, total)
	})

	// A transient message failure leaves the cursor unchanged and succeeds on retry.
	fake.addMessage(account, "m-transient", "Transient failure", "Synthetic transient body")
	fake.setHistoryError(account, "m-transient", 503, 1)
	forcePoll(t, conn, sub.Id)
	eventually(t, "transient failure not saved", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		return cursor.HistoryID == "3" && lastError != "" && !cachedMessageExists(dataDir, cursor.NS, "m-transient") &&
				countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id) == 1,
			fmt.Sprintf("cursor=%+v lastError=%q", cursor, lastError)
	})
	forcePoll(t, conn, sub.Id)
	eventually(t, "retry after transient failure", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id)
		return cursor.Phase == "ready" && cursor.HistoryID == "4" && lastError == "" && n == 2 && cachedMessageExists(dataDir, cursor.NS, "m-transient"),
			fmt.Sprintf("cursor=%+v lastError=%q n=%d", cursor, lastError, n)
	})

	// One missing message is a single-message deletion, not a full rebuild.
	fake.addHistoryAddedOnly(account, "m-gone")
	forcePoll(t, conn, sub.Id)
	eventually(t, "single 404 handled without rebuild", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		return cursor.Phase == "ready" && cursor.HistoryID == "5" && cursor.NS == oldNS && lastError == "" &&
				countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id) == 2,
			fmt.Sprintf("cursor=%+v lastError=%q", cursor, lastError)
	})
	if cachedMessageExists(dataDir, oldNS, "m-gone") {
		t.Fatal("missing message was cached")
	}

	// A delete history record removes the cached body and metadata.
	fake.deleteMessage(account, "base1")
	forcePoll(t, conn, sub.Id)
	eventually(t, "history deletion removes cached message", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		return cursor.Phase == "ready" && cursor.HistoryID == "6" && lastError == "" && !cachedMessageExists(dataDir, oldNS, "base1"),
			fmt.Sprintf("cursor=%+v lastError=%q", cursor, lastError)
	})

	// Only an expired history baseline rebuilds into a fresh cache collection silently.
	fake.deleteMessage(account, "base2")
	historyNow := uint64(7)
	fake.setExpireBefore(account, historyNow)
	forcePoll(t, conn, sub.Id)
	var rebuilt pollCursor
	eventually(t, "expired history rebuild", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		rebuilt = cursor
		return cursor.Phase == "ready" && cursor.NS != oldNS && cursor.HistoryID == "7" && lastError == "",
			fmt.Sprintf("cursor=%+v oldNS=%s lastError=%q", cursor, oldNS, lastError)
	})
	ids := cachedMetaIDs(t, dataDir, rebuilt.NS)
	if !slices.Contains(ids, "m-fail") || !slices.Contains(ids, "m-transient") || slices.Contains(ids, "base1") || slices.Contains(ids, "base2") {
		t.Fatalf("rebuilt collection = %v", ids)
	}
	if n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id); n != 2 {
		t.Fatalf("silent rebuild emitted events: %d", n)
	}

	// A credential for another account is refused before writes.
	beforeNS := rebuilt.NS
	setSubscriptionToken(t, d, sub.Id, "bob-token")
	forcePoll(t, conn, sub.Id)
	eventually(t, "cross-account profile mismatch", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		return lastError != "" && cursor.NS == beforeNS && cursor.HistoryID == "7" &&
				countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id) == 2 &&
				len(cachedMetaIDs(t, dataDir, beforeNS)) == 2,
			fmt.Sprintf("cursor=%+v lastError=%q", cursor, lastError)
	})
	setSubscriptionToken(t, d, sub.Id, "alice-token")

	// Changing the configured account is also refused without touching the old cache.
	otherConfig := api.PluginConfig{"account": "other@example.test", "notify": true}
	enableMailSubscription(t, d, sub.Id, sub.Name, otherConfig)
	forcePoll(t, conn, sub.Id)
	eventually(t, "changed subscription account refused", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		return lastError != "" && cursor.NS == beforeNS && cursor.HistoryID == "7" &&
				countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id) == 2,
			fmt.Sprintf("cursor=%+v lastError=%q", cursor, lastError)
	})
	sub = updateMailNotify(t, d, sub, true)
	forcePoll(t, conn, sub.Id)
	eventually(t, "restored subscription poll clears previous error", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		return cursor.Phase == "ready" && cursor.HistoryID == "7" && lastError == "", fmt.Sprintf("cursor=%+v lastError=%q", cursor, lastError)
	})

	// Preview cannot write cache data or move the cursor.
	fake.addMessage(account, "m-preview", "Preview only", "Synthetic preview body")
	status, raw := d.call(t, http.MethodPost, "/api/settings/events/"+sub.Id+"/preview", nil)
	if status == http.StatusOK {
		t.Fatalf("preview unexpectedly succeeded with cache writes: %s", raw)
	}
	cursorAfterPreview, _ := subscriptionCursor(t, conn, sub.Id)
	if cursorAfterPreview.HistoryID != "7" || cursorAfterPreview.NS != beforeNS || cachedMessageExists(dataDir, beforeNS, "m-preview") {
		t.Fatalf("preview changed state: cursor=%+v raw=%s", cursorAfterPreview, raw)
	}

	// An upstream response over Dex's 2 MiB fetch limit fails without skipping or
	// storing the message; retrying after recovery stores and notifies once.
	fake.setOversized(account, "m-preview", true)
	forcePoll(t, conn, sub.Id)
	eventually(t, "oversized response not saved", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		return lastError != "" && cursor.HistoryID == "7" && !cachedMessageExists(dataDir, beforeNS, "m-preview") &&
				countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id) == 2,
			fmt.Sprintf("cursor=%+v lastError=%q", cursor, lastError)
	})
	foundFailureLog := false
	for _, entry := range pluginLogs(t, d) {
		if strings.Contains(entry.Message, "Gmail fetch failed before this poll page was saved") {
			foundFailureLog = true
		}
		if strings.Contains(entry.Message, "xxxxxxxx") || strings.Contains(entry.Message, "alice-token") {
			t.Fatalf("plugin log leaked oversized content or secret: %q", entry.Message)
		}
	}
	if !foundFailureLog {
		t.Fatalf("missing safe oversized-response log: %+v", pluginLogs(t, d))
	}
	fake.setOversized(account, "m-preview", false)
	forcePoll(t, conn, sub.Id)
	eventually(t, "recovery after oversized response", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ? AND change_key = 'mail:m-preview'", sub.Id)
		return cursor.Phase == "ready" && cursor.HistoryID == "8" && lastError == "" && n == 1 && cachedMessageExists(dataDir, beforeNS, "m-preview"),
			fmt.Sprintf("cursor=%+v lastError=%q n=%d", cursor, lastError, n)
	})
}
