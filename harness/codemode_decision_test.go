package harness_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	"github.com/vaayne/dex/harness/codemode"
	"github.com/vaayne/dex/harness/durable"
)

func TestUserCodeModeDecision(t *testing.T) {
	t.Parallel()
	const setup = `const model={provider:"desk",id:"decision"};
 const input={state:{ticket:"duplicate charge"},questions:{
 team:{type:"choice",instructions:"Team?",criteria:{billing:"Payments",support:"Service"}},
 urgent:{type:"bool",instructions:"Urgent?",criteria:{true:"Down",false:"Available"}},
 impact:{type:"score",instructions:"Impact?",criteria:["low","high"]}}};
 const classify=(m=model,i=input)=>models.classify(m,i);
 `
	const reply = `"answers":[
 {"name":"team","type":"choice","choice":"billing","confidence":0.8,"probabilities":[{"value":"billing","probability":0.9},{"value":"support","probability":0.1}]},
 {"name":"impact","type":"score","score":1,"probabilities":[{"value":0,"probability":0},{"value":1,"probability":1}]},
 {"name":"urgent","type":"refusal"}]`
	const race = `const {answers:a}=await classify();store("route",a.team.choice);
 await Promise.race([tools.slow({}),tools.gate({})]);return a.team.choice`
	for _, tc := range []struct {
		name, script, want string
		calls              int32
	}{
		{"off", `return typeof models`, "undefined", 0},
		{"denied", `for (const m of [{...model,provider:"other"},{...model,id:"other"},{...model,headers:{test:1}},{...model,baseURL:"https://invalid.invalid"},{...model,apiKey:"untrusted"}]){
 try{await classify(m);return "bad"}catch{}}
 try{await classify(model,{...input,headers:{}});return "bad"}catch{}
 return "blocked"`, "blocked", 0},
		{"custom", `return (await classify()).result`, "custom result", 0},
		{"error", `try{await classify();return "bad"}catch(e){return String(e)}`, "429", 1},
		{"invalid", `try{await classify();return "bad"}catch(e){return String(e)}`, "decision request failed", 1},
		{"abort", `return await classify()`, "", 1},
		{"cleanup", race, "not allowed", 1},
		{"retained", race, "billing", 1},
		{"cleanupDeadline", race, "deadline exceeded", 1},
		{"final", `const {answers:a}=await classify();store("route",a.team.choice);await tools.gate({});return a.team.choice`, "not allowed", 1},
		{"source", `const {answers:a}=await classify();await tools.gate({});return a.team.choice`, "not allowed", 1},
		{"deadline", `return (await classify()).answers.team.choice`, "deadline exceeded", 1},
		{"receipt", `const {answers:a}=await classify();await tools.gate({});return a.team.choice`, "not allowed", 1},
		{"revoked", `const {answers:a}=await classify();await tools.gate({});return a.team.choice`, "not allowed", 1},
		{"restart", `const {answers:a}=await classify();
 await tools.gate({});
 if(!a.urgent.refused || a.urgent.probability!==undefined || a.impact.score!==1 || a.team.confidence!==0.8 || a.team.probabilities.billing!==0.9) return "bad answer";
 return "route to "+a.team.choice;`, "route to billing", 1},
		{"malformed", `return (await classify()).answers.team.choice`, "billing", 1},
		{"unmetered", `return (await classify()).answers.team.choice`, "billing", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			// Given a private instance and a real JavaScript sandbox.
			var calls atomic.Int32
			entered, stopped := make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) > tc.calls {
					t.Error("unexpected provider request")
					http.Error(w, "denied", http.StatusForbidden)
					return
				}
				var body ai.JSONObject
				if err := json.UnmarshalRead(r.Body, &body); err != nil || body["model"] != "decision" || body["input"] != `{"ticket":"duplicate charge"}` || r.Header.Get("Authorization") != "Bearer local-only" || r.URL.Path != "/decisions" {
					t.Error("wrong model, evidence or credentials", err)
				}
				switch tc.name {
				case "abort":
					close(entered)
					select {
					case <-r.Context().Done():
						close(stopped)
					case <-ctx.Done():
					}
				case "malformed":
					fmt.Fprint(w, `{"usage":{"input_tokens":1,"input_tokens_details":{"cached_tokens":2}},`+reply+"}")
				case "invalid":
					fmt.Fprint(w, `{"usage":{"input_tokens":7,"output_tokens":2,"input_tokens_details":{"cached_tokens":3}},"answers":[]}`)
				case "error":
					http.Error(w, `{"error":{"code":429,"message":"private-error"},"usage":{"input_tokens":7,"output_tokens":2,"input_tokens_details":{"cached_tokens":3}}}`, http.StatusTooManyRequests)
				case "restart", "revoked", "receipt", "source", "final", "cleanup", "retained", "cleanupDeadline":
					fmt.Fprint(w, `{"usage":{"input_tokens":7,"output_tokens":2,"input_tokens_details":{"cached_tokens":3}},`+reply+"}")
				default:
					fmt.Fprint(w, "{"+reply+"}")
				}
			}))
			defer server.Close()
			path := filepath.Join(t.TempDir(), "state.db")
			seen := make(chan string, 1)
			var parent durable.TaskID
			var permitted, cleanupDone atomic.Bool
			permitted.Store(true)
			open := func(restart bool) harness.Harness {
				sandbox, err := codemode.NewSandbox(codemode.SandboxOptions{})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { sandbox.Close() })
				opts := codemode.ToolOptions{Sandbox: sandbox}
				if tc.name != "off" {
					revision := "global-v1"
					if restart && tc.name == "source" {
						revision = "bot-v1"
					}
					opts.Classify = codemode.BoundDecisionClassifier(revision, func(checkCtx context.Context, api durable.ToolExecutionAPI, ref durable.ModelRef) bool {
						if tc.name == "deadline" && calls.Load() == 1 || tc.name == "cleanupDeadline" && cleanupDone.Load() {
							if _, ok := checkCtx.Deadline(); !ok {
								t.Error("missing decision delivery deadline")
								return false
							}
							<-checkCtx.Done()
							return false
						}
						return permitted.Load() && api.ConversationID() != 0 && ref.Provider == "desk" && ref.ModelID == "decision"
					})
				}
				if tc.name == "custom" {
					var invoked atomic.Int32
					opts.Classify = func(context.Context, ai.JSONObject, ai.JSONObject, durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
						if invoked.Add(1) != 1 {
							t.Error("repeated custom classifier")
						}
						return durable.ToolExecutionResult{HasStructuredOutput: true, StructuredOutput: ai.JSONObject{"decisionModel": ai.JSONObject{"id": "test"}, "result": "custom result"}}, nil
					}
				}
				reg := harness.CreateRegistry()
				if err := reg.Install(codemode.CreateExtension(opts)); err != nil {
					t.Fatal(err)
				}
				gate := &durable.ToolRegistration{Name: "gate", Parameters: ai.JSONObject{"type": "object"}, Replay: durable.ReplaySafe, Execute: func(ctx context.Context, _ any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					if tc.script == race {
						// The winner must wait for the losing tool to start.
						select {
						case <-entered:
							return durable.ToolExecutionResult{}, nil
						case <-ctx.Done():
							return durable.ToolExecutionResult{}, ctx.Err()
						}
					}
					if tc.name == "final" {
						permitted.Store(false)
						return durable.ToolExecutionResult{}, nil
					}
					if !restart {
						child, err := api.GetTask(ctx, api.TaskID())
						if err != nil || child == nil || child.Owner == nil {
							return durable.ToolExecutionResult{}, fmt.Errorf("missing gate parent")
						}
						parent = *child.Owner
						close(entered)
						<-ctx.Done()
						return durable.ToolExecutionResult{}, ctx.Err()
					}
					return durable.ToolExecutionResult{}, nil
				}}
				slow := &durable.ToolRegistration{Name: "slow", Parameters: ai.JSONObject{"type": "object"}, Execute: func(ctx context.Context, _ any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					close(entered)
					<-ctx.Done()
					permitted.Store(tc.name != "cleanup")
					cleanupDone.Store(true)
					return durable.ToolExecutionResult{}, ctx.Err()
				}}
				if err := reg.Install(&durable.Extension{Name: "checkpoint", Tools: []*durable.ToolRegistration{gate, slow}}); err != nil {
					t.Fatal(err)
				}
				models := ai.CreateModels()
				t.Cleanup(models.Close)
				chat := aitest.NewProvider(aitest.Config{ProviderID: "faux", Models: []aitest.ModelDefinition{{ID: "chat"}}, TokensPerSecond: 100000})
				source := setup + tc.script
				if tc.name == "deadline" || tc.name == "cleanupDeadline" {
					source = "// @options: {\"timeout_ms\":1500}\n" + source
				}
				var steps []aitest.ResponseStep
				if !restart {
					steps = append(steps, aitest.AssistantMessage([]ai.AssistantContentBlock{aitest.ToolCall("codemode", ai.JSONObject{"code": source}, &aitest.ToolCallOptions{ID: "script"})}, aitest.AssistantMessageOptions{StopReason: "toolUse"}))
				}
				chat.SetResponses(append(steps, aitest.ResponseFactory(func(_ context.Context, tc ai.TranscriptContext, _ ai.StreamOptions, _ *ai.Model) (ai.AssistantMessage, error) {
					for _, m := range tc.Messages() {
						if tr, ok := m.(ai.ToolResultMessage); ok && tr.ToolCallID == "script" {
							seen <- ai.ContentText(tr.Content)
							break
						}
					}
					return aitest.AssistantMessage("done", aitest.AssistantMessageOptions{}), nil
				})))
				models.SetProvider(chat.Provider())
				return openDecisions(t, path, harness.Options{Registry: reg, Models: models, DecisionProviders: []ai.ProviderConfig{{ID: "desk", DirectoryID: "openai", APIKey: "local-only", BaseURL: server.URL, Models: []string{"decision"}}}})
			}
			// When the model calls Code Mode through a real conversation.
			h := open(false)
			conv, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{Agent: &harness.AgentChange{Model: harness.SetTo(durable.ModelRef{Provider: "faux", ModelID: "chat"})}})
			if err != nil {
				t.Fatal(err)
			}
			sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("route")})
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "abort" || tc.name == "restart" || tc.name == "source" || tc.name == "receipt" || tc.name == "revoked" {
				select {
				case <-entered:
				case got := <-seen:
					t.Fatal("script stopped early", got)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				if tc.name == "abort" {
					inspection, err := h.Inspect(ctx)
					if err != nil {
						t.Fatal(err)
					}
					live, err := durable.Snapshot(ctx, h, harness.LiveDoc, conv.ID())
					if err != nil {
						t.Fatal(err)
					}
					for _, task := range inspection.Tasks {
						raw, _ := json.Marshal(task.Record.Input)
						if strings.Contains(string(raw), "__codemode_models.classify") {
							data, err := json.Marshal([]any{task.Record.Input, task.Record.State.Checkpoint, live.NestedTools})
							if err != nil || strings.Contains(string(data), "duplicate charge") {
								t.Error("private nested arguments", err)
							}
						}
					}
					if _, err := conv.Abort(ctx, nil); err != nil {
						t.Fatal(err)
					}
					select {
					case <-stopped:
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
					return
				}
				// Simulate interruption after child settlement but before journal delivery.
				_, err = conv.Commit(ctx, func(tx durable.Tx) (any, error) {
					journal, err := durable.TxDoc(tx, codemode.JournalDoc, parent)
					if err != nil {
						return nil, err
					}
					data, err := json.Marshal(journal.Snapshot())
					if err != nil || strings.Contains(string(data), "duplicate charge") {
						return nil, fmt.Errorf("journal retained evidence")
					}
					if tc.name == "receipt" {
						issued, _ := journal.Get("issued").([]any)
						if len(issued) != 2 {
							return nil, fmt.Errorf("expected two issued calls")
						}
						if err := journal.Set("issued", issued[:1]); err != nil {
							return nil, err
						}
						return nil, journal.Set("entries", []any{})
					}
					return nil, nil
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := h.Close(ctx); err != nil {
					t.Fatal(err)
				}
				permitted.Store(tc.name == "restart" || tc.name == "source")
				h = open(true)
				sub, err = h.Submission(ctx, sub.ID())
				if err != nil {
					t.Fatal(err)
				}
				h.Resume()
			}
			// Then the chat receives the script result and replay does not charge twice.
			if receipt, err := sub.Wait(ctx); err != nil || receipt.Status != durable.SubmissionDone {
				t.Fatal(receipt, err)
			}
			select {
			case got := <-seen:
				if !strings.Contains(got, tc.want) || strings.Contains(got, "private-error") || (tc.script == race && tc.name != "retained" && strings.Contains(got, "billing")) {
					t.Errorf("got %q, want %q", got, tc.want)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if tc.script == race && !cleanupDone.Load() {
				t.Fatal("slow tool did not finish cleanup")
			}
			if tc.name == "final" || tc.script == race {
				store, err := durable.Snapshot(ctx, h, codemode.StoreDoc, conv.ID())
				if err != nil {
					t.Fatal(err)
				}
				if tc.name == "retained" {
					if string(store.Values["route"]) != `"billing"` {
						t.Fatalf("missing route: %s", store.Values["route"])
					}
				} else if len(store.Values) != 0 {
					t.Fatalf("stored revoked answer: %v", store.Values)
				}
			}
			usage, err := h.Usage(ctx)
			if err != nil || calls.Load() != tc.calls || len(usage.Tools) != 0 {
				t.Fatalf("requests %d, usage %+v, error %v", calls.Load(), usage, err)
			}
			u, ok := usage.Models["desk/decision"]
			if tc.script == race || tc.name == "final" || tc.name == "restart" || tc.name == "source" || tc.name == "receipt" || tc.name == "revoked" || tc.name == "invalid" || tc.name == "error" {
				if !ok || u.Input != 4 || u.Output != 2 || u.CacheRead != 3 || u.TotalTokens != 9 {
					t.Fatalf("decision usage %+v", u)
				}
			} else if ok {
				t.Fatal("invented usage")
			}
		})
	}
}
