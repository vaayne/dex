package delivery

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/channel"
	"github.com/recally-io/dex/internal/db/sqlc"
)

// The durable sender talks to a local HTTP endpoint. The system boundary can
// independently deliver, refuse or acknowledge each request.
type multipartHTTPBot struct {
	server       *httptest.Server
	beforeReturn func(string)
}

func (*multipartHTTPBot) Run(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
func (*multipartHTTPBot) Parts(reply channel.Reply) []channel.Part {
	var parts []channel.Part
	for line := range strings.SplitSeq(reply.Answer, "\n") {
		parts = append(parts, channel.Part{Text: line})
	}
	return parts
}
func (b *multipartHTTPBot) Send(ctx context.Context, peer, id string, part channel.Part) (channel.Receipt, error) {
	payload, err := json.Marshal(part)
	if err != nil {
		return channel.Receipt{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.server.URL, bytes.NewReader(payload))
	if err != nil {
		return channel.Receipt{}, err
	}
	req.Header.Set("Delivery-ID", id)
	req.Header.Set("Peer", peer)
	resp, err := b.server.Client().Do(req)
	if err != nil {
		return channel.Receipt{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("platform status %d", resp.StatusCode)
		if after, _ := strconv.Atoi(resp.Header.Get("Retry-After")); after > 0 {
			return channel.Receipt{}, &channel.RetryError{Err: err, After: time.Duration(after) * time.Second}
		}
		return channel.Receipt{}, err
	}
	idBody, err := io.ReadAll(resp.Body)
	if b.beforeReturn != nil {
		b.beforeReturn(id)
	}
	return channel.Receipt{MessageID: string(idBody), Kind: "message"}, err
}

type multipartRequest struct{ id, peer, text string }

func localMultipartPlatform(t *testing.T, handle func(http.ResponseWriter, multipartRequest)) *multipartHTTPBot {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var part channel.Part
		if err := json.UnmarshalRead(r.Body, &part); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		handle(w, multipartRequest{id: r.Header.Get("Delivery-ID"), peer: r.Header.Get("Peer"), text: part.Text})
	}))
	t.Cleanup(srv.Close)
	return &multipartHTTPBot{server: srv}
}

func setMultipartBody(t *testing.T, conn *sql.DB, body string) {
	t.Helper()
	if _, err := conn.ExecContext(t.Context(), `UPDATE outbox_messages SET body=? WHERE id='final'`, body); err != nil {
		t.Fatal(err)
	}
}

func revokeMultipartPeer(t *testing.T, m *Manager) {
	t.Helper()
	if _, err := m.q.SetTelegramSettings(t.Context(), sqlc.SetTelegramSettingsParams{BotID: "fixture-bot", Token: "123:fixture", AllowedUsers: "99", Options: "{}"}); err != nil {
		t.Fatal(err)
	}
}

func multipartFlush(t *testing.T, m *Manager, rt *runtime) time.Duration {
	t.Helper()
	wake, err := m.flush(t.Context(), "telegram", rt)
	if err != nil {
		t.Fatal(err)
	}
	return wake
}

func multipartRow(t *testing.T, m *Manager) sqlc.OutboxMessage {
	t.Helper()
	r, err := m.q.GetOutboxMessage(t.Context(), "final")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestUserKeepsLateMultipartReceiptWithoutRevivingWithdrawnReply(t *testing.T) {
	t.Parallel()
	for _, revoke := range []string{"final", "final:1", "final:2"} {
		t.Run(revoke, func(t *testing.T) {
			t.Parallel()
			m, conn := pendingTelegramConclusion(t)
			m.partPace = 0
			setMultipartBody(t, conn, "首片\n中片\n末片")
			seen := make(chan string, 6)
			bot := localMultipartPlatform(t, func(w http.ResponseWriter, r multipartRequest) {
				seen <- r.id
				_, _ = fmt.Fprint(w, r.id)
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			bot.beforeReturn = func(id string) {
				if id == revoke {
					revokeMultipartPeer(t, m)
					cancel()
				}
			}
			rt := &runtime{bot: bot}
			if _, err := m.flush(ctx, "telegram", rt); err != nil && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			multipartFlush(t, m, rt)
			row := multipartRow(t, m)
			var remotes []channel.RemoteMessage
			if err := json.Unmarshal([]byte(row.RemoteIds), &remotes); err != nil {
				t.Fatal(err)
			}
			var want []channel.RemoteMessage
			for i := range int64(3) {
				id := partDeliveryID("final", i)
				want = append(want, channel.RemoteMessage{ID: id, Kind: "message"})
				if id == revoke {
					break
				}
			}
			var parts int
			if err := conn.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM outbox_parts`).Scan(&parts); err != nil {
				t.Fatal(err)
			}
			if row.Status != "failed" || !slices.Equal(remotes, want) || parts != 0 || len(seen) != len(want) {
				t.Fatalf("withdrawal: status=%s receipts=%v pending parts=%d requests=%d; want failed, %v, no parts and no continued sends", row.Status, remotes, parts, len(seen), want)
			}
		})
	}
}

func TestUserUnpairsDuringMultipartPaceWithoutSendingPrefetchedPart(t *testing.T) {
	t.Parallel()
	m, conn := pendingTelegramConclusion(t)
	setMultipartBody(t, conn, "首片\n绝不发送\n末片")
	seen := make(chan string, 4)
	bot := localMultipartPlatform(t, func(w http.ResponseWriter, r multipartRequest) { seen <- r.id; _, _ = fmt.Fprint(w, r.id) })
	m.timer = func(delay time.Duration) (<-chan time.Time, func()) {
		if delay != 200*time.Millisecond {
			t.Fatalf("fragment pace = %s", delay)
		}
		revokeMultipartPeer(t, m)
		ready := make(chan time.Time, 1)
		ready <- m.now()
		return ready, func() {}
	}
	multipartFlush(t, m, &runtime{bot: bot})
	if requests := len(seen); requests != 1 {
		t.Fatalf("unpaired peer received %d requests; want only the already confirmed first part", requests)
	}
	if row := multipartRow(t, m); row.Status != "failed" || !strings.Contains(row.RemoteIds, `"id":"final"`) {
		t.Fatalf("withdrawn row = %s, receipts = %s", row.Status, row.RemoteIds)
	}
}

func TestUserRetriesOnlyUnconfirmedPartAfterNineteenFailedAttempts(t *testing.T) {
	t.Parallel()
	m, conn := pendingTelegramConclusion(t)
	setMultipartBody(t, conn, "已确认\n重试我\n最后一段")
	m.partPace = 0
	now := time.Unix(2_000_000_000, 0)
	m.now = func() time.Time { return now }
	if _, err := conn.ExecContext(t.Context(), `UPDATE outbox_messages SET attempts=19, error='previous error', retry_at=1 WHERE id='final'`); err != nil {
		t.Fatal(err)
	}
	seen := make(chan string, 8)
	failed := false // access only in serial HTTP handlers
	bot := localMultipartPlatform(t, func(w http.ResponseWriter, r multipartRequest) {
		seen <- r.id
		if r.id == "final:1" && !failed {
			failed = true
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = fmt.Fprint(w, r.id)
	})
	wake := multipartFlush(t, m, &runtime{bot: bot})
	row := multipartRow(t, m)
	if row.Status != "pending" || row.Attempts != 1 || row.RetryAt != now.Add(5*time.Second).UnixMilli() || wake != 5*time.Second {
		t.Fatalf("next fragment starts fresh: status=%q attempts=%d retryAt=%d nextWake=%s", row.Status, row.Attempts, row.RetryAt, wake)
	}
	now = now.Add(5 * time.Second)
	// A new delivery manager reads the frozen payload and resumes at the failed part.
	restarted := New(t.Context(), conn, nil, "fixture-bot", nil, nil, nil)
	restarted.now, restarted.partPace = m.now, 0
	multipartFlush(t, restarted, &runtime{bot: bot})
	close(seen)
	var got []string
	for id := range seen {
		got = append(got, id)
	}
	if want := []string{"final", "final:1", "final:1", "final:2"}; !slices.Equal(got, want) {
		t.Fatalf("requests = %v, want %v", got, want)
	}
	if row := multipartRow(t, restarted); row.Status != "sent" || row.Attempts != 0 {
		t.Fatalf("status=%s attempts=%d after completion", row.Status, row.Attempts)
	}
}

func TestUserReceivesEntireMegabyteAcrossBatchesAndRestart(t *testing.T) {
	t.Parallel()
	m, conn := pendingTelegramConclusion(t)
	var lines []string
	for i := range 67 {
		lines = append(lines, fmt.Sprintf("第%02d段", i)+strings.Repeat("完整", 2700))
	}
	body := strings.Join(lines, "\n")
	if len(body) <= 1<<20 {
		t.Fatal("fixture needs over 1 MiB")
	}
	setMultipartBody(t, conn, body)
	seen := make(chan multipartRequest, len(lines)+5)
	bot := localMultipartPlatform(t, func(w http.ResponseWriter, r multipartRequest) { seen <- r; _, _ = fmt.Fprint(w, r.id) })
	now := time.Unix(2_000_000_000, 0)
	m.now, m.partPace = func() time.Time { return now }, 0
	rt := &runtime{bot: bot}
	var received []string
	for len(received) < len(lines) {
		wake := multipartFlush(t, m, rt)
		got := len(seen)
		want := min(5, len(lines)-len(received))
		if got != want {
			t.Fatalf("flush sent %d of %d remaining; want %d", got, len(lines)-len(received), want)
		}
		for range got {
			r := <-seen
			if want := partDeliveryID("final", int64(len(received))); r.id != want {
				t.Fatalf("delivery id = %q, want %q", r.id, want)
			}
			received = append(received, r.text)
		}
		if len(received) == 5 {
			restarted := New(t.Context(), conn, nil, "fixture-bot", nil, nil, nil)
			restarted.now, restarted.partPace = m.now, 0
			m, rt = restarted, &runtime{bot: bot}
		}
		now = now.Add(wake)
	}
	if !slices.Equal(lines, received) {
		t.Fatal("original body did not arrive intact")
	}
	var parts int
	if err := conn.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM outbox_parts`).Scan(&parts); err != nil {
		t.Fatal(err)
	}
	if row := multipartRow(t, m); row.Status != "sent" || row.RenderedMessage != `{"multipart":67}` || parts != 0 {
		t.Fatalf("status=%s frozen=%q retained parts=%d", row.Status, row.RenderedMessage, parts)
	}
}

func TestUserMultipartLeavesOtherPeersAndControlResponsiveWithoutOvertaking(t *testing.T) {
	t.Parallel()
	m, conn := pendingTelegramConclusion(t)
	setMultipartBody(t, conn, strings.TrimSuffix(strings.Repeat("正文\n", 12), "\n"))
	exec := func(sql string) {
		t.Helper()
		if _, err := conn.ExecContext(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE telegram_settings SET allowed_users='42,43';
UPDATE outbox_messages SET source_submission_id=NULL WHERE id='final';
INSERT INTO outbox_messages (id,event_id,bot_id,session_id,kind,peer,channel_context,body,created_at)
VALUES ('slow','slow','fixture-bot',1,'proactive','telegram:43','{"accountId":"123"}','other peer',5),
       ('later','later','fixture-bot',1,'proactive','telegram:42','{"accountId":"123"}','later reply',6),
       ('file:final','file:final','fixture-bot',1,'file','telegram:42','{"accountId":"123"}','file.txt',7);
INSERT INTO outbox_files (id,bot_id,operation_key,submission_id,outbox_id,name,mime_type,body)
VALUES ('snap','fixture-bot','op','original','file:final','file.txt','text/plain',cast('file' AS BLOB));`)
	seen := make(chan string, 20)
	bot := localMultipartPlatform(t, func(w http.ResponseWriter, r multipartRequest) { seen <- r.id; _, _ = fmt.Fprint(w, r.id) })
	now := time.Unix(2_000_000_000, 0)
	m.now = func() time.Time { return now }
	var pauses []time.Duration
	m.timer = func(wait time.Duration) (<-chan time.Time, func()) {
		pauses = append(pauses, wait)
		now = now.Add(wait)
		ready := make(chan time.Time, 1)
		ready <- now
		return ready, func() {}
	}
	bot.beforeReturn = func(id string) {
		if id == "slow" {
			now = now.Add(2 * time.Second)
		}
	}
	rt := &runtime{bot: bot}
	check := func(want ...string) {
		t.Helper()
		var got []string
		for range len(seen) {
			got = append(got, <-seen)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("platform received %v, want %v", got, want)
		}
	}
	multipartFlush(t, m, rt)
	check("final", "final:1", "final:2", "final:3", "final:4", "slow")
	if len(pauses) != 4 {
		t.Fatalf("first batch made %d spacing waits, want 4", len(pauses))
	}
	if wake := multipartFlush(t, m, rt); wake != time.Second {
		t.Fatalf("batch wake = %s, want 1s", wake)
	}
	check("final:5", "final:6", "final:7", "final:8", "final:9")
	exec(`INSERT INTO outbox_messages (id,event_id,bot_id,session_id,kind,peer,channel_context,body,created_at)
VALUES ('stop','stop','fixture-bot',1,'control','telegram:42','{"accountId":"123"}','Stopped',8);`)
	if wake := multipartFlush(t, m, rt); wake != time.Second {
		t.Fatalf("early wake = %s, want 1s", wake)
	}
	check("stop")
	now = now.Add(time.Second)
	multipartFlush(t, m, rt)
	check("final:10", "final:11", "later", "file:final")
	for _, wait := range pauses {
		if wait != 200*time.Millisecond {
			t.Fatalf("part spacing = %s, want 200ms", wait)
		}
	}
}

func TestUserIdleChannelWaitsWithoutSpinningAndRespondsToWake(t *testing.T) {
	t.Parallel()
	m, conn := pendingTelegramConclusion(t)
	if _, err := conn.ExecContext(t.Context(), `DELETE FROM outbox_messages`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	type waitRequest struct {
		duration time.Duration
		timer    chan time.Time
	}
	waits := make(chan waitRequest, 2)
	m.timer = func(wait time.Duration) (<-chan time.Time, func()) {
		req := waitRequest{wait, make(chan time.Time, 1)}
		select {
		case waits <- req:
		case <-ctx.Done():
		}
		// Act like a real time.Timer: zero values fire immediately.
		if wait <= 0 {
			req.timer <- time.Now()
		}
		return req.timer, func() {}
	}
	seen := make(chan string, 3)
	bot := localMultipartPlatform(t, func(w http.ResponseWriter, r multipartRequest) { seen <- r.id; _, _ = fmt.Fprint(w, r.id) })
	rt := &runtime{bot: bot, wake: make(chan struct{}, 1)}
	done := make(chan struct{})
	go func() { defer close(done); m.deliver(ctx, "telegram", rt) }()
	t.Cleanup(func() { cancel(); <-done })
	waitForTimer := func() time.Duration {
		t.Helper()
		select {
		case req := <-waits:
			return req.duration
		case <-time.After(10 * time.Second):
			t.Fatal("delivery loop did not arm its timer")
			return 0
		}
	}
	if wait := waitForTimer(); wait != 5*time.Second {
		t.Fatalf("idle timer = %s, want 5s rather than a busy loop", wait)
	}
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO outbox_messages (id,event_id,bot_id,session_id,kind,peer,channel_context,body,created_at)
VALUES ('woke','woke','fixture-bot',1,'proactive','telegram:42','{"accountId":"123"}','awake',5)`); err != nil {
		t.Fatal(err)
	}
	select {
	case wait := <-waits:
		t.Fatalf("unexpected poll without timer or wake: %s", wait.duration)
	default:
	}
	rt.wake <- struct{}{}
	if wait := waitForTimer(); wait != 5*time.Second {
		t.Fatalf("after wake idle timer = %s", wait)
	}
	if got := len(seen); got != 1 {
		t.Fatalf("wake delivered %d messages without advancing clock, want 1", got)
	}
}

func TestUserMultipartWaitsForPlatformAndRequiresTelegramReceipt(t *testing.T) {
	t.Parallel()
	m, conn := pendingTelegramConclusion(t)
	setMultipartBody(t, conn, "第一段\n第二段")
	now := time.Unix(2_000_000_000, 0)
	m.now, m.partPace = func() time.Time { return now }, 0
	seen := make(chan string, 5)
	bot := localMultipartPlatform(t, func(w http.ResponseWriter, r multipartRequest) {
		seen <- r.id
		switch len(seen) {
		case 1:
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		case 2:
			w.WriteHeader(http.StatusOK) // Telegram success without a message ID is not confirmation.
		default:
			_, _ = fmt.Fprint(w, r.id)
		}
	})
	rt := &runtime{bot: bot}
	if got := multipartFlush(t, m, rt); got != time.Minute {
		t.Fatalf("retry = %s, want 60s", got)
	}
	now = now.Add(59 * time.Second)
	multipartFlush(t, m, rt)
	if len(seen) != 1 {
		t.Fatalf("wake bypassed Retry-After: %d sends", len(seen))
	}
	now = now.Add(time.Second)
	if got := multipartFlush(t, m, rt); got != 10*time.Second {
		t.Fatalf("retry after empty confirmation = %s, want 10s", got)
	}
	if row := multipartRow(t, m); row.Status != "pending" || row.Attempts != 2 {
		t.Fatalf("empty receipt: status=%s attempts=%d", row.Status, row.Attempts)
	}
	now = now.Add(10 * time.Second)
	multipartFlush(t, m, rt)
	var got []string
	for range len(seen) {
		got = append(got, <-seen)
	}
	if want := []string{"final", "final", "final", "final:1"}; !slices.Equal(got, want) {
		t.Fatalf("requests = %v, want %v", got, want)
	}
}

func TestUserMultipartCannotFreezeOrphanPartsAfterRevocation(t *testing.T) {
	t.Parallel()
	m, conn := pendingTelegramConclusion(t)
	revokeMultipartPeer(t, m)
	parts := []channel.Part{{Text: "one"}, {Text: "two"}}
	if frozen, err := m.freezeParts(t.Context(), "final", parts); err != nil || frozen {
		t.Fatalf("revoked row: frozen=%t err=%v", frozen, err)
	}
	if err := m.insertCommandParts(t.Context(), sqlc.InsertOutboxMessageParams{
		ID: "command", EventID: "ctrl", BotID: "fixture-bot", SessionID: 1, Kind: "control", Peer: "telegram:42",
		ChannelContext: `{"accountId":"123"}`, Status: "pending", RenderedMessage: multipartSentinel(2),
	}, parts); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM outbox_parts`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("retained parts = %d, err=%v", count, err)
	}
	if cmd, err := m.q.GetOutboxMessage(t.Context(), "command"); err != nil || cmd.Status != "failed" {
		t.Fatalf("unpaired command status=%s err=%v", cmd.Status, err)
	}
}

func TestUserCanCancelChannelDuringMultipartSpacing(t *testing.T) {
	t.Parallel()
	m, conn := pendingTelegramConclusion(t)
	setMultipartBody(t, conn, "first\nnext")
	seen := make(chan string, 3)
	bot := localMultipartPlatform(t, func(w http.ResponseWriter, r multipartRequest) { seen <- r.id; _, _ = fmt.Fprint(w, r.id) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waiting := make(chan time.Duration, 1)
	m.timer = func(delay time.Duration) (<-chan time.Time, func()) {
		waiting <- delay
		return make(chan time.Time), func() {}
	}
	done := make(chan error, 1)
	go func() { _, err := m.flush(ctx, "telegram", &runtime{bot: bot}); done <- err }()
	select {
	case wait := <-waiting:
		if wait != 200*time.Millisecond {
			t.Fatalf("entered timer for %s, want 200ms", wait)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not reach part spacing")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("delivery returned %v, want cancellation", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancellation did not interrupt spacing")
	}
	if got := len(seen); got != 1 {
		t.Fatalf("sent %d parts after cancellation, want 1", got)
	}
}

func TestUserSchedulerBacksOffAfterDatabaseErrors(t *testing.T) {
	t.Parallel()
	m, conn := pendingTelegramConclusion(t)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	delays := make(chan time.Duration, 4)
	advance := make(chan time.Time)
	m.timer = func(wait time.Duration) (<-chan time.Time, func()) {
		select {
		case delays <- wait:
		case <-ctx.Done():
		}
		return advance, func() {}
	}
	done := make(chan struct{})
	go func() { defer close(done); m.deliver(ctx, "telegram", &runtime{}) }()
	t.Cleanup(func() { cancel(); <-done })
	for _, want := range []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second} {
		select {
		case got := <-delays:
			if got != want {
				t.Fatalf("error timer = %s, want %s", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("missing database-error backoff timer")
		}
		select {
		case advance <- time.Now():
		case <-time.After(10 * time.Second):
			t.Fatal("delivery did not wait for retry timer")
		}
	}
}

func TestFrozenSingleMessageIsNotMistakenForMultipartSentinel(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{`{"multipart":1}`, `{"multipart":02}`, `{"multipart":+2}`, `{"multipart":2.0}`, `{"multipart":2,"text":"one"}`, `{"multipart":2} `, `{"text":"one"}`, `{"multipart":9223372036854775808}`} {
		if _, ok := parseMultipartSentinel(raw); ok {
			t.Fatalf("incorrectly routed %s to multipart", raw)
		}
	}
	if n, ok := parseMultipartSentinel(`{"multipart":23}`); !ok || n != 23 {
		t.Fatalf("canonical marker found = %t, count=%d", ok, n)
	}
}

func TestUserWithdrawnReplyKeepsOneCopyOfRepeatedLateReceipt(t *testing.T) {
	t.Parallel()
	m, conn := pendingTelegramConclusion(t)
	m.partPace = 0
	setMultipartBody(t, conn, "one\ntwo\nthree")
	bot := localMultipartPlatform(t, func(w http.ResponseWriter, _ multipartRequest) { _, _ = fmt.Fprint(w, "same-platform-receipt") })
	bot.beforeReturn = func(id string) {
		if id == "final:1" {
			revokeMultipartPeer(t, m)
		}
	}
	multipartFlush(t, m, &runtime{bot: bot})
	row := multipartRow(t, m)
	if row.Status != "failed" || row.RemoteIds != `[{"id":"same-platform-receipt","kind":"message"}]` {
		t.Fatalf("withdrawn message = %s with receipts %s, want one distinct receipt", row.Status, row.RemoteIds)
	}
}
