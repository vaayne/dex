package engine

import (
	"context"
	"errors"
	"fmt"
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

type accountActionGrant struct {
	Grant  string   `json:"grant"`
	Model  ModelRef `json:"model"`
	Origin string   `json:"origin"`
	Source string   `json:"source"`
}

var accountActionGrants = durable.DefineDocFamily(durable.DocFamilyDefinition[accountActionGrant, string]{
	Kind: "dex.account.action.grant", Version: 1, Family: true,
	DocumentSemantics: durable.DocumentSemantics{Scope: durable.ScopeSession}, //nolint:modernize // Generic literals require the explicit embedded type.
	Initial:           func(string) accountActionGrant { return accountActionGrant{} },
	CheckpointWhen:    func(accountActionGrant, []durable.Op, durable.CheckpointInfo) bool { return false },
})

func storeAccountActionGrant(tx durable.Tx, key string, input Input) error {
	doc, err := tx.Doc(accountActionGrants, key, key)
	if err != nil {
		return err
	}
	model, err := durable.ToJsonValue(input.Model)
	if err != nil {
		return err
	}
	if err := doc.Set("model", model); err != nil {
		return err
	}
	if err := doc.Set("origin", input.Origin); err != nil {
		return err
	}
	if err := doc.Set("source", input.Source); err != nil {
		return err
	}
	return doc.Set("grant", input.ChatGrant)
}

func continueGrantKey(id durable.ConversationId, request string) string {
	return fmt.Sprintf("continue/%d/%s", id, request)
}

func compactGrantKey(id durable.TaskId) string { return fmt.Sprintf("compact/%d", id) }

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
		harness.Hook(harness.CompactionTask, &harness.CompactionHooks{
			BeforeCompact: func(ctx context.Context, request harness.CompactionRequest, api harness.HookApi) (*harness.CompactionDecision, error) {
				if request.Reason != durable.CompactionManual {
					return nil, nil
				}
				key := compactGrantKey(api.TaskId())
				grant, err := durable.Snapshot(ctx, api, accountActionGrants, key, key)
				if err != nil {
					return nil, err
				}
				if grant == nil || grant.Grant == "" || a.config.ChatClient(ctx, runtime, grant.Model, grant.Grant) == nil {
					return nil, errChatGrant
				}
				return localCompaction(ctx, request, api)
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
		if sub == nil || sub.ConversationId != id || sub.RequestId == nil {
			return "", errChatGrant
		}
		if sub.Type == durable.SubmissionTypeContinue {
			key := continueGrantKey(id, *sub.RequestId)
			receipt, err := durable.Snapshot(ctx, api, accountActionGrants, key, key)
			if err != nil {
				return "", err
			}
			if receipt == nil || receipt.Grant == "" || (grant != "" && grant != receipt.Grant) {
				return "", errChatGrant
			}
			grant = receipt.Grant
			continue
		}
		if sub.Entry == nil {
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
