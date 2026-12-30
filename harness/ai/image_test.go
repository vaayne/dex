package ai_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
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
	"time"

	"github.com/vaayne/dex/harness/ai"
)

func samplePNG() []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func imageProvider(url, key string) ai.ProviderConfig {
	return ai.ProviderConfig{ID: "local", API: ai.APIOpenAIResponses, BaseURL: url + "/v1", APIKey: key, Models: []string{"art", "chat"}, ModelConfigs: map[string]ai.ModelConfig{"art": {Operation: ai.ImageGenerationAndEdit}}}
}

func TestImageInstances(t *testing.T) {
	for i, key := range []string{"local-first", "local-second"} {
		t.Run(fmt.Sprintf("instance-%d", i), func(t *testing.T) {
			t.Parallel()
			src := samplePNG()
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+key {
					t.Error("wrong method or instance")
				}
				switch r.URL.Path {
				case "/v1/images/generations":
					var fields map[string]string
					if json.UnmarshalRead(r.Body, &fields) != nil || fields["model"] != "art" || fields["prompt"] != "draw" {
						t.Error("generation request")
					}
				case "/v1/images/edits":
					f, h, err := r.FormFile("image")
					if err != nil {
						t.Error(err)
						return
					}
					defer f.Close()
					data, err := io.ReadAll(f)
					if err != nil || !bytes.Equal(data, src) || h.Header.Get("Content-Type") != "image/png" || r.FormValue("model") != "art" || r.FormValue("prompt") != "edit" {
						t.Error("edit request")
					}
				default:
					t.Error("wrong endpoint")
				}
				_, _ = fmt.Fprintf(w, `{"data":[{"b64_json":"%s"}]}`, base64.StdEncoding.EncodeToString(src))
			}))
			defer srv.Close()
			p := imageProvider(srv.URL, key)
			c := ai.NewCatalog(ai.CatalogOptions{Offline: true})
			if models := c.Provider(p).GetModels(); len(models) != 1 || models[0].ID != "chat" {
				t.Fatal("image model registered for chat")
			}
			out, err := p.GenerateImage(t.Context(), "art", "draw")
			if err != nil || out.Format != "png" || !bytes.Equal(out.Data, src) {
				t.Fatal(err)
			}
			edited, err := p.EditImage(t.Context(), "art", "edit", out.Data)
			if err != nil || edited.Format != "png" || calls.Load() != 2 {
				t.Fatal(err)
			}
			if _, err := png.Decode(bytes.NewReader(edited.Data)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestImageDirectory(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"demo":{"models":{
"art":{"type":"image","modalities":{"input":["text","image"],"output":["image"]}},
"draw":{"type":"image","modalities":{"input":["text"],"output":["image/png"]}},
"vision":{"modalities":{"input":["text","image"],"output":["text"]},"limit":{"context":2048}},
"jpeg":{"type":"image","modalities":{"input":["text"],"output":["image/jpeg"]}},
"missing":{"type":"image"},
"bad":{"type":"image","modalities":{"input":["text","image"],"output":["text"]}}
}}}`)
	}))
	defer s.Close()
	opts := ai.CatalogOptions{SourceURL: s.URL, CachePath: filepath.Join(t.TempDir(), "models.json")}
	c := ai.NewCatalog(opts)
	if !c.SyncIfStale(t.Context()) {
		t.Fatal("refresh")
	}
	opts.Offline = true
	for _, cat := range []*ai.Catalog{c, ai.NewCatalog(opts)} {
		for _, id := range []string{"jpeg", "missing", "bad", "art", "draw"} {
			if model, ok := cat.ResolveModel(id, ai.ModelOptions{DirectoryID: "demo"}); ok || model != nil {
				t.Errorf("%s resolved as chat", id)
			}
		}
		m := cat.ImageModels("demo")
		if len(m) != 2 || m["art"].Operation != ai.ImageGenerationAndEdit || m["draw"].Operation != ai.ImageGeneration || len(cat.Models("demo")) != 1 {
			t.Fatal(m)
		}
	}
}

func ExampleProviderConfig_GenerateImage() {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"data":[{"b64_json":"%s"}]}`, base64.StdEncoding.EncodeToString(samplePNG()))
	}))
	defer server.Close()
	p := ai.ProviderConfig{API: ai.APIOpenAICompletions, BaseURL: server.URL + "/v1", APIKey: "example", ModelConfigs: map[string]ai.ModelConfig{"art": {Operation: ai.ImageGenerationAndEdit}}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	original, err := p.GenerateImage(ctx, "art", "Draw a circle")
	if err != nil {
		panic(err)
	}
	edited, err := p.EditImage(ctx, "art", "Make it blue", original.Data)
	if err != nil {
		panic(err)
	}
	fmt.Println(edited.Format)
	// Output: png
}

func TestImageInputRejectedBeforeSend(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer s.Close()
	p := imageProvider(s.URL, "local")
	ctx := t.Context()
	src := samplePNG()
	for _, bad := range [][]byte{nil, []byte("text"), src[:len(src)-1], make([]byte, 16<<20+1)} {
		if _, err := p.EditImage(ctx, "art", "draw", bad); err == nil {
			t.Fatal("accepted invalid input")
		}
	}
	for _, prompt := range []string{" ", strings.Repeat("x", 32001)} {
		if _, err := p.GenerateImage(ctx, "art", prompt); err == nil {
			t.Fatal("accepted invalid prompt")
		}
	}
	p.ModelConfigs["art"] = ai.ModelConfig{Operation: ai.ImageGeneration}
	if _, err := p.EditImage(ctx, "art", "edit", src); err == nil {
		t.Fatal("unexpected edit")
	}
	p.ModelConfigs["art"] = ai.ModelConfig{Operation: ai.ImageEdit}
	if _, err := p.GenerateImage(ctx, "art", "draw"); err == nil {
		t.Fatal("unexpected generation")
	}
	p.BaseURL += "#"
	if _, err := p.EditImage(ctx, "art", "edit", src); err == nil || calls.Load() != 0 {
		t.Error("empty fragment allowed upload")
	}
	p.BaseURL = s.URL + "/v1"
	p.API = ai.APIAnthropicMessages
	if _, err := p.EditImage(ctx, "art", "edit", src); err == nil || calls.Load() != 0 {
		t.Fatal("unexpected request")
	}
}

func TestImageResponseErrors(t *testing.T) {
	src := samplePNG()
	for _, tc := range []struct {
		name string
		code int
		body string
	}{
		{"redirect", 307, ""},
		{"rejection", 401, "private"},
		{"upstream", 503, "private"},
		{"multiple", 200, fmt.Sprintf(`{"data":[{"b64_json":"%[1]s"},{"b64_json":"%[1]s"}]}`, base64.StdEncoding.EncodeToString(src))},
		{"empty", 200, `{"data":[]}`},
		{"truncated", 200, `{"data":[`},
		{"bad base64", 200, `{"data":[{"b64_json":"!"}]}`},
		{"bad png", 200, fmt.Sprintf(`{"data":[{"b64_json":"%s"}]}`, base64.StdEncoding.EncodeToString(src[:len(src)-1]))},
		{"url", 200, `{"data":[{"url":"http://%s/private"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) > 1 {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Location", "/private")
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, strings.ReplaceAll(tc.body, "%s", r.Host))
			}))
			defer s.Close()
			p := imageProvider(s.URL, "private")
			out, err := p.GenerateImage(t.Context(), "art", "private")
			if err == nil || strings.Contains(err.Error(), "private") || len(out.Data) != 0 || calls.Load() != 1 {
				t.Fatal("failed to reject safely")
			}
			if tc.name == "url" && !strings.Contains(err.Error(), "URL") {
				t.Fatal("missing URL error")
			}
		})
	}
}

func TestImageCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		cancel()
		<-r.Context().Done()
	}))
	defer s.Close()
	_, err := imageProvider(s.URL, "local").GenerateImage(ctx, "art", "draw")
	if !errors.Is(err, context.Canceled) || !errors.Is(err, ai.ErrImageOutcomeUnknown) {
		t.Fatal(err)
	}
}
