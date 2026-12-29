package engine

import (
	"context"
	"fmt"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/durable"
)

type compactReceipt struct {
	TaskID         durable.TaskID         `json:"taskId"`
	ConversationID durable.ConversationID `json:"conversationId"`
	Instructions   string                 `json:"instructions"`
}

var compactReceipts = durable.DocumentDefinition{
	Kind: "dex.compact.receipt", Version: 1,
	Initial: func() (durable.JSONObject, error) { return durable.JSONObject{}, nil },
}

type compactAdmission struct {
	id      durable.TaskID
	created bool
}

// compactOnce commits the operation key with the PiG compaction task.
func compactOnce(ctx context.Context, conversation harness.Conversation, conversationID durable.ConversationID, requestID, instructions string, input Input, configure func(durable.Tx) error) (compactAdmission, error) {
	result, err := conversation.Commit(ctx, func(tx durable.Tx) (any, error) {
		doc, err := tx.Document(durable.DocumentAddress{Kind: compactReceipts.Kind, Scope: durable.DocumentRecordScope{Kind: durable.ScopeSession}, Key: &requestID}, compactReceipts)
		if err != nil {
			return nil, err
		}
		receipt, err := durable.FromJSONValue[compactReceipt](doc.Snapshot())
		if err != nil {
			return nil, err
		}
		if receipt.TaskID != 0 {
			if receipt.ConversationID != conversationID || receipt.Instructions != instructions {
				return nil, fmt.Errorf("%w: compact request ID belongs to another operation", ErrInvalidInput)
			}
			return compactAdmission{id: receipt.TaskID}, nil
		}
		if input.BeforeAdmission != nil {
			if err := input.BeforeAdmission(ctx); err != nil {
				return nil, err
			}
		}
		if configure != nil {
			if err := configure(tx); err != nil {
				return nil, err
			}
		}
		var keep *string
		if instructions != "" {
			keep = &instructions
		}
		id, err := harness.CreateCompaction(tx, conversationID, harness.CompactionInput{Reason: durable.CompactionManual, Instructions: keep}, nil)
		if err != nil {
			return nil, err
		}
		if err := doc.Set("taskId", int64(id)); err != nil {
			return nil, err
		}
		if err := doc.Set("conversationId", int64(conversationID)); err != nil {
			return nil, err
		}
		if err := doc.Set("instructions", instructions); err != nil {
			return nil, err
		}
		if input.ChatGrant != "" {
			if err := storeAccountActionGrant(tx, compactGrantKey(id), input); err != nil {
				return nil, err
			}
		}
		return compactAdmission{id: id, created: true}, nil
	})
	if err != nil {
		return compactAdmission{}, err
	}
	return result.(compactAdmission), nil //nolint:forcetypeassert // The transaction returns compactAdmission on success.
}
