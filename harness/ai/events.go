package ai

import (
	"context"
	"fmt"
	"iter"
	"maps"
	"sync"
	"time"
)

type AssistantEventType string

const (
	EventStart         AssistantEventType = "start"
	EventTextStart     AssistantEventType = "text_start"
	EventTextDelta     AssistantEventType = "text_delta"
	EventTextEnd       AssistantEventType = "text_end"
	EventThinkingStart AssistantEventType = "thinking_start"
	EventThinkingDelta AssistantEventType = "thinking_delta"
	EventThinkingEnd   AssistantEventType = "thinking_end"
	EventToolCallStart AssistantEventType = "toolcall_start"
	EventToolCallDelta AssistantEventType = "toolcall_delta"
	EventToolCallEnd   AssistantEventType = "toolcall_end"
	EventDone          AssistantEventType = "done"
	EventError         AssistantEventType = "error"
)

type StreamEvent struct {
	ContentIndex int
	Delta        string
	Type         AssistantEventType
	Reason       StopReason
	Message      *AssistantMessage
}

func (e StreamEvent) EventType() AssistantEventType { return e.Type }

type AssistantMessageEventStream struct {
	mu      sync.Mutex
	queue   []StreamEvent
	changed chan struct{}
	started time.Time
	ended   bool
	result  *AssistantMessage
}

func NewAssistantMessageEventStream() *AssistantMessageEventStream {
	return &AssistantMessageEventStream{changed: make(chan struct{})}
}

func (s *AssistantMessageEventStream) Push(event StreamEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return fmt.Errorf("assistant stream has ended")
	}
	if s.started.IsZero() && event.Type != EventStart && event.Type != EventError {
		return fmt.Errorf("assistant stream has not started")
	}
	if event.Type == EventStart {
		if !s.started.IsZero() {
			return fmt.Errorf("assistant stream already started")
		}
		s.started = time.Now()
	}
	event.Message = cloneAssistantMessage(event.Message)
	if event.Type == EventDone || event.Type == EventError {
		s.finish(event.Message)
	}
	s.queue = append(s.queue, event)
	s.notify()
	return nil
}

func cloneAssistantMessage(msg *AssistantMessage) *AssistantMessage {
	if msg == nil {
		return nil
	}
	cp := *msg
	if msg.DurationMs != nil {
		cp.DurationMs = new(*msg.DurationMs)
	}
	if len(msg.Content) > 0 {
		cp.Content = make([]AssistantContentBlock, len(msg.Content))
		for i, block := range msg.Content {
			if call, ok := block.(ToolCall); ok {
				call.Arguments = maps.Clone(call.Arguments)
				block = call
			}
			cp.Content[i] = block
		}
	}
	return &cp
}

func (s *AssistantMessageEventStream) finish(result *AssistantMessage) {
	if result != nil && !s.started.IsZero() && result.DurationMs == nil {
		result.DurationMs = new(time.Since(s.started).Milliseconds())
	}
	s.result, s.ended = result, true
}

func (s *AssistantMessageEventStream) notify() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *AssistantMessageEventStream) End(result ...*AssistantMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	var message *AssistantMessage
	if len(result) > 0 {
		message = result[0]
	}
	s.finish(message)
	s.notify()
}

func (s *AssistantMessageEventStream) Events(ctx context.Context) iter.Seq[StreamEvent] {
	return func(yield func(StreamEvent) bool) {
		for ctx.Err() == nil {
			s.mu.Lock()
			if len(s.queue) > 0 {
				event := s.queue[0]
				s.queue[0] = StreamEvent{}
				s.queue = s.queue[1:]
				s.mu.Unlock()
				if !yield(event) {
					return
				}
				continue
			}
			ended, changed := s.ended, s.changed
			s.mu.Unlock()
			if ended {
				return
			}
			select {
			case <-changed:
			case <-ctx.Done():
				return
			}
		}
	}
}

func (s *AssistantMessageEventStream) Result() *AssistantMessage {
	result, _ := s.ResultContext(context.Background())
	return result
}

func (s *AssistantMessageEventStream) ResultContext(ctx context.Context) (*AssistantMessage, error) {
	for {
		s.mu.Lock()
		result, ended, changed := s.result, s.ended, s.changed
		s.mu.Unlock()
		if ended {
			return result, nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		}
	}
}
