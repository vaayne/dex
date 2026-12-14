package app

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/session"
)

func TestUserNotifyFileReplayDoesNotPublishOrQueueAgain(t *testing.T) {
	t.Parallel()
	// Given a committed Web notice with an artifact link.
	data, home := t.TempDir(), t.TempDir()
	a, err := Start(t.Context(), Config{DataDir: data, Home: home, FakeModel: true, ToolEnv: map[string]string{"HOME": home}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	botDir := filepath.Join(data, "agents", DefaultBotID)
	workspace := filepath.Join(botDir, "workspace")
	if err := os.MkdirAll(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "report.txt"), []byte("report"), 0600); err != nil {
		t.Fatal(err)
	}
	sessions := a.bots.sessions
	if err := sqlc.New(a.db).UpdateBotSettings(t.Context(), sqlc.UpdateBotSettingsParams{ID: DefaultBotID, Name: "Bot", ModelProvider: "faux", ModelID: "tool", ThinkingLevel: "off"}); err != nil {
		t.Fatal(err)
	}
	const requestID = "notify-replay"
	id, err := sessions.Send(t.Context(), DefaultBotID, "chat:notify-replay", session.Message{
		ID: requestID, Content: `notify_user {"content":"Ready","publish":"report.txt"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var receipt, body string
	for tick := time.Tick(20 * time.Millisecond); ; {
		err := a.db.QueryRowContext(ctx, `SELECT id, body FROM outbox_messages WHERE channel = 'web' AND source_submission_id = ?`, requestID).Scan(&receipt, &body)
		if err == nil {
			break
		}
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatal("Web notice did not commit")
		case <-tick:
		}
	}
	if !strings.Contains(body, "[Download artifact](</api/artifacts/") || !strings.Contains(body, "/versions/1>)") || !strings.Contains(body, "Ready") {
		t.Fatalf("Web notice = %q", body)
	}
	_, rest, _ := strings.Cut(body, "/api/artifacts/")
	artifactID, _, _ := strings.Cut(rest, "/")
	file := filepath.Join(filepath.Dir(filepath.Dir(botDir)), "artifacts")
	if err := os.RemoveAll(file); err != nil {
		t.Fatal(err)
	}
	conv, err := sqlc.New(a.db).GetSession(ctx, id)
	if err != nil {
		t.Fatal(err)
	}

	// When the same durable operation replays after the user deletes its artifact.
	got, err := sessions.ToolNotify(ctx, engine.TaskContext{
		BotID: DefaultBotID, ConversationID: conv.ExecutionID.Int64,
		SourceRequestID: requestID, Key: strings.TrimPrefix(receipt, "notify:"),
	}, session.NotifyUserArgs{Content: "Ready", ArtifactID: artifactID, Version: 1})
	if err != nil || got.OutboxID != receipt || got.Artifact != nil {
		t.Fatalf("replay = %+v, want %q without an artifact: %v", got, receipt, err)
	}

	// Then the first receipt stays valid, without a second copy or notice.
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("replay recreated the deleted artifact: %v", err)
	}
	var notices int
	if err := a.db.QueryRowContext(ctx, `SELECT count(*) FROM outbox_messages WHERE channel = 'web' AND source_submission_id = ?`, requestID).Scan(&notices); err != nil || notices != 1 {
		t.Fatalf("replay left %d Web notices, want 1: %v", notices, err)
	}
}
