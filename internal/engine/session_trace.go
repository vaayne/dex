package engine

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/vaayne/dex/internal/durable"
	durableenv "github.com/vaayne/dex/internal/durable/env"
	"github.com/vaayne/dex/internal/durable/harness"
)

func sessionTraceExtension(bot string) *durable.Extension {
	namespace := "private"
	// Native generation hooks run again on retries and tool rounds. Keep a bounded
	// cache of the last observed input list per conversation; misses only repeat
	// a diagnostic and do not affect execution.
	type stamp struct {
		conversation durable.ConversationID
		last         durable.SubmissionID
		count        int
	}
	var seen [128]stamp
	var mu sync.Mutex
	return &durable.Extension{Name: "dex-session-trace", Hooks: []durable.HookRegistration{
		harness.Hook(harness.GenerationTask, &harness.GenerationHooks{
			BeforeRequest: func(ctx context.Context, _ harness.GenerationRequest, api harness.HookAPI) (*harness.GenerationRequest, error) {
				// The hook runs in the generation task, not in the admission commit.
				// It precedes provider dispatch. It must not change execution on read failure.
				live, err := durable.Snapshot(ctx, api, harness.LiveDoc, api.ConversationID())
				if err == nil && live != nil && live.Run != nil && live.Run.TaskID == api.TaskID() && len(live.Run.Inputs) != 0 {
					inputs := live.Run.Inputs
					current := stamp{api.ConversationID(), inputs[len(inputs)-1], len(inputs)}
					slot := current.conversation & (durable.ConversationID(len(seen)) - 1)
					mu.Lock()
					alreadyLogged := seen[slot] == current
					seen[slot] = current
					mu.Unlock()
					if alreadyLogged {
						return nil, nil
					}
					slog.InfoContext(ctx, "session input", "phase", "generation_started", "agent", bot, "native_namespace", namespace,
						"native_conversation_id", api.ConversationID(), "native_task_id", api.TaskID(), "native_submission_ids", live.Run.Inputs)
				}
				return nil, nil
			},
		}),
	}}
}

// Trace a typed shell timeout before the tool converts it to display text.
// A timeout error describes the local result, not confirmed remote exit.
func (e *sessionPromptEnv) Exec(ctx context.Context, command any, opts *durableenv.ShellExecOptions) (durableenv.ShellExecResult, error) {
	started := time.Now()
	result, err := e.ExecutionEnv.Exec(ctx, command, opts)
	executionErr, typed := errors.AsType[*durableenv.ExecutionError](err)
	if errors.Is(err, context.DeadlineExceeded) || (typed && executionErr.Code == durableenv.ExecutionErrorTimeout) {
		slog.InfoContext(ctx, "session execution", "phase", "shell_timeout", "agent", e.botID,
			"native_namespace", "private", "native_conversation_id", e.conversation, "elapsed_ms", time.Since(started).Milliseconds())
	}
	return result, err
}
