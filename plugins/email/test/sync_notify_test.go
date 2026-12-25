package emailtest

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
)

func startFakeGmailServer(t *testing.T) (*fakeGmail, *httptest.Server) {
	t.Helper()
	fake := newFakeGmail()
	srv := httptest.NewTLSServer(fake)
	t.Cleanup(srv.Close)
	return fake, srv
}

func TestUserSyncsGmailSilentlyThenNotifiesOnlyTheSubscriptionBot(t *testing.T) {
	// The Dex plugin VM budget is process-wide; keep full-host E2E cases sequential.
	fake, upstream := startFakeGmailServer(t)
	const account = "alice@example.test"
	fake.addAccount("alice-token", account)
	for i := 1; i <= 25; i++ {
		id := fmt.Sprintf("m%02d", i)
		fake.seed(account, fakeMessage{
			ID:          id,
			Subject:     fmt.Sprintf("Seed %02d", i),
			Body:        fmt.Sprintf("Synthetic baseline body %02d", i),
			From:        fmt.Sprintf("Sender %02d <sender%02d@example.test>", i, i),
			FromAddress: fmt.Sprintf("sender%02d@example.test", i),
		})
	}
	fake.setOnFirstList(account, func(f *fakeGmail, acct string) {
		delete(f.onFirstList, acct)
		f.seedLocked(acct, fakeMessage{
			ID:      "late1",
			Subject: "Arrived during baseline",
			Body:    "Synthetic message added while baseline paging was running",
		})
	})

	dataDir := t.TempDir()
	d := startMailDex(t, dataDir, upstream)
	installed := installMailPlugin(t, d)
	if installed.Manifest.Name != pluginName || installed.Manifest.ApiVersion != 2 || installed.Manifest.Version != "1.0.0" {
		t.Fatalf("installed manifest = %+v", installed.Manifest)
	}
	if installed.Manifest.Events == nil || installed.Manifest.Events.Fetch == nil ||
		!slices.Equal(installed.Manifest.Events.Fetch.Origins, []string{"https://gmail.googleapis.com"}) ||
		installed.Manifest.Events.Config.Secrets[0] != "gmailAccessToken" || len(installed.Manifest.Events.Config.Secrets) != 1 ||
		installed.Manifest.Events.Poll == nil || installed.Manifest.Events.Poll.IntervalSeconds != 60 ||
		installed.Manifest.Events.View != nil || installed.Manifest.Events.Webhook != nil {
		t.Fatalf("events manifest is too broad: %+v", installed.Manifest.Events)
	}
	if installed.Manifest.Tools == nil || installed.Manifest.Tools.Fetch != nil ||
		len(installed.Manifest.Tools.Config.Secrets) != 0 || len(installed.Manifest.Tools.Definitions) != 4 {
		t.Fatalf("tools manifest declares network or secrets: %+v", installed.Manifest.Tools)
	}

	botA := createBot(t, d, "Mail Alice")
	botB := createBot(t, d, "Mail Bob")
	conn := controlWriteDB(t, dataDir)
	sub := createMailSubscription(t, d, botA, account, "alice-token", false, false)

	// First sync: paginated baseline plus history catch-up stays silent.
	eventually(t, "baseline cache with catch-up message", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		ids := cachedMetaIDs(t, dataDir, cursor.NS)
		return cursor.Phase == "ready" && lastError == "" && len(ids) == 26 &&
			slices.Contains(ids, "late1") && cachedMessageExists(dataDir, cursor.NS, "late1"), fmt.Sprintf("cursor=%+v lastError=%q cached=%d", cursor, lastError, len(ids))
	})
	cursor, lastError := subscriptionCursor(t, conn, sub.Id)
	if cursor.Account != account || cursor.HistoryID != "26" || lastError != "" {
		t.Fatalf("baseline cursor=%+v lastError=%q", cursor, lastError)
	}
	if body := cachedBody(t, dataDir, cursor.NS, "late1"); !strings.Contains(body, "while baseline paging was running") {
		t.Fatalf("late baseline body = %q", body)
	}
	if n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id); n != 0 {
		t.Fatalf("first sync emitted %d notifications", n)
	}
	if n := countRows(t, conn, "SELECT count(*) FROM event_batches WHERE subscription_id = ?", sub.Id); n != 0 {
		t.Fatalf("first sync created %d notification batches", n)
	}
	requests, tokens, paths := fake.snapshot()
	if requests["GET /gmail/v1/users/me/messages"] < 2 {
		t.Fatalf("baseline was not paged: %v", requests)
	}
	if requests["GET /gmail/v1/users/me/profile"] < 1 || fake.sendCount() != 0 {
		t.Fatalf("requests=%v sendCalls=%d", requests, fake.sendCount())
	}
	for _, token := range tokens {
		if token != "alice-token" {
			t.Fatalf("unexpected upstream token %q", token)
		}
	}
	for _, path := range paths {
		if !strings.HasPrefix(path, "GET /gmail/v1/users/me/") {
			t.Fatalf("unexpected upstream request %q", path)
		}
	}

	// Custom Plugins cannot retarget notifications to another Bot; the host
	// rejects notifyBotId and keeps routing to the subscription Bot.
	status, raw := d.call(t, http.MethodPut, "/api/settings/events/"+sub.Id, api.EventSubscriptionSettings{
		Name:    sub.Name,
		Config:  api.PluginConfig{"account": account, "notify": false},
		Enabled: true,
		Processing: &api.EventSubscriptionProcessing{
			Mode:        "realtime",
			NotifyBotId: new(botB),
		},
	})
	if status == http.StatusOK {
		t.Fatalf("custom plugin accepted notifyBotId: %s", raw)
	}

	// Notifications remain off by default while a new message still syncs.
	fake.addMessage(account, "m1", "Collected while off", "Synthetic UNIQUE_BODY_MARKER_M1")
	forcePoll(t, conn, sub.Id)
	eventually(t, "message collected with notifications off", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		return cursor.Phase == "ready" && cursor.HistoryID == "27" && lastError == "" && cachedMessageExists(dataDir, cursor.NS, "m1"), fmt.Sprintf("cursor=%+v lastError=%q", cursor, lastError)
	})
	if n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id); n != 0 {
		t.Fatalf("disabled notifications emitted %d events", n)
	}
	if n := countRows(t, conn, "SELECT count(*) FROM event_batches WHERE subscription_id = ?", sub.Id); n != 0 {
		t.Fatalf("disabled notifications created %d batches", n)
	}

	// Enabling notifications on the subscription emits only the next message.
	sub = updateMailNotify(t, d, sub, true)
	fake.addMessage(account, "m2", "Notify this one", "Synthetic UNIQUE_BODY_MARKER_M2")
	forcePoll(t, conn, sub.Id)
	eventually(t, "first notification", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		return cursor.Phase == "ready" && cursor.HistoryID == "28" && lastError == "" &&
			countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id) == 1, fmt.Sprintf("cursor=%+v lastError=%q", cursor, lastError)
	})
	if n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ? AND change_key = 'mail:m2' AND event_type = 'email.received' AND title = 'Notify this one'", sub.Id); n != 1 {
		t.Fatalf("m2 event count = %d", n)
	}
	if n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ? AND change_key IN ('mail:m1','mail:late1')", sub.Id); n != 0 {
		t.Fatalf("old collected events leaked into notifications: %d", n)
	}
	var session sessionRef
	d.must(t, http.MethodGet, "/api/settings/events/"+sub.Id+"/session", nil, &session)
	if session.BotID != botA || session.SessionID != sub.SessionId || session.ReadOnly {
		t.Fatalf("event session = %+v, subscription session = %d", session, sub.SessionId)
	}
	eventually(t, "notification batch routed to the subscription Bot session", func() (bool, any) {
		n := countRows(t, conn, `SELECT count(*) FROM event_batches b JOIN submissions s ON s.id = b.submission_id
			WHERE b.subscription_id = ? AND s.session_id = ? AND json_array_length(b.event_ids) = 1`, sub.Id, sub.SessionId)
		return n == 1, n
	})
	if n := countRows(t, conn, "SELECT count(*) FROM sessions WHERE bot_id = ? AND channel_key = ?", botB, "event:"+sub.Id); n != 0 {
		t.Fatalf("other Bot received a target Event Session: %d", n)
	}
	settleOpenEventBatchesForTest(t, conn, sub.Id)

	// Turning notifications off still syncs; turning them on again only notifies
	// about messages received after reopening.
	sub = updateMailNotify(t, d, sub, false)
	fake.addMessage(account, "m3", "Collected while closed", "Synthetic UNIQUE_BODY_MARKER_M3")
	forcePoll(t, conn, sub.Id)
	eventually(t, "closed notification period sync", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		return cursor.Phase == "ready" && cursor.HistoryID == "29" && lastError == "" && cachedMessageExists(dataDir, cursor.NS, "m3"), fmt.Sprintf("cursor=%+v lastError=%q", cursor, lastError)
	})
	if n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id); n != 1 {
		t.Fatalf("closed period emitted events: %d", n)
	}
	sub = updateMailNotify(t, d, sub, true)
	fake.addMessage(account, "m4", "After reopening", "Synthetic UNIQUE_BODY_MARKER_M4")
	forcePoll(t, conn, sub.Id)
	eventually(t, "second notification after reopening", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		return cursor.Phase == "ready" && cursor.HistoryID == "30" && lastError == "" &&
			countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id) == 2, fmt.Sprintf("cursor=%+v lastError=%q", cursor, lastError)
	})
	if n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ? AND change_key = 'mail:m4'", sub.Id); n != 1 {
		t.Fatalf("m4 event count = %d", n)
	}
	if n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ? AND change_key = 'mail:m3'", sub.Id); n != 0 {
		t.Fatalf("message collected while notifications were closed was emitted")
	}
	eventually(t, "two notification batches in the target session", func() (bool, any) {
		n := countRows(t, conn, `SELECT count(*) FROM event_batches b JOIN submissions s ON s.id = b.submission_id
			WHERE b.subscription_id = ? AND s.session_id = ? AND json_array_length(b.event_ids) = 1`, sub.Id, sub.SessionId)
		return n == 2, n
	})
	if n := countRows(t, conn, `SELECT count(*) FROM event_batches b JOIN submissions s ON s.id = b.submission_id
		JOIN events e ON e.id = json_extract(b.event_ids, '$[0]')
		WHERE b.subscription_id = ? AND s.session_id = ? AND b.settled_at IS NULL AND e.change_key = 'mail:m4'`, sub.Id, sub.SessionId); n != 1 {
		t.Fatalf("latest batch is not for m4: %d", n)
	}
	settleOpenEventBatchesForTest(t, conn, sub.Id)
	if fake.sendCount() != 0 {
		t.Fatalf("sync path sent mail: %d", fake.sendCount())
	}
	for _, entry := range pluginLogs(t, d) {
		if strings.Contains(entry.Message, "UNIQUE_BODY_MARKER") || strings.Contains(entry.Message, "alice-token") {
			t.Fatalf("plugin log leaked mail content or credentials: %q", entry.Message)
		}
	}

	// Restart with the same data directory: cache and cursor persist and do not
	// replay notifications; a later message is delivered once.
	d.stop()
	if _, err := os.Stat(filepath.Join(dataDir, "plugins", pluginName, "index.ts")); err != nil {
		t.Fatalf("installed package source missing after stop: %v", err)
	}
	d = startMailDex(t, dataDir, upstream)
	var listed api.PluginList
	d.must(t, http.MethodGet, "/api/settings/plugins", nil, &listed)
	installedAfterRestart := false
	for _, item := range listed.Installed {
		if item.Manifest.Name == pluginName && item.Enabled {
			installedAfterRestart = true
		}
	}
	if !installedAfterRestart {
		t.Fatalf("installed plugin missing after restart: %+v", listed.Installed)
	}
	var beforeRun sql.NullInt64
	if err := conn.QueryRowContext(t.Context(), "SELECT last_run FROM event_subscriptions WHERE id = ?", sub.Id).Scan(&beforeRun); err != nil {
		t.Fatal(err)
	}
	forcePoll(t, conn, sub.Id)
	eventually(t, "poll finish after restart without new messages", func() (bool, any) {
		var after sql.NullInt64
		var lastError string
		if err := conn.QueryRowContext(t.Context(), "SELECT last_run, coalesce(last_error, '') FROM event_subscriptions WHERE id = ?", sub.Id).Scan(&after, &lastError); err != nil {
			t.Fatal(err)
		}
		return after.Valid && after.Int64 != beforeRun.Int64 && lastError == "", fmt.Sprintf("before=%v after=%v error=%q", beforeRun, after, lastError)
	})
	if n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id); n != 2 {
		t.Fatalf("restart replayed events: %d", n)
	}
	fake.addMessage(account, "m5", "After restart", "Synthetic body after restart")
	forcePoll(t, conn, sub.Id)
	eventually(t, "message after restart", func() (bool, any) {
		cursor, lastError := subscriptionCursor(t, conn, sub.Id)
		return cursor.Phase == "ready" && cursor.HistoryID == "31" && lastError == "" &&
			countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ?", sub.Id) == 3, fmt.Sprintf("cursor=%+v lastError=%q", cursor, lastError)
	})
	if n := countRows(t, conn, "SELECT count(*) FROM events WHERE subscription_id = ? AND change_key IN ('mail:m2','mail:m4')", sub.Id); n != 2 {
		t.Fatalf("restart duplicated existing change keys: %d", n)
	}
	eventually(t, "notification after restart", func() (bool, any) {
		n := countRows(t, conn, `SELECT count(*) FROM event_batches b JOIN submissions s ON s.id = b.submission_id
			WHERE b.subscription_id = ? AND s.session_id = ? AND json_array_length(b.event_ids) = 1`, sub.Id, sub.SessionId)
		return n == 3, n
	})
	if fake.sendCount() != 0 {
		t.Fatalf("real Gmail send endpoint was called: %d", fake.sendCount())
	}
}
