package ai_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/ai"
)

// One mono PCM sample at 8 kHz.
const wav = "RIFF\x26\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x80\x3e\x00\x00\x02\x00\x10\x00data\x02\x00\x00\x00\x01\x00"

func audioProvider(base, key string) ai.ProviderConfig {
	return ai.ProviderConfig{
		ID: "local", API: ai.APIOpenAICompletions, BaseURL: base + "/v1", APIKey: key,
		Models:       []string{"listen", "say", "chat"},
		ModelConfigs: map[string]ai.ModelConfig{"listen": {Operation: ai.Transcription}, "say": {Operation: ai.SpeechSynthesis}},
	}
}

func TestAudioInstances(t *testing.T) {
	for i, key := range []string{"local-one", "local-two"} {
		t.Run(fmt.Sprintf("instance-%d", i+1), func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+key {
					t.Error("wrong instance or method")
				}
				switch r.URL.Path {
				case "/v1/audio/transcriptions":
					f, h, err := r.FormFile("file")
					if err != nil {
						t.Error(err)
						return
					}
					defer f.Close()
					data, err := io.ReadAll(f)
					if err != nil || h.Filename != "sample.wav" || !bytes.Equal(data, []byte(wav)) || r.FormValue("language") != "zh" || r.FormValue("model") != "listen" {
						t.Error("wrong transcription request")
					}
					_, _ = io.WriteString(w, `{"text":" 你好 "}`)
				case "/v1/audio/speech":
					var fields map[string]string
					if json.UnmarshalRead(r.Body, &fields) != nil || fields["model"] != "say" || fields["voice"] != "alloy" || fields["input"] != "你好" || fields["response_format"] != "wav" {
						t.Error("wrong synthesis request")
					}
					_, _ = io.WriteString(w, wav)
				default:
					t.Error("unexpected endpoint")
				}
			}))
			defer srv.Close()
			p := audioProvider(srv.URL, key)
			c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
			if models := c.Provider(p).GetModels(); len(models) != 1 || models[0].ID != "chat" {
				t.Fatal("audio in chat")
			}
			s, err := p.Transcribe(t.Context(), "listen", ai.TranscriptionInput{Name: "sample.wav", Language: "zh", Audio: strings.NewReader(wav)})
			if s != "你好" || err != nil {
				t.Fatal(s, err)
			}
			out, err := p.Synthesize(t.Context(), "say", "你好", "alloy")
			if err != nil || out.Format != "wav" || string(out.Data) != wav {
				t.Fatal(err)
			}
		})
	}
}

func TestAudioCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := audioProvider("http://127.0.0.1", "private").Synthesize(ctx, "say", "hi", "voice")
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestAudioCancelWhileWaitingForResponse(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		cancel()
		<-r.Context().Done()
	}))
	defer srv.Close()
	_, err := audioProvider(srv.URL, "local").Transcribe(ctx, "listen", ai.TranscriptionInput{Name: "sample.wav", Audio: strings.NewReader(wav)})
	if !errors.Is(err, context.Canceled) || !errors.Is(err, ai.ErrAudioOutcomeUnknown) {
		t.Fatal(err)
	}
}

func TestAudioRejectsBeforeSending(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unexpected upload") }))
	defer srv.Close()
	p := audioProvider(srv.URL, "local")
	for _, tc := range []struct{ model, text, voice string }{
		{"say", "", "voice"},
		{"say", "hi", " "},
		{"say", strings.Repeat("a", 4097), "voice"},
		{"listen", "hi", "voice"},
		{"chat", "hi", "voice"},
	} {
		if _, err := p.Synthesize(t.Context(), tc.model, tc.text, tc.voice); err == nil {
			t.Error("accepted invalid synthesis")
		}
	}
	for _, data := range []string{"", wav} {
		if _, err := p.Transcribe(t.Context(), "listen", ai.TranscriptionInput{Name: "test.wav", Audio: strings.NewReader(data), MaxBytes: 4}); err == nil {
			t.Error("accepted invalid upload")
		}
	}
	p.API = ai.APIAnthropicMessages
	if _, err := p.Synthesize(t.Context(), "say", "hi", "voice"); err == nil {
		t.Fatal("unsupported protocol")
	}
}

func TestAudioFailures(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		unknown bool
	}{
		{"redirect", 307, "", false},
		{"denied", 401, "private", false},
		{"provider", 503, "private", true},
		{"short", 200, "private", true},
		{"invalid", 200, "private", false},
		{"cut WAV", 200, wav[:44], false},
		{"empty", 200, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) > 2 || r.URL.Path == "/other" {
					t.Error("retry or redirect")
					return
				}
				w.Header().Set("Location", "/other")
				if tc.name == "short" {
					w.Header().Set("Content-Length", "100")
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			p := audioProvider(srv.URL, "private")
			p.API = ai.APIOpenAIResponses
			_, a := p.Synthesize(t.Context(), "say", "hi", "voice")
			_, b := p.Transcribe(t.Context(), "listen", ai.TranscriptionInput{Name: "sample.wav", Audio: strings.NewReader(wav)})
			for _, err := range []error{a, b} {
				if err == nil || strings.Contains(err.Error(), "private") || errors.Is(err, ai.ErrAudioOutcomeUnknown) != tc.unknown {
					t.Fatalf("unexpected result %v", err)
				}
			}
			if calls.Load() != 2 {
				t.Fatalf("calls %d", calls.Load())
			}
		})
	}
}

func TestAudioCatalogAndConfig(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"demo":{"models":{
"whisper-large-v3":{"type":"transcription","modalities":{"input":["audio"],"output":["text"]},"limit":{"context":2048}},
"canopylabs/orpheus-v1-english":{"type":"speech","modalities":{"input":["text"],"output":["audio"]},"limit":{"context":2048}},
"chat":{"modalities":{"input":["text","audio","image"],"output":["text","audio"]},"limit":{"context":2048}}
}}}`)
	}))
	defer srv.Close()
	opts := ai.CatalogOptions{SourceURL: srv.URL, CachePath: filepath.Join(t.TempDir(), "models.json")}
	c := ai.NewCatalog(opts)
	if !c.SyncIfStale(t.Context()) {
		t.Fatal("refresh failed")
	}
	opts.Offline = true
	for _, catalog := range []*ai.Catalog{c, ai.NewCatalog(opts)} {
		audio := catalog.AudioModels("demo")
		if len(audio) != 2 || audio["whisper-large-v3"].Operation != ai.Transcription || audio["canopylabs/orpheus-v1-english"].Operation != ai.SpeechSynthesis {
			t.Fatal(audio)
		}
		delete(audio, "whisper-large-v3")
		if len(catalog.AudioModels("demo")) != 2 {
			t.Fatal("shared audio config")
		}
		models := catalog.Models("demo")
		if len(models) != 1 || !models["chat"].AudioInput || !models["chat"].AudioOutput || !slices.Equal(models["chat"].Input, []string{"text", "image"}) {
			t.Fatal(models)
		}
	}
	p := audioProvider(srv.URL, "local")
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var saved ai.ProviderConfig
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.ModelConfigs) != 2 || saved.APIKey != "" {
		t.Fatal("invalid configuration round trip")
	}
	for id, cfg := range saved.ModelConfigs {
		if ai.ValidateModelConfig(cfg) != nil || cfg.Operation != p.ModelConfigs[id].Operation {
			t.Fatal("lost model operation")
		}
	}
	for _, cfg := range []ai.ModelConfig{{Operation: "unknown"}, {Operation: ai.SpeechSynthesis, Input: []string{"text"}}} {
		if ai.ValidateModelConfig(cfg) == nil {
			t.Fatal("invalid operation accepted")
		}
	}
}

func ExampleProviderConfig_Transcribe() {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/audio/speech" {
			_, _ = io.WriteString(w, wav)
			return
		}
		_, _ = io.WriteString(w, `{"text":"hello"}`)
	}))
	defer server.Close()

	p := ai.ProviderConfig{
		API: ai.APIOpenAICompletions, BaseURL: server.URL + "/v1",
		ModelConfigs: map[string]ai.ModelConfig{
			"listener": {Operation: ai.Transcription},
			"speaker":  {Operation: ai.SpeechSynthesis},
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	text, err := p.Transcribe(ctx, "listener", ai.TranscriptionInput{Name: "hello.wav", Audio: strings.NewReader(wav)})
	if err != nil {
		panic(err)
	}
	audio, err := p.Synthesize(ctx, "speaker", text, "alloy")
	if err != nil {
		panic(err)
	}
	fmt.Println(text, audio.Format, len(audio.Data))
	// Output: hello wav 46
}

func TestAudioOperationsStayOutOfChatDiscovery(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"listen"},{"id":"chat","context_window":4096},{"id":"say"}]}`)
	}))
	defer server.Close()
	p := audioProvider(server.URL, "synthetic")
	c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
	for id, cfg := range p.ModelConfigs {
		if m, matched := c.ResolveModel(id, ai.ModelOptions{ProviderID: p.ID, API: p.API, BaseURL: p.BaseURL, Override: &cfg}); m != nil || matched {
			t.Fatalf("resolved %s as chat", id)
		}
	}
	models, matched, err := c.Discover(t.Context(), p)
	if err != nil || len(models) != 1 || models[0].ID != "chat" || len(matched) != 1 || !matched[0] {
		t.Fatalf("discovery=%v matched=%v err=%v", models, matched, err)
	}
}

func TestDirectoryAudioCannotFallBackToChat(t *testing.T) {
	const id = "whisper-large-v3"
	var discoveryCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			discoveryCalls.Add(1)
			_, _ = io.WriteString(w, `{"data":[{"id":"whisper-large-v3"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{
 "groq":{"npm":"@ai-sdk/groq","models":{
 "whisper-large-v3":{"canonical_model_id":"shared/whisper-large-v3","type":"transcription","modalities":{"input":["audio"],"output":["text"]}},
 "chat":{"limit":{"context":4096}}}},
 "other":{"models":{"whisper-large-v3":{"canonical_model_id":"shared/whisper-large-v3","type":"chat","modalities":{"input":["text"],"output":["text"]},"limit":{"context":8192}}}}
 }`)
	}))
	defer server.Close()
	opts := ai.CatalogOptions{SourceURL: server.URL, CachePath: filepath.Join(t.TempDir(), "catalog.json")}
	initial := ai.NewCatalog(opts)
	if !initial.SyncIfStale(t.Context()) {
		t.Fatal("catalog refresh failed")
	}
	opts.Offline = true
	for _, c := range []*ai.Catalog{initial, ai.NewCatalog(opts)} {
		p := ai.ProviderConfig{ID: "account", DirectoryID: "groq", BaseURL: server.URL + "/v1", API: ai.APIOpenAICompletions, APIKey: "synthetic", Models: []string{id, "chat"}}
		if c.AudioModels("groq")[id].Operation != ai.Transcription || c.AudioModels("other")[id].Operation != "" {
			t.Error("shared canonical ID changed the provider's operation")
		}
		if m, ok := c.ResolveModel(id, ai.ModelOptions{ProviderID: p.ID, DirectoryID: p.DirectoryID}); m != nil || ok {
			t.Error("audio resolved as chat")
		}
		if m, ok := c.Model("groq", id); m != nil || ok {
			t.Error("directory selected audio as chat")
		}
		if _, ok := c.ModelsByProvider()["groq"][id]; ok {
			t.Error("audio in chat snapshot")
		}
		if list := c.Provider(p).GetModels(); len(list) != 1 || list[0].ID != "chat" {
			t.Error("audio in explicit model list")
		}
		reg := ai.CreateModels()
		c.RegisterBuiltins(reg, map[string][]string{"groq": p.Models}, map[string]string{"groq": "synthetic"}, nil)
		if reg.GetModel("groq", id) != nil || reg.GetModel("groq", "chat") == nil {
			t.Error("incorrect built-in registration")
		}
		reg.Close()
		before := discoveryCalls.Load()
		if _, _, err := c.Discover(t.Context(), p); err == nil || discoveryCalls.Load() != before {
			t.Fatal("directory connection triggered endpoint discovery")
		}
		if m, ok := c.ResolveModel(id, ai.ModelOptions{ProviderID: p.ID, DirectoryID: "other"}); !ok || m == nil || m.Capabilities.ContextWindow != 8192 {
			t.Error("blocked another directory's chat model")
		}
		p.DirectoryID = ""
		p.ID = "groq"
		if list, _, err := c.Discover(t.Context(), p); err != nil || len(list) != 1 || list[0].ID != id {
			t.Fatalf("blocked independent endpoint: %v", err)
		}
	}
}
