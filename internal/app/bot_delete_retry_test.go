package app_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/runner/runnertest"
)

func TestUserCanDisconnectTelegramWhileItApprovesAnotherBotDeletion(t *testing.T) {
	t.Parallel()
	// Given a Telegram Owner in the default Bot and a deletion question in its Main.
	f := newFakeTelegram(t)
	dir := t.TempDir()
	committed, cancelled, handoff := make(chan struct{}), make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(handoff) })
	cfg := app.Config{DataDir: dir, TelegramAPIURL: f.srv.URL}
	app.ConfigureBotDeletionTest(&cfg, func(ctx context.Context) {
		close(committed)
		select {
		case <-ctx.Done():
			close(cancelled)
		case <-handoff:
			return
		}
		<-handoff
	}, 0)
	d := startDexWith(t, cfg)
	t.Cleanup(release)
	conn := sessionDB(t, d)
	d.setModel(t, "tool")
	const channel = "/api/bots/default/channels/telegram"
	d.must(t, http.MethodPut, channel, map[string]any{"token": fakeToken, "allowedUsers": []int64{42}}, nil)
	bot := d.createCoder(t)
	home := filepath.Join(dir, "agents", bot.ID)
	writeFile(t, filepath.Join(home, "private.txt"), "private")
	main := d.mainSession(t)
	d.send(t, main, `bot_delete {"bot":"Coder","reason":"No longer in use"}`)
	q := d.awaitQuestion(t, main, "open")
	d.awaitIdle(t, main)
	f.message(1, 42, 42, "/question")
	question := f.next(t)
	button := f.button(t, question.ID, "Delete Coder")

	// When the Telegram command commits but has not handed off cleanup, the HTTP
	// disconnect acquires the channel settings lock and cancels that same worker.
	f.callback(2, 42, 42, 0, question.ID, button)
	waitSignal(t, committed, "Telegram approval commits")
	status := make(chan int, 1)
	go func() {
		code, _ := d.call(t, http.MethodDelete, channel, nil)
		status <- code
	}()
	waitSignal(t, cancelled, "disconnect holds the channel lock and is stopping the approver")
	release()

	// Then the approver exits without joining cleanup, the disconnect completes,
	// and durable cleanup still finishes for the other Bot.
	select {
	case got := <-status:
		if got < 200 || got >= 300 {
			t.Fatalf("disconnect status = %d", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Telegram disconnect is waiting for approval cleanup")
	}
	if n := count(t, conn, `SELECT count(*) FROM telegram_settings WHERE bot_id = 'default'`); n != 0 {
		t.Fatalf("default Bot still has Telegram settings: %d", n)
	}
	if got := questionOutcome(t, conn, q.ID); !strings.Contains(got, "is permanently deleted") {
		t.Fatal("approval has no durable outcome")
	}
	awaitDeletedBotCleanup(t, conn, bot.ID, home)
}

func TestUserBotDeletionRetriesTheSameE2BOverrideAfterAFailedClose(t *testing.T) {
	t.Parallel()
	// Given a Bot with an explicit, open E2B override, and a local service that
	// rejects its first DELETE and holds the second one until the owner checks status.
	const key = "fixture-override-key"
	fake := runnertest.NewFakeE2B(t, key)
	upstream, err := url.Parse(fake.APIURL())
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	attempts := make(chan string, 4)
	var deletes atomic.Int32
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			attempt := deletes.Add(1)
			attempts <- r.URL.Path
			if attempt == 1 {
				http.Error(w, "try again", http.StatusServiceUnavailable)
				return
			}
			select {
			case <-resume:
			case <-r.Context().Done():
				return
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(func() { release(); control.Close() })
	dir := t.TempDir()
	cfg := app.Config{DataDir: dir, E2BAPIURL: control.URL, E2BEnvdURL: fake.EnvdURL()}
	app.ConfigureBotDeletionTest(&cfg, nil, 100*time.Millisecond)
	d := startDexWith(t, cfg)
	t.Cleanup(release)
	bot := d.createCoder(t)
	var saved apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "Temporary sandbox", "kind": "e2b", "secret": key, "config": map[string]any{},
	}, &saved, http.StatusCreated)
	var session sessionInfo
	path := "/api/bots/" + bot.ID + "/sessions"
	d.must(t, http.MethodPost, path, nil, &session, http.StatusCreated)
	d.must(t, http.MethodPut, fmt.Sprintf("%s/%d/runner", path, session.ID), map[string]string{"runnerId": saved.ID}, nil)
	d.must(t, http.MethodPost, fmt.Sprintf("%s/%d/messages", path, session.ID), map[string]string{"id": uuid.NewV7().String(), "text": "open the selected override"}, nil, http.StatusAccepted)
	conn := sessionDB(t, d)
	eventually(t, "the override is open and its input settled", func() (bool, any) {
		counts := fake.Counts()
		return counts.Created == 1 && count(t, conn, `SELECT count(*) FROM submissions WHERE session_id = ? AND status = 'done'`, session.ID) == 1, counts
	})

	// When deletion commits, the failure must leave both the durable record and
	// private files intact until the second remote DELETE succeeds.
	deleteCoder(t, d)
	awaitAttempt := func() string {
		t.Helper()
		select {
		case path := <-attempts:
			return path
		case <-time.After(12 * time.Second):
			t.Fatal("no remote DELETE attempt for the override")
			return ""
		}
	}
	first, second := awaitAttempt(), awaitAttempt()
	if first != "/sandboxes/sbx-1" || second != first {
		t.Fatalf("remote DELETE attempts: %s and %s", first, second)
	}
	if n := count(t, conn, `SELECT count(*) FROM bot_deletions WHERE bot_id = ? AND last_error = 'cannot close runtime'`, bot.ID); n != 1 {
		t.Fatalf("failed resource close not recorded: %d", n)
	}
	home := filepath.Join(dir, "agents", bot.ID)
	if _, err := os.Stat(home); err != nil {
		t.Fatalf("Bot home removed before remote DELETE succeeded: %v", err)
	}

	// Then a confirmed DELETE allows private resource cleanup to finish.
	release()
	awaitDeletedBotCleanup(t, conn, bot.ID, home)
	if got := fake.Counts().Killed; got != 1 || deletes.Load() != 2 {
		t.Fatalf("override reclamation: %d successes across %d attempts", got, deletes.Load())
	}
}

func awaitDeletedBotCleanup(t *testing.T, conn *sql.DB, id, home string) {
	t.Helper()
	eventually(t, "deleted Bot's home and cleanup receipt are both gone", func() (bool, any) {
		_, err := os.Lstat(home)
		n := count(t, conn, `SELECT count(*) FROM bot_deletions WHERE bot_id = ?`, id)
		return errors.Is(err, os.ErrNotExist) && n == 0, fmt.Sprintf("home: %v, receipts: %d", err, n)
	})
}
