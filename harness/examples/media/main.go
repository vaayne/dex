// Command media runs a local Agent Loop with consent for one media workflow.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json/v2"
	"errors"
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

// Each WAV contains one signed 16-bit mono sample at 8 kHz.
const wavHeader = "RIFF\x26\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x80\x3e\x00\x00\x02\x00\x10\x00data\x02\x00\x00\x00"
const clip = wavHeader + "\x01\x00"
const speechWAV = wavHeader + "\x34\x12"

func pixelPNG(pixel color.RGBA) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.SetRGBA(0, 0, pixel)
	var buf bytes.Buffer
	err := png.Encode(&buf, img)
	return buf.Bytes(), err
}

func uploaded(r *http.Request, field string, want []byte) bool {
	f, _, err := r.FormFile(field)
	if err != nil {
		return false
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	return err == nil && bytes.Equal(data, want)
}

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
	generated, err := pixelPNG(color.RGBA{R: 255, A: 255})
	if err != nil {
		return err
	}
	edited, err := pixelPNG(color.RGBA{B: 255, A: 255})
	if err != nil {
		return err
	}
	calls := map[string]*atomic.Int32{
		"/images/generations": {}, "/images/edits": {}, "/audio/transcriptions": {}, "/audio/speech": {},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := calls[r.URL.Path]
		if count == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		count.Add(1)
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/images/generations", "/images/edits":
			data := generated
			if r.URL.Path == "/images/edits" {
				if !uploaded(r, "image", generated) || r.FormValue("model") != "art" || r.FormValue("prompt") != "blue" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				data = edited
			} else {
				var req map[string]string
				if json.UnmarshalRead(r.Body, &req) != nil || req["model"] != "art" || req["prompt"] != "cat" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
			}
			fmt.Fprintf(w, `{"data":[{"b64_json":"%s"}],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}`, base64.StdEncoding.EncodeToString(data))
		case "/audio/transcriptions":
			if !uploaded(r, "file", []byte(clip)) || r.FormValue("model") != "listen" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fmt.Fprint(w, `{"text":"hello","usage":{"type":"duration","seconds":1}}`)
		case "/audio/speech":
			var req map[string]string
			if json.UnmarshalRead(r.Body, &req) != nil || req["input"] != "hello" || req["model"] != "say" || req["voice"] != "alloy" || req["response_format"] != "wav" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, speechWAV)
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
		for _, message := range req.Messages {
			if _, ok := message.(ai.AssistantMessage); ok {
				return &req, nil
			}
		}
		text, err := api.Media(ctx, "listen", durable.ModelRef{Provider: "local", ModelID: "listen"}, durable.MediaInput{Operation: ai.Transcription, Data: []byte(clip)})
		if err != nil {
			return nil, err
		}
		speech, err := api.Media(ctx, "say", durable.ModelRef{Provider: "local", ModelID: "say"}, durable.MediaInput{Operation: ai.SpeechSynthesis, Text: text.Transcript, Voice: "alloy"})
		if err != nil {
			return nil, err
		}
		audio := speech.Audio.Data
		if speech.Audio.Format != "wav" || len(audio) != len(wavHeader)+2 || !bytes.HasPrefix(audio, []byte(wavHeader)) || binary.LittleEndian.Uint16(audio[len(wavHeader):]) != 0x1234 {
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
	for path, counter := range calls {
		if n := counter.Load(); n != 1 {
			return fmt.Errorf("%s received %d requests, want 1", path, n)
		}
	}
	select {
	case result := <-seen:
		_, payload, _ := strings.CutLast(result, "\n")
		data, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			return err
		}
		decoded, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return err
		}
		if decoded.Bounds() != image.Rect(0, 0, 1, 1) || color.RGBAModel.Convert(decoded.At(0, 0)) != (color.RGBA{B: 255, A: 255}) {
			return errors.New("expected the edited blue pixel")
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
