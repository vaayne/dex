package engine

import (
	"context"
	"errors"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
)

const (
	agyExtensionName = "dex-local-agy"
	agyProvider      = "dex:local"
	agyModelID       = "agy"

	AgyUnknownOutcome = "agy prompt outcome is unknown. Check the project before sending a new message."
)

// ErrAgyQueueFull means the Dex receipt is durable, but the single native
// follow-up slot is occupied. A later admission pass can fill it.
var ErrAgyQueueFull = errors.New("the agy follow-up slot is occupied")

var agyModel = ai.Model{ID: agyModelID, DisplayName: "agy", ProviderMeta: ai.ProviderMetadata{ProviderID: agyProvider, API: agyProvider}}

func agyChange() harness.AgentChange {
	return harness.AgentChange{
		Model:        harness.SetTo(durable.ModelRef{Provider: agyProvider, ModelId: agyModelID}),
		Instructions: harness.Cleared[string](),
		Extensions:   harness.SetTo(harness.ExtensionChange{List: []*Extension{{Name: agyExtensionName}}}),
		Compaction:   harness.SetTo(durable.CompactionSettings{Enabled: new(false)}),
	}
}

func (a *Bots) agyExtension(botID string) *Extension {
	return &Extension{Name: agyExtensionName, Hooks: []durable.HookRegistration{
		harness.Hook(harness.GenerationTask, &harness.GenerationHooks{
			BeforeRequest: func(ctx context.Context, _ harness.GenerationRequest, api harness.HookApi) (*harness.GenerationRequest, error) {
				msg := agyAnswer("", "No eligible agy input was found.")
				request := agyRequest(ctx, api)
				if request != "" && a.config.AgyTurn != nil {
					answer, failure := a.config.AgyTurn(ctx, Ref{BotID: botID, ID: int64(api.ConversationId())}, request)
					msg = agyAnswer(answer, failure)
				}
				// Never give the projector the native transcript, even on failure.
				return &harness.GenerationRequest{Messages: []ai.Message{msg}}, nil
			},
		}),
	}}
}

func agyRequest(ctx context.Context, api harness.HookApi) string {
	live, err := durable.Snapshot(ctx, api, harness.LiveDoc, api.ConversationId())
	if err != nil || live == nil || live.Run == nil || live.Run.TaskId != api.TaskId() || len(live.Run.Inputs) != 1 || live.Run.First == nil {
		return ""
	}
	entry, err := api.Entry(ctx, *live.Run.First)
	if err != nil || entry == nil || entry.Kind != "dex.user" {
		return ""
	}
	return metadata(entry.Data).RequestID
}

func agyAnswer(text, failure string) ai.AssistantMessage {
	msg := ai.AssistantMessage{API: agyProvider, Provider: agyProvider, Model: agyModelID, StopReason: ai.StopReasonStop,
		Timestamp: time.Now().UnixMilli(), Content: []ai.AssistantContentBlock{}}
	if failure != "" {
		msg.StopReason, msg.ErrorMessage = ai.StopReasonError, failure
	} else if text != "" {
		msg.Content = append(msg.Content, ai.TextContent{Text: text})
	}
	return msg
}

// agyProjection is an in-process projector, not a model provider or a fallback.
// Only the agy hook can replace the request with this one assistant message.
func agyProjection(request ai.Context) *ai.AssistantMessageEventStream {
	msg := agyAnswer("", "The local agy projector did not receive a turn outcome.")
	if len(request.Messages) == 1 {
		if projected, ok := request.Messages[0].(ai.AssistantMessage); ok && projected.Provider == agyProvider && projected.Model == agyModelID {
			msg = projected
		}
	}
	stream := ai.NewAssistantMessageEventStream()
	if msg.StopReason == ai.StopReasonError {
		_ = stream.Push(ai.ErrorEvent{Reason: msg.StopReason, Error: &msg})
	} else {
		_ = stream.Push(ai.DoneEvent{Reason: msg.StopReason, Message: &msg})
	}
	stream.End(&msg)
	return stream
}
