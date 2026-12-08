package app_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/vault/vaulttest"
)

func TestUserContinuesSessionWithRetiredArtifactExtensionAfterRestart(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	d := startDex(t, data, "")
	d.setModel(t, "echo")
	id := d.newSessionWithMessage(t, "before upgrade")
	d.watch(t, id).until(t, "saved session", answered("echo: before upgrade"))
	ref := engine.Ref{BotID: "default"}
	if err := sessionDB(t, d).QueryRowContext(t.Context(), `SELECT execution_id FROM sessions WHERE id = ?`, id).Scan(&ref.ID); err != nil {
		t.Fatal(err)
	}
	d.stop()

	// Save an explicit legacy selection through PiG, without editing its database.
	func() {
		const legacy = "artifact-delivery"
		old, err := engine.New(engine.Config{
			DataDir: data, Home: t.TempDir(), Vault: vaulttest.New(t, data), FakeModel: true,
			Extensions: func(context.Context, engine.ExtensionRuntime) engine.ExtensionSet {
				return engine.ExtensionSet{Optional: []*engine.Extension{{Name: legacy, Tools: []*durable.ToolRegistration{{
					Name: "deliver_file", Description: "Publish a legacy artifact.", Replay: durable.ReplaySafe,
					Parameters: engine.ObjectSchema(nil, map[string]any{}),
					Execute: func(context.Context, any, durable.ToolExecutionApi) (durable.ToolExecutionResult, error) {
						return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "legacy artifact"}}}, nil
					},
				}}}}}
			},
			InputExtensions: func(engine.Input) engine.ExtensionEdit { return engine.ExtensionEdit{Add: []string{legacy}} },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := old.Close(t.Context()); err != nil {
				t.Error(err)
			}
		}()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		sub, err := old.Submit(ctx, ref, engine.Input{
			RequestID: "legacy-artifact", Origin: "web", Content: "deliver_file {}",
			Model: engine.ModelRef{Provider: "faux", ModelID: "direct"}, ThinkingLevel: "off",
		})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := sub.Wait(ctx); err != nil || got.Answer != "tool: legacy artifact" {
			t.Fatalf("legacy turn: %+v, %v", got, err)
		}
	}()

	d = startDex(t, data, "")
	d.send(t, id, "after upgrade")
	d.watch(t, id).until(t, "same session answers after the upgrade", answered("echo: after upgrade"))
	if answer := taskTool(t, d, id, "deliver_file", map[string]string{"path": "report.md"}); !strings.Contains(answer, "not available") {
		t.Fatalf("legacy tool remained available: %q", answer)
	}
}
