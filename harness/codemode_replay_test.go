package harness

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	cm "github.com/vaayne/dex/harness/codemode"
	"github.com/vaayne/dex/harness/durable"
	dcm "github.com/vaayne/dex/harness/durable/codemode"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

func TestCodemodeReplayAcrossRestart(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"same", "old_version", "different_heap"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			path := filepath.Join(t.TempDir(), "state.sqlite")
			var writes atomic.Int32
			entered := make(chan struct{})
			result := make(chan ai.ToolResultMessage, 1)
			open := func(t *testing.T, restart bool) Harness {
				var opts cm.SandboxOptions
				if restart && scenario == "different_heap" {
					opts.MemoryLimitBytes = 48 << 20
				}
				sandbox, err := cm.NewSandbox(opts)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { sandbox.Close() })
				reg := CreateRegistry()
				if err := reg.Install(dcm.CreateExtension(dcm.ToolOptions{Sandbox: sandbox})); err != nil {
					t.Fatal(err)
				}
				if err := reg.Install(&durable.Extension{Name: "actions", Tools: []*durable.ToolRegistration{
					{Name: "charge", Parameters: ai.JSONObject{"type": "object"}, Replay: durable.ReplayUnsafe, Execute: func(context.Context, any, durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
						writes.Add(1)
						return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "receipt"}}}, nil
					}},
					{Name: "gate", Parameters: ai.JSONObject{"type": "object"}, Replay: durable.ReplaySafe, Execute: func(c context.Context, _ any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
						if !restart {
							close(entered)
							<-c.Done()
							return durable.ToolExecutionResult{}, c.Err()
						}
						return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "open"}}}, nil
					}},
				}}); err != nil {
					t.Fatal(err)
				}
				models := ai.CreateModels()
				t.Cleanup(models.Close)
				provider := aitest.NewProvider(aitest.Config{ProviderID: "faux", Models: []aitest.ModelDefinition{{ID: "m"}}, TokensPerSecond: 10000})
				if !restart {
					provider.SetResponses([]aitest.ResponseStep{aitest.AssistantMessage([]ai.AssistantContentBlock{aitest.ToolCall("codemode", ai.JSONObject{"code": "const receipt = await tools.charge({}); await tools.gate({}); return receipt;"}, &aitest.ToolCallOptions{ID: "script"})}, aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonToolUse)})})
				} else {
					provider.SetResponses([]aitest.ResponseStep{aitest.ResponseFactory(func(_ context.Context, tc ai.TranscriptContext, _ ai.StreamOptions, _ *ai.Model) (ai.AssistantMessage, error) {
						for _, msg := range tc.Messages() {
							if tr, ok := msg.(ai.ToolResultMessage); ok && tr.ToolCallID == "script" {
								result <- tr
								break
							}
						}
						return aitest.AssistantMessage("done", aitest.AssistantMessageOptions{}), nil
					})})
				}
				models.SetProvider(provider.Provider())
				store, err := sqlite.Open(ctx, path, sqlite.Options{})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { store.Close(context.WithoutCancel(ctx)) })
				h, err := OpenHarness(ctx, store, Options{Registry: reg, Models: models})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { h.Close(context.WithoutCancel(ctx)) })
				return h
			}
			var id durable.SubmissionID
			t.Run("before", func(t *testing.T) {
				h := open(t, false)
				conv, err := h.CreateConversation(ctx, ConversationCreateOptions{Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless}, Agent: &AgentChange{Model: SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}})
				if err != nil {
					t.Fatal(err)
				}
				sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("charge")})
				if err != nil {
					t.Fatal(err)
				}
				id = sub.ID()
				select {
				case <-entered:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				if err := h.Close(ctx); err != nil {
					t.Fatal(err)
				}
			})
			if t.Failed() {
				return
			}
			if scenario == "old_version" {
				db, err := sql.Open("sqlite", path)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				// Change only the module version in the in-flight start record.
				res, err := db.ExecContext(ctx, `UPDATE document_revisions SET content=replace(content,?,?) WHERE document_id IN (SELECT id FROM documents WHERE kind='pi.codemode.run') AND instr(content,'"fingerprint"')>0`, fmt.Sprintf(`"version":%d`, dcm.ModuleVersion), fmt.Sprintf(`"version":%d`, dcm.ModuleVersion-1))
				if err != nil {
					t.Fatal(err)
				}
				if n, err := res.RowsAffected(); err != nil || n != 1 {
					t.Fatalf("start records %d: %v", n, err)
				}
			}
			h := open(t, true)
			sub, err := h.Submission(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := sub.Wait(ctx)
			if err != nil || receipt.Status != durable.SubmissionDone || writes.Load() != 1 {
				t.Fatalf("receipt %+v, writes %d, err %v", receipt, writes.Load(), err)
			}
			select {
			case tr := <-result:
				want := "receipt"
				if scenario != "same" {
					want = "code mode sandbox changed since the script began"
				}
				if tr.IsError != (scenario != "same") || !strings.Contains(ai.ContentText(tr.Content), want) {
					t.Fatalf("result %+v, want %q", tr, want)
				}
			default:
				t.Fatal("missing tool result")
			}
		})
	}
}
