package tools

import (
	"errors"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserPluginCallRechecksAnEventReportInput(t *testing.T) {
	t.Parallel()
	s, conn := openTools(t)
	ctx := t.Context()
	// Given an active Event report in Main with no reply route.
	if _, err := sqlc.New(conn).CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: "event-report", SessionID: 1, Source: db.SourceEventReport,
		Content: "Event reference", Attachments: "null", CreatedAt: 1, WhenBusy: "reject",
	}); err != nil {
		t.Fatal(err)
	}
	// When an existing registration tries to use this input, the receipt refuses it.
	if _, _, err := s.PluginReceipt(ctx, toolCall("assignee", 1, "event-report", "event-read"), "notes_read"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("the Event input entered the plugin execution path: %v", err)
	}
	// An ordinary active Main input still passes the same check.
	if _, found, err := s.PluginReceipt(ctx, toolCall("assignee", 1, "user", "user-read"), "notes_read"); found || err != nil {
		t.Fatalf("ordinary input failed the preflight: %t, %v", found, err)
	}
}
