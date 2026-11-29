package engine

import (
	"context"

	"github.com/MichaelKinsy/PiG/durable"
)

const agyDisplayInput = "dex.agy_display_input"

type agyDisplay struct {
	Input inputMetadata `json:"input"`
	At    int64         `json:"at"`
}

// RecordAgyInput writes an accepted Web dispatch or its result to the native
// transcript without placing model input. PiG admits display writes even while
// the conversation is busy. The native request ID makes receipt repair safe.
func (a *Bots) RecordAgyInput(ctx context.Context, ref Ref, input Input, at int64) error {
	if err := a.begin(ref.BotID); err != nil {
		return err
	}
	defer a.end(ref.BotID)
	unlock, err := a.lock(ctx, ref)
	if err != nil {
		return err
	}
	defer unlock()
	conversation, err := a.conversation(ctx, ref)
	if err != nil {
		return err
	}
	data, err := durable.ToJsonValue(agyDisplay{At: at, Input: inputMetadata{RequestID: input.RequestID, Kind: input.Kind, Content: input.Content, Origin: input.Origin}})
	if err != nil {
		return err
	}
	_, err = conversation.Commit(ctx, func(tx durable.Tx) (any, error) {
		existing, err := tx.SubmissionByRequest(conversation.Id(), input.RequestID)
		if err != nil || existing != nil {
			return nil, err
		}
		if err := input.BeforeAdmission(ctx); err != nil {
			return nil, err
		}
		_, err = conversation.SubmitIn(tx, durable.SubmissionDraft{
			Type: durable.SubmissionTypeWrite, RequestId: &input.RequestID,
			Entry: &durable.EntryDraft{Kind: agyDisplayInput, Data: data},
		})
		return nil, err
	})
	return err
}
