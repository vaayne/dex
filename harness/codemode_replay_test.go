package harness

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	cm "github.com/vaayne/dex/harness/codemode"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

func TestCodemodeReplayAcrossRestart(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"same", "old_version", "different_heap", "saved_same", "saved_old_version", "saved_different_heap", "legacy", "legacy_unverified", "changed_name", "changed_global", "changed_args", "changed_pending", "expired_explicit", "expired_host"} {
		scenario, saved := strings.CutPrefix(name, "saved_")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			path := filepath.Join(t.TempDir(), "state.sqlite")
			ledger := filepath.Join(filepath.Dir(path), "ledger")
			var scriptID durable.TaskID
			var fingerprint string
			var afterGate atomic.Int32
			checkLedger := func() {
				t.Helper()
				data, err := os.ReadFile(ledger)
				if err != nil || string(data) != "charge\n" {
					t.Fatalf("expected one charge, got %q, err %v", data, err)
				}
			}
			var conversationID durable.ConversationID
			entered := make(chan struct{})
			result := make(chan ai.ToolResultMessage, 1)
			open := func(t *testing.T, restart bool) Harness {
				var opts cm.SandboxOptions
				if scenario == "expired_host" && !restart {
					opts.TimeoutMs = 2000
				}
				if restart && scenario == "different_heap" {
					opts.MemoryLimitBytes = 48 << 20
				}
				sandbox, err := cm.NewSandbox(opts)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { sandbox.Close() })
				fingerprint = sandbox.Fingerprint()
				reg := CreateRegistry()
				ext := cm.CreateExtension(cm.ToolOptions{Sandbox: sandbox})
				if !restart {
					// Stop after Code Mode commits its result but before the outer tool writes history.
					execute := ext.Tools[0].Execute
					ext.Tools[0].Execute = func(ctx context.Context, args any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
						scriptID = api.TaskID()
						out, err := execute(ctx, args, api)
						if saved && err == nil {
							close(entered)
							<-ctx.Done()
						}
						return out, err
					}
				}
				if err := reg.Install(ext); err != nil {
					t.Fatal(err)
				}
				if err := reg.Install(&durable.Extension{Name: "actions", Tools: []*durable.ToolRegistration{
					{Name: "charge", Parameters: ai.JSONObject{"type": "object"}, Replay: durable.ReplayUnsafe, Execute: func(context.Context, any, durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
						f, err := os.OpenFile(ledger, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
						if err != nil {
							return durable.ToolExecutionResult{}, err
						}
						_, writeErr := f.WriteString("charge\n")
						if err := errors.Join(writeErr, f.Close()); err != nil {
							return durable.ToolExecutionResult{}, err
						}
						return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "receipt"}}}, nil
					}},
					{Name: "after_gate", Parameters: ai.JSONObject{"type": "object"}, Replay: durable.ReplayUnsafe, Execute: func(context.Context, any, durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
						afterGate.Add(1)
						return durable.ToolExecutionResult{}, nil
					}},
					{Name: "gate", Parameters: ai.JSONObject{"type": "object"}, Replay: durable.ReplaySafe, Execute: func(c context.Context, _ any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
						if !restart && !saved {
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
					code := "const receipt = await tools.charge({}); await tools.gate({}); await tools.after_gate({}); return receipt;"
					if scenario == "expired_explicit" {
						code = "// @options: {\"timeout_ms\":2000}\n" + code
					}
					provider.SetResponses([]aitest.ResponseStep{aitest.AssistantMessage([]ai.AssistantContentBlock{aitest.ToolCall("codemode", ai.JSONObject{"code": code}, &aitest.ToolCallOptions{ID: "script"})}, aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonToolUse)})})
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
				conversationID = conv.ID()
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
			checkLedger()
			if got := afterGate.Load(); (saved && got != 1) || (!saved && got != 0) {
				t.Fatalf("after_gate calls before recovery: %d", got)
			}
			if scenario == "old_version" {
				db, err := sql.Open("sqlite", path)
				if err != nil {
					t.Fatal(err)
				}
				// Change only the module version in the persisted start record.
				res, err := db.ExecContext(ctx, `UPDATE document_revisions SET content=replace(content,?,?) WHERE document_id IN (SELECT id FROM documents WHERE kind='pi.codemode.run') AND instr(content,'"fingerprint"')>0`, fmt.Sprintf(`"version":%d`, cm.ModuleVersion), fmt.Sprintf(`"version":%d`, cm.ModuleVersion-1))
				err = errors.Join(err, db.Close())
				if err != nil {
					t.Fatal(err)
				}
				if n, err := res.RowsAffected(); err != nil || n != 1 {
					t.Fatalf("start records %d: %v", n, err)
				}
			}
			rejected := !saved && scenario != "same" && scenario != "legacy"
			want := "receipt"
			if rejected {
				want = "code mode sandbox changed since the script began"
				switch {
				case strings.HasPrefix(scenario, "expired_"):
					want = context.DeadlineExceeded.Error()
				case scenario == "changed_pending":
					want = "code mode replay call 2 changed"
				case strings.HasPrefix(scenario, "changed") || scenario == "legacy_unverified":
					want = "code mode replay call 1 changed"
				}
			}
			check := func(t *testing.T, tr ai.ToolResultMessage) {
				t.Helper()
				if tr.ToolName != cm.ToolName || tr.ToolCallID != "script" || tr.IsError != rejected || !strings.Contains(ai.ContentText(tr.Content), want) {
					t.Fatalf("result %+v, want %q", tr, want)
				}
			}
			t.Run("resume", func(t *testing.T) {
				h := open(t, true)
				run, err := durable.Snapshot(ctx, h, cm.RunDoc, scriptID)
				if err != nil || run == nil || run.Start == nil || (run.Result != nil) != saved {
					t.Fatalf("unexpected run before resume: %+v, %v", run, err)
				}
				if strings.HasPrefix(scenario, "expired_") {
					if run.Start.Deadline == nil || *run.Start.Deadline != run.Start.StartedAt+2000 {
						t.Fatalf("wrong persisted deadline: %+v", run.Start)
					}
					// Resume only after the original deadline, with a longer host timeout.
					select {
					case <-time.After(time.Until(time.UnixMilli(int64(*run.Start.Deadline)))):
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
				}
				version := cm.ModuleVersion
				if scenario == "old_version" {
					version--
				}
				if run.Start.Version != version || (run.Start.Fingerprint != fingerprint) != (scenario == "different_heap") {
					t.Fatalf("unexpected version or fingerprint: %+v", run.Start)
				}
				journal, err := durable.Snapshot(ctx, h, cm.JournalDoc, scriptID)
				if err != nil || journal == nil || len(journal.Issued) < 2 || string(journal.Issued[0].Args) != "{}" || string(journal.Issued[1].Args) != "{}" {
					t.Fatalf("empty objects lost in SQLite: %+v, %v", journal, err)
				}
				if strings.HasPrefix(scenario, "legacy") || strings.HasPrefix(scenario, "changed") {
					conv, err := h.Conversation(ctx, conversationID)
					if err != nil {
						t.Fatal(err)
					}
					_, err = conv.Commit(ctx, func(tx durable.Tx) (any, error) {
						doc, err := durable.TxDoc(tx, cm.JournalDoc, scriptID)
						if err != nil {
							return nil, err
						}
						issued := doc.Array("issued")
						first := issued.Object(0)
						switch scenario {
						case "changed_name":
							return nil, first.Set("name", "other")
						case "changed_global":
							return nil, first.Set("global", true)
						case "changed_args":
							return nil, first.Set("args", durable.JSONObject{"amount": float64(1)})
						case "changed_pending":
							return nil, issued.Object(1).Set("args", durable.JSONObject{"unexpected": true})
						}
						// JSON v2 with omitempty dropped both the settled and pending empty objects.
						if err := first.Delete("args"); err != nil {
							return nil, err
						}
						if err := issued.Object(1).Delete("args"); err != nil {
							return nil, err
						}
						if scenario == "legacy_unverified" {
							receipt, err := nestedDocument(tx, scriptID, "c1")
							if err != nil {
								return nil, err
							}
							return nil, receipt.Delete("taskId")
						}
						return nil, nil
					})
					if err != nil {
						t.Fatal(err)
					}
				}
				sub, err := h.Submission(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				receipt, err := sub.Wait(ctx)
				if err != nil || receipt.Status != durable.SubmissionDone {
					t.Fatalf("receipt %+v, err %v", receipt, err)
				}
				select {
				case tr := <-result:
					check(t, tr)
				default:
					t.Fatal("missing tool result in model request")
				}
			})
			if t.Failed() {
				return
			}
			// Read committed history from another SQLite connection after closing the runtime.
			store, err := sqlite.Open(ctx, path, sqlite.Options{ReadOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close(context.WithoutCancel(ctx))
			page, err := store.ScanEntries(ctx, durable.EntryQuery{ConversationID: conversationID}, 32, nil)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, entry := range page.Items {
				for _, msg := range entry.Model {
					if tr, ok := msg.(ai.ToolResultMessage); ok && tr.ToolCallID == "script" {
						check(t, tr)
						count++
					}
				}
			}
			checkLedger()
			wantAfter := int32(1)
			if rejected {
				wantAfter = 0
			}
			if got := afterGate.Load(); got != wantAfter {
				t.Fatalf("after_gate calls %d, want %d", got, wantAfter)
			}
			if count != 1 {
				t.Fatalf("history results %d, want 1", count)
			}
		})
	}
}
