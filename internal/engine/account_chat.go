package engine

import (
	"context"
	"errors"
	"time"

	"github.com/Pi-in-Go/PiG/ai"
	"github.com/Pi-in-Go/PiG/durable"
	"github.com/Pi-in-Go/PiG/durable/harness"
)

var errChatGrant = errors.New("the input no longer has access to the model")

type chatTicket struct {
	ai.UserMessage
	grant string
}

func rejectChatRequest(model *ai.Model) *ai.AssistantMessageEventStream {
	response := ai.NewAssistantMessageEventStream()
	message := &ai.AssistantMessage{API: model.ProviderMeta.API, Provider: model.ProviderID(), Model: model.ID,
		StopReason: ai.StopReasonError, ErrorMessage: errChatGrant.Error(), Timestamp: time.Now().UnixMilli()}
	_ = response.Push(ai.ErrorEvent{Reason: message.StopReason, Error: message})
	response.End(message)
	return response
}

// The ticket lives only in the current request. The input's grant stays in the
// native receipt so a resumed run uses the same authorization.
func (a *Bots) accountChatGrant(runtime string, store durable.Storage) *Extension {
	return &Extension{Name: "account-chat-grant", Hooks: []durable.HookRegistration{
		harness.Hook(harness.GenerationTask, &harness.GenerationHooks{
			BeforeRequest: func(ctx context.Context, request harness.GenerationRequest, api harness.HookApi) (*harness.GenerationRequest, error) {
				grant, err := currentChatGrant(ctx, api, store)
				if err != nil {
					return nil, err
				}
				messages := make([]ai.Message, 1, 1+len(request.Messages))
				messages[0] = &chatTicket{grant: grant}
				request.Messages = append(messages, request.Messages...)
				return &request, nil
			},
			AfterResponse: func(ctx context.Context, message ai.AssistantMessage, api harness.HookApi) error {
				if message.StopReason != ai.StopReasonStop && message.StopReason != ai.StopReasonLength && message.StopReason != ai.StopReasonToolUse {
					return nil
				}
				grant, err := currentChatGrant(ctx, api, store)
				if err != nil {
					return err
				}
				model := ModelRef{Provider: message.Provider, ModelID: message.Model}
				if a.config.ChatClient(ctx, runtime, model, grant) == nil {
					return errChatGrant
				}
				return nil
			},
		}),
	}}
}

func currentChatGrant(ctx context.Context, api harness.HookApi, store durable.Storage) (string, error) {
	id := api.ConversationId()
	live, err := durable.Snapshot(ctx, api, harness.LiveDoc, id)
	if err != nil {
		return "", err
	}
	if live == nil || live.Run == nil || live.Run.TaskId != api.TaskId() {
		return "", errChatGrant
	}
	var grant string
	for _, input := range live.Run.Inputs {
		sub, err := store.Submission(ctx, input)
		if err != nil {
			return "", err
		}
		if sub == nil || sub.ConversationId != id || sub.Entry == nil || sub.RequestId == nil {
			return "", errChatGrant
		}
		entry, err := api.Entry(ctx, *sub.Entry)
		if err != nil {
			return "", err
		}
		if entry == nil || entry.ConversationId != id || !isDexInputEntry(entry.Kind) {
			return "", errChatGrant
		}
		m := metadata(entry.Data)
		if m.ChatGrant == "" || m.RequestID != *sub.RequestId || (grant != "" && grant != m.ChatGrant) {
			return "", errChatGrant
		}
		grant = m.ChatGrant
	}
	if grant == "" {
		return "", errChatGrant
	}
	return grant, nil
}
