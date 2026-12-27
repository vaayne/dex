package harness

import (
	"context"
	"encoding/json/v2"

	"github.com/vaayne/dex/harness/durable"
)

// TaskGraph contains live tasks only. A terminal task leaves the graph.
type TaskGraph struct {
	Tasks map[durable.TaskID]TaskGraphNode
}

type TaskGraphNode struct {
	ID                         durable.TaskID
	Kind                       string
	Blocked                    string
	ConversationID             durable.ConversationID
	Owner                      *durable.TaskID
	Background, AbortRequested bool
	Conversations              []durable.ConversationID
	State                      TaskGraphState
}

type TaskGraphState struct {
	Status  durable.TaskStatus
	Phase   string
	On      []durable.TaskID
	Policy  durable.JoinPolicy
	Until   *float64
	Signals []durable.SignalKey
	Outcome durable.TaskOutcomeStatus
}

func (h *harness) taskGraph(ctx context.Context) (graph TaskGraph, changed <-chan struct{}, err error) {
	err = h.session.ReadView(ctx, func(durable.DocumentReader) error {
		changed = h.change()
		tasks, err := h.scanLiveTasks(ctx)
		if err != nil {
			return err
		}
		graph.Tasks = make(map[durable.TaskID]TaskGraphNode, len(tasks))
		for _, t := range tasks {
			state := t.State
			node := TaskGraphNode{Blocked: h.blocked(t), ID: t.ID, Kind: t.Kind, ConversationID: t.ConversationID, Owner: t.Owner, Background: t.Background, AbortRequested: t.AbortRequested,
				State: TaskGraphState{Status: state.Status, On: state.On, Policy: state.Policy, Until: state.Until, Signals: state.Signals}}
			if state.Checkpoint != nil {
				cp, _ := (*state.Checkpoint).(durable.JSONObject)
				node.State.Phase, _ = cp["phase"].(string)
			}
			if state.Outcome != nil {
				node.State.Outcome = state.Outcome.Status
			}
			owned, err := scanAll(func(cursor durable.Cursor) (durable.Page[durable.ConversationRecord, durable.Cursor], error) {
				return h.store.ScanConversations(ctx, durable.ConversationQuery{OwnerTaskID: &t.ID}, 128, cursor)
			})
			if err != nil {
				return err
			}
			for _, c := range owned {
				node.Conversations = append(node.Conversations, c.ID)
			}
			graph.Tasks[t.ID] = node
		}
		return nil
	})
	return
}

type TaskGraphWatch struct {
	Snapshot TaskGraph
	Changes  <-chan TaskGraph
	cancel   context.CancelFunc
	closed   <-chan struct{}
}

func (w *TaskGraphWatch) Close() {
	w.cancel()
	<-w.closed
}

// WatchTaskGraph coalesces commits while the observer processes a snapshot.
func (h *harness) WatchTaskGraph(ctx context.Context) (*TaskGraphWatch, error) {
	first, changed, err := h.taskGraph(ctx)
	if err != nil {
		return nil, err
	}
	// Keep only the encoding for comparison. Readers own the maps and slices.
	prev, err := json.Marshal(first, json.Deterministic(true))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	changes := make(chan TaskGraph)
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		defer close(changes)
		defer cancel()
		for h.wait(ctx, changed) == nil {
			next, signal, err := h.taskGraph(ctx)
			if err != nil {
				return
			}
			changed = signal
			raw, err := json.Marshal(next, json.Deterministic(true))
			if err != nil {
				return
			}
			if string(raw) == string(prev) {
				continue
			}
			prev = raw
			select {
			case <-ctx.Done():
				return
			case <-h.ctx.Done():
				return
			case changes <- next:
			}
		}
	}()
	return &TaskGraphWatch{Snapshot: first, Changes: changes, cancel: cancel, closed: closed}, nil
}
