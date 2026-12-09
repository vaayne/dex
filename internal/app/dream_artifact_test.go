package app

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/dream"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/session"
)

func TestUserDreamDoesNotReceiveArtifactTools(t *testing.T) {
	t.Parallel()
	// Given a Dream Session running with the real engine.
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

	// When the Dream model reports its available tools.
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	id, err := a.bots.sessions.Send(ctx, DefaultBotID, dream.Channel+"artifact-permissions", session.Message{
		ID: "dream-artifact-permissions", Content: "List your tools.",
		Settings: session.Settings{Provider: "faux", ModelID: "tool-names"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for tick := time.Tick(20 * time.Millisecond); ; {
		conv, err := sqlc.New(a.db).GetSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if conv.ExecutionID.Valid {
			history, err := a.engine.History(ctx, engine.Ref{BotID: DefaultBotID, ID: conv.ExecutionID.Int64}, math.MaxInt64, 10)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range history.Items {
				if item.Kind == "assistant" && item.Text != "" {
					// Then only Dream tools are available, with no Artifact tools or notification tool.
					if !strings.Contains(item.Text, "memory_source_read") || strings.Contains(item.Text, "artifact_") || strings.Contains(item.Text, "notify_user") {
						t.Fatalf("Dream tool list: %s", item.Text)
					}
					return
				}
			}
		}
		select {
		case <-ctx.Done():
			t.Fatal("Dream did not report its tools", ctx.Err())
		case <-tick:
		}
	}
}
