package telegram_test

import (
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/channel/telegram"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/dbtest"
)

func TestUserCannotSaveTelegramSettingsAfterDeletionCommit(t *testing.T) {
	t.Parallel()
	// Given saved Telegram credentials and a request to replace them.
	q, writer, id := deleteRaceDB(t)
	if _, err := q.SetTelegramSettings(t.Context(), sqlc.SetTelegramSettingsParams{BotID: id, Token: "123:old", Options: "{}"}); err != nil {
		t.Fatal(err)
	}
	var started bool
	var deletionErr error
	s := telegram.NewSetup(sqlc.New(writer), writer, new(sync.Mutex), "", nil, func(_ string, cfg *telegram.Config) {
		if cfg != nil {
			started = true
			return
		}
		// Commit the deletion as the old account stops, before the settings write.
		deletionErr = dbtest.DeleteBot(t.Context(), writer, id)
	}, nil)

	// When the save continues after the deletion commits.
	saveErr := s.Set(t.Context(), id, "456:new", nil, nil, "", nil)
	if deletionErr != nil {
		t.Fatal(deletionErr)
	}

	// Then no credentials remain and no runtime starts.
	cfg, err := s.Config(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	kept := cfg != nil
	if !errors.Is(saveErr, db.ErrBotMissing) || kept || started {
		t.Fatalf("after deletion: err=%v credentials present=%t start requested=%t", saveErr, kept, started)
	}
}

func TestUserCannotPairTelegramAfterDeletionCommit(t *testing.T) {
	t.Parallel()
	// Given an deleted Bot with a valid pairing code and a runtime that has not stopped yet.
	q, writer, id := deleteRaceDB(t)
	ctx := t.Context()
	if _, err := q.SetTelegramSettings(ctx, sqlc.SetTelegramSettingsParams{BotID: id, Token: "123:secret", Options: "{}"}); err != nil {
		t.Fatal(err)
	}
	if err := q.SetTelegramPairing(ctx, sqlc.SetTelegramPairingParams{BotID: id, PairingCode: "code", PairingExpires: time.Now().Add(time.Minute).Unix()}); err != nil {
		t.Fatal(err)
	}
	s := telegram.NewSetup(q, writer, new(sync.Mutex), "", nil, nil, nil)
	tg, err := s.Config(ctx, id)
	if err != nil || tg == nil {
		t.Fatalf("read initial Telegram settings: configured=%t err=%v", tg != nil, err)
	}
	if err := dbtest.DeleteBot(ctx, writer, id); err != nil {
		t.Fatal(err)
	}

	// When the runtime delivers a pairing request, the deleted Bot must not gain an owner.
	users, telegramErr := tg.Pair(ctx, "code", 42)
	telegramRow, err := q.GetTelegramSettings(ctx, id)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted settings read: %v", err)
	}
	if len(users) != 0 || !errors.Is(telegramErr, db.ErrBotMissing) || telegramRow.AllowedUsers != "" {
		t.Fatalf("after deletion: Telegram users=%v saved=%q err=%v", users, telegramRow.AllowedUsers, telegramErr)
	}
}

func TestUserCannotDeleteTelegramAfterDeletionCommit(t *testing.T) {
	t.Parallel()
	// Given a saved Telegram account, deletion its bot when disconnect stops the runtime.
	q, writer, id := deleteRaceDB(t)
	ctx := t.Context()
	if _, err := q.SetTelegramSettings(ctx, sqlc.SetTelegramSettingsParams{BotID: id, Token: "123:old", Options: "{}"}); err != nil {
		t.Fatal(err)
	}
	var deletionErr error
	deletion := sync.OnceFunc(func() { deletionErr = dbtest.DeleteBot(ctx, writer, id) })
	var started bool
	s := telegram.NewSetup(q, writer, new(sync.Mutex), "", nil, func(_ string, cfg *telegram.Config) {
		if cfg == nil {
			deletion()
		} else {
			started = true
		}
	}, nil)

	// When the disconnect continues, then the deleted Bot cannot get settings.
	deleteErr := s.Delete(ctx, id)
	if deletionErr != nil {
		t.Fatal(deletionErr)
	}
	row, err := q.GetTelegramSettings(ctx, id)
	if !errors.Is(deleteErr, db.ErrBotMissing) || !errors.Is(err, sql.ErrNoRows) || row.Token != "" || started {
		t.Fatalf("after deletion: disconnect err=%v read err=%v credentials present=%t start requested=%t", deleteErr, err, row.Token != "", started)
	}
}

func TestUserCannotCreateTelegramPairingLinkAfterDeletionCommit(t *testing.T) {
	t.Parallel()
	// Given an unpaired account, deletion its bot while Telegram returns the username.
	q, writer, id := deleteRaceDB(t)
	ctx := t.Context()
	if _, err := q.SetTelegramSettings(ctx, sqlc.SetTelegramSettingsParams{BotID: id, Token: "123:secret", Options: "{}"}); err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := dbtest.DeleteBot(r.Context(), writer, id); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true,"result":{"username":"example_bot"}}`)
	}))
	t.Cleanup(api.Close)
	s := telegram.NewSetup(q, writer, new(sync.Mutex), api.URL, nil, nil, nil)

	// When link creation continues, then the deleted Bot does not get a code.
	link, _, linkErr := s.CreatePairing(ctx, id)
	row, err := q.GetTelegramSettings(ctx, id)
	if !errors.Is(linkErr, db.ErrBotMissing) || !errors.Is(err, sql.ErrNoRows) || link != "" || row.PairingCode != "" {
		t.Fatalf("after deletion: link err=%v read err=%v link returned=%t code saved=%t", linkErr, err, link != "", row.PairingCode != "")
	}
}

func deleteRaceDB(t *testing.T) (*sqlc.Queries, *sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	open := func() *sql.DB {
		conn, err := db.Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	q := sqlc.New(open())
	const id = "coder"
	if err := q.CreateBotIfMissing(t.Context(), sqlc.CreateBotIfMissingParams{ID: id, Name: "Coder"}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.EnsureSession(t.Context(), sqlc.EnsureSessionParams{BotID: id, ChannelKey: "main"}); err != nil {
		t.Fatal(err)
	}
	writer := open()
	writer.SetMaxOpenConns(1)
	return q, writer, id
}
