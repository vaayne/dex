package harness_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness/durable/storage/sqlite"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

func TestMediaDisabled(t *testing.T) {
	h := taskDatabase(t.Context(), t, t.TempDir()+"/db", harness.CreateRegistry())
	_, err := h.Media(t.Context(), durable.ModelRef{Provider: "local", ModelID: "art"}, durable.MediaInput{Operation: ai.ImageGeneration, Text: "cat"})
	if !errors.Is(err, harness.ErrMediaDenied) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = h.Media(ctx, durable.ModelRef{}, durable.MediaInput{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func mediaHarness(ctx context.Context, t *testing.T, path string, options harness.Options) harness.Harness {
	t.Helper()
	db, err := sqlite.Open(ctx, path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close(context.WithoutCancel(ctx)) })
	h, err := harness.OpenHarness(ctx, db, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.Close(context.WithoutCancel(ctx)); err != nil {
			t.Error(err)
		}
	})
	return h
}

func TestMediaRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var calls atomic.Int32
	var deny atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.Header.Get("Authorization") {
		case "Bearer one-key":
			fmt.Fprint(w, `{"text":"one","usage":{"input_tokens":4,"output_tokens":1,"total_tokens":5}}`)
		case "Bearer two-key":
			fmt.Fprint(w, `{"text":"two","usage":{"cost":0.125}}`)
		default:
			t.Error("unexpected credentials")
		}
	}))
	defer srv.Close()
	opts := harness.Options{Registry: harness.CreateRegistry(), ResolveMedia: func(_ context.Context, _ durable.ConversationID, _ durable.TaskID, ref durable.ModelRef, _ ai.Operation) (ai.ProviderConfig, bool) {
		return ai.ProviderConfig{ID: ref.Provider, API: ai.APIOpenAICompletions, BaseURL: srv.URL, APIKey: ref.Provider + "-key", Models: []string{"listen"}, ModelConfigs: map[string]ai.ModelConfig{"listen": {Operation: ai.Transcription}}}, !deny.Load()
	}}
	saved := make(chan struct{})
	task := &harness.TaskDefinition{Name: "media", Revision: 1, Start: func(any) (durable.JSONObject, error) { return durable.JSONObject{"phase": "listen"}, nil }, Phases: map[string]harness.TaskPhase{
		"listen": func(ctx context.Context, record durable.RawTask, rt harness.TaskRuntime) (harness.TaskChange, error) {
			for i, c := range []struct{ step, instance, input string }{
				{"a", "one", "private input"}, {"b", "one", "private input"}, {"a", "one", "other"}, {"a", "two", "private input"},
			} {
				ref := durable.ModelRef{Provider: c.instance, ModelID: "listen"}
				in := durable.MediaInput{Operation: ai.Transcription, Data: []byte(c.input)}
				if i == 0 && record.Restarts > 0 {
					deny.Store(true)
					if _, err := rt.Media(ctx, c.step, ref, in); !errors.Is(err, harness.ErrMediaDenied) {
						return nil, errors.New("revoked replay allowed")
					}
					deny.Store(false)
				}
				result, err := rt.Media(ctx, c.step, ref, in)
				if err != nil {
					return nil, err
				}
				if result.Transcript != c.instance {
					return nil, errors.New("wrong transcript")
				}
				if i == 0 && record.Restarts == 0 {
					close(saved)
					<-ctx.Done()
					return nil, ctx.Err()
				}
			}
			return complete("ok"), nil
		},
	}}
	if err := opts.Registry.Install(&durable.Extension{Name: "listen", Tasks: []durable.AnyTask{task}}); err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/db"
	h := mediaHarness(ctx, t, path, opts)
	id := startCustom(ctx, t, h, task)
	h.Resume()
	select {
	case <-saved:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := h.Close(ctx); err != nil {
		t.Fatal(err)
	}
	h = mediaHarness(ctx, t, path, opts)
	h.Resume()
	result, err := h.WaitForTask(ctx, id)
	if err != nil || result.State.Outcome.Result == nil || *result.State.Outcome.Result != "ok" {
		t.Fatalf("task %+v %v", result, err)
	}
	usage, err := h.Usage(ctx)
	if err != nil || calls.Load() != 4 || usage.Models["one/listen"].TotalTokens != 15 || usage.Models["two/listen"].Cost.Total != 0.125 {
		t.Fatalf("calls %d usage %+v %v", calls.Load(), usage, err)
	}
	rec, err := h.GetTask(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(rec.Memos)
	if err != nil || bytes.Contains(data, []byte("one-key")) || bytes.Contains(data, []byte("private input")) || bytes.Contains(data, []byte("cHJpdmF0ZSBpbnB1dA==")) {
		t.Fatal("unsafe memo")
	}
}

func TestMediaInterruption(t *testing.T) {
	for _, mode := range []string{"abort", "restart"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			started, stopped := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) != 1 {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				_, _ = io.Copy(io.Discard, r.Body)
				close(started)
				select {
				case <-r.Context().Done():
					close(stopped)
				case <-ctx.Done():
				}
			}))
			defer srv.Close()
			opts := harness.Options{Registry: harness.CreateRegistry(), ResolveMedia: func(context.Context, durable.ConversationID, durable.TaskID, durable.ModelRef, ai.Operation) (ai.ProviderConfig, bool) {
				return ai.ProviderConfig{ID: "local", API: ai.APIOpenAICompletions, BaseURL: srv.URL, APIKey: "test", Models: []string{"say"}, ModelConfigs: map[string]ai.ModelConfig{"say": {Operation: ai.SpeechSynthesis}}}, true
			}}
			task := &harness.TaskDefinition{Name: "speech", Revision: 1, Start: func(any) (durable.JSONObject, error) { return durable.JSONObject{"phase": "speak"}, nil }, Phases: map[string]harness.TaskPhase{
				"speak": func(ctx context.Context, record durable.RawTask, rt harness.TaskRuntime) (harness.TaskChange, error) {
					_, err := rt.Media(ctx, "say", durable.ModelRef{Provider: "local", ModelID: "say"}, durable.MediaInput{Operation: ai.SpeechSynthesis, Text: "test", Voice: "alloy"})
					if record.Restarts > 0 && errors.Is(err, harness.ErrMediaInterrupted) {
						return complete("unknown"), nil
					}
					return nil, err
				},
			}}
			if err := opts.Registry.Install(&durable.Extension{Name: "speak", Tasks: []durable.AnyTask{task}}); err != nil {
				t.Fatal(err)
			}
			path := t.TempDir() + "/db"
			h := mediaHarness(ctx, t, path, opts)
			id := startCustom(ctx, t, h, task)
			h.Resume()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if mode == "abort" {
				if _, err := h.AbortTask(ctx, id); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := h.Close(ctx); err != nil {
					t.Fatal(err)
				}
				h = mediaHarness(ctx, t, path, opts)
				h.Resume()
			}
			select {
			case <-stopped:
			case <-ctx.Done():
				t.Fatal("request outlived cancellation")
			}
			taskResult, err := h.WaitForTask(ctx, id)
			if err != nil || calls.Load() != 1 {
				t.Fatalf("requests %d: %v", calls.Load(), err)
			}
			outcome := taskResult.State.Outcome
			if mode == "abort" && outcome.Status != durable.OutcomeAborted || mode == "restart" && (outcome.Result == nil || *outcome.Result != "unknown") {
				t.Fatalf("outcome %+v", outcome)
			}
		})
	}
}

func TestMediaBoundaries(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		switch calls.Add(1) {
		case 1:
			fmt.Fprint(w, `{"text":"ok","usage":{"total_tokens":0}}`)
		case 2:
			fmt.Fprint(w, `{"text":"ok","usage":{"type":"duration","seconds":9}}`)
		case 3:
			fmt.Fprint(w, `{"text":"ok"}`)
		case 4:
			fmt.Fprint(w, "private malformed response")
		case 5:
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, "private error")
		default:
			t.Error("unexpected retry")
		}
	}))
	defer srv.Close()
	p := ai.ProviderConfig{ID: "a", BaseURL: srv.URL, APIKey: "private-key", API: ai.APIOpenAIResponses, Models: []string{"listen"}, ModelConfigs: map[string]ai.ModelConfig{"listen": {Operation: ai.Transcription}}}
	h := mediaHarness(ctx, t, t.TempDir()+"/db", harness.Options{Registry: harness.CreateRegistry(), ResolveMedia: func(context.Context, durable.ConversationID, durable.TaskID, durable.ModelRef, ai.Operation) (ai.ProviderConfig, bool) {
		return p, true
	}})
	ref := durable.ModelRef{Provider: "a", ModelID: "listen"}
	in := durable.MediaInput{Operation: ai.Transcription, Data: []byte("private input")}
	for _, bad := range []durable.ModelRef{{Provider: "b", ModelID: "listen"}, {Provider: "a", ModelID: "unknown"}} {
		if _, err := h.Media(t.Context(), bad, in); !errors.Is(err, harness.ErrMediaDenied) {
			t.Fatal(err)
		}
	}
	for _, bad := range []durable.MediaInput{{Operation: ai.ImageGeneration, Text: "cat"}, {Operation: ai.Transcription, Data: make([]byte, 20<<20+1)}} {
		if _, err := h.Media(t.Context(), ref, bad); err == nil {
			t.Fatal("invalid input accepted")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid request reached provider")
	}
	for i := range 5 {
		out, err := h.Media(t.Context(), ref, in)
		if i < 3 {
			if err != nil || out.Transcript != "ok" || (out.Usage != nil) != (i == 0) {
				t.Fatalf("response %d: %+v %v", i, out, err)
			}
		} else if err == nil || strings.Contains(err.Error(), "private") || i == 4 && !errors.Is(err, ai.ErrAudioOutcomeUnknown) {
			t.Fatalf("response %d error %v", i, err)
		}
	}
	if calls.Load() != 5 {
		t.Fatal(calls.Load())
	}
}

func TestMediaFailureReplay(t *testing.T) {
	for _, test := range []struct {
		name                     string
		input                    durable.MediaInput
		response                 string
		status, requests, tokens int
		match                    string
	}{
		{"input", durable.MediaInput{Operation: ai.ImageEdit, Data: []byte("broken"), Text: "cat"}, "", 0, 0, 0, "PNG"},
		{"image503", durable.MediaInput{Operation: ai.ImageGeneration, Text: "cat"}, `{"error":{"code":500,"message":"private"},"usage":{"total_tokens":7}}`, http.StatusServiceUnavailable, 1, 7, "503"},
		{"audio400", durable.MediaInput{Operation: ai.Transcription, Data: []byte("sample")}, `{"error":{"code":{},"message":"private"},"usage":{"total_tokens":9}}`, http.StatusBadRequest, 1, 9, "400"},
		{"speech502", durable.MediaInput{Operation: ai.SpeechSynthesis, Text: "cat", Voice: "alloy"}, `{"error":{"code":502,"message":"private"},"usage":{"total_tokens":8}}`, http.StatusBadGateway, 1, 8, "502"},
		{"rejected", durable.MediaInput{Operation: ai.ImageGeneration, Text: "cat"}, "private", http.StatusForbidden, 1, 0, "403"},
		{"image", durable.MediaInput{Operation: ai.ImageGeneration, Text: "cat"}, `{"data":[{"b64_json":"YWJj"}],"usage":{"total_tokens":7}}`, http.StatusOK, 1, 7, "PNG"},
		{"transcript", durable.MediaInput{Operation: ai.Transcription, Data: []byte("sample")}, `{"text":"","usage":{"total_tokens":9}}`, http.StatusOK, 1, 9, "empty transcript"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				if test.status > 0 {
					w.WriteHeader(test.status)
				}
				fmt.Fprint(w, test.response)
			}))
			defer server.Close()
			opts := harness.Options{Registry: harness.CreateRegistry(), ResolveMedia: func(context.Context, durable.ConversationID, durable.TaskID, durable.ModelRef, ai.Operation) (ai.ProviderConfig, bool) {
				return ai.ProviderConfig{ID: "local", API: ai.APIOpenAIResponses, BaseURL: server.URL, APIKey: "private-key", Models: []string{"m"}, ModelConfigs: map[string]ai.ModelConfig{"m": {Operation: test.input.Operation}}}, true
			}}
			task := &harness.TaskDefinition{Name: "failure", Revision: 1, Start: func(any) (durable.JSONObject, error) { return durable.JSONObject{"phase": "call"}, nil }, Phases: map[string]harness.TaskPhase{
				"call": func(ctx context.Context, _ durable.RawTask, rt harness.TaskRuntime) (harness.TaskChange, error) {
					for i := range 2 {
						out, err := rt.Media(ctx, "first", durable.ModelRef{Provider: "local", ModelID: "m"}, test.input)
						if err == nil || !strings.Contains(err.Error(), test.match) || strings.Contains(err.Error(), "private") {
							t.Errorf("attempt %d: %v", i, err)
						}
						if test.tokens != 0 && (out.Usage == nil || out.Usage.TotalTokens != test.tokens) {
							t.Errorf("attempt %d lost reported usage", i)
						}
					}
					return complete("checked"), nil
				},
			}}
			if err := opts.Registry.Install(&durable.Extension{Name: "check", Tasks: []durable.AnyTask{task}}); err != nil {
				t.Fatal(err)
			}
			h := mediaHarness(ctx, t, t.TempDir()+"/db", opts)
			id := startCustom(ctx, t, h, task)
			h.Resume()
			result, err := h.WaitForTask(ctx, id)
			if err != nil || result.State.Outcome.Status != durable.OutcomeCompleted {
				t.Fatalf("%+v %v", result, err)
			}
			usage, err := h.Usage(ctx)
			u, ok := usage.Models["local/m"]
			if err != nil || ok != (test.tokens != 0) || u.TotalTokens != test.tokens || int(calls.Load()) != test.requests {
				t.Fatalf("requests=%d usage=%v err=%v", calls.Load(), usage, err)
			}
		})
	}
}
