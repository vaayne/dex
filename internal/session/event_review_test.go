package session

import (
	"testing"

	"github.com/vaayne/dex/internal/engine"
)

func TestUserReviewDiffRequiresTheActiveResearchReport(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	// Given one settled report, its research child, and another report in the same Bot.
	exec := func(statement string) {
		t.Helper()
		if _, err := r.conn.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO sessions(id, bot_id, channel_key, title, created_at, execution_id) VALUES (100, 'bot', 'main', 'Main', 1, 200)`)
	exec(`INSERT INTO sessions(id, bot_id, channel_key, title, created_at, execution_id, parent_id)
		VALUES (101, 'bot', 'event-research:research', 'Research', 1, 201, 100)`)
	exec(`INSERT INTO submissions(user_id, id, session_id, content, source, status, created_at)
		VALUES ('owner', 'report', 100, '', 'event_report', 'pending', 1), ('owner', 'other-report', 100, '', 'event_report', 'pending', 1)`)
	exec(`INSERT INTO submissions(user_id, id, session_id, content, source, status, created_at, parent_request_id)
		VALUES ('owner', 'research', 101, '', 'parent', 'pending', 1, 'report')`)
	exec(`INSERT INTO event_batches(id, subscription_id, event_ids, last_event_seq, report_submission_id, report_event_ids, created_at, settled_at)
		VALUES ('batch', 'source', '["approved","not-reported"]', 1, 'report', '["approved"]', 1, 2),
			('other-batch', 'source', '["other"]', 2, 'other-report', '["other"]', 1, 2)`)
	call := engine.TaskContext{BotID: "bot", ConversationID: 201, SourceRequestID: "research"}
	// When the child reads an ID, only IDs cited by its parent input are eligible.
	if source, err := r.service.reviewEventSubscription(ctx, call, "approved"); err != nil || source != "source" {
		t.Fatalf("read the cited review scope: source=%q err=%v", source, err)
	}
	for _, tc := range []struct {
		name, id string
		call     engine.TaskContext
	}{
		{"unreported", "not-reported", call},
		{"other report", "other", call},
		{"main", "approved", engine.TaskContext{BotID: "bot", ConversationID: 200, SourceRequestID: "report"}},
		{"forged receipt", "approved", engine.TaskContext{BotID: "bot", ConversationID: 201, SourceRequestID: "report"}},
		{"other bot", "approved", engine.TaskContext{BotID: "other", ConversationID: 201, SourceRequestID: "research"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := r.service.reviewEventSubscription(ctx, tc.call, tc.id); err == nil {
				t.Fatal("read outside the research scope succeeded")
			}
		})
	}
	// Then stopping the research input revokes its scope.
	exec(`UPDATE submissions SET stop_requested = 1 WHERE id = 'research'`)
	if _, err := r.service.reviewEventSubscription(ctx, call, "approved"); err == nil {
		t.Fatal("stopped research can still read")
	}
}
