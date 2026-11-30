package engine

import (
	"context"
	"errors"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
)

const acpExtensionName = "dex-local-acp"

// ErrAcpQueueFull means a follow-up already occupies the ACP queue slot.
var ErrAcpQueueFull = errors.New("the ACP follow-up slot is occupied")

func acpChange(model ModelRef) harness.AgentChange {
	return harness.AgentChange{
		Model:        harness.SetTo(durable.ModelRef{Provider: model.Provider, ModelId: model.ModelID}),
		Instructions: harness.Cleared[string](),
		Extensions:   harness.SetTo(harness.ExtensionChange{List: []*Extension{{Name: acpExtensionName}}}),
		Compaction:   harness.SetTo(durable.CompactionSettings{Enabled: new(false)}),
	}
}

func (a *Bots) acpExtension(botID string) *Extension {
	return &Extension{Name: acpExtensionName, Hooks: []durable.HookRegistration{
		harness.Hook(harness.GenerationTask, &harness.GenerationHooks{
			BeforeRequest: func(ctx context.Context, _ harness.GenerationRequest, api harness.HookApi) (*harness.GenerationRequest, error) {
				id := api.ConversationId()
				agent, err := durable.Snapshot(ctx, api, harness.AgentDoc, id)
				if err != nil {
					return nil, err
				}
				// A deleted or replaced provider must not send this session to an LLM.
				if agent == nil || agent.Model == nil || !a.Catalog.IsACP(agent.Model.Provider) {
					return nil, errors.New("the ACP provider is unavailable")
				}
				answer, failure := "", "No eligible ACP input was found."
				if requestID := acpRequestID(ctx, api); requestID != "" && a.config.AcpTurn != nil {
					answer, failure = a.config.AcpTurn(ctx, Ref{BotID: botID, ID: int64(id)}, requestID)
				}
				msg := acpAnswer(agent.Model.Provider, agent.Model.ModelId, answer, failure)
				// The projector must not receive the native transcript.
				return &harness.GenerationRequest{Messages: []ai.Message{msg}}, nil
			},
		}),
	}}
}

func acpRequestID(ctx context.Context, api harness.HookApi) string {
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

func acpAnswer(provider, model, text, failure string) ai.AssistantMessage {
	msg := ai.AssistantMessage{API: "acp", Provider: provider, Model: model, StopReason: ai.StopReasonStop,
		Timestamp: time.Now().UnixMilli(), Content: []ai.AssistantContentBlock{}}
	if failure != "" {
		msg.StopReason, msg.ErrorMessage = ai.StopReasonError, failure
	} else if text != "" {
		msg.Content = append(msg.Content, ai.TextContent{Text: text})
	}
	return msg
}

func acpProjection(model *ai.Model, request ai.Context) *ai.AssistantMessageEventStream {
	provider := model.ProviderID()
	msg := acpAnswer(provider, model.ID, "", "The ACP projector did not receive a turn outcome.")
	if len(request.Messages) == 1 {
		if projected, ok := request.Messages[0].(ai.AssistantMessage); ok && projected.API == "acp" && projected.Provider == provider && projected.Model == model.ID {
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
