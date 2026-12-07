package session

import (
	"errors"
	"testing"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

func TestUserKeepsTheSessionWhenInputArrivesDuringARunnerChange(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := startNative(t, "echo")
	if _, err := r.q.CreateRunner(ctx, sqlc.CreateRunnerParams{ID: "machine", Name: "Machine", Kind: "runner", Config: `{}`}); err != nil {
		t.Fatal(err)
	}
	if err := r.q.UpsertProvider(ctx, sqlc.UpsertProviderParams{ID: "cli", Name: "CLI", Api: "acp", Command: "fixture-cli", RunnerID: "machine"}); err != nil {
		t.Fatal(err)
	}
	c, err := r.service.Create(ctx, "bot")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.service.SetProject(ctx, "bot", c.ID, r.dir); err != nil {
		t.Fatal(err)
	}

	// Hold the writer mutex until the move finishes its checks before the transaction.
	moved := make(chan error, 1)
	func() {
		r.service.writeMu.Lock()
		defer r.service.writeMu.Unlock()
		go func() {
			moved <- r.service.PatchSession(ctx, "bot", c.ID, SettingsInput{Provider: new("cli"), ModelID: new("default")})
		}()
		waitFor(t, func() bool {
			if r.service.admissionMu.TryLock() {
				r.service.admissionMu.Unlock()
				return false
			}
			return true
		})
		if _, err := r.service.enqueue(ctx, "bot", c.ChannelKey, "", "web", Message{ID: "queued", Content: "keep this input"}, true); err != nil {
			t.Error(err)
		}
	}()
	if err := <-moved; !errors.Is(err, engine.ErrBusy) {
		t.Fatalf("move accepted input during the save: %v", err)
	}
	got, err := r.service.Get(ctx, "bot", c.ID)
	if err != nil || got.RunnerID != "" || got.Settings.ModelID != "" || got.Cwd != r.dir {
		t.Fatalf("move changed the Session: %+v, %v", got, err)
	}
}
