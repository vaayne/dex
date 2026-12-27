package harness_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	"github.com/vaayne/dex/harness/codemode"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
	"github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/harness/env/node"
	"github.com/vaayne/dex/harness/tools"
)

func TestNestedToolDiscoveryAndRepair(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	dir := t.TempDir()
	fs := node.NewNodeExecutionEnv(node.ExecutionEnvOptions{Cwd: dir})
	if err := fs.WriteFile(ctx, "note", "old"); err != nil {
		t.Fatal(err)
	}
	reg := harness.CreateRegistry()
	sandbox, err := codemode.NewSandbox(codemode.SandboxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close()
	if err := fs.WriteFile(ctx, "long", "标题\r\n"+strings.Repeat("界", 20000)); err != nil {
		t.Fatal(err)
	}
	ns := &durable.ToolNamespace{Name: "late", Pending: true, Description: "delayed tools"}
	for _, ext := range []*durable.Extension{codemode.CreateExtension(codemode.ToolOptions{Sandbox: sandbox}), {Name: "editor", Namespaces: []*durable.ToolNamespace{ns}, Tools: []*durable.ToolRegistration{tools.CreateEditTool(), tools.CreateReadTool(nil)}}} {
		if err := reg.Install(ext); err != nil {
			t.Fatal(err)
		}
	}
	models := ai.CreateModels()
	defer models.Close()
	f := aitest.NewProvider(aitest.Config{ProviderID: "fixture", Models: []aitest.ModelDefinition{{ID: "test"}}, TokensPerSecond: 100000})
	script := `const info = await describeNamespace("late");
 const head=await tools.read({path:"long"});
 const tail=await tools.read({path:"long",offset:2});
 if (!head.startsWith("标题\r\n") || !head.includes("offset 2") || head.includes("界") || !tail.includes("Line 2 exceeds")) throw Error("invalid line limit");
 await tools.edit({path:"note",edits:JSON.stringify({oldText:"first",newText:"second"})});
 return [info.description, await tools.late.run({})];`
	call := func(name string, args ai.JSONObject) ai.AssistantMessage {
		return aitest.AssistantMessage([]ai.AssistantContentBlock{aitest.ToolCall(name, args, nil)}, aitest.AssistantMessageOptions{StopReason: "toolUse"})
	}
	f.SetResponses([]aitest.ResponseStep{
		call("edit", ai.JSONObject{"path": "note", "oldText": "old", "newText": "first"}),
		call("codemode", ai.JSONObject{"code": script}),
		aitest.AssistantMessage("done", aitest.AssistantMessageOptions{}),
	})
	models.SetProvider(f.Provider())
	store, err := sqlite.Open(ctx, filepath.Join(dir, "tools.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	h, err := harness.OpenHarness(ctx, store, harness.Options{Registry: reg, Models: models, Env: func(context.Context, harness.EnvTarget) (env.ExecutionEnv, error) { return fs, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(context.WithoutCancel(ctx))
	c, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{Agent: &harness.AgentChange{Model: harness.SetTo(durable.ModelRef{Provider: "fixture", ModelID: "test"})}})
	if err != nil {
		t.Fatal(err)
	}
	w, err := h.WatchTaskGraph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	sub, err := c.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("test")})
	if err != nil {
		t.Fatal(err)
	}
	// Install the extension after the script has already issued its nested call.
waiting:
	for {
		select {
		case graph, ok := <-w.Changes:
			if !ok {
				t.Fatal("watch closed")
			}
			for id, n := range graph.Tasks {
				if n.Kind != harness.ToolTask.Kind() || n.State.Status != durable.TaskRunning {
					continue
				}
				r, err := h.GetTask(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				input, ok := r.Input.(map[string]any)
				if ok && input["namespace"] == "late" {
					break waiting
				}
			}
		case <-ctx.Done():
			t.Fatal("no nested task in the pending namespace")
		}
	}
	late := &durable.ToolRegistration{Name: "late__run", Parameters: ai.JSONObject{"type": "object"}, Execute: func(context.Context, any, durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
		return durable.ToolExecutionResult{Usage: &ai.Usage{Input: 8}, Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "arrived"}}}, nil
	}}
	if err := reg.Install(&durable.Extension{Name: "late", Namespace: &durable.ToolNamespace{Name: "late"}, Tools: []*durable.ToolRegistration{late}}); err != nil {
		t.Fatal(err)
	}
	if _, err := sub.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if text, err := fs.ReadTextFile(ctx, "note"); err != nil || text != "second" {
		t.Fatalf("file %q %v", text, err)
	}
	if usage, err := c.Usage(ctx); err != nil || usage.Tools["late__run"].Input != 8 {
		t.Fatalf("nested usage %+v %v", usage, err)
	}
	view, err := c.Context(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range view.Messages {
		if result, ok := message.(ai.ToolResultMessage); ok && result.ToolName == "codemode" {
			text := ai.ContentText(result.Content)
			if !strings.Contains(text, "arrived") || !strings.Contains(text, "delayed tools") {
				t.Fatalf("script result %q", text)
			}
			return
		}
	}
	t.Fatal("missing script output")
}
