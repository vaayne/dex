package engine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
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

var accountActionGrants = durable.DocumentDefinition{
	Kind: "dex.account.action.grant", Version: 1,
	Initial: func() (durable.JSONObject, error) { return durable.JSONObject{}, nil },
}

func accountActionGrantAddress(key string) durable.DocumentAddress {
	return durable.DocumentAddress{Kind: accountActionGrants.Kind, Scope: durable.DocumentRecordScope{Kind: durable.ScopeSession}, Key: &key}
}

func readAccountActionGrant(ctx context.Context, api durable.DocumentReader, key string) (*accountActionGrant, error) {
	doc, err := api.Snapshot(ctx, accountActionGrantAddress(key), durable.CurrentDocumentPoint)
	if err != nil || doc == nil {
		return nil, err
	}
	grant, err := durable.FromJSONValue[accountActionGrant](doc.Value)
	return &grant, err
}

func storeAccountActionGrant(tx durable.Tx, key string, input Input) error {
	doc, err := tx.Document(accountActionGrantAddress(key), accountActionGrants)
	if err != nil {
		return err
	}
	model, err := durable.ToJSONValue(input.Model)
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

func continueGrantKey(id durable.ConversationID, request string) string {
	return fmt.Sprintf("continue/%d/%s", id, request)
}

func compactGrantKey(id durable.TaskID) string { return fmt.Sprintf("compact/%d", id) }

func rejectChatRequest(model *ai.Model) *ai.AssistantMessageEventStream {
	response := ai.NewAssistantMessageEventStream()
	message := &ai.AssistantMessage{API: model.ProviderMeta.API, Provider: model.ProviderID(), Model: model.ID,
		StopReason: ai.StopReasonError, ErrorMessage: errChatGrant.Error(), Timestamp: time.Now().UnixMilli()}
	_ = response.Push(ai.StreamEvent{Type: ai.EventError, Reason: message.StopReason, Message: message})
	return response
}

// The ticket lives only in the current request. The input's grant stays in the
// native receipt so a resumed run uses the same authorization.
func (a *Bots) accountChatGrant(runtime string, store durable.Storage) *Extension {
	return &Extension{Name: "account-chat-grant", Hooks: []durable.HookRegistration{
		harness.Hook(harness.GenerationTask, &harness.GenerationHooks{
			BeforeRequest: func(ctx context.Context, request harness.GenerationRequest, api harness.HookAPI) (*harness.GenerationRequest, error) {
				grants, err := currentChatGrants(ctx, api, store, api.TaskID())
				if err != nil {
					return nil, err
				}
				ticket := grants[0]
				if len(grants) > 1 {
					agent, err := durable.Snapshot(ctx, api, harness.AgentDoc, api.ConversationID())
					if err != nil || agent == nil || agent.Model == nil {
						return nil, errChatGrant
					}
					model := ModelRef{Provider: agent.Model.Provider, ModelID: agent.Model.ModelID}
					matched := ""
					for _, g := range grants {
						if a.config.ChatClient(ctx, runtime, model, g) != nil {
							matched = g
						} else if a.config.ChatClient(ctx, runtime, ModelRef{}, g) == nil {
							return nil, errChatGrant
						}
					}
					if matched == "" {
						return nil, errChatGrant
					}
					ticket = matched
				}
				messages := make([]ai.Message, 1, 1+len(request.Messages))
				messages[0] = &chatTicket{grant: ticket}
				request.Messages = append(messages, request.Messages...)
				return &request, nil
			},
			AfterResponse: func(ctx context.Context, message ai.AssistantMessage, api harness.HookAPI) error {
				if message.StopReason != ai.StopReasonStop && message.StopReason != ai.StopReasonLength && message.StopReason != ai.StopReasonToolUse {
					return nil
				}
				grants, err := currentChatGrants(ctx, api, store, api.TaskID())
				if err != nil {
					return err
				}
				model := ModelRef{Provider: message.Provider, ModelID: message.Model}
				matched := false
				for _, g := range grants {
					if a.config.ChatClient(ctx, runtime, model, g) != nil {
						matched = true
					} else if a.config.ChatClient(ctx, runtime, ModelRef{}, g) == nil {
						return errChatGrant
					}
				}
				if !matched {
					return errChatGrant
				}
				return nil
			},
		}),
		harness.Hook(harness.CompactionTask, &harness.CompactionHooks{
			BeforeCompact: func(ctx context.Context, request harness.CompactionRequest, api harness.HookAPI) (*harness.CompactionDecision, error) {
				grant, err := accountCompactionGrant(ctx, api, store, request.Reason)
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

func accountCompactionGrant(ctx context.Context, api harness.HookAPI, store durable.Storage, reason durable.CompactionReason) (*accountActionGrant, error) {
	switch reason {
	case durable.CompactionManual:
		return readAccountActionGrant(ctx, api, compactGrantKey(api.TaskID()))
	case durable.CompactionThreshold:
		child, err := store.Task(ctx, api.TaskID())
		if err != nil {
			return nil, err
		}
		if child == nil || child.Owner == nil || child.AbortRequested || child.ConversationID != api.ConversationID() {
			return nil, errChatGrant
		}
		parent, err := store.Task(ctx, *child.Owner)
		if err != nil {
			return nil, err
		}
		if parent == nil || parent.Kind != harness.GenerationTask.Kind() || parent.AbortRequested || parent.ConversationID != api.ConversationID() {
			return nil, errChatGrant
		}
		grants, err := currentChatGrants(ctx, api, store, parent.ID)
		if err != nil {
			return nil, err
		}
		agent, err := durable.Snapshot(ctx, api, harness.AgentDoc, api.ConversationID())
		if err != nil {
			return nil, err
		}
		if agent == nil || agent.Model == nil {
			return nil, errChatGrant
		}
		return &accountActionGrant{Grant: grants[0], Model: ModelRef{Provider: agent.Model.Provider, ModelID: agent.Model.ModelID}}, nil
	case durable.CompactionOverflow:
		// Overflow recovery requires a model. Account compaction stays local.
	}
	return nil, errChatGrant
}

func currentChatGrants(ctx context.Context, api harness.HookAPI, store durable.Storage, generation durable.TaskID) ([]string, error) {
	id := api.ConversationID()
	live, err := durable.Snapshot(ctx, api, harness.LiveDoc, id)
	if err != nil {
		return nil, err
	}
	if live == nil || live.Run == nil || live.Run.TaskID != generation {
		return nil, errChatGrant
	}
	var grants []string
	add := func(g string) {
		for _, existing := range grants {
			if existing == g {
				return
			}
		}
		grants = append(grants, g)
	}
	for _, input := range live.Run.Inputs {
		sub, err := store.Submission(ctx, input)
		if err != nil {
			return nil, err
		}
		if sub == nil || sub.ConversationID != id || sub.RequestID == nil {
			return nil, errChatGrant
		}
		if sub.Type == durable.SubmissionTypeContinue {
			key := continueGrantKey(id, *sub.RequestID)
			receipt, err := readAccountActionGrant(ctx, api, key)
			if err != nil {
				return nil, err
			}
			if receipt == nil || receipt.Grant == "" {
				return nil, errChatGrant
			}
			add(receipt.Grant)
			continue
		}
		if sub.Entry == nil {
			return nil, errChatGrant
		}
		entry, err := api.Entry(ctx, *sub.Entry)
		if err != nil {
			return nil, err
		}
		if entry == nil || entry.ConversationID != id || !isDexInputEntry(entry.Kind) {
			return nil, errChatGrant
		}
		m := metadata(entry.Data)
		if m.ChatGrant == "" || m.RequestID != *sub.RequestID {
			return nil, errChatGrant
		}
		add(m.ChatGrant)
	}
	if len(grants) == 0 {
		return nil, errChatGrant
	}
	return grants, nil
}
