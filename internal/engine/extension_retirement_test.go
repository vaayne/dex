package engine

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
)

func TestUserFollowUpKeepsToolOfActiveLegacyRun(t *testing.T) {
	t.Parallel()
	// Given an active run admitted with the old default extension selection.
	const legacy = "retired-fixture"
	bots := coreEngine(t, Config{
		Extensions: func(context.Context, ExtensionRuntime) ExtensionSet {
			return ExtensionSet{Before: map[string][]*Extension{"memory": {{Name: legacy, Tools: []*durable.ToolRegistration{{
				Name: "retired_tool", Description: "Test tool.", Parameters: ObjectSchema(nil, map[string]any{}), Replay: durable.ReplaySafe,
				Execute: func(context.Context, any, durable.ToolExecutionApi) (durable.ToolExecutionResult, error) {
					return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "legacy output"}}}, nil
				},
			}}}}}}
		},
		InputExtensions: func(input Input) ExtensionEdit {
			if input.RequestID == "old" {
				return ExtensionEdit{}
			}
			return ExtensionEdit{RemoveWhenIdle: []string{legacy}}
		},
	})
	started, release := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	model := ai.NewFauxProvider(ai.FauxConfig{ProviderID: "upgrade", Models: []ai.FauxModelDefinition{{ID: "gated"}}, TokensPerSecond: 10000})
	model.SetResponses([]ai.FauxResponseStep{ai.FauxFactoryStep(func(ai.TranscriptContext, ai.StreamOptions, *ai.FauxProviderState, *ai.Model) (ai.AssistantMessage, error) {
		close(started)
		select {
		case <-release:
			return fakeCall("retired_tool", map[string]any{}), nil
		case <-ctx.Done():
			return ai.AssistantMessage{}, ctx.Err()
		}
	}), ai.FauxFactoryStep(func(t ai.TranscriptContext, _ ai.StreamOptions, _ *ai.FauxProviderState, _ *ai.Model) (ai.AssistantMessage, error) {
		for _, message := range t.Messages() {
			if result, ok := message.(ai.ToolResultMessage); ok && result.ToolName == "retired_tool" {
				return fakeText("result: " + ai.ContentText(result.Content, "")), nil
			}
		}
		return fakeText("no tool result"), nil
	})})
	bots.Catalog.Models.SetProvider(model.Provider())
	options := Options{Model: ModelRef{Provider: "upgrade", ModelID: "gated"}, ThinkingLevel: "off"}
	ref := coreCreate(t, bots, "bot", options)
	first, err := bots.Submit(ctx, ref, Input{RequestID: "old", Origin: "web", Content: "old input", Options: options})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("old model did not start")
	}

	// When a new input changes the selection before PiG looks up the old tool.
	// Use the same model while the old run is active, then give the queued turn its own response.
	queued, err := bots.Submit(ctx, ref, Input{RequestID: "follow-up", Origin: "web", Content: "follow-up", Options: options})
	if err != nil {
		t.Fatal(err)
	}
	model.AppendResponses([]ai.FauxResponseStep{ai.FauxFactoryStep(func(ai.TranscriptContext, ai.StreamOptions, *ai.FauxProviderState, *ai.Model) (ai.AssistantMessage, error) {
		return fakeText("follow-up answer"), nil
	})})
	close(release)

	// The first run can still use its tool. The next idle admission removes it.
	if got := coreWait(t, first); got.Answer != "result: legacy output" {
		t.Fatalf("legacy tool did not complete: %+v", got)
	}
	coreWait(t, queued)
	got := coreWait(t, coreSubmit(t, bots, ref, "idle", `retired_tool {}`, "direct"))
	if !strings.Contains(got.Answer, "not available") {
		t.Fatalf("legacy tool remained visible after idle admission: %+v", got)
	}
}
