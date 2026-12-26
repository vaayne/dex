package harness

import (
	"fmt"

	"github.com/vaayne/dex/internal/chord/delta"
	"github.com/vaayne/dex/internal/durable"
)

// admitSubmission must run before the first table write. Its result is
// provisional until the caller's commit publishes.
func admitSubmission(tx durable.Tx, conversation durable.ConversationID, draft durable.SubmissionDraft, now float64, modes QueueModes) (durable.SubmissionID, error) {
	switch draft.Type {
	case durable.SubmissionTypeInput:
		if draft.InputEntry != nil && draft.InputEntry.Kind == "" {
			return 0, fmt.Errorf("an input entry must have a non-empty kind")
		}
	case durable.SubmissionTypeWrite:
		if draft.Entry == nil {
			return 0, fmt.Errorf("a write submission requires an entry")
		}
	case durable.SubmissionTypeContinue:
	default:
		return 0, fmt.Errorf("unknown submission type %q", draft.Type)
	}
	if draft.RequestID != nil {
		record, err := tx.SubmissionByRequest(conversation, *draft.RequestID)
		if err != nil {
			return 0, err
		}
		if record != nil {
			if record.Type != draft.Type {
				return 0, fmt.Errorf("request %q already identifies a submission of type %s", *draft.RequestID, record.Type)
			}
			return record.ID, nil
		}
	}
	create := durable.SubmissionCreate{
		ConversationID: conversation, Type: draft.Type, RequestID: draft.RequestID, Notify: draft.Notify,
	}
	inbox, err := durable.TxDoc(tx, InboxDoc, conversation)
	if err != nil {
		return 0, err
	}
	queue, err := durable.DecodeDoc[InboxState](inbox.Snapshot())
	if err != nil {
		return 0, err
	}
	if draft.Type == durable.SubmissionTypeWrite && displayOnly(*draft.Entry) && !hasReset(queue.Items) {
		return appendWrite(tx, create, *draft.Entry)
	}

	live, err := durable.TxDoc(tx, LiveDoc, conversation)
	if err != nil {
		return 0, err
	}
	busy := live.Has("run")
	if busy && (draft.Type == durable.SubmissionTypeContinue ||
		(draft.Type == durable.SubmissionTypeInput && draft.WhenBusy == durable.WhenBusyReject)) {
		return 0, durable.NewConversationBusy(conversation)
	}
	if !busy && draft.Type == durable.SubmissionTypeInput && draft.WhenIdle == durable.WhenIdleReject {
		return 0, durable.NewConversationIdle(conversation)
	}
	var next boundary
	if !busy {
		next, err = prepareBoundary(tx, conversation, modes)
		if err != nil {
			return 0, err
		}
	}

	switch {
	case draft.Type == durable.SubmissionTypeContinue:
		state, err := durable.DecodeDoc[LiveState](live.Snapshot())
		if err != nil {
			return 0, err
		}
		create.Status = durable.SubmissionPlaced
		record, err := tx.CreateSubmission(create)
		if err != nil {
			return 0, err
		}
		placed, err := next.apply(tx, true, now)
		if err != nil {
			return 0, err
		}
		if state.RunFailure != nil && state.RunFailure.First != nil {
			placed.first = state.RunFailure.First
		}
		placed.inputs = append(placed.inputs, record.ID)
		return record.ID, startRun(tx, conversation, live, placed, false)

	case busy || len(queue.Items) != 0:
		create.Status = durable.SubmissionQueued
		record, err := tx.CreateSubmission(create)
		if err != nil {
			return 0, err
		}
		if err := enqueue(inbox, record.ID, draft); err != nil {
			return 0, err
		}
		if !busy {
			placed, err := next.apply(tx, true, now)
			if err != nil {
				return 0, err
			}
			if len(placed.inputs) != 0 {
				return record.ID, startRun(tx, conversation, live, placed, false)
			}
		}
		return record.ID, nil

	case draft.Type == durable.SubmissionTypeWrite:
		if next.stale(*draft.Entry) {
			create.Status, create.Reason = durable.SubmissionUnanswered, new("stale")
			record, err := tx.CreateSubmission(create)
			return record.ID, err
		}
		return appendWrite(tx, create, *draft.Entry)

	default:
		entry, err := appendInput(tx, conversation, draft.Content, draft.InputEntry, now)
		if err != nil {
			return 0, err
		}
		create.Status, create.Entry = durable.SubmissionPlaced, new(entry.ID)
		record, err := tx.CreateSubmission(create)
		if err != nil {
			return 0, err
		}
		placed := boundaryResult{inputs: []durable.SubmissionID{record.ID}, first: new(entry.ID)}
		return record.ID, startRun(tx, conversation, live, placed, false)
	}
}

func appendWrite(tx durable.Tx, create durable.SubmissionCreate, draft durable.EntryDraft) (durable.SubmissionID, error) {
	entry, err := tx.AppendEntry(create.ConversationID, draft)
	if err != nil {
		return 0, err
	}
	create.Status, create.Entry = durable.SubmissionDone, new(entry.ID)
	record, err := tx.CreateSubmission(create)
	return record.ID, err
}

func enqueue(inbox *delta.Object, id durable.SubmissionID, draft durable.SubmissionDraft) error {
	item := InboxItem{ID: id}
	if draft.Type == durable.SubmissionTypeWrite {
		entry, err := durable.ToJSONObject(draft.Entry)
		if err != nil {
			return err
		}
		if draft.Entry.HeadSelf {
			entry["head"] = "self"
		}
		item.Mode, item.Entry = InboxWrite, entry
	} else {
		content, err := durable.ToJSONValue(draft.Content)
		if err != nil {
			return err
		}
		item.Mode, item.Content = InboxFollowUp, content
		if draft.WhenBusy == durable.WhenBusySteer {
			item.Mode = InboxSteer
		}
		if draft.OnAbort == durable.OnAbortKeep {
			item.OnAbort = durable.OnAbortKeep
		}
		if draft.InputEntry != nil {
			item.Entry, err = durable.ToJSONObject(draft.InputEntry)
			if err != nil {
				return err
			}
		}
	}
	value, err := durable.ToJSONValue(item)
	if err != nil {
		return err
	}
	_, err = inbox.Array("items").Push(value)
	return err
}

func abortSubmission(tx durable.Tx, id durable.SubmissionID, conversation *durable.ConversationID) (durable.SubmissionAbortResult, error) {
	record, err := tx.Submission(id)
	if err != nil {
		return "", err
	}
	if record == nil || (conversation != nil && *conversation != record.ConversationID) {
		return durable.SubmissionNotFound, nil
	}
	if record.Status == durable.SubmissionPlaced {
		return durable.SubmissionAlreadyPlaced, nil
	}
	if record.Status != durable.SubmissionQueued {
		return durable.SubmissionSettled, nil
	}
	if err := tx.SettleSubmission(id, durable.SubmissionSettlement{Status: durable.SubmissionUnanswered, Reason: "aborted"}); err != nil {
		return "", err
	}
	return durable.SubmissionAborted, removeInboxItem(tx, record.ConversationID, id)
}
