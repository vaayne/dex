package session

import (
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
)

func TestUserRouteDoesNotAuthorizeScheduledInput(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	id, call := taskParent(t, r)
	if err := r.service.ToolBotCaller(t.Context(), call, true); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{db.SourceAutomation, db.SourceWake} {
		call.SourceRequestID = "system-" + source
		_, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{ID: call.SourceRequestID, SessionID: id, Source: source, Origin: "web", Content: "update bot", Attachments: "null", CreatedAt: 2})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.service.ToolBotCaller(t.Context(), call, true); err == nil {
			t.Fatalf("scheduled %s inherited user authority", source)
		}
	}
}

func TestUserStoppedAndRevokedTurnsCannotChangeSettings(t *testing.T) {
	t.Parallel()
	// Given a real Owner receipt, either cancellation or revocation can race a tool call.
	r := startNative(t, "echo")
	_, call := taskParent(t, r)
	for _, update := range []string{
		`UPDATE submissions SET stop_requested = 1 WHERE id = ?`,
		`UPDATE submissions SET stop_requested = 0, channel_revoked = 1 WHERE id = ?`,
	} {
		if _, err := r.conn.ExecContext(t.Context(), update, call.SourceRequestID); err != nil {
			t.Fatal(err)
		}
		// When a late tool asks for a new change, neither the route nor the existing execution grants it.
		if err := r.service.ToolBotCaller(t.Context(), call, true); err == nil {
			t.Fatal("late bot change accepted")
		}
		if _, err := r.service.ToolMonitorSet(t.Context(), call, MonitorSetArgs{DelaySeconds: 120, Prompt: "late"}); err == nil {
			t.Fatal("late monitor accepted")
		}
		if _, err := r.service.ToolSessionUpdate(t.Context(), call, UpdateArgs{Cwd: new("")}); err == nil {
			t.Fatal("late project change accepted")
		}
	}
}
