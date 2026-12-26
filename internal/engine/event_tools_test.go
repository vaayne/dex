package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/durable"
)

func TestUserEventTurnsCannotExecuteShell(t *testing.T) {
	t.Parallel()
	// Given a native conversation on a Runner that can execute bash.
	bots := coreEngine(t, Config{})
	ref := coreCreate(t, bots, "alpha", coreOptions("bash"))
	for _, origin := range []string{"event", "event-report", "event-research"} {
		marker := filepath.Join(t.TempDir(), "wrote")
		// When an Event turn asks the model to write a file with bash.
		sub, err := bots.Submit(t.Context(), ref, Input{
			RequestID: origin, Content: "touch " + marker, Kind: "message",
			Origin: origin, Options: coreOptions("bash"),
		})
		if err != nil {
			t.Fatal(err)
		}
		outcome := coreWait(t, sub)
		// Then no shell writes the file.
		if _, err := os.Stat(marker); !os.IsNotExist(err) || !strings.Contains(outcome.Answer, "Tool bash is not available") {
			t.Fatalf("%s could run shell: answer=%q stat=%v", origin, outcome.Answer, err)
		}
	}
}

func TestUserEventReportAndResearchTurnsCannotUseGrantedPluginTools(t *testing.T) {
	t.Parallel()
	// Given an ordinary Session with one registered and granted plugin tool.
	bots := coreEngine(t, Config{
		InputExtensions: func(Input) ExtensionEdit { return ExtensionEdit{Plugins: true} },
		Extensions: func(_ context.Context, rt ExtensionRuntime) ExtensionSet {
			plugin := NewContextTextTool("notes_read", "Read a note.", ObjectSchema(nil, nil), true,
				func(context.Context, TaskContext, struct{}) (string, error) { return "granted note", nil })
			return ExtensionSet{Plugins: []*Extension{{Name: "plugin:notes", Tools: []*durable.ToolRegistration{plugin.Native(rt.BotID)}}}}
		},
	})
	ref := coreCreate(t, bots, "alpha", coreOptions("tool"))
	if got := coreWait(t, coreSubmit(t, bots, ref, "regular", "notes_read {}", "tool")); got.Answer != "tool: granted note" {
		t.Fatalf("ordinary input failed to use the plugin: %q", got.Answer)
	}
	for _, origin := range []string{"event-report", "event-research"} {
		// When an Event turn asks for that same tool.
		sub, err := bots.Submit(t.Context(), ref, Input{
			RequestID: origin, Content: "notes_read {}", Kind: "message", Origin: origin, Options: coreOptions("tool"),
		})
		if err != nil {
			t.Fatal(err)
		}
		// Then even a tool that an earlier turn discovered is unavailable.
		outcome := coreWait(t, sub)
		if !strings.Contains(outcome.Answer, "Tool notes_read is not available") {
			t.Fatalf("%s could use the granted tool: %q", origin, outcome.Answer)
		}
	}
	// The next ordinary input restores the Bot's selected tools.
	if got := coreWait(t, coreSubmit(t, bots, ref, "after", "notes_read {}", "tool")); got.Answer != "tool: granted note" {
		t.Fatalf("ordinary input could not restore its tools: %q", got.Answer)
	}
}

func TestUserCannotChangeTheToolScopeOfAnActiveEventReport(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	done := make(chan struct{})
	bots := coreEngine(t, Config{
		Extensions: func(_ context.Context, rt ExtensionRuntime) ExtensionSet {
			read := NewContextTextTool("event_read", "Read the current Event.", ObjectSchema(nil, map[string]any{}), true,
				func(ctx context.Context, _ TaskContext, _ struct{}) (string, error) {
					close(started)
					select {
					case <-done:
						return "event detail", nil
					case <-ctx.Done():
						return "", ctx.Err()
					}
				})
			return ExtensionSet{Optional: []*Extension{{Name: EventReportToolsExtension, Tools: []*durable.ToolRegistration{read.Native(rt.BotID)}}}}
		},
	})
	ref := coreCreate(t, bots, "alpha", coreOptions("tool"))
	// Given an active Event report reading its cited event.
	_, err := bots.Submit(t.Context(), ref, Input{
		RequestID: "report", Content: "event_read {}", Kind: "message", Origin: "event-report", Options: coreOptions("tool"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("event_read did not start")
	}
	defer close(done)
	// When ordinary input tries to join the same conversation, it cannot change the active report's profile.
	_, err = bots.Submit(ctx, ref, Input{
		RequestID: "web", Content: "follow-up", Kind: "message", Origin: "web", Options: coreOptions("echo"),
	})
	if !errors.Is(err, ErrOriginBusy) {
		t.Fatalf("ordinary input crossed into the Event report: %v", err)
	}
}
