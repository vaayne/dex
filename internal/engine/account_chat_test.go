package engine

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/vaayne/dex/harness/durable"
)

func TestAccountCompactsAtContextThreshold(t *testing.T) {
	bots := coreEngine(t, Config{
		ChatClient: func(_ context.Context, _ string, _ ModelRef, grant string) *http.Client {
			if grant == "obsolete" {
				return nil
			}
			return http.DefaultClient
		},
		ContextWindow: func(context.Context, string) int { return 20000 },
	})
	options := coreOptions("window-small")
	for _, grant := range []string{"obsolete", "current"} {
		t.Run(grant, func(t *testing.T) {
			ref := coreCreate(t, bots, "member", options)
			submit := func(id, text, ticket, want string) {
				t.Helper()
				submitted, err := bots.Submit(t.Context(), ref, Input{Options: options, RequestID: id, Kind: "message",
					Origin: "web", Content: text, ChatGrant: ticket})
				if err != nil {
					t.Fatal(err)
				}
				if got := coreWait(t, submitted); got.Status != want {
					t.Fatalf("message %s: %+v", id, got)
				}
			}
			submit("old", "older message", "current", "done")
			want := "done"
			if grant == "obsolete" {
				want = "unanswered"
			}
			submit("retained", "retained "+strings.Repeat("words ", 21000), grant, want)
			c, err := bots.conversation(t.Context(), ref)
			if err != nil {
				t.Fatal(err)
			}
			page, err := c.Entries(t.Context(), durable.EntryQuery{}, 100, nil)
			if err != nil {
				t.Fatal(err)
			}
			var compacted, retained durable.EntryID
			for _, entry := range page.Items {
				if entry.Kind == durable.CompactionEntry.Kind && entry.Head != nil {
					compacted = *entry.Head
				}
				if entry.Kind == "dex.user" && metadata(entry.Data).RequestID == "retained" {
					retained = entry.ID
				}
			}
			if grant == "obsolete" {
				if compacted != 0 {
					t.Fatalf("obsolete parent wrote a compaction retaining entry %d", compacted)
				}
				return
			}
			if compacted == 0 || compacted != retained {
				t.Fatalf("threshold did not retain the current message: compacted head %d, want %d", compacted, retained)
			}
			submit("later", "later request", "current", "done")
		})
	}
}

func TestUserChatsWithoutHostCapabilities(t *testing.T) {
	t.Parallel()
	bots := coreEngine(t, Config{ChatClient: func(context.Context, string, ModelRef, string) *http.Client { return http.DefaultClient }})
	ref := coreCreate(t, bots, "member", coreOptions("echo"))
	submitted, err := bots.Submit(t.Context(), ref, Input{Options: coreOptions("echo"), RequestID: "1", Kind: "message", Origin: "web", Content: "private", ChatGrant: "test-grant"})
	if err != nil {
		t.Fatal(err)
	}
	result := coreWait(t, submitted)
	if result.Answer != "echo: private" {
		t.Fatalf("chat: %+v", result)
	}
	options := coreOptions("echo")
	options.Cwd = "/"
	if _, err := bots.Submit(t.Context(), ref, Input{Options: options, RequestID: "2", Kind: "message", Origin: "web", Content: "again"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("host directory accepted: %v", err)
	}
}
