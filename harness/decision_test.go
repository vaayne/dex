package harness_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "state.db"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.WithoutCancel(ctx))
	h, err := harness.OpenHarness(ctx, db, harness.Options{Registry: reg, Models: models, DecisionProviders: []ai.ProviderConfig{{ID: "desk", DirectoryID: "typesafe", BaseURL: server.URL, APIKey: "local-only", Models: []string{"jev-latest"}}}})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(context.WithoutCancel(ctx))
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
