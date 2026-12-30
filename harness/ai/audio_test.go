package ai_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vaayne/dex/harness/ai"
)

// One mono PCM sample at 8 kHz.
const wav = "RIFF\x26\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x80\x3e\x00\x00\x02\x00\x10\x00data\x02\x00\x00\x00\x01\x00"

func audioProvider(base, key string) ai.ProviderConfig {
	return ai.ProviderConfig{ID: key, API: ai.APIOpenAICompletions, BaseURL: base + "/v1", APIKey: key, Models: []string{"listen", "say", "chat"}, ModelConfigs: map[string]ai.ModelConfig{"listen": {Operation: ai.Transcription}, "say": {Operation: ai.SpeechSynthesis}}}
}

func TestAudioInstances(t *testing.T) {
	for _, key := range []string{"local-one", "local-two"} {
		t.Run(key, func(t *testing.T) {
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
