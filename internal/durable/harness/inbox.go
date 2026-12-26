package harness

import (
	"maps"
	"slices"

	"github.com/vaayne/dex/internal/ai"
	"github.com/vaayne/dex/internal/chord/delta"
	"github.com/vaayne/dex/internal/durable"
)

type InboxMode string

const (
	InboxSteer    InboxMode = "steer"
	InboxFollowUp InboxMode = "followUp"
	InboxWrite    InboxMode = "write"
)

type InboxItem struct {
	ID      durable.SubmissionID `json:"id"`
	Mode    InboxMode            `json:"mode"`
	Content durable.JSONValue    `json:"content,omitempty"`
	Entry   durable.JSONObject   `json:"entry,omitempty"`
	OnAbort durable.OnAbort      `json:"onAbort,omitempty"`
}

type InboxState struct {
	Items []InboxItem `json:"items"`
}

type WithdrawnInput = durable.WithdrawnInput

var InboxDoc = durable.DefineDoc(durable.DocDefinition[InboxState]{
	Kind:              "pi.inbox",
	Version:           1,
	DocumentSemantics: durable.NewLatestConversationSemantics(durable.ForkInitial).DocumentSemantics,
	Initial:           func() InboxState { return InboxState{Items: []InboxItem{}} },
	CheckpointWhenRaw: func(value durable.JSONObject, _ []durable.Op, _ durable.CheckpointInfo) bool {
		items, _ := value["items"].([]any)
		return len(items) == 0
	},
})

type QueueModes struct {
	SteeringMode durable.QueueMode
	FollowUpMode durable.QueueMode
}

type boundary struct {
	conversation durable.ConversationID
	inbox        *delta.Object
	modes        QueueModes
	head         *durable.EntryID
}

type boundaryResult struct {
	inputs []durable.SubmissionID
	first  *durable.EntryID
	reset  bool
}

func prepareBoundary(tx durable.Tx, id durable.ConversationID, modes QueueModes) (boundary, error) {
	marker, err := tx.LatestHeadMarker(id)
	if err != nil {
		return boundary{}, err
	}
	inbox, err := durable.TxDoc(tx, InboxDoc, id)
	if err != nil {
		return boundary{}, err
	}
	result := boundary{conversation: id, inbox: inbox, modes: modes}
	if marker != nil {
		result.head = marker.Head
	}
	return result, nil
}

func (b boundary) stale(draft durable.EntryDraft) bool {
	return draft.Head != nil && b.head != nil && *draft.Head < *b.head
}

func hasReset(items []InboxItem) bool {
	return slices.ContainsFunc(items, func(item InboxItem) bool {
		return item.Mode == InboxWrite && item.Entry["head"] == "self"
	})
}

func displayOnly(entry durable.EntryDraft) bool {
	return entry.Model == nil && entry.Head == nil && !entry.HeadSelf && entry.Edits == nil
}

func appendInput(tx durable.Tx, id durable.ConversationID, content durable.UserInput, input *durable.InputEntry, now float64) (durable.EntryRecord, error) {
	draft := durable.EntryDraft{
		Kind:  "pi.user",
		Model: []ai.Message{ai.UserMessage{Content: content, Timestamp: int64(now)}},
	}
	if input != nil {
		draft.Kind, draft.Data = input.Kind, input.Data
	}
	return tx.AppendEntry(id, draft)
}

func (b boundary) apply(tx durable.Tx, final bool, now float64) (boundaryResult, error) {
	state, err := durable.DecodeDoc[InboxState](b.inbox.Snapshot())
	if err != nil {
		return boundaryResult{}, err
	}
	result := boundaryResult{reset: hasReset(state.Items)}
	final = final || result.reset

	var writes, inputs []int
	steered, followed := false, false
	for i, item := range state.Items {
		switch {
		case item.Mode == InboxWrite:
			writes = append(writes, i)
		case item.Mode == InboxSteer && (!steered || b.modes.SteeringMode == durable.QueueAll):
			inputs = append(inputs, i)
			steered = true
		case item.Mode == InboxFollowUp && final && (!followed || b.modes.FollowUpMode == durable.QueueAll):
			inputs = append(inputs, i)
			followed = true
		}
	}

	// Writes go first so input submitted before a reset enters the new context.
	for _, i := range writes {
		item := state.Items[i]
		entryJSON := item.Entry
		isReset := entryJSON["head"] == "self"
		if isReset {
			entryJSON = maps.Clone(entryJSON)
			delete(entryJSON, "head")
		}
		draft, err := durable.FromJSONValue[durable.EntryDraft](entryJSON)
		draft.HeadSelf = isReset
		if err != nil {
			return boundaryResult{}, err
		}
		if b.stale(draft) {
			if err := tx.SettleSubmission(item.ID, durable.SubmissionSettlement{Status: durable.SubmissionUnanswered, Reason: "stale"}); err != nil {
				return boundaryResult{}, err
			}
			continue
		}
		entry, err := tx.AppendEntry(b.conversation, draft)
		if err != nil {
			return boundaryResult{}, err
		}
		if entry.Head != nil {
			b.head = entry.Head
		}
		if err := tx.PlaceSubmission(item.ID, entry.ID); err != nil {
			return boundaryResult{}, err
		}
		if result.first == nil {
			result.first = new(entry.ID)
		}
	}
	for _, i := range inputs {
		item := state.Items[i]
		content, err := durable.DecodeUserContent(item.Content)
		if err != nil {
			return boundaryResult{}, err
		}
		var input *durable.InputEntry
		if item.Entry != nil {
			entry, err := durable.FromJSONValue[durable.InputEntry](item.Entry)
			if err != nil {
				return boundaryResult{}, err
			}
			input = &entry
		}
		entry, err := appendInput(tx, b.conversation, content, input, now)
		if err != nil {
			return boundaryResult{}, err
		}
		if err := tx.PlaceSubmission(item.ID, entry.ID); err != nil {
			return boundaryResult{}, err
		}
		if result.first == nil {
			result.first = new(entry.ID)
		}
		result.inputs = append(result.inputs, item.ID)
	}

	removed := make([]int, 0, len(writes)+len(inputs))
	removed = append(removed, writes...)
	removed = append(removed, inputs...)
	slices.Sort(removed)
	queue := b.inbox.Array("items")
	for _, i := range slices.Backward(removed) {
		if _, err := queue.Splice(i, 1); err != nil {
			return boundaryResult{}, err
		}
	}
	return result, nil
}

func removeInboxItem(tx durable.Tx, conversation durable.ConversationID, id durable.SubmissionID) error {
	inbox, err := durable.TxDoc(tx, InboxDoc, conversation)
	if err != nil {
		return err
	}
	queue := inbox.Array("items")
	for i := range queue.Len() {
		if queue.Object(i).Get("id") == float64(id) {
			_, err := queue.Splice(i, 1)
			return err
		}
	}
	return nil
}

// WithdrawQueuedInputsFor settles every input, including those marked keep.
// Passive writes remain queued.
func WithdrawQueuedInputsFor(tx durable.Tx, id durable.ConversationID, reason string) error {
	_, err := withdrawInputs(tx, id, reason, false)
	return err
}

func withdrawInputs(tx durable.Tx, id durable.ConversationID, reason string, keepOnAbort bool) ([]WithdrawnInput, error) {
	inbox, err := durable.TxDoc(tx, InboxDoc, id)
	if err != nil {
		return nil, err
	}
	state, err := durable.DecodeDoc[InboxState](inbox.Snapshot())
	if err != nil {
		return nil, err
	}
	var withdrawn []WithdrawnInput
	queue := inbox.Array("items")
	for i, item := range slices.Backward(state.Items) {
		if item.Mode == InboxWrite || (keepOnAbort && item.OnAbort == durable.OnAbortKeep) {
			continue
		}
		if err := tx.SettleSubmission(item.ID, durable.SubmissionSettlement{Status: durable.SubmissionUnanswered, Reason: reason}); err != nil {
			return nil, err
		}
		if _, err := queue.Splice(i, 1); err != nil {
			return nil, err
		}
		withdrawn = append(withdrawn, WithdrawnInput{
			ID: item.ID, Mode: string(item.Mode), Content: item.Content, Entry: item.Entry, OnAbort: item.OnAbort, ConversationID: id,
		})
	}
	slices.Reverse(withdrawn)
	return withdrawn, nil
}
