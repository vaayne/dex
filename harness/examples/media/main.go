// Command media runs a local Agent Loop with consent for one media workflow.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	"github.com/vaayne/dex/harness/codemode"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
	"github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/harness/env/node"
)

const wav = "RIFF\x26\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x80\x3e\x00\x00\x02\x00\x10\x00data\x02\x00\x00\x00\x01\x00"

func main() {
	if err := run(); err != nil {
		panic(err)
	}
	fmt.Println("PNG generated and edited, speech transcribed and synthesized")
}

func run() error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "media-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	var sample bytes.Buffer
	if err := png.Encode(&sample, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		return err
	}
	encoded := base64.StdEncoding.EncodeToString(sample.Bytes())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/images/edits":
			f, _, err := r.FormFile("image")
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer f.Close()
			data, err := io.ReadAll(f)
			if err != nil || !bytes.Equal(data, sample.Bytes()) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fallthrough
		case "/images/generations":
			fmt.Fprintf(w, `{"data":[{"b64_json":"%s"}],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}`, encoded)
		case "/audio/transcriptions":
			fmt.Fprint(w, `{"text":"hello","usage":{"type":"duration","seconds":1}}`)
		case "/audio/speech":
			body, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Contains(body, []byte(`"input":"hello"`)) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, wav)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	p := ai.ProviderConfig{ID: "local", API: ai.APIOpenAICompletions, BaseURL: srv.URL, APIKey: "sample", Models: []string{"art", "listen", "say"}, ModelConfigs: map[string]ai.ModelConfig{"art": {Operation: ai.ImageGenerationAndEdit}, "listen": {Operation: ai.Transcription}, "say": {Operation: ai.SpeechSynthesis}}}
	reg := harness.CreateRegistry()
	sandbox, err := codemode.NewSandbox(codemode.SandboxOptions{})
	if err != nil {
		return err
	}
	defer sandbox.Close()
	if err := reg.Install(codemode.CreateExtension(codemode.ToolOptions{Sandbox: sandbox, GenerateImages: codemode.GenerateImages})); err != nil {
		return err
	}
	// The host controls the clip and voice. The script cannot select a file.
	hook := &harness.GenerationHooks{BeforeRequest: func(ctx context.Context, req harness.GenerationRequest, api harness.HookAPI) (*harness.GenerationRequest, error) {
		if len(req.Messages) != 1 {
			return &req, nil
		}
		text, err := api.Media(ctx, "listen", durable.ModelRef{Provider: "local", ModelID: "listen"}, durable.MediaInput{Operation: ai.Transcription, Data: []byte(wav)})
		if err != nil {
			return nil, err
		}
		speech, err := api.Media(ctx, "say", durable.ModelRef{Provider: "local", ModelID: "say"}, durable.MediaInput{Operation: ai.SpeechSynthesis, Text: text.Transcript, Voice: "alloy"})
		if err != nil {
			return nil, err
		}
		if string(speech.Audio.Data) != wav {
			return nil, errors.New("wrong PCM sample")
		}
		return &req, nil
	}}
	if err := reg.Install(&durable.Extension{Name: "voice", Hooks: []durable.HookRegistration{harness.Hook(harness.GenerationTask, hook)}}); err != nil {
		return err
	}
	source := `const m={provider:"local",id:"art"};
 const first=await models.generateImages(m,{input:[{type:"text",text:"cat"}]});
 const edit=await models.generateImages(m,{input:[first.output[0],{type:"text",text:"blue"}]});
 return edit.output[0].data;`
	models := ai.CreateModels()
	defer models.Close()
	chat := aitest.NewProvider(aitest.Config{ProviderID: "faux", Models: []aitest.ModelDefinition{{ID: "chat"}}, TokensPerSecond: 10000})
	seen := make(chan string, 1)
	chat.SetResponses([]aitest.ResponseStep{
		aitest.AssistantMessage([]ai.AssistantContentBlock{aitest.ToolCall("codemode", ai.JSONObject{"code": source}, &aitest.ToolCallOptions{ID: "script"})}, aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonToolUse)}),
		aitest.ResponseFactory(func(_ context.Context, tc ai.TranscriptContext, _ ai.StreamOptions, _ *ai.Model) (ai.AssistantMessage, error) {
			for _, m := range tc.Messages() {
				if tool, ok := m.(ai.ToolResultMessage); ok {
					seen <- ai.ContentText(tool.Content)
				}
			}
			return aitest.AssistantMessage("done", aitest.AssistantMessageOptions{}), nil
		}),
	})
	models.SetProvider(chat.Provider())
	db, err := sqlite.Open(ctx, filepath.Join(dir, "state.db"), sqlite.Options{})
	if err != nil {
		return err
	}
	defer db.Close(context.Background())
	h, err := harness.OpenHarness(ctx, db, harness.Options{Registry: reg, Models: models, Env: func(context.Context, harness.EnvTarget) (env.ExecutionEnv, error) {
		return node.NewNodeExecutionEnv(node.ExecutionEnvOptions{Cwd: dir}), nil
	}, ResolveMedia: func(_ context.Context, _ durable.ConversationID, _ durable.TaskID, ref durable.ModelRef, _ ai.Operation) (ai.ProviderConfig, bool) {
		return p, ref.Provider == p.ID
	}})
	if err != nil {
		return err
	}
	defer h.Close(context.Background())
	conv, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless}, Agent: &harness.AgentChange{Model: harness.SetTo(durable.ModelRef{Provider: "faux", ModelID: "chat"})}})
	if err != nil {
		return err
	}
	sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("illustrate")})
	if err != nil {
		return err
	}
	receipt, err := sub.Wait(ctx)
	if err != nil || receipt.Status != durable.SubmissionDone {
		return fmt.Errorf("submission %v: %w", receipt, err)
	}
	select {
	case result := <-seen:
		_, payload, _ := strings.CutLast(result, "\n")
		data, err := base64.StdEncoding.DecodeString(payload)
		if err != nil || !bytes.Equal(data, sample.Bytes()) {
			return fmt.Errorf("unexpected script output %q", result)
		}
	default:
		return errors.New("missing image")
	}
	usage, err := conv.Usage(ctx)
	if err != nil {
		return err
	}
	if usage.Models["local/art"].TotalTokens != 10 {
		return fmt.Errorf("wrong usage %+v", usage)
	}
	return nil
}
