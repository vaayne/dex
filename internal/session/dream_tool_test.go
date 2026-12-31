package session

import (
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/dream"
	"github.com/vaayne/dex/internal/engine"
)

func TestUserDreamUsesNativeToolToReadItsEvidence(t *testing.T) {
	t.Parallel()
	// Given a dream with a clipped source record in the real control database.
	r := startNative(t, "tool")
	ctx := t.Context()
	ref, err := r.bots.Create(ctx, "bot", engine.Options{Model: engine.ModelRef{Provider: "faux", ModelID: "tool"}, ThinkingLevel: "off"})
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO sessions (id, bot_id, channel_key, title, created_at) VALUES (101, 'bot', 'chat:original', '', 1)`,
		`INSERT INTO sessions (id, bot_id, channel_key, title, created_at, execution_id) VALUES (102, 'bot', 'chat:dream-run', '', 1, ?)`,
		`INSERT INTO submissions (id, session_id, content, attachments, source_key, origin, source, status, created_at, settled_at) VALUES ('original', 101, 'correction', '[]', NULL, 'web', 'user', 'done', 1, 2)`,
		`INSERT INTO submissions (id, session_id, content, attachments, source_key, origin, source, status, created_at) VALUES ('run', 102, ?, '[]', NULL, '', 'dream', 'pending', 3)`,
	} {
		var err error
		switch {
		case strings.Contains(query, "execution_id"):
			_, err = r.conn.ExecContext(ctx, query, ref.ID)
		case strings.Contains(query, "'run'"):
			_, err = r.conn.ExecContext(ctx, query, dream.Header+`{"message_id":"original"}`+"\n")
		default:
			_, err = r.conn.ExecContext(ctx, query)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	// When the actual native model invokes the dream-only tool.
	sub, err := r.bots.Submit(ctx, ref, engine.Input{RequestID: "run", Origin: "dream", Kind: "message", Source: "dex:bot/dream/run", Content: `memory_source_read {"messageId":"original","field":"user","offset":0}`, Model: engine.ModelRef{Provider: "faux", ModelID: "tool"}, ThinkingLevel: "off"})
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := sub.Wait(ctx)
	// Then the tool resolves the real source receipt and returns the original evidence.
	if err != nil || outcome.Status != "done" || !strings.Contains(outcome.Answer, "correction") {
		t.Fatalf("outcome=%+v err=%v", outcome, err)
	}
}

func TestUserDreamReadsOnlyItsOwnIncludedMessage(t *testing.T) {
	t.Parallel()
	// Given a settled long message and a dream containing its truncated record.
	r := startNative(t, "echo")
	ctx := t.Context()
	long := strings.Repeat("记", 4000) + "CORRECTION" + strings.Repeat("忆", 100)
	for _, query := range []string{
		`INSERT INTO sessions (id, bot_id, channel_key, title, created_at) VALUES (101, 'bot', 'chat:original', '', 1)`,
		`INSERT INTO sessions (id, bot_id, channel_key, title, created_at, execution_id) VALUES (102, 'bot', 'chat:dream-run', '', 1, 102)`,
		`INSERT INTO submissions (id, session_id, content, attachments, source_key, origin, source, status, created_at, settled_at) VALUES ('original', 101, ?, '[]', NULL, 'web', 'user', 'done', 1, 2)`,
		`INSERT INTO submissions (id, session_id, content, attachments, source_key, origin, source, status, created_at) VALUES ('run', 102, ?, '[]', NULL, '', 'dream', 'pending', 3)`,
	} {
		var err error
		switch {
		case strings.Contains(query, "'original'"):
			_, err = r.conn.ExecContext(ctx, query, long)
		case strings.Contains(query, "'run'"):
			_, err = r.conn.ExecContext(ctx, query, dream.Header+`{"message_id":"original"}`+"\n")
		default:
			_, err = r.conn.ExecContext(ctx, query)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	caller := engine.TaskContext{BotID: "bot", ConversationID: 102, SourceRequestID: "run"}
	// A stale digest can name a top-level Project message from the same Bot.
	tx, err := r.conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sessions (id, bot_id, channel_key, project_id, created_at) VALUES (103, 'bot', 'project:alpha', 'alpha', 1);
		INSERT INTO projects (id, name, main_session_id, creation_hash, created_at, updated_at) VALUES ('alpha', 'Alpha', 103, X'01', 1, 1);
		INSERT INTO submissions (id, session_id, content, attachments, origin, source, status, created_at, settled_at)
			VALUES ('private', 103, 'project note', '[]', 'web', 'user', 'done', 1, 2);
		UPDATE submissions SET content = content || '{"message_id":"private"}' WHERE id = 'run';`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	// When the dream requests the next page at a Unicode character boundary.
	page, err := r.service.ToolReadDreamMessage(ctx, caller, DreamMessageRequest{MessageID: "original", Field: "user", Offset: 4000})
	if err != nil || !strings.HasPrefix(page.Text, "CORRECTION") || page.HasMore {
		t.Fatalf("page = %+v, %v", page, err)
	}
	// Then the source tool independently rejects Project records, other callers and absent IDs.
	for _, tc := range []struct {
		caller engine.TaskContext
		id     string
	}{
		{engine.TaskContext{BotID: "other", ConversationID: 102, SourceRequestID: "run"}, "original"},
		{engine.TaskContext{BotID: "bot", ConversationID: 101, SourceRequestID: "run"}, "original"},
		{caller, "run"},
		{caller, "private"},
	} {
		if _, err := r.service.ToolReadDreamMessage(ctx, tc.caller, DreamMessageRequest{MessageID: tc.id, Field: "user"}); err == nil {
			t.Fatalf("unexpected access: %+v", tc)
		}
	}
}
