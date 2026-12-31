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
	var tasks []durable.RawTask
	err = h.session.ReadView(ctx, func(durable.DocumentReader) error {
		changed = h.change()
		var scanErr error
		tasks, scanErr = h.scanLiveTasks(ctx)
		return scanErr
	})
	if err != nil {
		return graph, changed, err
	}
	blocked := make(map[durable.TaskID]string, len(tasks))
	for _, t := range tasks {
		reason := "dependency_unavailable"
		if deps, depErr := h.dependencies(ctx, t.ConversationID); depErr == nil {
			reason = h.blockedBy(t, deps.Registry.Task(t.Kind))
		}
		blocked[t.ID] = reason
	}
	ownedByTask := map[durable.TaskID][]durable.ConversationID{}
	err = h.session.ReadView(ctx, func(durable.DocumentReader) error {
		for _, t := range tasks {
			owned, scanErr := scanAll(func(cursor durable.Cursor) (durable.Page[durable.ConversationRecord, durable.Cursor], error) {
				return h.store.ScanConversations(ctx, durable.ConversationQuery{OwnerTaskID: &t.ID}, 128, cursor)
			})
			if scanErr != nil {
				return scanErr
			}
			for _, c := range owned {
				ownedByTask[t.ID] = append(ownedByTask[t.ID], c.ID)
			}
		}
		return nil
	})
	if err != nil {
		return graph, changed, err
	}
	graph.Tasks = make(map[durable.TaskID]TaskGraphNode, len(tasks))
	for _, t := range tasks {
		state := t.State
		node := TaskGraphNode{Blocked: blocked[t.ID], ID: t.ID, Kind: t.Kind, ConversationID: t.ConversationID, Owner: t.Owner, Background: t.Background, AbortRequested: t.AbortRequested,
			State: TaskGraphState{Status: state.Status, On: state.On, Policy: state.Policy, Until: state.Until, Signals: state.Signals}}
		if state.Checkpoint != nil {
			cp, _ := (*state.Checkpoint).(durable.JSONObject)
			node.State.Phase, _ = cp["phase"].(string)
		}
		if state.Outcome != nil {
			node.State.Outcome = state.Outcome.Status
		}
		node.Conversations = ownedByTask[t.ID]
		graph.Tasks[t.ID] = node
	}
	return graph, changed, nil
}

type TaskGraphWatch = Watch[TaskGraph]

type Watch[T any] struct {
	Snapshot T
	Changes  <-chan T
	cancel   context.CancelFunc
	closed   <-chan struct{}
}

func (w *Watch[T]) Close() {
	w.cancel()
	<-w.closed
}

// WatchTaskGraph coalesces commits while the observer processes a snapshot.
func (h *harness) WatchTaskGraph(ctx context.Context) (*TaskGraphWatch, error) {
	return observe(ctx, h, h.taskGraph)
}

func observe[T any](ctx context.Context, h *harness, read func(context.Context) (T, <-chan struct{}, error)) (*Watch[T], error) {
	first, changed, err := read(ctx)
	if err != nil {
		return nil, err
	}
	// Keep only the encoding for comparison. Readers own the maps and slices.
	prev, err := json.Marshal(first, json.Deterministic(true))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	changes := make(chan T)
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		defer close(changes)
		defer cancel()
		for h.wait(ctx, changed) == nil {
			next, signal, err := read(ctx)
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
	return &Watch[T]{Snapshot: first, Changes: changes, cancel: cancel, closed: closed}, nil
}

// WatchDocument delivers a nil snapshot when the document does not exist.
func (h *harness) WatchDocument(ctx context.Context, address durable.DocumentAddress) (*Watch[*durable.StoredDocument], error) {
	if address.Key != nil {
		address.Key = new(*address.Key)
	}
	return observe(ctx, h, func(ctx context.Context) (doc *durable.StoredDocument, changed <-chan struct{}, err error) {
		err = h.session.ReadView(ctx, func(read durable.DocumentReader) error {
			changed = h.docChange(address)
			doc, err = read.Snapshot(ctx, address, durable.CurrentDocumentPoint)
			return err
		})
		return doc, changed, err
	})
}
