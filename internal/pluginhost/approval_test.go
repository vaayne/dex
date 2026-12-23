package pluginhost

import (
	"path/filepath"
	"testing"

	"github.com/Pi-in-Go/PiG/ai"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasktools "github.com/vaayne/dex/internal/task/tools"
)

func TestUserGetsTheCompletedPluginReceiptOnReplay(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)
	if _, err := q.CreateBot(ctx, sqlc.CreateBotParams{ID: "bot", Name: "Bot", ThinkingLevel: "off"}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO sessions (id, bot_id, channel_key, execution_id, created_at)
		VALUES (1, 'bot', 'main', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: "answer", SessionID: 1, Source: db.SourceUser, Origin: "web",
		Content: "Run once", Attachments: "null", CreatedAt: 1, WhenBusy: "reject",
	}); err != nil {
		t.Fatal(err)
	}
	call := engine.TaskContext{Key: "bot/17", BotID: "bot", ConversationID: 1, SourceRequestID: "answer"}
	receipts := tasktools.New(conn)
	host := &Service{q: q, receipts: receipts}

	// Given the execution receipt, when the same invocation retries after the plugin is gone.
	if err := receipts.RecordPlugin(ctx, call, "notes_read", tasktools.PluginResult{Text: "saved result"}); err != nil {
		t.Fatal(err)
	}
	result, err := host.runTool(ctx, call, toolGrant{plugin: "notes", tool: "read"}, map[string]any{"id": "42"})

	// Then it can recover the result without a grant or an approval path.
	if err != nil || result.IsError == nil || *result.IsError || ai.ContentText(result.Output, "") != "saved result" {
		t.Fatalf("replayed tool result = %+v, %v", result, err)
	}
}
