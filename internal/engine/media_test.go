package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"uuid"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
	"github.com/vaayne/dex/internal/cliproc"
	"github.com/vaayne/dex/internal/vault"
)

func TestUserMediaGrants(t *testing.T) {
	ctx := t.Context()
	var pixel bytes.Buffer
	if err := png.Encode(&pixel, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	const wav = "RIFF\x26\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x80\x3e\x00\x00\x02\x00\x10\x00data\x02\x00\x00\x00\x01\x00"
	var requests atomic.Int32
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
			_, _ = io.WriteString(w, wav)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	for _, spec := range mediaOperations {
		t.Run(spec.name, func(t *testing.T) {
			start := requests.Load()
			id := uuid.NewV7().String()
			a := &Bots{config: Config{
				OpenUpload: func(bot, upload string) (io.ReadCloser, Attachment, error) {
					if bot != "a" || upload != id {
						return nil, Attachment{}, harness.ErrMediaDenied
					}
					data := pixel.String()
					if spec.op == ai.Transcription {
						data = wav
					}
					return io.NopCloser(strings.NewReader(data)), Attachment{}, nil
				},
				SaveUpload: func(bot, name string, r io.Reader) (Attachment, error) {
					data, err := io.ReadAll(r)
					valid := name == "image.png" && bytes.Equal(data, pixel.Bytes()) || name == "speech.wav" && string(data) == wav
					if bot != "a" || err != nil || !valid {
						return Attachment{}, harness.ErrMediaDenied
					}
					return Attachment{ID: id}, nil
				}}}
			lookup := func(_ context.Context, bot, op string) (string, string, string, error) {
				if bot != "a" || op != spec.binding || version.Load() == 0 {
					return "", "", "", harness.ErrMediaDenied
				}
				return "instance", "model", fmt.Sprint(version.Load()), nil
			}
			provider := func(_ context.Context, _, _, _ string) (ai.ProviderConfig, error) {
				return ai.ProviderConfig{ID: "instance", API: ai.APIOpenAIResponses, APIKey: "local", BaseURL: server.URL, Models: []string{"model"}, ModelConfigs: map[string]ai.ModelConfig{"model": {Operation: spec.op}}}, nil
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
			store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "media.sqlite"), sqlite.Options{})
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
			want := id
			if spec.op == ai.Transcription {
				want = "hello"
			}
			chat.SetResponses([]aitest.ResponseStep{
				aitest.AssistantMessage([]ai.AssistantContentBlock{aitest.ToolCall(spec.name, args, nil)}, aitest.AssistantMessageOptions{StopReason: "toolUse"}),
				aitest.ResponseFactory(func(_ context.Context, tc ai.TranscriptContext, _ ai.StreamOptions, _ *ai.Model) (ai.AssistantMessage, error) {
					for _, m := range tc.Messages() {
						if tool, ok := m.(ai.ToolResultMessage); ok && ai.ContentText(tool.Content) == want {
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
			sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("media")})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = sub.Wait(ctx); err != nil {
				t.Fatal(err)
			}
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
			if got := callCLI(); !strings.Contains(got, want) || strings.Contains(got, `"isError":true`) {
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
		})
	}
}
