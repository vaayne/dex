package harness

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	cm "github.com/vaayne/dex/harness/codemode"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
	"github.com/vaayne/dex/harness/env"
	nodeenv "github.com/vaayne/dex/harness/env/node"
	dtools "github.com/vaayne/dex/harness/tools"
)

func TestOpenHarnessIsolateBeforeSchedule(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "state.sqlite")

	var isolatedRuns, activeRuns atomic.Int64

	makeRegistry := func() Registry {
		reg := CreateRegistry()
		ext := &durable.Extension{
			Name: "side-effect",
			Tools: []*durable.ToolRegistration{{
				Name:        "run_cmd",
				Description: "Run a side-effect command.",
				Parameters:  durable.JSONObject{"type": "object", "properties": durable.JSONObject{"tag": durable.JSONObject{"type": "string"}}},
				Execute: func(_ context.Context, args any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					m, _ := args.(map[string]any)
					switch m["tag"] {
					case "isolated":
						isolatedRuns.Add(1)
					case "active":
						activeRuns.Add(1)
					}
					return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
				},
			}},
		}
		if err := reg.Install(ext); err != nil {
			t.Fatal(err)
		}
		return reg
	}

	makeModels := func() *ai.Models {
		models := ai.CreateModels()
		t.Cleanup(models.Close)
		faux := aitest.NewProvider(aitest.Config{
			ProviderID:      "faux",
			Models:          []aitest.ModelDefinition{{ID: "m"}},
			TokensPerSecond: 10000,
		})
		faux.SetResponses([]aitest.ResponseStep{
			aitest.AssistantMessage("done", aitest.AssistantMessageOptions{}),
			aitest.AssistantMessage("done", aitest.AssistantMessageOptions{}),
		})
		models.SetProvider(faux.Provider())
		return models
	}

	// Persist two conversations with pending (unstarted) tool tasks while harness is paused.
	store1, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	h1, err := OpenHarness(ctx, store1, Options{Registry: makeRegistry(), Models: makeModels()})
	if err != nil {
		t.Fatal(err)
	}
	createPendingToolConv := func(tag string) durable.ConversationID {
		conv, err := h1.CreateConversation(ctx, ConversationCreateOptions{
			Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
			Agent:     &AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})},
		})
		if err != nil {
			t.Fatal(err)
		}
		var entryID durable.EntryID
		var genID durable.TaskID
		if _, err := conv.Commit(ctx, func(tx durable.Tx) (any, error) {
			entry, err := tx.AppendEntry(conv.ID(), durable.EntryDraft{
				Kind: durable.AssistantEntry.Kind,
				Model: []ai.Message{ai.AssistantMessage{
					Content:    []ai.AssistantContentBlock{ai.ToolCall{ID: "call_" + tag, Name: "run_cmd", Arguments: map[string]any{"tag": tag}}},
					StopReason: ai.StopReasonToolUse,
				}},
			})
			if err != nil {
				return nil, err
			}
			entryID = entry.ID
			genID, err = tx.CreateTask(GenerationTask, durable.JSONObject{}, durable.TaskOptions{
				Ownership:      durable.TaskOwnership{Kind: durable.TaskOwnedByConversation},
				ConversationID: new(conv.ID()),
			})
			return nil, err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := conv.Commit(ctx, func(tx durable.Tx) (any, error) {
			genTask, err := tx.Task(genID)
			if err != nil {
				return nil, err
			}
			live, err := durable.TxDoc(tx, LiveDoc, conv.ID())
			if err != nil {
				return nil, err
			}
			toolID, err := createToolTask(tx, conv.ID(), genID, toolInput{
				Kind: "model", Assistant: entryID, CallID: "call_" + tag,
			})
			if err != nil {
				return nil, err
			}
			if err := saveCheckpoint(tx, genTask, generationCheckpoint{Phase: "tools", Round: []durable.TaskID{toolID}, Attempt: 1}); err != nil {
				return nil, err
			}
			if err := setObject(live, "run", LiveRun{TaskID: genID, Turns: 1}); err != nil {
				return nil, err
			}
			return nil, setObject(live, "tools", []ToolSlot{{CallID: "call_" + tag, Name: "run_cmd", Status: ToolSlotPending, TaskID: new(toolID)}})
		}); err != nil {
			t.Fatal(err)
		}
		return conv.ID()
	}

	isolatedID := createPendingToolConv("isolated")
	activeID := createPendingToolConv("active")
	if err := h1.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store1.Close(ctx); err != nil {
		t.Fatal(err)
	}

	// Reopen SQLite without calling Resume().
	store2, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store2.Close(context.WithoutCancel(ctx))
	h2, err := OpenHarness(ctx, store2, Options{Registry: makeRegistry(), Models: makeModels()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h2.Close(ctx) }()

	// Pause before isolation and assert zero executions.
	time.Sleep(80 * time.Millisecond)
	if isolatedRuns.Load() != 0 || activeRuns.Load() != 0 {
		t.Fatalf("tasks ran before Resume: isolated=%d active=%d", isolatedRuns.Load(), activeRuns.Load())
	}

	// Isolate only isolatedID via Inspect + AbortTask, then Resume.
	state, err := h2.Inspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range state.Tasks {
		if item.Record.ConversationID == isolatedID {
			if _, err := h2.AbortTask(ctx, item.Record.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	h2.Resume()

	isoConv, _ := h2.Conversation(ctx, isolatedID)
	actConv, _ := h2.Conversation(ctx, activeID)
	if err := isoConv.WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if err := actConv.WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if isolatedRuns.Load() != 0 {
		t.Fatalf("isolated pending tool executed %d times, want 0", isolatedRuns.Load())
	}
	if activeRuns.Load() != 1 {
		t.Fatalf("active pending tool executed %d times, want 1", activeRuns.Load())
	}
}

func TestSequentialToolsAcrossRestart(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	targetFile := filepath.Join(t.TempDir(), "doc.txt")
	if err := os.WriteFile(targetFile, []byte("A"), 0o600); err != nil {
		t.Fatal(err)
	}

	var inFlight, maxConcurrent, totalCalls atomic.Int64
	firstDone := make(chan struct{})
	var closeOnce sync.Once

	makeRegistry := func(stopAfterFirst bool) Registry {
		reg := CreateRegistry()
		ext := &durable.Extension{
			Name: "seq",
			Tools: []*durable.ToolRegistration{{
				Name:          "seq_edit",
				Description:   "Sequential file edit.",
				ExecutionMode: durable.ToolSequential,
				Parameters: durable.JSONObject{
					"type": "object",
					"properties": durable.JSONObject{
						"old": durable.JSONObject{"type": "string"},
						"new": durable.JSONObject{"type": "string"},
					},
				},
				Execute: func(_ context.Context, args any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					cur := inFlight.Add(1)
					defer inFlight.Add(-1)
					for {
						prev := maxConcurrent.Load()
						if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
							break
						}
					}
					time.Sleep(25 * time.Millisecond)
					m := args.(map[string]any)
					oldText, newText := m["old"].(string), m["new"].(string)
					raw, err := os.ReadFile(targetFile)
					if err != nil {
						return durable.ToolExecutionResult{}, err
					}
					if string(raw) != oldText {
						return Error("mismatch", fmt.Sprintf("got %q want %q", string(raw), oldText)), nil
					}
					if err := os.WriteFile(targetFile, []byte(newText), 0o600); err != nil {
						return durable.ToolExecutionResult{}, err
					}
					totalCalls.Add(1)
					if stopAfterFirst && newText == "B" {
						closeOnce.Do(func() { close(firstDone) })
					}
					return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: newText}}}, nil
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
		models.SetProvider(faux.Provider())
		return models
	}

	store1, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	h1, err := OpenHarness(ctx, store1, Options{
		Registry: makeRegistry(true),
		Models: makeModels([]aitest.ResponseStep{
			aitest.AssistantMessage(
				[]ai.AssistantContentBlock{
					aitest.ToolCall("seq_edit", ai.JSONObject{"old": "A", "new": "B"}, &aitest.ToolCallOptions{ID: "c1"}),
					aitest.ToolCall("seq_edit", ai.JSONObject{"old": "B", "new": "C"}, &aitest.ToolCallOptions{ID: "c2"}),
				},
				aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonToolUse)},
			),
			aitest.AssistantMessage("updated", aitest.AssistantMessageOptions{}),
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	conv1, err := h1.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
		Agent:     &AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conv1.Submit(ctx, durable.SubmissionDraft{
		Type: durable.SubmissionTypeInput, Content: ai.UserText("edit twice"),
	}); err != nil {
		t.Fatal(err)
	}
	<-firstDone
	// Close mid-round after first sequential edit completes.
	if err := h1.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store1.Close(ctx); err != nil {
		t.Fatal(err)
	}

	// Reopen and finish remaining sequential tool + final assistant message.
	store2, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store2.Close(context.WithoutCancel(ctx))
	h2, err := OpenHarness(ctx, store2, Options{
		Registry: makeRegistry(false),
		Models:   makeModels([]aitest.ResponseStep{aitest.AssistantMessage("updated", aitest.AssistantMessageOptions{})}),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h2.Close(ctx) }()
	h2.Resume()
	conv2, err := h2.Conversation(ctx, conv1.ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := conv2.WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	finalContent, err := os.ReadFile(targetFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(finalContent) != "C" {
		t.Fatalf("file content = %q, want %q", string(finalContent), "C")
	}
	if maxConcurrent.Load() != 1 {
		t.Fatalf("max concurrent sequential tool executions = %d, want 1", maxConcurrent.Load())
	}
	if totalCalls.Load() != 2 {
		t.Fatalf("total calls = %d, want 2", totalCalls.Load())
	}
}

func TestDuplicateAndEmptyToolCallIDsRejectedZeroExecution(t *testing.T) {
	t.Parallel()

	runCase := func(t *testing.T, sse string, abort bool) (int64, []string) {
		t.Helper()
		// Each independent case opens a fresh SQLite store and runs its own turn.
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		var runs atomic.Int64
		var mu sync.Mutex
		var seenVals []string
		var turn atomic.Int32
		var paired atomic.Bool
		flushed := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			if turn.Add(1) == 1 {
				_, _ = fmt.Fprint(w, sse)
				if abort {
					_ = http.NewResponseController(w).Flush()
					close(flushed)
					select {
					case <-req.Context().Done():
					case <-ctx.Done():
					}
				}
				return
			}
			var body struct {
				Messages []struct {
					Role    string `json:"role"`
					ID      string `json:"tool_call_id"`
					Content any    `json:"content"`
				} `json:"messages"`
			}
			if err := json.UnmarshalRead(req.Body, &body); err != nil {
				t.Error(err)
			}
			for _, msg := range body.Messages {
				if msg.Role == "tool" && msg.ID == "ok_1" && msg.Content == "ok" {
					paired.Store(true)
				}
			}
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}))
		defer srv.Close()

		reg := CreateRegistry()
		if err := reg.Install(&durable.Extension{
			Name: "counter",
			Tools: []*durable.ToolRegistration{{
				Name:        "record",
				Description: "Record value",
				Parameters:  durable.JSONObject{"type": "object", "properties": durable.JSONObject{"val": durable.JSONObject{"type": "string"}}},
				Execute: func(_ context.Context, args any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					runs.Add(1)
					m, _ := args.(map[string]any)
					mu.Lock()
					seenVals = append(seenVals, fmt.Sprint(m["val"]))
					mu.Unlock()
					return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
				},
			}},
		}); err != nil {
			t.Fatal(err)
		}
		models := ai.CreateModels()
		defer models.Close()
		models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
			ID: "local", BaseURL: srv.URL, API: ai.OpenAICompletionsAPI(),
			Models: []*ai.Model{{ID: "m", ProviderMeta: ai.ProviderMetadata{API: ai.APIOpenAICompletions, DirectoryID: "openrouter"}}},
		}))
		store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"), sqlite.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close(context.WithoutCancel(ctx))
		h, err := OpenHarness(ctx, store, Options{
			Registry: reg, Models: models,
			Settings: func() *Settings {
				return &Settings{Retry: durable.ConversationRetryPolicy{Enabled: false, MaxRetries: -1}}
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = h.Close(ctx) }()
		conv, err := h.CreateConversation(ctx, ConversationCreateOptions{
			Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
			Agent:     &AgentChange{Model: SetTo(durable.ModelRef{Provider: "local", ModelID: "m"})},
		})
		if err != nil {
			t.Fatal(err)
		}
		sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("go")})
		if err != nil {
			t.Fatal(err)
		}
		if abort {
			select {
			case <-flushed:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if _, err := conv.Abort(ctx, nil); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := sub.Wait(ctx); err != nil {
			t.Fatal(err)
		}
		if err := conv.WaitForIdle(ctx); err != nil {
			t.Fatal(err)
		}
		t.Logf("runs=%d requests=%d paired=%v", runs.Load(), turn.Load(), paired.Load())
		if runs.Load() == 1 && (turn.Load() != 2 || !paired.Load()) {
			t.Error("missing tool continuation")
		}
		return runs.Load(), seenVals
	}

	dupSSE := strings.Join([]string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"dup_1","type":"function","function":{"name":"record","arguments":"{\"val\":\"X\"}"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"dup_1","type":"function","function":{"name":"record","arguments":"{\"val\":\"Y\"}"}}]}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
	}, "\n\n") + "\n\n"
	if runs, _ := runCase(t, dupSSE, false); runs != 0 {
		t.Fatalf("duplicate call IDs executed %d times, want 0", runs)
	}

	emptySSE := strings.Join([]string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"","type":"function","function":{"name":"record","arguments":"{\"val\":\"X\"}"}}]}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
	}, "\n\n") + "\n\n"
	if runs, _ := runCase(t, emptySSE, false); runs != 0 {
		t.Fatalf("empty call ID executed %d times, want 0", runs)
	}

	validSSE := strings.Join([]string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"ok_1","type":"function","function":{"name":"record","arguments":"{\"val\":\"X\"}"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"ok_2","type":"function","function":{"name":"record","arguments":"{\"val\":\"Y\"}"}}]}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
	}, "\n\n") + "\n\n"
	runs, vals := runCase(t, validSSE, false)
	if runs != 2 || len(vals) != 2 {
		t.Fatalf("valid calls runs=%d vals=%v, want 2", runs, vals)
	}
	// A successful Completions stop may still carry an actionable call.
	one := strings.Split(validSSE, "\n\n")[0] + "\n\n"
	finish := func(reason string) string {
		return fmt.Sprintf(`data: {"choices":[{"delta":{},"finish_reason":%q,"native_finish_reason":"STOP"}]}`+"\n\n", reason)
	}
	for _, tc := range []struct {
		name, wire string
		want       int64
	}{
		{"stop", one + finish("stop"), 1},
		{"end", one + finish("end"), 1},
		{"duplicate", strings.Replace(dupSSE, `"finish_reason":"tool_calls"`, `"finish_reason":"stop"`, 1), 0},
		{"empty", strings.Replace(emptySSE, `"finish_reason":"tool_calls"`, `"finish_reason":"stop"`, 1), 0},
		{"length", one + finish("length"), 0},
		{"error", one + finish("content_filter"), 0},
		{"aborted", one + finish("stop"), 0},
		{"interrupted", one + finish("stop") + "data: {\"error\":{\"message\":\"broken\"}}\n\n", 0},
		{"missing finish", one, 0},
		{"invalid", strings.Replace(one, `{\"val\":\"X\"}`, `{`, 1) + finish("stop"), 0},
		{"unoffered", strings.Replace(one, "record", "unavailable", 1) + finish("stop"), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runs, values := runCase(t, tc.wire, tc.name == "aborted")
			if runs != tc.want || tc.want == 1 && (len(values) != 1 || values[0] != "X") {
				t.Errorf("runs=%d values=%v want %d", runs, values, tc.want)
			}
		})
	}
}

func TestCodemodeTimeoutAndRaceAbortNestedTools(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	t.Run("timeout_aborts_bash_and_no_resume_on_restart", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "state.sqlite")
		leaked := filepath.Join(dir, "leaked.txt")

		makeHarness := func(steps []aitest.ResponseStep) (Harness, *cm.Sandbox, durable.Storage) {
			sb, err := cm.NewSandbox(cm.SandboxOptions{})
			if err != nil {
				t.Fatal(err)
			}
			reg := CreateRegistry()
			bashTool := dtools.CreateBashTool(nil)
			if err := reg.Install(&durable.Extension{Name: "tools", Tools: []*durable.ToolRegistration{bashTool}}); err != nil {
				t.Fatal(err)
			}
			if err := reg.Install(cm.CreateExtension(cm.ToolOptions{Sandbox: sb})); err != nil {
				t.Fatal(err)
			}
			models := ai.CreateModels()
			t.Cleanup(models.Close)
			faux := aitest.NewProvider(aitest.Config{
				ProviderID: "faux", Models: []aitest.ModelDefinition{{ID: "m"}}, TokensPerSecond: 10000,
			})
			faux.SetResponses(steps)
			models.SetProvider(faux.Provider())
			store, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
			if err != nil {
				t.Fatal(err)
			}
			h, err := OpenHarness(ctx, store, Options{
				Registry: reg, Models: models,
				Env: func(context.Context, EnvTarget) (env.ExecutionEnv, error) {
					return nodeenv.NewNodeExecutionEnv(nodeenv.ExecutionEnvOptions{Cwd: dir}), nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			return h, sb, store
		}

		script := fmt.Sprintf("// @options: {\"timeout_ms\":200}\nawait tools.bash({command: \"sleep 30 && touch %s\"})", leaked)
		h1, sb1, store1 := makeHarness([]aitest.ResponseStep{
			aitest.AssistantMessage(
				[]ai.AssistantContentBlock{aitest.ToolCall("codemode", ai.JSONObject{"code": script}, &aitest.ToolCallOptions{ID: "cm1"})},
				aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonToolUse)},
			),
			aitest.AssistantMessage("timed out", aitest.AssistantMessageOptions{}),
		})
		conv1, err := h1.CreateConversation(ctx, ConversationCreateOptions{
			Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
			Agent:     &AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})},
		})
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		sub, err := conv1.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("run")})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sub.Wait(ctx); err != nil {
			t.Fatal(err)
		}
		if err := conv1.WaitForIdle(ctx); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("codemode timeout took %v, expected < 5s", elapsed)
		}
		insp, err := h1.Inspect(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(insp.Tasks) != 0 {
			t.Fatalf("expected 0 live tasks after timeout, got %d", len(insp.Tasks))
		}
		_ = h1.Close(ctx)
		_ = store1.Close(ctx)
		_ = sb1.Close()

		// Restart SQLite and verify no leaked task resumes.
		h2, sb2, store2 := makeHarness(nil)
		defer func() { _ = h2.Close(ctx); _ = store2.Close(context.WithoutCancel(ctx)); _ = sb2.Close() }()
		h2.Resume()
		time.Sleep(150 * time.Millisecond)
		if _, err := os.Stat(leaked); !os.IsNotExist(err) {
			t.Fatalf("leaked file exists after timeout/restart")
		}
	})

	t.Run("promise_race_aborts_slow_loser", func(t *testing.T) {
		dir := t.TempDir()
		sb, err := cm.NewSandbox(cm.SandboxOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer sb.Close()
		slowStarted := make(chan struct{})
		var slowFinished atomic.Bool
		var slowAborted atomic.Bool

		reg := CreateRegistry()
		if err := reg.Install(&durable.Extension{
			Name: "race",
			Tools: []*durable.ToolRegistration{
				{
					Name: "fast", Description: "fast", Parameters: durable.JSONObject{"type": "object"},
					Execute: func(ctx context.Context, _ any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
						// Cancellation before Execute cannot reach the slow tool's handler.
						select {
						case <-slowStarted:
						case <-ctx.Done():
							return durable.ToolExecutionResult{}, ctx.Err()
						}
						return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "fast_win"}}}, nil
					},
				},
				{
					Name: "slow", Description: "slow", Parameters: durable.JSONObject{"type": "object"},
					Execute: func(execCtx context.Context, _ any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
						close(slowStarted)
						select {
						case <-execCtx.Done():
							slowAborted.Store(true)
							return durable.ToolExecutionResult{}, execCtx.Err()
						case <-time.After(10 * time.Second):
							slowFinished.Store(true)
							return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "slow_done"}}}, nil
						}
					},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if err := reg.Install(cm.CreateExtension(cm.ToolOptions{Sandbox: sb})); err != nil {
			t.Fatal(err)
		}
		models := ai.CreateModels()
		defer models.Close()
		faux := aitest.NewProvider(aitest.Config{
			ProviderID: "faux", Models: []aitest.ModelDefinition{{ID: "m"}}, TokensPerSecond: 10000,
		})
		faux.SetResponses([]aitest.ResponseStep{
			aitest.AssistantMessage(
				[]ai.AssistantContentBlock{aitest.ToolCall("codemode", ai.JSONObject{"code": `return await Promise.race([tools.fast({}), tools.slow({})]);`}, &aitest.ToolCallOptions{ID: "cm_race"})},
				aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonToolUse)},
			),
			aitest.AssistantMessage("raced", aitest.AssistantMessageOptions{}),
		})
		models.SetProvider(faux.Provider())
		store, err := sqlite.Open(ctx, filepath.Join(dir, "state.sqlite"), sqlite.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close(context.WithoutCancel(ctx))
		h, err := OpenHarness(ctx, store, Options{Registry: reg, Models: models})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = h.Close(ctx) }()
		conv, err := h.CreateConversation(ctx, ConversationCreateOptions{
			Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
			Agent:     &AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})},
		})
		if err != nil {
			t.Fatal(err)
		}
		sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("race")})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sub.Wait(ctx); err != nil {
			t.Fatal(err)
		}
		if err := conv.WaitForIdle(ctx); err != nil {
			t.Fatal(err)
		}
		if slowFinished.Load() {
			t.Fatal("slow loser finished after Promise.race")
		}
		if !slowAborted.Load() {
			t.Fatal("slow loser was not aborted after Promise.race")
		}
		insp, err := h.Inspect(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(insp.Tasks) != 0 {
			t.Fatalf("live tasks remain after Promise.race: %d", len(insp.Tasks))
		}
	})
}

func TestToolStreamingOutputAndPreserveOnAbort(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	dir := t.TempDir()

	reg := CreateRegistry()
	if err := reg.Install(&durable.Extension{Name: "tools", Tools: []*durable.ToolRegistration{dtools.CreateBashTool(nil)}}); err != nil {
		t.Fatal(err)
	}
	models := ai.CreateModels()
	defer models.Close()
	faux := aitest.NewProvider(aitest.Config{
		ProviderID: "faux", Models: []aitest.ModelDefinition{{ID: "m"}}, TokensPerSecond: 10000,
	})
	faux.SetResponses([]aitest.ResponseStep{
		aitest.AssistantMessage(
			[]ai.AssistantContentBlock{aitest.ToolCall("bash", ai.JSONObject{"command": "printf 'marker\\n'; sleep 30"}, &aitest.ToolCallOptions{ID: "bash_1"})},
			aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonToolUse)},
		),
	})
	models.SetProvider(faux.Provider())

	store, err := sqlite.Open(ctx, filepath.Join(dir, "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(context.WithoutCancel(ctx))
	h, err := OpenHarness(ctx, store, Options{
		Registry: reg, Models: models,
		Env: func(context.Context, EnvTarget) (env.ExecutionEnv, error) {
			return nodeenv.NewNodeExecutionEnv(nodeenv.ExecutionEnvOptions{Cwd: dir}), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close(ctx) }()

	conv, err := h.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
		Agent:     &AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("run bash")}); err != nil {
		t.Fatal(err)
	}

	// Poll LiveDoc until streaming output contains "marker" before command exits.
	deadline := time.Now().Add(5 * time.Second)
	sawLive := false
	for time.Now().Before(deadline) {
		live, err := durable.Snapshot(ctx, h, LiveDoc, conv.ID())
		if err == nil && live != nil {
			for _, slot := range live.Tools {
				if slot.Output != nil && strings.Contains(*slot.Output, "marker") {
					sawLive = true
					break
				}
			}
		}
		if sawLive {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !sawLive {
		t.Fatal("did not observe streaming 'marker' in LiveDoc before abort")
	}

	// Abort the running command and verify "marker" is preserved in persisted history.
	if _, err := conv.Abort(ctx, nil); err != nil {
		t.Fatal(err)
	}
	view, err := conv.Context(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	sawHistory := false
	for _, msg := range view.Messages {
		tr, ok := msg.(ai.ToolResultMessage)
		if !ok || tr.ToolCallID != "bash_1" {
			continue
		}
		if strings.Contains(ai.ContentText(tr.Content), "marker") {
			sawHistory = true
		}
	}
	if !sawHistory {
		t.Fatalf("aborted tool result history lost buffered output 'marker': %#v", view.Messages)
	}
}

func TestSlowStreamPublishesPartialBeforeDone(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello \"}}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		<-release
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"world\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	models := ai.CreateModels()
	defer models.Close()
	models.SetProvider(ai.CreateProvider(ai.CreateProviderOptions{
		ID: "slow", BaseURL: srv.URL, API: ai.OpenAICompletionsAPI(),
		Models: []*ai.Model{{ID: "m", ProviderMeta: ai.ProviderMetadata{API: ai.APIOpenAICompletions}}},
	}))
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close(context.WithoutCancel(ctx))
	h, err := OpenHarness(ctx, store, Options{Registry: CreateRegistry(), Models: models})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close(ctx) }()

	conv, err := h.CreateConversation(ctx, ConversationCreateOptions{
		Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless},
		Agent:     &AgentChange{Model: SetTo(durable.ModelRef{Provider: "slow", ModelID: "m"})},
	})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("hi")})
	if err != nil {
		t.Fatal(err)
	}

	extractText := func(m ai.AssistantMessage) string {
		var sb strings.Builder
		for _, block := range m.Content {
			if tc, ok := block.(ai.TextContent); ok {
				sb.WriteString(tc.Text)
			}
		}
		return sb.String()
	}

	deadline := time.Now().Add(5 * time.Second)
	sawPartial := false
	for time.Now().Before(deadline) {
		live, err := durable.Snapshot(ctx, h, LiveDoc, conv.ID())
		if err == nil && live != nil && live.Generation != nil && live.Generation.Message != nil {
			if strings.Contains(extractText(*live.Generation.Message), "hello ") {
				sawPartial = true
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !sawPartial {
		t.Fatal("slow stream did not publish partial text to LiveDoc before Done")
	}

	releaseOnce.Do(func() { close(release) })
	if _, err := sub.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if err := conv.WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	view, err := conv.Context(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var finalText string
	for _, msg := range view.Messages {
		if am, ok := msg.(ai.AssistantMessage); ok {
			finalText = extractText(am)
		}
	}
	if finalText != "hello world" {
		t.Fatalf("final assistant text = %q, want %q", finalText, "hello world")
	}
}
