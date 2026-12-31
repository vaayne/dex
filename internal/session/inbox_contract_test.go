package session

import (
	"errors"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserInboxContractRecordsSourceAndRejectsImmutableIntentMismatch(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()

	// Given a paired Telegram channel on the test bot.
	if _, err := r.service.Main(t.Context(), "bot"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.SetTelegramSettings(ctx, sqlc.SetTelegramSettingsParams{
		ChannelID:    "bot",
		Token:        "123:tok",
		AllowedUsers: "42",
		Options:      "{}",
	}); err != nil {
		t.Fatal(err)
	}

	// When the user submits a Web message and a Telegram private message.
	webID := "web:0194f2c0-0000-7000-8000-000000000001"
	if _, err := r.service.Send(ctx, "bot", MainKey, Message{ID: webID, Content: "hello web"}); err != nil {
		t.Fatal(err)
	}
	if err := testAcceptMessage(ctx, r.service, "telegram:42", "telegram:123:1", Message{
		Content:        "hello tg",
		ChannelContext: ChannelContext{BindingVersion: 1, ChannelID: "bot", TargetID: 1, AccountID: "123", SenderID: "42"},
	}); err != nil {
		t.Fatal(err)
	}

	// Then both inputs have the user source, and each origin is its reply route.
	webRow, err := r.q.GetSubmission(ctx, webID)
	if err != nil {
		t.Fatal(err)
	}
	if webRow.Source != db.SourceUser || webRow.Origin != "web" {
		t.Fatalf("web submission = (%q, %q), want (user, web)", webRow.Source, webRow.Origin)
	}
	tgReceipt, err := r.service.LookupSource(ctx, "bot", "telegram:123:1")
	if err != nil || tgReceipt.ID == "" {
		t.Fatalf("lookup telegram source = (%+v, %v)", tgReceipt, err)
	}
	tgRow, err := r.q.GetSubmission(ctx, tgReceipt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if tgRow.Source != db.SourceUser || tgRow.Origin != "telegram:42" {
		t.Fatalf("tg submission = (%q, %q), want (user, telegram:42)", tgRow.Source, tgRow.Origin)
	}

	// When the same request ID is retried with a different reply origin or mode, it is rejected rather than silently deduplicated.
	if _, err := r.service.enqueue(ctx, "bot", MainKey, "", db.SourceUser, "telegram:42", Message{
		ID:             webID,
		Content:        "hello web",
		ChannelContext: ChannelContext{BindingVersion: 1, ChannelID: "bot", TargetID: 1, AccountID: "123", SenderID: "42"},
	}, true); !errors.Is(err, ErrMessageID) {
		t.Fatalf("origin mismatch error = %v, want ErrMessageID", err)
	}
	if _, err := r.service.Send(ctx, "bot", MainKey, Message{
		ID:       webID,
		Content:  "hello web",
		WhenBusy: "steer",
	}); !errors.Is(err, ErrMessageID) {
		t.Fatalf("mode mismatch error = %v, want ErrMessageID", err)
	}
}

func TestUserCannotSubmitWebInputAsAnotherSource(t *testing.T) {
	t.Parallel()
	// Given no conversation, a destination key cannot turn a Web input into scheduled or channel work.
	r := startNative(t, "echo")
	for _, key := range []string{"automation:run", "dream:digest", "telegram:42"} {
		if _, err := r.service.Send(t.Context(), "bot", key, Message{ID: key, Content: "injected"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Send to %s: %v", key, err)
		}
	}
	// Then no work is queued.
	if rows, err := r.q.ListPendingSubmissions(t.Context(), 0); err != nil || len(rows) != 0 {
		t.Fatalf("pending: %v, %v", rows, err)
	}
}
