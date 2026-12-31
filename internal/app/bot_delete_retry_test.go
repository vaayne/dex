package app_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/app"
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
	channel := d.channel(t, "default", "telegram") + "/telegram"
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
	if n := count(t, conn, `SELECT count(*) FROM telegram_settings WHERE channel_id IN (SELECT id FROM channel_destinations WHERE bot_id='default')`); n != 0 {
		t.Fatalf("default Bot still has Telegram settings: %d", n)
	}
	if got := questionOutcome(t, conn, q.ID); !strings.Contains(got, "is permanently deleted") {
		t.Fatal("approval has no durable outcome")
	}
	awaitDeletedBotCleanup(t, conn, bot.ID, home)
}

func awaitDeletedBotCleanup(t *testing.T, conn *sql.DB, id, home string) {
	t.Helper()
	eventually(t, "deleted Bot's home and cleanup receipt are both gone", func() (bool, any) {
		_, err := os.Lstat(home)
		n := count(t, conn, `SELECT count(*) FROM bot_deletions WHERE bot_id = ?`, id)
		return errors.Is(err, os.ErrNotExist) && n == 0, fmt.Sprintf("home: %v, receipts: %d", err, n)
	})
}
