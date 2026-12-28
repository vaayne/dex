package harness_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	"github.com/vaayne/dex/harness/codemode"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
	"github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/harness/env/node"
	"github.com/vaayne/dex/harness/mcp"
	"github.com/vaayne/dex/harness/tools"
)

func TestLibraryConsumer(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	dir := t.TempDir()
	fs := node.NewNodeExecutionEnv(node.ExecutionEnvOptions{Cwd: dir})
	if err := fs.WriteFile(ctx, "note", "private note"); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	started, stopped := make(chan struct{}), make(chan struct{})
	server := sdk.NewServer(&sdk.Implementation{Name: "book", Version: "1"}, nil)
	server.AddTool(&sdk.Tool{Name: "label", InputSchema: ai.JSONObject{"type": "object"}}, func(run context.Context, _ *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		if requests.Add(1) == 2 {
			close(started)
			select {
			case <-run.Done():
				close(stopped)
				return nil, run.Err()
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "local label"}}}, nil
	})
	left, right := sdk.NewInMemoryTransports()
	peer, err := server.Connect(ctx, left, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	client := mcp.NewClient(mcp.ClientOptions{Name: "guest", Version: "1"})
	defer client.Close()
	if _, err := client.Connect(ctx, right); err != nil {
		t.Fatal(err)
	}
	var allowed atomic.Bool
	allowed.Store(true)
	var id durable.ConversationID
	var jobID durable.TaskID
	saved := make(chan struct{})
	job := &harness.TaskDefinition{Name: "index", Revision: 1, Start: func(any) (durable.JSONObject, error) { return durable.JSONObject{"phase": "read"}, nil }, Phases: map[string]harness.TaskPhase{
		"read": func(ctx context.Context, r durable.RawTask, rt harness.TaskRuntime) (harness.TaskChange, error) {
			if r.Restarts == 0 {
				if _, err := rt.MemoCandidate(ctx, "label", "local label"); err != nil {
					return nil, err
				}
				close(saved)
				<-ctx.Done()
				return nil, ctx.Err()
			}
			label, _, err := rt.Memo(ctx, "label")
			return complete(fmt.Sprintf("%d:%v", r.Restarts, label)), err
		},
	}}
	for round, source := range []string{
		`const note = await tools.read({path: "note"});
		 const label = await tools.book.label({});
		 const model = await models.getModelOfType("classifier", "local", "test");
		 const result = await models.classify(model, {state: {note}, questions: {}});
		 const images = await models.generateImages({id: "local-image"}, {input: [{type: "text", text: label}]});
		 store("note", note);
		 return [note, label, result.answer, images.output[0].mimeType];`,
		`try {await tools.book.label({});return "unexpected permission"} catch(e){return [load("note"),String(e),typeof models]}`,
		`await tools.book.label({})`,
	} {
		func() {
			sandbox, err := codemode.NewSandbox(codemode.SandboxOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer sandbox.Close()
			opts := codemode.ToolOptions{Sandbox: sandbox}
			if round == 0 {
				opts.Globals = []codemode.HostGlobal{{Name: "models.getModelOfType", Spread: true, Execute: func(context.Context, any, durable.ToolExecutionAPI) (any, error) {
					return ai.JSONObject{"id": "test"}, nil
				}}}
				opts.GenerateImages = func(_ context.Context, model, params ai.JSONObject, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					if model["id"] != "local-image" || params["input"] == nil {
						return durable.ToolExecutionResult{}, errors.New("bad image request")
					}
					return durable.ToolExecutionResult{StructuredOutput: ai.JSONObject{"output": []any{ai.JSONObject{"type": "image", "mimeType": "image/png", "data": "iVBORw0KGgo="}}}, HasStructuredOutput: true}, nil
				}
				opts.Classify = func(_ context.Context, model, params ai.JSONObject, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					if model["id"] != "test" || params["state"] == nil {
						return durable.ToolExecutionResult{}, errors.New("bad model call")
					}
					return durable.ToolExecutionResult{StructuredOutput: ai.JSONObject{"answer": "classified"}, HasStructuredOutput: true}, nil
				}
			}
			reg := harness.CreateRegistry()
			label := &durable.ToolRegistration{Name: "book__label", Parameters: ai.JSONObject{"type": "object"}, Execute: func(ctx context.Context, _ any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
				if !allowed.Load() {
					return durable.ToolExecutionResult{}, errors.New("permission revoked")
				}
				r, err := client.CallTool(ctx, "label", nil, mcp.RequestOptions{})
				if err != nil {
					return durable.ToolExecutionResult{}, err
				}
				return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: mcp.ToLLMContent(*r)[0].Text}}}, nil
			}}
			if err := reg.Install(&durable.Extension{Name: "host", Tasks: []durable.AnyTask{job}, Tools: []*durable.ToolRegistration{tools.CreateReadTool(nil), label}}); err != nil {
				t.Fatal(err)
			}
			if err := reg.Install(codemode.CreateExtension(opts)); err != nil {
				t.Fatal(err)
			}
			models := ai.CreateModels()
			defer models.Close()
			provider := aitest.NewProvider(aitest.Config{ProviderID: "faux", Models: []aitest.ModelDefinition{{ID: "m"}}, TokensPerSecond: 10000})
			seen := make(chan string, 1)
			provider.SetResponses([]aitest.ResponseStep{
				aitest.AssistantMessage([]ai.AssistantContentBlock{aitest.ToolCall("codemode", ai.JSONObject{"code": source}, &aitest.ToolCallOptions{ID: "script"})}, aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonToolUse)}),
				aitest.ResponseFactory(func(_ context.Context, tc ai.TranscriptContext, _ ai.StreamOptions, _ *ai.Model) (ai.AssistantMessage, error) {
					var text string
					for _, msg := range tc.Messages() {
						if tr, ok := msg.(ai.ToolResultMessage); ok && tr.ToolCallID == "script" {
							text = ai.ContentText(tr.Content)
						}
					}
					seen <- text
					return aitest.AssistantMessage("done", aitest.AssistantMessageOptions{}), nil
				}),
				aitest.AssistantMessage("saved summary", aitest.AssistantMessageOptions{}),
			})
			models.SetProvider(provider.Provider())
			db, err := sqlite.Open(ctx, filepath.Join(dir, "state.db"), sqlite.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close(context.WithoutCancel(ctx))
			h, err := harness.OpenHarness(ctx, db, harness.Options{Registry: reg, Models: models, Env: func(context.Context, harness.EnvTarget) (env.ExecutionEnv, error) { return fs, nil }})
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close(context.WithoutCancel(ctx))
			var conv harness.Conversation
			if round == 0 {
				conv, err = h.CreateConversation(ctx, harness.ConversationCreateOptions{Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless}, Agent: &harness.AgentChange{Compaction: harness.SetTo(durable.CompactionSettings{KeepRecentTokens: new(1)}), Model: harness.SetTo(durable.ModelRef{Provider: "faux", ModelID: "m"})}})
			} else {
				conv, err = h.Conversation(ctx, id)
			}
			if err != nil {
				t.Fatal(err)
			}
			id = conv.ID()
			if round == 1 {
				watch, err := h.WatchTaskGraph(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer watch.Close()
				node := watch.Snapshot.Tasks[jobID]
				if node.ConversationID != id || node.State.Status != durable.TaskRunning || node.Kind != job.Name {
					t.Fatalf("saved job: %+v", node)
				}
				h.Resume()
				result, err := h.WaitForTask(ctx, jobID)
				if err != nil || result.State.Outcome.Result == nil || *result.State.Outcome.Result != "1:local label" {
					t.Fatalf("recovered job: %+v %v", result, err)
				}
				for {
					select {
					case graph, ok := <-watch.Changes:
						if !ok {
							t.Fatal("graph closed")
						}
						if _, live := graph.Tasks[jobID]; live {
							continue
						}
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
					break
				}
			}
			sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("read")})
			if err != nil {
				t.Fatal(err)
			}
			if round == 2 {
				select {
				case <-started:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				if _, err := conv.Abort(ctx, nil); err != nil {
					t.Fatal(err)
				}
				select {
				case <-stopped:
				case <-ctx.Done():
					t.Fatal("MCP call outlived abort")
				}
				if receipt, err := sub.Status(ctx); err != nil || receipt.Status != durable.SubmissionUnanswered {
					t.Fatalf("aborted receipt %+v %v", receipt, err)
				}
				t.Log("round 3: MCP handler stopped after abort and the submission is unanswered")
				return
			}
			if receipt, err := sub.Wait(ctx); err != nil || receipt.Status != durable.SubmissionDone {
				t.Fatalf("receipt %+v %v", receipt, err)
			}
			select {
			case got := <-seen:
				want := [][]string{{"private note", "local label", "classified", "image/png"}, {"private note", "permission revoked", "undefined"}}
				for _, part := range want[round] {
					if !strings.Contains(got, part) {
						t.Fatalf("round %d expected %s in %q", round, part, got)
					}
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if round == 0 {
				value, err := conv.Commit(ctx, func(tx durable.Tx) (any, error) {
					return tx.CreateTask(job, nil, durable.TaskOptions{ConversationID: &id, Ownership: durable.TaskOwnership{Kind: durable.TaskOwnedByConversation}})
				})
				if err != nil {
					t.Fatal(err)
				}
				jobID = value.(durable.TaskID)
				select {
				case <-saved:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			} else {
				summary, err := conv.Compact(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				result, err := h.WaitForTask(ctx, summary)
				if err != nil || result.State.Outcome.Status != durable.OutcomeCompleted {
					t.Fatalf("summary: %+v %v", result, err)
				}
				view, err := conv.Context(ctx, nil)
				if err != nil || view.Head == nil || !strings.Contains(fmt.Sprint(view.Messages), "saved summary") {
					t.Fatalf("compacted context: %+v %v", view, err)
				}
			}
		}()
		if round == 1 && requests.Load() != 1 {
			t.Fatal("revoked request reached server")
		}
		allowed.Store(round == 1)
	}
	if requests.Load() != 2 {
		t.Fatalf("MCP calls: %d", requests.Load())
	}
}
