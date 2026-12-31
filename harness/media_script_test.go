package harness_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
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
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

// Capture actual committed databases before the script can consume each result.
type imageSnapshots struct {
	*sqlite.Storage
	db                 *sql.DB
	dir                string
	journal            durable.DocumentID
	receipt, delivered bool
}

func (s *imageSnapshots) Commit(ctx context.Context, batches [][]durable.StorageWrite, receive func(int, durable.Seq)) (durable.CommitResult, error) {
	result, err := s.Storage.Commit(ctx, batches, receive)
	if err != nil {
		return result, err
	}
	for _, batch := range batches[:result.Stored] {
		for _, write := range batch {
			switch w := write.(type) {
			case durable.DocumentCreateWrite:
				if w.Record.Kind == "pi.codemode.journal" {
					s.journal = w.Record.ID
				}
			case durable.TaskWrite:
				input, _ := w.Value.Input.(map[string]any)
				if !s.receipt && input["kind"] == "nested" && w.Value.State.Status == durable.TaskTerminal {
					s.receipt = true
					_, err = s.db.ExecContext(ctx, "VACUUM INTO ?", filepath.Join(s.dir, "receipt"))
				}
			case durable.DocumentChangeWrite:
				if s.receipt && !s.delivered && w.ID == s.journal {
					s.delivered = true
					_, err = s.db.ExecContext(ctx, "VACUUM INTO ?", filepath.Join(s.dir, "journal"))
				}
			}
			if err != nil {
				return result, err
			}
		}
	}
	return result, nil
}

func imageFixture(t *testing.T, red uint8) string {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.SetRGBA(0, 0, color.RGBA{R: red, A: 255})
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestScriptMedia(t *testing.T) {
	for _, mode := range []string{"replay", "cancel", "invalid", "timeout", "revoke", "cleanup", "finalTimeout"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			dir := t.TempDir()
			file := filepath.Join(dir, "original")
			store, err := sqlite.Open(ctx, file, sqlite.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close(context.WithoutCancel(ctx))
			db, err := sql.Open("sqlite", file)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			snap := &imageSnapshots{Storage: store, db: db, dir: dir}
			src, output := imageFixture(t, 13), imageFixture(t, 42)
			var requests, checks atomic.Int32
			var revoked atomic.Bool
			blocked, resume := make(chan struct{}), make(chan struct{})
			started, release, stopped := make(chan struct{}), make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requests.Add(1) != 1 || mode == "invalid" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				_, _ = io.Copy(io.Discard, r.Body)
				close(started)
				select {
				case <-r.Context().Done():
					close(stopped)
				case <-ctx.Done():
				case <-release:
					fmt.Fprintf(w, `{"data":[{"b64_json":"%s"}],"usage":{"total_tokens":7}}`, output)
				}
			}))
			t.Cleanup(server.Close)
			// Construct sensitive values at runtime so the original script does not contain them.
			extra := ""
			if mode == "invalid" {
				extra = `,apiKey:["INVALID","FIELD"].join("-")`
			}
			source := fmt.Sprintf(`const model={provider:"local",id:"art"%s};
 const result=await models.generateImages(model,{input:[{type:"text",text:["SECRET","PROMPT"].join("-")},{type:"image",mimeType:"image/png",data:"%s"+"%s"}]});
 return result.output[0].data;`, extra, src[:32], src[32:])
			if mode == "revoke" {
				source = strings.Replace(source, "return result", `await tools.pause({}); store("saved",result.output[0].data); return result`, 1)
			}
			if mode == "cleanup" {
				source = strings.Replace(source, "await models.generateImages", "await Promise.race([tools.pause({}),models.generateImages", 1)
				source = strings.Replace(source, ";\n return result", `]); store("saved",result.output[0].data); return result`, 1)
			}
			timeout := 500 * time.Millisecond
			if mode == "finalTimeout" {
				timeout = 1500 * time.Millisecond
			}
			if mode == "timeout" || mode == "finalTimeout" {
				source = fmt.Sprintf("// @options: {\"timeout_ms\":%d}\n", timeout.Milliseconds()) + source
				close(release)
			}
			seen := make(chan string, 1)
			options := func(t *testing.T, restart, denied bool, revision string) harness.Options {
				t.Helper()
				sandbox, err := codemode.NewSandbox(codemode.SandboxOptions{})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = sandbox.Close() })
				reg := harness.CreateRegistry()
				if err := reg.Install(codemode.CreateExtension(codemode.ToolOptions{Sandbox: sandbox, GenerateImages: codemode.GenerateImages})); err != nil {
					t.Fatal(err)
				}
				if mode == "revoke" || mode == "cleanup" {
					if err := reg.Install(&durable.Extension{Name: "pause", Tools: []*durable.ToolRegistration{{Name: "pause", Parameters: ai.JSONObject{"type": "object"}, Callers: []durable.ToolCaller{durable.CallerTools}, Execute: func(ctx context.Context, _ any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
						close(blocked)
						if mode == "cleanup" {
							<-ctx.Done()
							revoked.Store(true)
							return durable.ToolExecutionResult{}, ctx.Err()
						}
						select {
						case <-resume:
							return durable.ToolExecutionResult{}, nil
						case <-ctx.Done():
							return durable.ToolExecutionResult{}, ctx.Err()
						}
					}}}}); err != nil {
						t.Fatal(err)
					}
				}
				models := ai.CreateModels()
				t.Cleanup(func() { models.Close() })
				chat := aitest.NewProvider(aitest.Config{ProviderID: "faux", Models: []aitest.ModelDefinition{{ID: "chat"}}, TokensPerSecond: 10000})
				steps := []aitest.ResponseStep{}
				if !restart {
					steps = append(steps, aitest.AssistantMessage([]ai.AssistantContentBlock{aitest.ToolCall("codemode", ai.JSONObject{"code": source}, &aitest.ToolCallOptions{ID: "script"})}, aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonToolUse)}))
				}
				steps = append(steps, aitest.ResponseFactory(func(_ context.Context, tc ai.TranscriptContext, _ ai.StreamOptions, _ *ai.Model) (ai.AssistantMessage, error) {
					for _, m := range tc.Messages() {
						if tool, ok := m.(ai.ToolResultMessage); ok {
							seen <- ai.ContentText(tool.Content)
						}
					}
					return aitest.AssistantMessage("done", aitest.AssistantMessageOptions{}), nil
				}))
				chat.SetResponses(steps)
				models.SetProvider(chat.Provider())
				return harness.Options{Registry: reg, Models: models, ResolveMedia: func(auth context.Context, _ durable.ConversationID, _ durable.TaskID, _ durable.ModelRef, _ ai.Operation) (ai.ProviderConfig, bool) {
					n := checks.Add(1)
					if mode == "timeout" && n == 3 || mode == "finalTimeout" && n == 4 {
						select {
						case <-auth.Done():
						case <-time.After(timeout + 2*time.Second):
							t.Error("delivery authorization outlived script deadline")
						}
						return ai.ProviderConfig{}, false
					}
					return ai.ProviderConfig{MediaRevision: revision, ID: "local", API: ai.APIOpenAIResponses, APIKey: "PRIVATE-KEY", BaseURL: server.URL, Models: []string{"art"}, ModelConfigs: map[string]ai.ModelConfig{"art": {Operation: ai.ImageGenerationAndEdit}}}, !denied && !revoked.Load()
				}}
			}
			var storage durable.Storage = store
			if mode == "replay" || mode == "invalid" {
				storage = snap
			}
			h, err := harness.OpenHarness(ctx, storage, options(t, false, false, "first"))
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close(context.WithoutCancel(ctx))
			conv, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless}, Agent: &harness.AgentChange{Model: harness.SetTo(durable.ModelRef{Provider: "faux", ModelID: "chat"})}})
			if err != nil {
				t.Fatal(err)
			}
			before := time.Now()
			sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("paint")})
			if err != nil {
				t.Fatal(err)
			}
			check := func() {
				rows, err := db.QueryContext(ctx, "SELECT 'task',record FROM exec_tasks UNION ALL SELECT d.kind,r.content FROM exec_documents d JOIN exec_document_revisions r ON d.id=r.document_id")
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				leaks := map[string]bool{}
				for rows.Next() {
					var kind, raw string
					if err := rows.Scan(&kind, &raw); err != nil {
						t.Fatal(err)
					}
					if (kind == "pi.tool.nested-call" || kind == "pi.codemode.journal") && strings.Contains(raw, output) {
						t.Errorf("duplicate media in %s", kind)
					}
					for _, value := range []string{"SECRET-PROMPT", "INVALID-FIELD", "PRIVATE-KEY", src} {
						if strings.Contains(raw, value) {
							leaks[kind] = true
						}
					}
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
				if len(leaks) != 0 {
					t.Errorf("sensitive inputs persisted in %v", leaks)
				}
			}
			if mode != "invalid" && mode != "timeout" && mode != "finalTimeout" {
				select {
				case <-started:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				check()
				if mode == "cancel" {
					if _, err := conv.Abort(ctx, nil); err != nil {
						t.Fatal(err)
					}
					select {
					case <-stopped:
					case <-ctx.Done():
						t.Fatal("script request outlived Abort")
					}
					return
				}
				if mode == "cleanup" {
					select {
					case <-blocked:
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
				}
				close(release)
			}
			wait := func(t *testing.T, sub durable.Submission, want bool) {
				t.Helper()
				if _, err := sub.Wait(ctx); err != nil {
					t.Fatal(err)
				}
				select {
				case result := <-seen:
					if strings.Contains(result, output) != want {
						t.Errorf("received image=%t, want %t", !want, want)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			if mode == "revoke" {
				select {
				case <-blocked:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				revoked.Store(true)
				close(resume)
			}
			if mode == "revoke" || mode == "cleanup" {
				wait(t, sub, false)
				if !revoked.Load() {
					t.Fatal("pending tool not cancelled")
				}
				usage, err := h.Usage(ctx)
				if err != nil || usage.Models["local/art"].TotalTokens != 7 {
					t.Fatalf("media usage %v: %v", usage, err)
				}
				saved, err := durable.Snapshot(ctx, h, codemode.StoreDoc, conv.ID())
				if err != nil || saved != nil && saved.Values["saved"] != nil || requests.Load() != 1 {
					t.Fatalf("revoked store or request count: %v %d", err, requests.Load())
				}
				return
			}
			if mode == "timeout" || mode == "finalTimeout" {
				wantChecks := int32(3)
				if mode == "finalTimeout" {
					wantChecks = 4
				}
				wait(t, sub, false)
				if elapsed := time.Since(before); elapsed > timeout+time.Second || elapsed < timeout-50*time.Millisecond || checks.Load() != wantChecks || requests.Load() != 1 {
					t.Fatalf("elapsed=%v checks=%d requests=%d", elapsed, checks.Load(), requests.Load())
				}
				return
			}
			wait(t, sub, mode != "invalid")
			check()
			if err := h.Close(ctx); err != nil {
				t.Fatal(err)
			}
			if mode == "invalid" {
				if requests.Load() != 0 || snap.receipt {
					t.Fatal("invalid input reached the child or HTTP")
				}
				return
			}
			if !snap.receipt || !snap.delivered {
				t.Fatal("missing replay snapshots")
			}
			for _, window := range []string{"receipt", "journal"} {
				for _, grant := range []string{"first", "denied", "rebound"} {
					t.Run(window+"/"+grant, func(t *testing.T) {

						path := filepath.Join(t.TempDir(), "restart")
						data, err := os.ReadFile(filepath.Join(dir, window))
						if err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(path, data, 0600); err != nil {
							t.Fatal(err)
						}
						reopened := mediaHarness(ctx, t, path, options(t, true, grant == "denied", grant))
						reopened.Resume()
						resumed, err := reopened.Submission(ctx, sub.ID())
						if err != nil {
							t.Fatal(err)
						}
						wait(t, resumed, grant == "first")
						usage, err := reopened.Usage(ctx)
						if err != nil || usage.Models["local/art"].TotalTokens != 7 || requests.Load() != 1 {
							t.Fatalf("usage %v requests %d err %v", usage, requests.Load(), err)
						}
					})
				}
			}
		})
	}
}
