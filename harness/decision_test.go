package harness_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/ai/aitest"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/storage/sqlite"
)

var triage = durable.ModelRef{Provider: "desk", ModelID: "jev-latest"}

func questions(text string) ai.DecisionInput {
	return ai.DecisionInput{Text: text, Questions: map[string]ai.DecisionQuestion{
		"team":   {Instructions: "归属团队？", Choices: map[string]string{"billing": "收费", "support": "服务"}},
		"charge": {Instructions: "涉及费用？"},
	}}
}

func route(ctx context.Context, req harness.GenerationRequest, api harness.HookAPI) (*harness.GenerationRequest, error) {
	if len(req.Messages) == 0 {
		return nil, errors.New("empty request")
	}
	msg, ok := req.Messages[0].(ai.UserMessage)
	text, isText := msg.Content.(ai.UserText)
	if !ok || !isText {
		return nil, errors.New("expected ticket")
	}
	answers, err := api.Decide(ctx, "ticket/route", triage, questions(string(text)))
	if err != nil {
		return nil, err
	}
	team := answers["team"]
	if team.Refused || team.Choice == "" || answers["charge"].Probability == nil {
		return nil, errors.New("incomplete triage")
	}
	req.Messages = append(req.Messages, ai.UserMessage{Content: ai.UserText("route to " + team.Choice)})
	return &req, nil
}

func TestUserDecisionRoute(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Given two conversations with the same ticket and different decisions.
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model     string         `json:"model"`
			Questions map[string]any `json:"questions"`
		}
		if err := json.UnmarshalRead(r.Body, &body); err != nil || body.Model != triage.ModelID || len(body.Questions) != 2 {
			t.Errorf("invalid decision request: %v", err)
		}
		team := "billing"
		if calls.Add(1) == 2 {
			team = "support"
		}
		if r.Header.Get("Authorization") != "Bearer local-only" || r.URL.Path != "/systemone" {
			t.Error("wrong decision instance")
		}
		fmt.Fprintf(w, `{"answers":{"team":{"type":"choice","choice":"%s","confidence":0.9,"probabilities":{"billing":0.5,"support":0.5}},"charge":{"type":"noul","noul":0.9,"confidence":0.8}}}`, team)
	}))
	defer server.Close()
	reg := harness.CreateRegistry()
	if err := reg.Install(&durable.Extension{Name: "desk", Hooks: []durable.HookRegistration{harness.Hook(harness.GenerationTask, &harness.GenerationHooks{BeforeRequest: route})}}); err != nil {
		t.Fatal(err)
	}
	models := ai.CreateModels()
	defer models.Close()
	chat := aitest.NewProvider(aitest.Config{ProviderID: "faux", Models: []aitest.ModelDefinition{{ID: "chat"}}, TokensPerSecond: 10000})
	seen := make(chan string, 2)
	reply := aitest.ResponseFactory(func(_ context.Context, tc ai.TranscriptContext, _ ai.StreamOptions, _ *ai.Model) (ai.AssistantMessage, error) {
		msgs := tc.Messages()
		text := string(msgs[len(msgs)-1].(ai.UserMessage).Content.(ai.UserText))
		seen <- text
		return aitest.AssistantMessage(text, aitest.AssistantMessageOptions{}), nil
	})
	chat.SetResponses([]aitest.ResponseStep{reply, reply})
	models.SetProvider(chat.Provider())
	h := openDecisions(t, filepath.Join(t.TempDir(), "state.db"), harness.Options{
		Registry: reg, Models: models,
		DecisionProviders: []ai.ProviderConfig{{ID: "desk", DirectoryID: "typesafe", BaseURL: server.URL, APIKey: "local-only", Models: []string{"jev-latest"}}},
	})
	for i, want := range []string{"route to billing", "route to support"} {
		// When the host submits a ticket through the normal loop.
		conv, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless}, Agent: &harness.AgentChange{Model: harness.SetTo(durable.ModelRef{Provider: "faux", ModelID: "chat"})}})
		if err != nil {
			t.Fatal(err)
		}
		sub, err := conv.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("订单重复扣款，服务仍可用")})
		if err != nil {
			t.Fatal(err)
		}
		// Then one decision changes the chat request and the submission completes.
		if receipt, err := sub.Wait(ctx); err != nil || receipt.Status != durable.SubmissionDone {
			t.Fatalf("receipt %+v %v", receipt, err)
		}
		select {
		case got := <-seen:
			if got != want || int(calls.Load()) != i+1 {
				t.Fatalf("got %q after %d decisions", got, calls.Load())
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func openDecisions(t *testing.T, path string, opts harness.Options) harness.Harness {
	t.Helper()
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close(context.Background()) })
	h, err := harness.OpenHarness(t.Context(), db, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return h
}

func TestUserDecisionRestart(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Given two independent instances with the same model ID.
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.Header.Get("Authorization") {
		case "Bearer first-test":
			fmt.Fprint(w, `{"answers":[{"name":"charge","type":"predicate","probability":0.8}]}`)
		case "Bearer second-test":
			fmt.Fprint(w, `{"answers":[{"name":"charge","type":"refusal"}]}`)
		default:
			t.Error("unexpected instance")
		}
	}))
	defer server.Close()
	opts := harness.Options{Registry: harness.CreateRegistry()}
	for _, id := range []string{"first", "second"} {
		opts.DecisionProviders = append(opts.DecisionProviders, ai.ProviderConfig{ID: id, DirectoryID: "openai", APIKey: id + "-test", BaseURL: server.URL})
	}
	saved := make(chan struct{})
	task := &harness.TaskDefinition{Name: "decision", Revision: 1, Start: func(any) (durable.JSONObject, error) { return durable.JSONObject{"phase": "check"}, nil }, Phases: map[string]harness.TaskPhase{
		"check": func(ctx context.Context, record durable.RawTask, rt harness.TaskRuntime) (harness.TaskChange, error) {
			for i, call := range []struct{ step, instance, text string }{
				{"round/1", "first", "private evidence"},
				{"round/2", "first", "private evidence"},
				{"round/1", "first", "changed evidence"},
				{"round/1", "second", "private evidence"},
			} {
				a, err := rt.Decide(ctx, call.step, durable.ModelRef{Provider: call.instance, ModelID: "decision"}, ai.DecisionInput{Text: call.text, Questions: map[string]ai.DecisionQuestion{"charge": {Instructions: "Charge?"}}})
				if err != nil {
					return nil, err
				}
				answer := a["charge"]
				if call.instance == "second" {
					if !answer.Refused || answer.Probability != nil {
						return nil, errors.New("refusal lost")
					}
				} else if answer.Probability == nil || *answer.Probability != 0.8 {
					return nil, errors.New("wrong probability")
				}
				if i == 0 && record.Restarts == 0 {
					close(saved)
					<-ctx.Done()
					return nil, ctx.Err()
				}
			}
			return complete("checked"), nil
		},
	}}
	if err := opts.Registry.Install(&durable.Extension{Name: "check", Tasks: []durable.AnyTask{task}}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "state.db")
	h := openDecisions(t, path, opts)
	id := startCustom(ctx, t, h, task)
	h.Resume()
	select {
	case <-saved:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// When the host restarts after the first answer commits.
	if err := h.Close(ctx); err != nil {
		t.Fatal(err)
	}
	h = openDecisions(t, path, opts)
	h.Resume()
	result, err := h.WaitForTask(ctx, id)
	if err != nil || result.State.Outcome.Result == nil || *result.State.Outcome.Result != "checked" {
		t.Fatalf("task failed: %+v %v", result, err)
	}
	// Then only changes to the step, instance or evidence cause more requests.
	if calls.Load() != 4 {
		t.Fatalf("got %d requests", calls.Load())
	}
	record, err := h.GetTask(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(record)
	if err != nil || strings.Contains(string(data), "evidence") || strings.Contains(string(data), "-test") {
		t.Fatal("unsafe task record", err)
	}
}

func TestUserDecisionErrors(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Given a local provider with an allowlist and no fallback.
	var calls atomic.Int32
	started, stopped := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch calls.Add(1) {
		case 1:
			fmt.Fprint(w, `{"answers":{}}`)
		case 2:
			http.Error(w, "private evidence", http.StatusTooManyRequests)
		case 3:
			close(started)
			select {
			case <-r.Context().Done():
				close(stopped)
			case <-ctx.Done():
			}
		default:
			t.Error("unexpected retry")
		}
	}))
	defer server.Close()
	h := openDecisions(t, filepath.Join(t.TempDir(), "host.db"), harness.Options{DecisionProviders: []ai.ProviderConfig{
		{ID: "desk", DirectoryID: "typesafe", APIKey: "local-only", BaseURL: server.URL, Models: []string{"jev-latest"}},
		{ID: "chat", DirectoryID: "faux", BaseURL: server.URL},
	}})
	input := questions("private evidence")
	// When the host requests an unavailable route, no HTTP request is sent.
	for _, ref := range []durable.ModelRef{{Provider: "unknown", ModelID: "jev-latest"}, {Provider: "chat", ModelID: "chat"}, {Provider: "desk", ModelID: "other"}} {
		if a, err := h.Decide(ctx, ref, input); err == nil || a != nil || calls.Load() != 0 {
			t.Fatalf("unexpected route result: %v", err)
		}
	}
	// Then missing answers, provider errors and cancellation remain distinct.
	if a, err := h.Decide(ctx, triage, input); err == nil || a != nil {
		t.Fatal("accepted missing answers")
	}
	a, err := h.Decide(ctx, triage, input)
	if failure, ok := errors.AsType[*ai.DecisionHTTPError](err); !ok || failure.StatusCode != http.StatusTooManyRequests || a != nil || strings.Contains(err.Error(), "private evidence") {
		t.Fatal("unsafe or missing provider error")
	}
	run, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { _, err := h.Decide(run, triage, input); done <- err }()
	select {
	case <-started:
		stop()
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
}

func TestUserDecisionToolOptInAndAbort(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Given a configured provider that waits for cancellation on the second request.
	var calls atomic.Int32
	started, stopped := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch calls.Add(1) {
		case 1:
			fmt.Fprint(w, `{"answers":[{"name":"charge","type":"predicate","probability":0.8}]}`)
		case 2:
			close(started)
			select {
			case <-r.Context().Done():
				close(stopped)
			case <-ctx.Done():
			}
		default:
			t.Error("unexpected decision request")
		}
	}))
	defer server.Close()
	model := durable.ModelRef{Provider: "desk", ModelID: "decision"}
	input := ai.DecisionInput{Text: "ticket", Questions: map[string]ai.DecisionQuestion{"charge": {Instructions: "Charge?"}}}
	before := func(ctx context.Context, call harness.ToolHookCall, api harness.HookAPI) (*harness.BeforeToolResult, error) {
		if call.ID == "plain" {
			return nil, nil
		}
		_, err := api.Decide(ctx, call.ID, model, input)
		return nil, err
	}
	var plain atomic.Bool
	tool := &durable.ToolRegistration{Name: "desk", Parameters: ai.JSONObject{"type": "object"}, Execute: func(ctx context.Context, _ any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
		if api.CallID() == "plain" {
			plain.Store(true)
			return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "done"}}}, nil
		}
		answers, err := api.Decide(ctx, api.CallID(), model, input)
		if err != nil || answers["charge"].Probability == nil || *answers["charge"].Probability != 0.8 || calls.Load() != 1 {
			t.Errorf("tool did not reuse the hook decision: %v", err)
		}
		_, err = api.Decide(ctx, "next", model, input)
		return durable.ToolExecutionResult{}, err
	}}
	reg := harness.CreateRegistry()
	if err := reg.Install(&durable.Extension{Name: "desk", Tools: []*durable.ToolRegistration{tool}, Hooks: []durable.HookRegistration{harness.Hook(harness.ToolTask, &harness.ToolHooks{BeforeTool: before})}}); err != nil {
		t.Fatal(err)
	}
	models := ai.CreateModels()
	defer models.Close()
	chat := aitest.NewProvider(aitest.Config{ProviderID: "faux", Models: []aitest.ModelDefinition{{ID: "chat"}}, TokensPerSecond: 10000})
	call := func(id string) ai.AssistantMessage {
		return aitest.AssistantMessage([]ai.AssistantContentBlock{aitest.ToolCall("desk", ai.JSONObject{}, &aitest.ToolCallOptions{ID: id})}, aitest.AssistantMessageOptions{StopReason: string(ai.StopReasonToolUse)})
	}
	chat.SetResponses([]aitest.ResponseStep{call("plain"), aitest.AssistantMessage("done", aitest.AssistantMessageOptions{}), call("triage")})
	models.SetProvider(chat.Provider())
	h := openDecisions(t, filepath.Join(t.TempDir(), "state.db"), harness.Options{Registry: reg, Models: models, DecisionProviders: []ai.ProviderConfig{{ID: "desk", DirectoryID: "openai", BaseURL: server.URL, APIKey: "local-only"}}})
	conv, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{Agent: &harness.AgentChange{Model: harness.SetTo(durable.ModelRef{Provider: "faux", ModelID: "chat"})}})
	if err != nil {
		t.Fatal(err)
	}
	// When neither the hook nor the tool opts in, the whole turn makes no decision request.
	draft := durable.SubmissionDraft{Type: durable.SubmissionTypeInput, Content: ai.UserText("go")}
	sub, err := conv.Submit(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	if receipt, err := sub.Wait(ctx); err != nil || receipt.Status != durable.SubmissionDone || !plain.Load() || calls.Load() != 0 {
		t.Fatalf("plain turn: status %s, tool ran %t, requests %d, error %v", receipt.Status, plain.Load(), calls.Load(), err)
	}
	// Then aborting the next turn cancels the tool's in-flight HTTP request.
	if _, err := conv.Submit(ctx, draft); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := conv.Abort(ctx, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func decisionTask(t *testing.T, server *httptest.Server, phase harness.TaskPhase, abort func(context.Context, durable.RawTask, harness.TaskRuntime) error, report func(durable.Report)) (harness.Harness, durable.TaskID) {
	t.Helper()
	task := &harness.TaskDefinition{Name: "decide", Revision: 1, Start: func(any) (durable.JSONObject, error) { return durable.JSONObject{"phase": "run"}, nil }, Phases: map[string]harness.TaskPhase{"run": phase}, Abort: abort}
	reg := harness.CreateRegistry()
	if err := reg.Install(&durable.Extension{Name: "check", Tasks: []durable.AnyTask{task}}); err != nil {
		t.Fatal(err)
	}
	h := openDecisions(t, filepath.Join(t.TempDir(), "task.db"), harness.Options{Registry: reg, OnReport: report, DecisionProviders: []ai.ProviderConfig{{ID: "desk", DirectoryID: "typesafe", APIKey: "local-only", BaseURL: server.URL}}})
	id := startCustom(t.Context(), t, h, task)
	h.Resume()
	return h, id
}

func TestUserDecisionPrivateFailure(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Given a provider that echoes evidence in an invalid JSON field path.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"answers":{"private-evidence":{"confidence":"bad"}}}`)
	}))
	defer server.Close()
	reports := make(chan error, 1)
	// When a task returns the decision error to the scheduler.
	h, id := decisionTask(t, server, func(ctx context.Context, _ durable.RawTask, rt harness.TaskRuntime) (harness.TaskChange, error) {
		_, err := rt.Decide(ctx, "check", triage, questions("private-evidence"))
		return nil, err
	}, nil, func(r durable.Report) {
		if r.Kind == "task" {
			reports <- r.Error
		}
	})
	result, err := h.WaitForTask(ctx, id)
	if err != nil || result.State.Outcome.Status != durable.OutcomeFaulted || result.State.Outcome.Error == nil {
		t.Fatal("expected faulted task", err)
	}
	// Then the stored task and report are safe to log, and code can inspect the cause.
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "private-evidence") {
		t.Error("task stored provider field path")
	}
	select {
	case err := <-reports:
		var logs strings.Builder
		slog.New(slog.NewJSONHandler(&logs, nil)).Error("bot execution", "type", "task", "error", err)
		if strings.Contains(logs.String(), "private-evidence") || strings.Contains(err.Error(), "private-evidence") {
			t.Error("task report logged provider field path")
		}
		if _, ok := errors.AsType[*json.SemanticError](err); !ok {
			t.Error("lost decoding cause")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestUserDecisionEmptyOptions(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"answers":{"charge":{"type":"noul","noul":0.9,"confidence":0.8}}}`)
	}))
	defer server.Close()
	h, id := decisionTask(t, server, func(ctx context.Context, _ durable.RawTask, rt harness.TaskRuntime) (harness.TaskChange, error) {
		// Given a saved probability for this step.
		q := ai.DecisionQuestion{Instructions: "Charge?"}
		input := ai.DecisionInput{Text: "ticket", Questions: map[string]ai.DecisionQuestion{"charge": q}}
		if _, err := rt.Decide(ctx, "check", triage, input); err != nil {
			return nil, err
		}
		// When a caller supplies empty choices or levels, the saved answer must not bypass validation.
		for name, invalid := range map[string]ai.DecisionQuestion{
			"choices": {Instructions: q.Instructions, Choices: map[string]string{}},
			"levels":  {Instructions: q.Instructions, Levels: []string{}},
		} {
			input.Questions["charge"] = invalid
			if answers, err := rt.Decide(ctx, "check", triage, input); err == nil || answers != nil {
				t.Errorf("accepted empty %s", name)
			}
		}
		return complete("checked"), nil
	}, nil, nil)
	// Then only the valid request reached the provider.
	if result, err := h.WaitForTask(ctx, id); err != nil || result.State.Outcome.Status != durable.OutcomeCompleted || calls.Load() != 1 {
		t.Fatalf("requests %d, error %v", calls.Load(), err)
	}
}

func TestUserDecisionAfterAbort(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Given a task with a cleanup callback that tries to start a decision.
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"answers":{}}`)
	}))
	defer server.Close()
	started := make(chan struct{})
	aborted := make(chan error, 1)
	h, id := decisionTask(t, server, func(ctx context.Context, _ durable.RawTask, _ harness.TaskRuntime) (harness.TaskChange, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}, func(ctx context.Context, _ durable.RawTask, rt harness.TaskRuntime) error {
		_, err := rt.Decide(ctx, "cleanup", triage, questions("ticket"))
		aborted <- err
		return nil
	}, nil)
	// When the host aborts a running task.
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := h.AbortTask(ctx, id); err != nil {
		t.Fatal(err)
	}
	// Then the callback cannot issue an HTTP request.
	select {
	case err := <-aborted:
		if !errors.Is(err, context.Canceled) || calls.Load() != 0 {
			t.Errorf("abort callback sent %d requests, error %v", calls.Load(), err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if result, err := h.WaitForTask(ctx, id); err != nil || result.State.Outcome.Status != durable.OutcomeAborted {
		t.Fatal("expected aborted task", err)
	}
}
