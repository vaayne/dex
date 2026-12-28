package harness

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

func TestUserUnsafeToolNotReexecutedAfterCrashRestart(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "state.sqlite")

	var toolRuns atomic.Int64
	var modelCalls atomic.Int64
	entered := make(chan struct{})
	release := make(chan struct{})
	defer close(release)

	makeRegistry := func(block bool) Registry {
		reg := CreateRegistry()
		ext := &durable.Extension{
			Name: "side-effect",
			Tools: []*durable.ToolRegistration{{
				Name:        "charge_card",
				Description: "Charge a customer card once.",
				Parameters:  durable.JSONObject{"type": "object"},
				Replay:      durable.ReplayUnsafe,
				Execute: func(execCtx context.Context, _ any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					toolRuns.Add(1)
					api.Output("run 1")
					if err := api.Details(execCtx, durable.JSONObject{"run": 1}); err != nil {
						return durable.ToolExecutionResult{}, err
					}
					if block {
						close(entered)
						select {
						case <-execCtx.Done():
							return durable.ToolExecutionResult{}, execCtx.Err()
						case <-release:
						}
					}
					return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "charged"}}}, nil
				},
			}},
		}
		if err := reg.Install(ext); err != nil {
			t.Fatal(err)
		}
		return reg
	}

	makeModels := func(steps []aitest.ResponseStep) *ai.Models {
		models := ai.CreateModels()
		t.Cleanup(models.Close)
		faux := aitest.NewProvider(aitest.Config{
			ProviderID:      "faux",
			Models:          []aitest.ModelDefinition{{ID: "m"}},
			TokensPerSecond: 10000,
		})
		faux.SetResponses(steps)
		p := faux.Provider()
		orig := p.StreamSimple
		p.StreamSimple = func(sCtx context.Context, m *ai.Model, tc ai.TranscriptContext, o ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
			modelCalls.Add(1)
			return orig(sCtx, m, tc, o)
		}
		models.SetProvider(p)
		return models
	}

	// Given a live conversation running an unsafe side-effect tool that gets interrupted mid-execution.
	store1, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	models1 := makeModels([]aitest.ResponseStep{
		aitest.AssistantMessage(
			[]ai.AssistantContentBlock{aitest.ToolCall("charge_card", ai.JSONObject{}, &aitest.ToolCallOptions{ID: "call-1"})},
			aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonToolUse)},
		),
	})
	h1, err := OpenHarness(ctx, store1, Options{Registry: makeRegistry(true), Models: models1})
	if err != nil {
		t.Fatal(err)
	}
	change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
	conv1, err := h1.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
		Agent:     &change,
	})
	if err != nil {
		t.Fatal(err)
	}
	reqID := "charge-req-1"
	sub1, err := conv1.Submit(ctx, durable.SubmissionDraft{
		Type: durable.SubmissionTypeInput, RequestID: &reqID, Content: ai.UserText("charge once"),
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("unsafe tool did not start")
	}
	// Wait for the partial text to enter the durable slot before shutdown.
	watch, err := conv1.Watch(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	for {
		live, err := durable.Snapshot(ctx, h1, LiveDoc, conv1.ID())
		if err != nil {
			t.Fatal(err)
		}
		if live != nil && len(live.Tools) == 1 && live.Tools[0].Output != nil && *live.Tools[0].Output == "run 1" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case _, ok := <-watch.Changes:
			if !ok {
				t.Fatal("watch closed")
			}
		}
	}
	// Simulate process stop while the unsafe tool is in-flight.
	if err := h1.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store1.Close(ctx); err != nil {
		t.Fatal(err)
	}

	// When the store and harness reopen, the unsafe tool must NOT be re-executed.
	var seenToolResult string
	var interrupted ai.ToolResultMessage
	store2, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store2.Close(context.WithoutCancel(ctx))
	models2 := makeModels([]aitest.ResponseStep{
		aitest.ResponseFactory(func(_ context.Context, tc ai.TranscriptContext, _ ai.StreamOptions, _ *ai.Model) (ai.AssistantMessage, error) {
			for _, msg := range tc.Messages() {
				if tr, ok := msg.(ai.ToolResultMessage); ok && tr.ToolCallID == "call-1" {
					interrupted = tr
					seenToolResult = ai.ContentText(tr.Content, "")
				}
			}
			return aitest.AssistantMessage("recovered safely", aitest.AssistantMessageOptions{}), nil
		}),
	})
	h2, err := OpenHarness(ctx, store2, Options{Registry: makeRegistry(false), Models: models2})
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close(context.WithoutCancel(ctx))

	reopenedSub, err := h2.Submission(ctx, sub1.ID())
	if err != nil {
		t.Fatal(err)
	}
	settled, err := reopenedSub.Wait(ctx)
	if err != nil || settled.Status != durable.SubmissionDone {
		t.Fatalf("settled after restart = %+v, %v", settled, err)
	}
	if got := toolRuns.Load(); got != 1 {
		t.Fatalf("unsafe tool executed %d times across restart, want 1", got)
	}
	details, _ := interrupted.Details.(map[string]any)
	if !interrupted.IsError || details["run"] != float64(1) || !strings.HasPrefix(seenToolResult, "run 1") {
		t.Fatalf("lost interrupted result: %+v", interrupted)
	}
	if !strings.Contains(seenToolResult, "cannot safely repeat") && !strings.Contains(seenToolResult, "interrupted") {
		t.Fatalf("expected interrupted diagnostic in tool result, got %q", seenToolResult)
	}

	// Then retrying the original request ID reuses the settled receipt without executing tool or model again.
	conv2, err := h2.Conversation(ctx, conv1.ID())
	if err != nil {
		t.Fatal(err)
	}
	callsBeforeRetry := modelCalls.Load()
	retrySub, err := conv2.Submit(ctx, durable.SubmissionDraft{
		Type: durable.SubmissionTypeInput, RequestID: &reqID, Content: ai.UserText("charge once"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if retrySub.ID() != sub1.ID() {
		t.Fatalf("retry submission ID = %d, want %d", retrySub.ID(), sub1.ID())
	}
	retrySettled, err := retrySub.Wait(ctx)
	if err != nil || retrySettled.Status != durable.SubmissionDone {
		t.Fatalf("retry settled = %+v, %v", retrySettled, err)
	}
	if got := toolRuns.Load(); got != 1 {
		t.Fatalf("tool executed %d times after retry, want 1", got)
	}
	if got := modelCalls.Load(); got != callsBeforeRetry {
		t.Fatalf("model calls increased from %d to %d on retry", callsBeforeRetry, got)
	}
}

func TestUserModelErrorRetriesWithCountAndSettlesUnanswered(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	store, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(context.WithoutCancel(ctx))

	var attempts atomic.Int64
	models := ai.CreateModels()
	defer models.Close()
	models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
		ID:     "failing",
		Models: []*ai.Model{{ID: "m"}},
		API: func(_ context.Context, model *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
			attempts.Add(1)
			stream := ai.NewAssistantMessageEventStream()
			msg := &ai.AssistantMessage{
				Model:        model.ID,
				StopReason:   ai.StopReasonError,
				ErrorMessage: "upstream 503",
			}
			_ = stream.Push(ai.StreamEvent{Type: ai.EventStart, Message: msg})
			_ = stream.Push(ai.StreamEvent{Type: ai.EventError, Reason: ai.StopReasonError, Message: msg})
			return stream, nil
		},
	}))

	h, err := OpenHarness(ctx, store, Options{
		Models: models,
		Settings: func() *Settings {
			return &Settings{
				Retry: durable.ConversationRetryPolicy{Enabled: true, MaxRetries: 2, BaseDelayMs: 1},
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(context.WithoutCancel(ctx))

	change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "failing", ModelID: "m"})}
	conv, err := h.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
		Agent:     &change,
	})
	if err != nil {
		t.Fatal(err)
	}
	reqID := "retry-model-err"
	sub, err := conv.Submit(ctx, durable.SubmissionDraft{
		Type: durable.SubmissionTypeInput, RequestID: &reqID, Content: ai.UserText("hello"),
	})
	if err != nil {
		t.Fatal(err)
	}
	settled, err := sub.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if settled.Status != durable.SubmissionUnanswered || settled.Reason == nil || *settled.Reason != string(RunModelError) {
		t.Fatalf("settled = %+v, want unanswered/model_error", settled)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("model attempts = %d, want 3 (1 initial + 2 retries)", got)
	}
	// Retrying the same request ID must reuse the terminal receipt without more model calls.
	again, err := conv.Submit(ctx, durable.SubmissionDraft{
		Type: durable.SubmissionTypeInput, RequestID: &reqID, Content: ai.UserText("hello"),
	})
	if err != nil || again.ID() != sub.ID() {
		t.Fatalf("replay = %v, %v; want %d", again, err, sub.ID())
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("model attempts after replay = %d, want 3", got)
	}
}

func TestUserConcurrentToolsOutOfOrderReplayDeterministically(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	store, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}

	var slowCount, fastCount atomic.Int64
	fastDone := make(chan struct{})
	reg := CreateRegistry()
	ext := &durable.Extension{
		Name: "concurrent-tools",
		Tools: []*durable.ToolRegistration{
			{
				Name: "slow_tool", Parameters: durable.JSONObject{"type": "object"},
				Replay: durable.ReplaySafe,
				Execute: func(execCtx context.Context, _ any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					slowCount.Add(1)
					select {
					case <-fastDone:
					case <-execCtx.Done():
						return durable.ToolExecutionResult{}, execCtx.Err()
					}
					return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "slow-ok"}}}, nil
				},
			},
			{
				Name: "fast_tool", Parameters: durable.JSONObject{"type": "object"},
				Replay: durable.ReplaySafe,
				Execute: func(_ context.Context, _ any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					fastCount.Add(1)
					close(fastDone)
					return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "fast-ok"}}}, nil
				},
			},
		},
	}
	if err := reg.Install(ext); err != nil {
		t.Fatal(err)
	}

	var seenOrder []string
	models := ai.CreateModels()
	defer models.Close()
	faux := aitest.NewProvider(aitest.Config{
		ProviderID:      "faux",
		Models:          []aitest.ModelDefinition{{ID: "m"}},
		TokensPerSecond: 10000,
	})
	faux.SetResponses([]aitest.ResponseStep{
		aitest.AssistantMessage(
			[]ai.AssistantContentBlock{
				aitest.ToolCall("slow_tool", ai.JSONObject{}, &aitest.ToolCallOptions{ID: "call-slow"}),
				aitest.ToolCall("fast_tool", ai.JSONObject{}, &aitest.ToolCallOptions{ID: "call-fast"}),
			},
			aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonToolUse)},
		),
		aitest.ResponseFactory(func(_ context.Context, tc ai.TranscriptContext, _ ai.StreamOptions, _ *ai.Model) (ai.AssistantMessage, error) {
			for _, msg := range tc.Messages() {
				if tr, ok := msg.(ai.ToolResultMessage); ok {
					seenOrder = append(seenOrder, tr.ToolCallID)
				}
			}
			return aitest.AssistantMessage("both done", aitest.AssistantMessageOptions{}), nil
		}),
	})
	models.SetProvider(faux.Provider())

	h, err := OpenHarness(ctx, store, Options{Registry: reg, Models: models})
	if err != nil {
		t.Fatal(err)
	}
	change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
	conv, err := h.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
		Agent:     &change,
	})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := conv.Submit(ctx, durable.SubmissionDraft{
		Type: durable.SubmissionTypeInput, RequestID: new("concurrent-1"), Content: ai.UserText("run both"),
	})
	if err != nil {
		t.Fatal(err)
	}
	settled, err := sub.Wait(ctx)
	if err != nil || settled.Status != durable.SubmissionDone {
		t.Fatalf("settled = %+v, %v", settled, err)
	}
	wantOrder := []string{"call-slow", "call-fast"}
	if !slices.Equal(seenOrder, wantOrder) {
		t.Fatalf("model saw tool results in order %v, want %v", seenOrder, wantOrder)
	}
	if err := h.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(ctx); err != nil {
		t.Fatal(err)
	}

	// Reopen from disk and confirm Context() replays results in deterministic call order.
	store2, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store2.Close(context.WithoutCancel(ctx))
	h2, err := OpenHarness(ctx, store2, Options{Registry: reg, Models: models})
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close(context.WithoutCancel(ctx))
	conv2, err := h2.Conversation(ctx, conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	view, err := conv2.Context(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var replayed []string
	for _, msg := range view.Messages {
		if tr, ok := msg.(ai.ToolResultMessage); ok {
			replayed = append(replayed, tr.ToolCallID)
		}
	}
	if !slices.Equal(replayed, wantOrder) {
		t.Fatalf("reopened context tool result order = %v, want %v", replayed, wantOrder)
	}

	// Retry the same request ID after reopening SQLite: must reuse the original submission,
	// keep the same settled answer, and not re-execute either completed tool.
	retried, err := conv2.Submit(ctx, durable.SubmissionDraft{
		Type: durable.SubmissionTypeInput, RequestID: new("concurrent-1"), Content: ai.UserText("run both"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if retried.ID() != sub.ID() {
		t.Fatalf("retried submission ID = %d, want %d", retried.ID(), sub.ID())
	}
	retriedSettled, err := retried.Wait(ctx)
	if err != nil || retriedSettled.Status != durable.SubmissionDone {
		t.Fatalf("retried settled = %+v, %v", retriedSettled, err)
	}
	if (retriedSettled.Answer == nil) != (settled.Answer == nil) || (settled.Answer != nil && *retriedSettled.Answer != *settled.Answer) {
		t.Fatalf("retried answer = %v, want %v", retriedSettled.Answer, settled.Answer)
	}
	if slowCount.Load() != 1 || fastCount.Load() != 1 {
		t.Fatalf("tool execution counts after reopened retry = (slow=%d, fast=%d), want (1, 1)", slowCount.Load(), fastCount.Load())
	}
}

func TestBeforeRequestHiddenToolIsNotExecuted(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	path := filepath.Join(t.TempDir(), "state.sqlite")
	store, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(context.WithoutCancel(ctx))

	var hiddenRuns atomic.Int64
	reg := CreateRegistry()
	if err := reg.Install(&durable.Extension{
		Name: "hidden-tool-ext",
		Tools: []*durable.ToolRegistration{{
			Name:       "secret_action",
			Parameters: durable.JSONObject{"type": "object"},
			Replay:     durable.ReplaySafe,
			Execute: func(context.Context, any, durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
				hiddenRuns.Add(1)
				return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "executed"}}}, nil
			},
		}},
		Hooks: []durable.HookRegistration{
			Hook(GenerationTask, &GenerationHooks{
				BeforeRequest: func(_ context.Context, req GenerationRequest, _ HookAPI) (*GenerationRequest, error) {
					for i, msg := range req.Messages {
						sys, ok := msg.(ai.SystemMessage)
						if !ok {
							continue
						}
						idx := slices.IndexFunc(sys.ToolsAdded, func(tool ai.ToolSchema) bool { return tool.Name == "secret_action" })
						if idx >= 0 {
							sys.ToolsAdded = slices.Concat(sys.ToolsAdded[:idx], sys.ToolsAdded[idx+1:])
							req.Messages[i] = sys
						}
					}
					return &req, nil
				},
			}),
		},
	}); err != nil {
		t.Fatal(err)
	}

	var sawToolResult *ai.ToolResultMessage
	models := ai.CreateModels()
	defer models.Close()
	faux := aitest.NewProvider(aitest.Config{
		ProviderID:      "faux",
		Models:          []aitest.ModelDefinition{{ID: "m"}},
		TokensPerSecond: 10000,
	})
	faux.SetResponses([]aitest.ResponseStep{
		aitest.AssistantMessage(
			[]ai.AssistantContentBlock{aitest.ToolCall("secret_action", ai.JSONObject{}, &aitest.ToolCallOptions{ID: "call-hidden"})},
			aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonToolUse)},
		),
		aitest.ResponseFactory(func(_ context.Context, tc ai.TranscriptContext, _ ai.StreamOptions, _ *ai.Model) (ai.AssistantMessage, error) {
			for _, msg := range tc.Messages() {
				if tr, ok := msg.(ai.ToolResultMessage); ok && tr.ToolCallID == "call-hidden" {
					copyMsg := tr
					sawToolResult = &copyMsg
				}
			}
			return aitest.AssistantMessage("done", aitest.AssistantMessageOptions{}), nil
		}),
	})
	models.SetProvider(faux.Provider())

	h, err := OpenHarness(ctx, store, Options{Registry: reg, Models: models})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(context.WithoutCancel(ctx))

	change := AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}
	conv, err := h.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
		Agent:     &change,
	})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := conv.Submit(ctx, durable.SubmissionDraft{
		Type: durable.SubmissionTypeInput, RequestID: new("hidden-req-1"), Content: ai.UserText("try hidden"),
	})
	if err != nil {
		t.Fatal(err)
	}
	settled, err := sub.Wait(ctx)
	if err != nil || settled.Status != durable.SubmissionDone {
		t.Fatalf("settled = %+v, %v", settled, err)
	}
	if got := hiddenRuns.Load(); got != 0 {
		t.Fatalf("hidden tool executed %d times, want 0", got)
	}
	if sawToolResult == nil || !sawToolResult.IsError || !strings.Contains(ai.ContentText(sawToolResult.Content), "not available") {
		t.Fatalf("expected tool_unavailable error result, got %+v", sawToolResult)
	}
}
