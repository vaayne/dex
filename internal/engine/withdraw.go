package engine

import (
	"context"
	"fmt"

	"github.com/Pi-in-Go/PiG/durable"
	"github.com/Pi-in-Go/PiG/durable/harness"
)

// Withdrawal is the native outcome of withdrawing one input.
type Withdrawal string

const (
	// Withdrawn means the input never ran. It is also the answer for an input that an earlier
	// withdrawal aborted, so a retry after a crash gets the same result.
	Withdrawn Withdrawal = "withdrawn"
	// Placed means the input already entered an execution context, or it finished.
	Placed Withdrawal = "placed"
	// NotAdmitted means native execution has no input with this request ID.
	NotAdmitted Withdrawal = "not_admitted"
)

type WithdrawnInput struct {
	Content     string       `json:"content"`
	Attachments []Attachment `json:"attachments"`
}

var withdrawnInputs = durable.DefineDocFamily(durable.DocFamilyDefinition[WithdrawnInput, string]{
	Kind: "dex.withdrawn.input", Version: 1, Family: true,
	DocumentSemantics: durable.DocumentSemantics{Scope: durable.ScopeSession}, //nolint:modernize // Generic literals require the explicit embedded type.
	Initial:           func(string) WithdrawnInput { return WithdrawnInput{} },
	CheckpointWhen:    func(WithdrawnInput, []durable.Op, durable.CheckpointInfo) bool { return false },
})

// WithdrawAccountInput returns the queued message from its private conversation.
// Keep its payload before abort so an idempotent retry can still return it.
func (a *Bots) WithdrawAccountInput(ctx context.Context, ref Ref, requestID string, check func(context.Context) error) (WithdrawnInput, Withdrawal, error) {
	conversation, release, err := a.acquireConversation(ctx, ref, false)
	if err != nil {
		return WithdrawnInput{}, "", err
	}
	defer release()
	var message WithdrawnInput
	var outcome Withdrawal
	_, err = conversation.Commit(ctx, func(tx durable.Tx) (any, error) {
		if err := check(ctx); err != nil {
			return nil, err
		}
		sub, err := tx.SubmissionByRequest(conversation.Id(), requestID)
		if err != nil {
			return nil, err
		}
		if sub == nil || sub.Type != durable.SubmissionTypeInput {
			outcome = NotAdmitted
			return nil, nil
		}
		key := fmt.Sprintf("%d/%s", conversation.Id(), requestID)
		doc, err := tx.Doc(withdrawnInputs, key, key)
		if err != nil {
			return nil, err
		}
		if sub.Status != durable.SubmissionQueued {
			if sub.Status == durable.SubmissionUnanswered && sub.Reason != nil && *sub.Reason == "aborted" && doc.Has("content") {
				message, err = durable.FromJsonValue[WithdrawnInput](doc.Snapshot())
				outcome = Withdrawn
				return nil, err
			}
			outcome = Placed
			return nil, nil
		}
		queue, err := durable.TxDoc[harness.InboxState](tx, harness.InboxDoc, conversation.Id())
		if err != nil {
			return nil, err
		}
		inbox, err := durable.DecodeDoc[harness.InboxState](queue.Snapshot())
		if err != nil {
			return nil, err
		}
		for _, item := range inbox.Items {
			if item.Id != sub.Id || item.Entry == nil {
				continue
			}
			raw, _ := item.Entry.Get("data")
			meta := metadata(raw)
			if meta.Kind != "message" || meta.Origin != "web" || meta.RequestID != requestID || meta.ChatGrant == "" {
				break
			}
			message = WithdrawnInput{Content: meta.Content, Attachments: meta.Attachments}
			attachments, err := durable.ToJsonValue(message.Attachments)
			if err != nil {
				return nil, err
			}
			if err := doc.Set("content", message.Content); err != nil {
				return nil, err
			}
			return nil, doc.Set("attachments", attachments)
		}
		outcome = NotAdmitted
		return nil, nil
	})
	if err != nil || outcome != "" {
		return message, outcome, err
	}
	h, err := a.harness(ctx, ref.BotID)
	if err != nil {
		return WithdrawnInput{}, "", err
	}
	if err := check(ctx); err != nil {
		return WithdrawnInput{}, "", err
	}
	outcome, err = withdrawNative(ctx, h, conversation, requestID)
	return message, outcome, err
}

// PeekWithdrawal reads the native state without waiting for the execution serialization gate.
// The result is a snapshot; placement can race with a later Stop.
func (a *Bots) PeekWithdrawal(ctx context.Context, ref Ref, requestID string) (Withdrawal, error) {
	if requestID == "" {
		return "", fmt.Errorf("%w: request ID is required", ErrInvalidInput)
	}
	if err := a.begin(ref.BotID); err != nil {
		return "", err
	}
	defer a.end(ref.BotID)
	conversation, err := a.conversation(ctx, ref)
	if err != nil {
		return "", err
	}
	var record *durable.SubmissionRecord
	if _, err := conversation.Commit(ctx, func(tx durable.Tx) (any, error) {
		var err error
		record, err = tx.SubmissionByRequest(conversation.Id(), requestID)
		return nil, err
	}); err != nil {
		return "", err
	}
	if record == nil {
		return NotAdmitted, nil
	}
	if record.Status == durable.SubmissionQueued || (record.Status == durable.SubmissionUnanswered && record.Reason != nil && *record.Reason == "aborted") {
		return Withdrawn, nil
	}
	return Placed, nil
}

// Withdraw removes one queued input by its business request ID. The native transaction decides
// whether the input is still queued; a placed input keeps running.
func (a *Bots) Withdraw(ctx context.Context, ref Ref, requestID string) (Withdrawal, error) {
	if requestID == "" {
		return "", fmt.Errorf("%w: request ID is required", ErrInvalidInput)
	}
	conversation, release, err := a.acquireConversation(ctx, ref, false)
	if err != nil {
		return "", err
	}
	defer release()
	h, err := a.harness(ctx, ref.BotID)
	if err != nil {
		return "", err
	}
	return withdrawNative(ctx, h, conversation, requestID)
}

func withdrawNative(ctx context.Context, h harness.Harness, conversation harness.Conversation, requestID string) (Withdrawal, error) {
	var record *durable.SubmissionRecord
	if _, err := conversation.Commit(ctx, func(tx durable.Tx) (any, error) {
		var err error
		record, err = tx.SubmissionByRequest(conversation.Id(), requestID)
		return nil, err
	}); err != nil {
		return "", err
	}
	if record == nil {
		return NotAdmitted, nil
	}
	native, err := h.Submission(ctx, record.Id)
	if err != nil {
		return "", err
	}
	result, err := native.Abort(ctx)
	if err != nil {
		return "", err
	}
	switch result {
	case durable.SubmissionAborted:
		return Withdrawn, nil
	case durable.SubmissionSettled:
		settled, err := native.Status(ctx)
		if err != nil {
			return "", err
		}
		// An earlier withdrawal can have aborted the input before the receipt write failed.
		if settled.Status == durable.SubmissionUnanswered && settled.Reason != nil && *settled.Reason == "aborted" {
			return Withdrawn, nil
		}
		return Placed, nil
	case durable.SubmissionAlreadyPlaced:
		return Placed, nil
	case durable.SubmissionNotFound:
		return NotAdmitted, nil
	}
	return "", fmt.Errorf("unknown submission abort result %q", result)
}
