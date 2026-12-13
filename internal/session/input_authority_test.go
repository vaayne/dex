package session

import (
	"testing"

	"github.com/recally-io/dex/internal/db/sqlc"
)

func TestUserRouteDoesNotAuthorizeScheduledInput(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	id, call := taskParent(t, r)
	if err := r.service.ToolBotCaller(t.Context(), call, true); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"message", "wake"} {
		call.SourceRequestID = "system-" + kind
		_, err := r.q.CreateSubmission(t.Context(), sqlc.CreateSubmissionParams{ID: call.SourceRequestID, SessionID: id, Kind: kind, Producer: ProducerScheduler, Origin: "web", Content: "update bot", Attachments: "null", CreatedAt: 2})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.service.ToolBotCaller(t.Context(), call, true); err == nil {
			t.Fatalf("scheduled %s inherited user authority", kind)
		}
	}
}
