package engine

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json/v2"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
	"github.com/vaayne/dex/internal/cliproc"
	"github.com/vaayne/dex/internal/vault"
)

func CheckMediaGrants(t *testing.T, uploads Config) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	var pixel bytes.Buffer
	if err := png.Encode(&pixel, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	const wav = "RIFF\x26\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x80\x3e\x00\x00\x02\x00\x10\x00data\x02\x00\x00\x00\x01\x00"
	var requests atomic.Int32
	var speechSize atomic.Int32
	var version atomic.Int32
	var revoke atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if revoke.Swap(false) {
			version.Store(0)
		}
		switch r.URL.Path {
		case "/images/generations", "/images/edits":
			fmt.Fprintf(w, `{"data":[{"b64_json":"%s"}],"usage":{"total_tokens":3}}`, base64.StdEncoding.EncodeToString(pixel.Bytes()))
		case "/audio/transcriptions":
			_, _ = io.WriteString(w, `{"text":"hello"}`)
		case "/audio/speech":
			if size := speechSize.Load(); size > 0 {
				data := make([]byte, size<<20)
				copy(data, wav)
				binary.LittleEndian.PutUint32(data[4:], uint32(len(data)-8))
				binary.LittleEndian.PutUint32(data[40:], uint32(len(data)-44))
				_, _ = w.Write(data)
				return
			}
			_, _ = io.WriteString(w, wav)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	for _, spec := range mediaOperations {
		t.Run(spec.name, func(t *testing.T) {
			start := requests.Load()
			dir := t.TempDir()
			path := filepath.Join(dir, "media.sqlite")
			// SaveUpload has published the file but the tool has no durable result yet.
			interrupted := filepath.Join(dir, "interrupted.sqlite")
			rebound := filepath.Join(dir, "rebound.sqlite")
			original := filepath.Join(dir, "settled.sqlite")
			var id, foreign string
			if spec.op == ai.Transcription || spec.op == ai.ImageEdit {
				data, name := pixel.String(), "image.png"
				if spec.op == ai.Transcription {
					data, name = wav, "speech.wav"
				}
				save := func(bot string) string {
					f, err := uploads.SaveUpload(bot, name, strings.NewReader(data))
					if err != nil {
						t.Fatal(err)
					}
					return f.ID
				}
				id, foreign = save("a"), save("b")
			}
			var saves atomic.Int32
			var saved atomic.Value
			snapshot := func(dest string) error {
				db, err := sql.Open("sqlite", path)
				if err != nil {
					return err
				}
				defer db.Close()
				_, err = db.ExecContext(ctx, "VACUUM INTO ?", dest)
				return err
			}
			a := &Bots{config: uploads}
			a.config.SaveUpload = func(bot, name string, r io.Reader) (Attachment, error) {
				file, err := uploads.SaveUpload(bot, name, r)
				if err != nil {
					return Attachment{}, err
				}
				saved.Store(file.ID)
				if saves.Add(1) == 1 {
					if err = snapshot(interrupted); err == nil {
						err = snapshot(rebound)
					}
				}
				return file, err
			}
			instance := func() string {
				if version.Load() == 3 {
					return "other"
				}
				return "instance"
			}
			lookup := func(_ context.Context, bot, op string) (string, string, string, error) {
				if bot != "a" || op != spec.binding || version.Load() == 0 {
					return "", "", "", harness.ErrMediaDenied
				}
				if version.Load() == 3 {
					return instance(), "model", "1", nil
				}
				return instance(), "model", fmt.Sprint(version.Load()), nil
			}
			provider := func(_ context.Context, _, _, _ string) (ai.ProviderConfig, error) {
				return ai.ProviderConfig{ID: instance(), API: ai.APIOpenAIResponses, APIKey: "local", BaseURL: server.URL, Models: []string{"model"}, ModelConfigs: map[string]ai.ModelConfig{"model": {Operation: spec.op}}}, nil
			}
			cli := newCLITools()
			version.Store(0)
			if ext, images, resolve := a.mediaTools(ctx, "a", cli, lookup, provider); ext != nil || images != nil || resolve != nil {
				t.Fatal("unconfigured media")
			}
			version.Store(1)
			ext, images, resolve := a.mediaTools(ctx, "a", cli, lookup, provider)
			if ext == nil || len(ext.Tools) != 1 || ext.Tools[0].Name != spec.name || (images != nil) != (spec.op == ai.ImageGeneration || spec.op == ai.ImageEdit) {
				t.Fatal("unexpected operations")
			}
			if err := cli.compile(); err != nil {
				t.Fatal(err)
			}
			registry := harness.CreateRegistry()
			if err := registry.Install(ext); err != nil {
				t.Fatal(err)
			}
			store, err := sqlite.Open(ctx, path, sqlite.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close(context.WithoutCancel(ctx))
			models := ai.CreateModels()
			defer models.Close()
			chat := aitest.NewProvider(aitest.Config{ProviderID: "local", Models: []aitest.ModelDefinition{{ID: "chat"}}, TokensPerSecond: 10000})
			args := ai.JSONObject{}
			for _, k := range spec.required {
				args[k] = map[string]string{"text": "paint", "voice": "alloy", "uploadId": id}[k]
			}
			want := func() string {
				if spec.op == ai.Transcription {
					return "hello"
				}
				v, _ := saved.Load().(string)
				return v
			}
			var ordinary *Extension
			calls := []ai.AssistantContentBlock{aitest.ToolCall(spec.name, args, nil)}
			queued, ready := filepath.Join(dir, "queued.sqlite"), filepath.Join(dir, "ready.sqlite")
			if spec.op == ai.Transcription {
				capture := func(dest string) func(any) (any, error) {
					save := sync.OnceValue(func() error { return snapshot(dest) })
					return func(args any) (any, error) { return args, save() }
				}
				ext.Tools[0].PrepareArguments = capture(ready)
				first := &durable.ToolRegistration{Name: "first", Parameters: ai.JSONObject{"type": "object"}, ExecutionMode: durable.ToolSequential, PrepareArguments: capture(queued), Execute: func(context.Context, any, durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
					return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
				}}
				ordinary = &Extension{Name: "ordinary", Tools: []*durable.ToolRegistration{first}}
				if err := registry.Install(ordinary); err != nil {
					t.Fatal(err)
				}
				calls = append([]ai.AssistantContentBlock{aitest.ToolCall("first", ai.JSONObject{}, nil)}, calls...)
			}
			chat.SetResponses([]aitest.ResponseStep{
				aitest.AssistantMessage(calls, aitest.AssistantMessageOptions{StopReason: "toolUse"}),
				aitest.ResponseFactory(func(_ context.Context, tc ai.TranscriptContext, _ ai.StreamOptions, _ *ai.Model) (ai.AssistantMessage, error) {
					for _, m := range tc.Messages() {
						if tool, ok := m.(ai.ToolResultMessage); ok && ai.ContentText(tool.Content) == want() && want() != "" {
							return aitest.AssistantMessage("done", aitest.AssistantMessageOptions{}), nil
						}
					}
					t.Error("missing native media output")
					return aitest.AssistantMessage("failed", aitest.AssistantMessageOptions{}), nil
				})})
			models.SetProvider(chat.Provider())
			h, err := harness.OpenHarness(ctx, store, harness.Options{Models: models, Registry: registry, ResolveMedia: resolve})
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close(context.WithoutCancel(ctx))
			conv, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless}, Agent: &harness.AgentChange{Model: harness.SetTo(durable.ModelRef{Provider: "local", ModelID: "chat"})}})
			if err != nil {
				t.Fatal(err)
			}
			draft := durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("media"), RequestID: new("media-1")}
			sub, err := conv.Submit(ctx, draft)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = sub.Wait(ctx); err != nil {
				t.Fatal(err)
			}
			if spec.op != ai.Transcription {
				if err := snapshot(original); err != nil {
					t.Fatal(err)
				}
				nativeID := want()
				file, _, err := uploads.OpenUpload("a", nativeID)
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(file)
				_ = file.Close()
				if err != nil || spec.op == ai.SpeechSynthesis && string(data) != wav || spec.op != ai.SpeechSynthesis && !bytes.Equal(data, pixel.Bytes()) {
					t.Fatal("invalid upload")
				}
				for _, window := range []string{original, interrupted, rebound} {
					t.Run(filepath.Base(window), func(t *testing.T) {
						if window == rebound {
							version.Store(0)
							version.Store(2)
							defer version.Store(1)
						}
						outputs := restoredMediaOutputs(ctx, t, window, chat, harness.Options{Models: models, Registry: registry, ResolveMedia: resolve}, conv.ID(), draft, sub.ID())
						if len(outputs) != 1 || saves.Load() != 1 || requests.Load()-start != 1 {
							t.Fatalf("tool results=%d saves=%d HTTP=%d", len(outputs), saves.Load(), requests.Load()-start)
						}
						text := ai.ContentText(outputs[0].Content)
						if window == original && text != nativeID || window != original && (!outputs[0].IsError || strings.Contains(text, nativeID)) {
							t.Fatal("unexpected restored upload")
						}
					})
				}
			}
			attachTestOwner(ctx, t, a, path, conv.ID(), "a", store, h)
			catalog := cliCatalog{tools: cli}
			a.resources = map[string]*botResources{"a": {harness: h, cli: catalog}}
			meta := cliMetaTools{source: TaskContext{BotID: "a", ConversationID: int64(conv.ID())}, tools: catalog.selectTools([]*Extension{ext})}
			raw, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
			checkSearch := func(want bool) {
				result, err := meta.search(ctx, []byte(fmt.Sprintf(`{"query":%q}`, spec.name)))
				if err != nil {
					t.Fatal(err)
				}
				data, _ := json.Marshal(result)
				if bytes.Contains(data, []byte(spec.name)) != want {
					t.Fatalf("search: %s", data)
				}
			}
			checkSearch(true)
			if foreign != "" {
				args["uploadId"] = foreign
				bad, err := json.Marshal(args)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := meta.execute(ctx, spec.name, bad); err == nil || requests.Load()-start != 1 {
					t.Fatal("foreign upload accepted")
				}
				args["uploadId"] = id
			}
			call := []byte(fmt.Sprintf(`{"name":%q,"arguments":%s}`, spec.name, raw))
			bridge, err := NewCLIMCP(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			endpoint := httptest.NewServer(bridge)
			defer endpoint.Close()
			grant, stop := bridge.grant(ctx, meta.tools, meta.source, vault.Snapshot{}, "dex", endpoint.URL, t.TempDir(), "")
			defer stop()
			callCLI := func() string {
				t.Helper()
				request := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"call_tool","arguments":%s,"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"fixture","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}}}}
`, call)
				var output strings.Builder
				if err := cliproc.RunCLIMCPBridge(ctx, strings.NewReader(request), &output, endpoint.URL, grant.token); err != nil {
					t.Fatal(err)
				}
				return output.String()
			}
			if got := callCLI(); !strings.Contains(got, want()) || strings.Contains(got, `"isError":true`) {
				t.Fatalf("cli: %s", got)
			}
			args["baseURL"] = server.URL
			bad, _ := json.Marshal(args)
			if _, err := meta.execute(ctx, spec.name, bad); err == nil {
				t.Fatal("endpoint override")
			}
			meta.source.BotID = "b"
			if _, err := meta.execute(ctx, spec.name, raw); err == nil {
				t.Fatal("cross bot")
			}
			meta.source.BotID = "a"
			revoke.Store(true)
			if _, err := meta.call(ctx, call); err == nil {
				t.Fatal("returned media after revocation during HTTP")
			}
			for _, v := range []int32{0, 2} {
				version.Store(v)
				checkSearch(false)
				if got := callCLI(); !strings.Contains(got, `"isError":true`) {
					t.Fatalf("old cli grant: %s", got)
				}
				if _, ok := resolve(ctx, conv.ID(), 0, durable.ModelRef{Provider: "instance", ModelID: "model"}, spec.op); ok {
					t.Fatal("old native grant")
				}
			}
			if n := requests.Load() - start; n != 3 {
				t.Fatalf("requests=%d", n)
			}
			if spec.op == ai.SpeechSynthesis {
				version.Store(1)
				for _, size := range []int32{20, 21} {
					t.Run(fmt.Sprintf("%dMiB", size), func(t *testing.T) {
						speechSize.Store(size)
						before := requests.Load()
						out, err := meta.execute(ctx, spec.name, raw)
						if size == 20 {
							if err != nil || out == nil {
								t.Fatalf("20 MiB delivery: %v", err)
							}
							file, info, e := uploads.OpenUpload("a", want())
							if e != nil {
								t.Fatal(e)
							}
							_ = file.Close()
							if info.Size != 20<<20 {
								t.Fatal(info.Size)
							}
						} else if err == nil || out != nil || !strings.Contains(err.Error(), "20 MiB") {
							t.Errorf("oversize delivery: %v", err)
						}
						usage, e := conv.Usage(ctx)
						if _, ok := usage.Models["instance/model"]; e != nil || ok || requests.Load()-before != 1 {
							t.Fatalf("HTTP=%d usage=%v err=%v", requests.Load()-before, usage, e)
						}
					})
				}
			}
			if spec.op == ai.Transcription {
				meta.dataDir = dir
				for _, window := range []string{queued, ready} {
					for _, next := range []int32{3, 2, 1} {
						t.Run(fmt.Sprintf("%s-%d", filepath.Base(window), next), func(t *testing.T) {
							version.Store(next)
							before := requests.Load()
							copyPath := filepath.Join(t.TempDir(), "restart.sqlite")
							db, err := sql.Open("sqlite", window)
							if err != nil {
								t.Fatal(err)
							}
							defer db.Close()
							if _, err = db.ExecContext(ctx, "VACUUM INTO ?", copyPath); err != nil {
								t.Fatal(err)
							}
							fresh, _, resolve := a.mediaTools(ctx, "a", CLITools{}, lookup, provider)
							reg := harness.CreateRegistry()
							if err = reg.Install(fresh); err != nil {
								t.Fatal(err)
							}
							if err = reg.Install(ordinary); err != nil {
								t.Fatal(err)
							}
							outputs := restoredMediaOutputs(ctx, t, copyPath, chat, harness.Options{Models: models, Registry: reg, ResolveMedia: resolve}, conv.ID(), draft, sub.ID())
							if len(outputs) == 2 && outputs[0].ToolName == spec.name {
								outputs[0], outputs[1] = outputs[1], outputs[0]
							}
							if len(outputs) != 2 || outputs[0].IsError || ai.ContentText(outputs[0].Content) != "ok" {
								t.Fatalf("ordinary tool: %v", outputs)
							}
							got := requests.Load() - before
							if next != 1 && (got != 0 || !outputs[1].IsError) || next == 1 && (got != 1 || ai.ContentText(outputs[1].Content) != "hello") {
								t.Errorf("restored HTTP=%d failure=%v", got, outputs[1].IsError)
							}
						})
					}
				}
				for _, next := range []int32{1, 0, 2} {
					t.Run(fmt.Sprintf("script-%d", next), func(t *testing.T) {
						version.Store(1)
						before := requests.Load()
						waiting, release := make(chan struct{}), make(chan struct{})
						meta.tools["pause"] = cliMCPTool{native: &durable.ToolRegistration{Execute: func(ctx context.Context, _ any, _ durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
							close(waiting)
							select {
							case <-release:
							case <-ctx.Done():
								return durable.ToolExecutionResult{}, ctx.Err()
							}
							return durable.ToolExecutionResult{}, nil
						}}}
						go func() {
							select {
							case <-waiting:
								version.Store(next)
								close(release)
							case <-ctx.Done():
							}
						}()
						end := "return value"
						if next == 2 {
							end = "throw new Error(value)"
						}
						code, _ := json.Marshal(map[string]string{"code": fmt.Sprintf("const value=await tools.audio_transcribe(%s); text(value); await tools.pause({}); %s", raw, end)})
						result, err := meta.code(ctx, code)
						data, _ := json.Marshal(result)
						if requests.Load() != before+1 || version.Load() != next {
							t.Fatalf("pause not reached: %s %v", data, err)
						}
						if next == 1 {
							if err != nil || result.IsError || bytes.Count(data, []byte("hello")) != 2 {
								t.Fatalf("control: %s %v", data, err)
							}
						} else if result != nil || err == nil || strings.Contains(err.Error(), "hello") {
							t.Errorf("script delivered after grant change: %s %v", data, err)
						}
					})
				}
			}
		})
	}
}

func restoredMediaOutputs(ctx context.Context, t *testing.T, window string, chat *aitest.Provider, opts harness.Options, id durable.ConversationID, draft durable.SubmissionDraft, submission durable.SubmissionID) []ai.ToolResultMessage {
	t.Helper()
	reopened, err := sqlite.Open(ctx, window, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close(context.WithoutCancel(ctx))
	chat.SetResponses([]aitest.ResponseStep{aitest.AssistantMessage("done", aitest.AssistantMessageOptions{})})
	again, err := harness.OpenHarness(ctx, reopened, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close(context.WithoutCancel(ctx))
	c, err := again.Conversation(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := c.Submit(ctx, draft)
	if err != nil || retry.ID() != submission {
		t.Fatalf("retry: %v", err)
	}
	if _, err = retry.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := c.Entries(ctx, durable.EntryQuery{}, 20, nil)
	if err != nil {
		t.Fatal(err)
	}
	var outputs []ai.ToolResultMessage
	for _, entry := range rows.Items {
		for _, msg := range entry.Model {
			if tool, ok := msg.(ai.ToolResultMessage); ok {
				outputs = append(outputs, tool)
			}
		}
	}

	return outputs
}

func TestUserRevokedToolShadowsEarlierRegistration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var enabled atomic.Bool
	first := &durable.ToolRegistration{Name: "image_generate"}
	last := &durable.ToolRegistration{Name: first.Name, Available: func(context.Context) bool { return enabled.Load() }}
	extensions := []*Extension{{Name: "first", Tools: []*durable.ToolRegistration{first}}, {Name: "last", Tools: []*durable.ToolRegistration{last}}}
	registry := harness.CreateRegistry()
	cli := newCLITools()
	for _, ext := range extensions {
		if err := registry.Install(ext); err != nil {
			t.Fatal(err)
		}
		tool := ext.Tools[0]
		tool.Execute = func(context.Context, any, durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
			return durable.ToolExecutionResult{}, nil
		}
		cli.tools[tool] = cliMCPTool{native: tool}
	}
	if err := cli.compile(); err != nil {
		t.Fatal(err)
	}
	enabled.Store(true)
	meta := cliMetaTools{tools: (cliCatalog{tools: cli}).selectTools(extensions)}
	agent := func() durable.Agent { return harness.ResolveAgent(nil, registry.Snapshot(), durable.Settings{}, nil) }
	if a := agent(); len(a.Tools) != 1 || a.Tools[0] != last || len(a.Callable) != 1 {
		t.Fatal("missing replacement")
	}
	checkSearch := func(want bool) {
		result, err := meta.search(ctx, []byte(`{"query":"image_generate"}`))
		data, _ := json.Marshal(result)
		if err != nil || bytes.Contains(data, []byte(last.Name)) != want {
			t.Errorf("search visible=%v: %v", want, err)
		}
	}
	checkSearch(true)
	enabled.Store(false)
	checkSearch(false)
	if a := agent(); len(a.Tools)+len(a.Deferred)+len(a.Callable) != 0 {
		t.Error("revoked replacement still visible")
	}
	if _, err := meta.execute(ctx, last.Name, []byte("{}")); err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Errorf("old CLI grant: %v", err)
	}
}
