// Package live serves typed engine transcripts as server-sent events.
package live

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sync"
	"time"

	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
)

type cliEvent struct {
	Type        string           `json:"type"`
	Running     bool             `json:"running"`
	Phase       string           `json:"phase,omitempty"`
	Tool        string           `json:"tool,omitempty"`
	Tasks       []engine.CLITask `json:"tasks,omitempty"`
	CanStopTask bool             `json:"canStopTask,omitzero"`
}

type queueEvent struct {
	Type  string        `json:"type"`
	Items []engine.Item `json:"items"`
}

const heartbeat = 15 * time.Second

type subscriber struct {
	signal  chan struct{}
	pending map[int64]struct{}
}

// Hub routes reference and child-state notifications to each transcript connection.
type Hub struct {
	sessions  *session.Service
	bots      *engine.Bots
	mu        sync.Mutex
	bySession map[int64]map[*subscriber]struct{}
}

func New(sessions *session.Service, bots *engine.Bots) *Hub {
	return &Hub{sessions: sessions, bots: bots, bySession: map[int64]map[*subscriber]struct{}{}}
}

// Changed coalesces notifications for the session and parents that observe this child.
func (h *Hub) Changed(sessionID int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.bySession[sessionID] {
		sub.pending[sessionID] = struct{}{}
		select {
		case sub.signal <- struct{}{}:
		default:
		}
	}
}

func (h *Hub) Open(ctx context.Context, botID string, sessionID int64) (io.ReadCloser, error) {
	return h.open(ctx, botID, sessionID, false)
}

func (h *Hub) OpenWeb(ctx context.Context, botID string, sessionID int64) (io.ReadCloser, error) {
	return h.open(ctx, botID, sessionID, true)
}

func (h *Hub) open(ctx context.Context, botID string, sessionID int64, web bool) (io.ReadCloser, error) {
	c, err := h.sessions.LiveState(ctx, botID, sessionID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	sub := &subscriber{signal: make(chan struct{}, 1), pending: map[int64]struct{}{}}
	h.subscribe(c.ID, sub)
	reader, writer := io.Pipe()
	stop := context.AfterFunc(ctx, func() { _ = writer.CloseWithError(ctx.Err()) })
	go func() {
		err := h.serve(ctx, botID, c, sub, writer, web)
		h.unsubscribe(c.ID, sub)
		stop()
		cancel()
		_ = writer.CloseWithError(err)
	}()
	return &streamReader{PipeReader: reader, cancel: cancel}, nil
}

type streamReader struct {
	*io.PipeReader
	cancel context.CancelFunc
}

func (r *streamReader) Close() error { r.cancel(); return r.PipeReader.Close() }

func (h *Hub) serve(ctx context.Context, botID string, c session.LiveState, sub *subscriber, writer io.Writer, web bool) error {
	children := map[int64]string{}
	states := map[int64]string{}
	defer func() {
		for id := range children {
			h.unsubscribe(id, sub)
		}
	}()
	send := func(event childEvent) error {
		if states[event.SessionID] == event.State {
			return nil
		}
		if err := writeJSONEvent(writer, "child", event); err != nil {
			return err
		}
		states[event.SessionID] = event.State
		return nil
	}
	observe := func(event engine.Event) error {
		if event.Type != "snapshot" && event.Type != "item" {
			return nil
		}
		found := map[int64]string{}
		items := event.Items
		if event.Item != nil {
			items = []engine.Item{*event.Item}
		}
		for _, item := range items {
			if id, bot := childRef(item, botID); id != 0 && id != c.ID {
				found[id] = cmp.Or(bot, found[id])
			}
		}
		if event.Type == "snapshot" {
			for id, bot := range children {
				if _, ok := found[id]; !ok {
					h.unsubscribe(id, sub)
					delete(children, id)
					if err := send(childEvent{Type: "child", SessionID: id, BotID: bot, State: "unavailable"}); err != nil {
						return err
					}
					delete(states, id)
				}
			}
		}
		for id, bot := range found {
			if _, ok := children[id]; ok {
				continue
			}
			if bot == "" {
				var err error
				bot, err = h.sessions.ChildBotID(ctx, c.ID, id)
				if errors.Is(err, session.ErrNotFound) {
					continue
				}
				if err != nil {
					return err
				}
			}
			// Register before the state read, so a native change during the read cannot be lost.
			h.subscribe(id, sub)
			state, err := h.childState(ctx, c.ID, id, bot, nil)
			if err != nil {
				h.unsubscribe(id, sub)
				if errors.Is(err, session.ErrNotFound) {
					continue
				}
				return err
			}
			children[id] = bot
			if err := send(state); err != nil {
				return err
			}
		}
		return nil
	}
	var watch *engine.Watch
	var execID int64
	var lastCLI *engine.CLILiveState
	var lastQueue []engine.Item
	running := false
	emitCLI := func() error {
		if execID == 0 {
			return nil
		}
		next := h.bots.CLILiveState(engine.Ref{BotID: botID, ID: execID})
		if next == nil {
			if lastCLI == nil {
				return nil
			}
			lastCLI = nil
			return writeJSONEvent(writer, "cli", cliEvent{Type: "cli", Running: false})
		}
		if reflect.DeepEqual(lastCLI, next) {
			return nil
		}
		cp := *next
		if len(next.Tasks) > 0 {
			cp.Tasks = append([]engine.CLITask(nil), next.Tasks...)
		}
		lastCLI = &cp
		return writeJSONEvent(writer, "cli", cliEvent{
			Type:        "cli",
			Running:     cp.Running,
			Phase:       cp.Phase,
			Tool:        cp.Tool,
			Tasks:       cp.Tasks,
			CanStopTask: cp.CanStopTask,
		})
	}
	emitQueue := func(initial bool) error {
		items, err := h.sessions.PendingQueuedUserItems(ctx, c.ID)
		if err != nil {
			return err
		}
		if initial && len(items) == 0 {
			lastQueue = nil
			return nil
		}
		if reflect.DeepEqual(lastQueue, items) {
			return nil
		}
		lastQueue = items
		out := items
		if out == nil {
			out = []engine.Item{}
		}
		return writeJSONEvent(writer, "queue", queueEvent{Type: "queue", Items: out})
	}
	ownState := func() error {
		var native *bool
		if watch != nil {
			native = &running
		}
		state, err := h.childState(ctx, c.ID, c.ID, botID, native)
		if err != nil {
			return err
		}
		return send(state)
	}
	defer func() {
		if watch != nil {
			watch.Close()
		}
	}()
	attach := func() error {
		if watch != nil {
			return nil
		}
		latest, err := h.sessions.LiveState(ctx, botID, c.ID)
		if err != nil {
			return err
		}
		if latest.ExecutionID == 0 {
			return nil
		}
		execID = latest.ExecutionID
		watch, err = h.bots.Watch(ctx, engine.Ref{BotID: botID, ID: latest.ExecutionID})
		if err != nil {
			return err
		}
		running = watch.Snapshot.Running
		if err := writeEvent(writer, watch.Snapshot); err != nil {
			return err
		}
		if err := emitCLI(); err != nil {
			return err
		}
		return observe(watch.Snapshot)
	}
	// Register before rereading the reference, so admission cannot be missed.
	if err := attach(); err != nil {
		return err
	}
	if watch == nil {
		if err := writeEvent(writer, engine.Event{Type: "snapshot", Items: []engine.Item{}}); err != nil {
			return err
		}
	}
	if err := emitQueue(true); err != nil {
		return err
	}
	notifications := notificationStream(ctx, writer, func(ctx context.Context, after int64, limit int) (session.NotificationPage, error) {
		return h.sessions.TimelineNotifications(ctx, botID, c.ID, "", after, limit)
	})
	if !web {
		notifications = func(bool) error { return nil }
	}
	if err := notifications(true); err != nil {
		return err
	}
	if err := ownState(); err != nil {
		return err
	}
	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	for {
		var events <-chan engine.Event
		if watch != nil {
			events = watch.Events
		}
		select {
		case <-ctx.Done():
			return nil
		case <-sub.signal:
			h.mu.Lock()
			pending := sub.pending
			sub.pending = map[int64]struct{}{}
			h.mu.Unlock()
			for id := range pending {
				if id == c.ID {
					if err := attach(); err != nil {
						return err
					}
					if err := emitCLI(); err != nil {
						return err
					}
					if err := emitQueue(false); err != nil {
						return err
					}
					if err := notifications(false); err != nil {
						return err
					}
					if err := ownState(); err != nil {
						return err
					}
				} else if bot, ok := children[id]; ok {
					state, err := h.childState(ctx, c.ID, id, bot, nil)
					if err != nil {
						return err
					}
					if err := send(state); err != nil {
						return err
					}
				}
			}
		case event, ok := <-events:
			if !ok {
				return nil
			}
			if err := writeEvent(writer, event); err != nil {
				return err
			}
			if err := observe(event); err != nil {
				return err
			}
			if event.Type == "snapshot" || event.Type == "run" {
				running = event.Running
				if err := emitCLI(); err != nil {
					return err
				}
				if err := ownState(); err != nil {
					return err
				}
			}
		case <-tick.C:
			if _, err := io.WriteString(writer, ": ping\n\n"); err != nil {
				return err
			}
		}
	}
}

func notificationStream(ctx context.Context, writer io.Writer, read func(context.Context, int64, int) (session.NotificationPage, error)) func(bool) error {
	var position int64
	return func(initial bool) error {
		limit := -1
		if initial {
			limit = 30
		}
		page, err := read(ctx, position, limit)
		if err != nil {
			return err
		}
		if !initial && len(page.Notifications) == 0 {
			return nil
		}
		position = page.Position
		return writeJSONEvent(writer, "notifications", struct {
			Type    string `json:"type"`
			Initial bool   `json:"initial"`
			session.NotificationPage
		}{"notifications", initial, page})
	}
}

func writeEvent(w io.Writer, event engine.Event) error {
	return writeJSONEvent(w, event.Type, event)
}

func writeJSONEvent(w io.Writer, kind string, event any) error {
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, raw)
	return err
}

// Detail returns the full tool output or thought of one committed item.
func (h *Hub) Detail(ctx context.Context, botID string, sessionID, entryID int64, itemID string) (engine.Item, error) {
	c, err := h.sessions.Get(ctx, botID, sessionID)
	if err != nil {
		return engine.Item{}, err
	}
	if c.ExecutionID == 0 {
		return engine.Item{}, engine.ErrItemNotFound
	}
	return h.bots.Detail(ctx, engine.Ref{BotID: botID, ID: c.ExecutionID}, entryID, itemID)
}

func (h *Hub) History(ctx context.Context, botID string, sessionID, before int64, limit int) (engine.History, error) {
	c, err := h.sessions.Get(ctx, botID, sessionID)
	if err != nil {
		return engine.History{}, err
	}
	if c.ExecutionID == 0 {
		return engine.History{Items: []engine.Item{}}, nil
	}
	return h.bots.History(ctx, engine.Ref{BotID: botID, ID: c.ExecutionID}, before, limit)
}

// Check the identity after the pipe unblocks. A snapshot can span several
// HTTP writes, and the caller can lose access while waiting for the next one.
type transcriptReader struct {
	*streamReader
	ctx    context.Context
	verify func(context.Context) error
}

func (r *transcriptReader) Read(p []byte) (int, error) {
	n, err := r.PipeReader.Read(p)
	if n > 0 {
		if denied := r.verify(r.ctx); denied != nil {
			clear(p[:n])
			_ = r.Close()
			return 0, denied
		}
	}
	return n, err
}

// OpenTranscript streams only the native conversation. An empty archived Main
// has no execution and must not start one to show an empty snapshot.
func OpenTranscript(ctx context.Context, watch *engine.Watch, verify func(context.Context) error) io.ReadCloser {
	return OpenAccountTranscript(ctx, watch, verify, nil)
}

// OpenAccountTranscript sends notifications from the caller's Session projection.
func OpenAccountTranscript(ctx context.Context, watch *engine.Watch, verify func(context.Context) error, notices func(context.Context, int64, int) (session.NotificationPage, error)) io.ReadCloser {
	ctx, cancel := context.WithCancel(ctx)
	reader, writer := io.Pipe()
	stop := context.AfterFunc(ctx, func() { _ = writer.CloseWithError(ctx.Err()) })
	go func() {
		defer cancel()
		defer stop()
		snapshot := engine.Event{Type: "snapshot", Items: []engine.Item{}}
		var events <-chan engine.Event
		if watch != nil {
			defer watch.Close()
			snapshot = watch.Snapshot
			events = watch.Events
		}
		tick := time.NewTicker(heartbeat)
		defer tick.Stop()
		emit := func(bool) error { return nil }
		if notices != nil {
			emit = notificationStream(ctx, writer, notices)
		}
		err := writeEvent(writer, snapshot)
		if err == nil {
			err = emit(true)
		}
		for err == nil {
			select {
			case <-ctx.Done():
				err = ctx.Err()
			case event, ok := <-events:
				if !ok {
					err = io.EOF
					break
				}
				err = writeEvent(writer, event)
				if err == nil && (event.Type == "run" || event.Type == "snapshot") {
					err = emit(false)
				}
			case <-tick.C:
				err = emit(false)
				if err == nil {
					_, err = io.WriteString(writer, ": ping\n\n")
				}
			}
		}
		_ = writer.CloseWithError(err)
	}()
	return &transcriptReader{streamReader: &streamReader{PipeReader: reader, cancel: cancel}, ctx: ctx, verify: verify}
}
