package ai

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"iter"
	"maps"
	"sync"
	"time"
)

type AssistantEventType string
type AssistantMessageEvent interface{ EventType() AssistantEventType }

type AssistantMessageEventStream struct {
	mu      sync.Mutex
	queue   []AssistantMessageEvent
	changed chan struct{}
	started time.Time
	ended   bool
	result  *AssistantMessage
}

func NewAssistantMessageEventStream() *AssistantMessageEventStream {
	return &AssistantMessageEventStream{changed: make(chan struct{})}
}
func (s *AssistantMessageEventStream) Push(event AssistantMessageEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return fmt.Errorf("assistant stream has ended")
	}
	switch e := event.(type) {
	case StartEvent:
		if !s.started.IsZero() {
			return fmt.Errorf("assistant stream already started")
		}
		s.started = time.Now()
		e.Partial = cloneAssistantMessage(e.Partial)
		event = e
	case TextStartEvent:
		if s.started.IsZero() {
			return fmt.Errorf("assistant stream has not started")
		}
		e.Partial = cloneAssistantMessage(e.Partial)
		event = e
	case TextDeltaEvent:
		if s.started.IsZero() {
			return fmt.Errorf("assistant stream has not started")
		}
		e.Partial = cloneAssistantMessage(e.Partial)
		event = e
	case TextEndEvent:
		if s.started.IsZero() {
			return fmt.Errorf("assistant stream has not started")
		}
		e.Partial = cloneAssistantMessage(e.Partial)
		event = e
	case ThinkingStartEvent:
		if s.started.IsZero() {
			return fmt.Errorf("assistant stream has not started")
		}
		e.Partial = cloneAssistantMessage(e.Partial)
		event = e
	case ThinkingDeltaEvent:
		if s.started.IsZero() {
			return fmt.Errorf("assistant stream has not started")
		}
		e.Partial = cloneAssistantMessage(e.Partial)
		event = e
	case ThinkingEndEvent:
		if s.started.IsZero() {
			return fmt.Errorf("assistant stream has not started")
		}
		e.Partial = cloneAssistantMessage(e.Partial)
		event = e
	case ToolCallStartEvent:
		if s.started.IsZero() {
			return fmt.Errorf("assistant stream has not started")
		}
		e.Partial = cloneAssistantMessage(e.Partial)
		event = e
	case ToolCallDeltaEvent:
		if s.started.IsZero() {
			return fmt.Errorf("assistant stream has not started")
		}
		e.Partial = cloneAssistantMessage(e.Partial)
		event = e
	case ToolCallEndEvent:
		if s.started.IsZero() {
			return fmt.Errorf("assistant stream has not started")
		}
		e.Partial = cloneAssistantMessage(e.Partial)
		event = e
	case ErrorEvent:
		e.Error = cloneAssistantMessage(e.Error)
		s.finish(e.Error)
		event = e
	case DoneEvent:
		if s.started.IsZero() {
			return fmt.Errorf("assistant stream has not started")
		}
		e.Message = cloneAssistantMessage(e.Message)
		s.finish(e.Message)
		event = e
	default:
		if s.started.IsZero() {
			return fmt.Errorf("assistant stream has not started")
		}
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
		d := *msg.DurationMs
		cp.DurationMs = &d
	}
	if len(msg.Content) > 0 {
		cp.Content = make([]AssistantContentBlock, len(msg.Content))
		for i, block := range msg.Content {
			switch b := block.(type) {
			case ToolCall:
				b.Arguments = maps.Clone(b.Arguments)
				cp.Content[i] = b
			default:
				cp.Content[i] = block
			}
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
func (s *AssistantMessageEventStream) Events(ctx context.Context) iter.Seq[AssistantMessageEvent] {
	return func(yield func(AssistantMessageEvent) bool) {
		for ctx.Err() == nil {
			s.mu.Lock()
			if len(s.queue) > 0 {
				event := s.queue[0]
				s.queue[0] = nil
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
func (s *AssistantMessageEventStream) SettledResult() (*AssistantMessage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result, s.ended
}

const EventStart AssistantEventType = "start"

type StartEvent struct {
	Partial *AssistantMessage `json:"partial"`
}

func (StartEvent) EventType() AssistantEventType { return EventStart }
func (v StartEvent) MarshalJSON() ([]byte, error) {
	type wire StartEvent
	return json.Marshal(struct {
		Type AssistantEventType `json:"type"`
		wire `json:",inline"`
	}{v.EventType(), wire(v)})
}

const EventTextStart AssistantEventType = "text_start"

type TextStartEvent struct {
	ContentIndex int `json:"contentIndex"`

	Partial *AssistantMessage `json:"partial"`
}

func (TextStartEvent) EventType() AssistantEventType { return EventTextStart }
func (v TextStartEvent) MarshalJSON() ([]byte, error) {
	type wire TextStartEvent
	return json.Marshal(struct {
		Type AssistantEventType `json:"type"`
		wire `json:",inline"`
	}{v.EventType(), wire(v)})
}

const EventTextDelta AssistantEventType = "text_delta"

type TextDeltaEvent struct {
	ContentIndex int               `json:"contentIndex"`
	Delta        string            `json:"delta"`
	Partial      *AssistantMessage `json:"partial"`
}

func (TextDeltaEvent) EventType() AssistantEventType { return EventTextDelta }
func (v TextDeltaEvent) MarshalJSON() ([]byte, error) {
	type wire TextDeltaEvent
	return json.Marshal(struct {
		Type AssistantEventType `json:"type"`
		wire `json:",inline"`
	}{v.EventType(), wire(v)})
}

const EventTextEnd AssistantEventType = "text_end"

type TextEndEvent struct {
	ContentIndex int               `json:"contentIndex"`
	Content      string            `json:"content"`
	Partial      *AssistantMessage `json:"partial"`
}

func (TextEndEvent) EventType() AssistantEventType { return EventTextEnd }
func (v TextEndEvent) MarshalJSON() ([]byte, error) {
	type wire TextEndEvent
	return json.Marshal(struct {
		Type AssistantEventType `json:"type"`
		wire `json:",inline"`
	}{v.EventType(), wire(v)})
}

const EventThinkingStart AssistantEventType = "thinking_start"

type ThinkingStartEvent struct {
	ContentIndex int `json:"contentIndex"`

	Partial *AssistantMessage `json:"partial"`
}

func (ThinkingStartEvent) EventType() AssistantEventType { return EventThinkingStart }
func (v ThinkingStartEvent) MarshalJSON() ([]byte, error) {
	type wire ThinkingStartEvent
	return json.Marshal(struct {
		Type AssistantEventType `json:"type"`
		wire `json:",inline"`
	}{v.EventType(), wire(v)})
}

const EventThinkingDelta AssistantEventType = "thinking_delta"

type ThinkingDeltaEvent struct {
	ContentIndex int               `json:"contentIndex"`
	Delta        string            `json:"delta"`
	Partial      *AssistantMessage `json:"partial"`
}

func (ThinkingDeltaEvent) EventType() AssistantEventType { return EventThinkingDelta }
func (v ThinkingDeltaEvent) MarshalJSON() ([]byte, error) {
	type wire ThinkingDeltaEvent
	return json.Marshal(struct {
		Type AssistantEventType `json:"type"`
		wire `json:",inline"`
	}{v.EventType(), wire(v)})
}

const EventThinkingEnd AssistantEventType = "thinking_end"

type ThinkingEndEvent struct {
	ContentIndex int               `json:"contentIndex"`
	Content      string            `json:"content"`
	Partial      *AssistantMessage `json:"partial"`
}

func (ThinkingEndEvent) EventType() AssistantEventType { return EventThinkingEnd }
func (v ThinkingEndEvent) MarshalJSON() ([]byte, error) {
	type wire ThinkingEndEvent
	return json.Marshal(struct {
		Type AssistantEventType `json:"type"`
		wire `json:",inline"`
	}{v.EventType(), wire(v)})
}

const EventToolCallStart AssistantEventType = "toolcall_start"

type ToolCallStartEvent struct {
	ContentIndex int `json:"contentIndex"`

	Partial *AssistantMessage `json:"partial"`
}

func (ToolCallStartEvent) EventType() AssistantEventType { return EventToolCallStart }
func (v ToolCallStartEvent) MarshalJSON() ([]byte, error) {
	type wire ToolCallStartEvent
	return json.Marshal(struct {
		Type AssistantEventType `json:"type"`
		wire `json:",inline"`
	}{v.EventType(), wire(v)})
}

const EventToolCallDelta AssistantEventType = "toolcall_delta"

type ToolCallDeltaEvent struct {
	ContentIndex int               `json:"contentIndex"`
	Delta        string            `json:"delta"`
	Partial      *AssistantMessage `json:"partial"`
}

func (ToolCallDeltaEvent) EventType() AssistantEventType { return EventToolCallDelta }
func (v ToolCallDeltaEvent) MarshalJSON() ([]byte, error) {
	type wire ToolCallDeltaEvent
	return json.Marshal(struct {
		Type AssistantEventType `json:"type"`
		wire `json:",inline"`
	}{v.EventType(), wire(v)})
}

const EventToolCallEnd AssistantEventType = "toolcall_end"

type ToolCallEndEvent struct {
	ContentIndex int               `json:"contentIndex"`
	ToolCall     ToolCall          `json:"toolCall"`
	Partial      *AssistantMessage `json:"partial"`
}

func (ToolCallEndEvent) EventType() AssistantEventType { return EventToolCallEnd }
func (v ToolCallEndEvent) MarshalJSON() ([]byte, error) {
	type wire ToolCallEndEvent
	return json.Marshal(struct {
		Type AssistantEventType `json:"type"`
		wire `json:",inline"`
	}{v.EventType(), wire(v)})
}

const EventDone AssistantEventType = "done"

type DoneEvent struct {
	Reason  StopReason        `json:"reason"`
	Message *AssistantMessage `json:"message"`
}

func (DoneEvent) EventType() AssistantEventType { return EventDone }
func (v DoneEvent) MarshalJSON() ([]byte, error) {
	type wire DoneEvent
	return json.Marshal(struct {
		Type AssistantEventType `json:"type"`
		wire `json:",inline"`
	}{v.EventType(), wire(v)})
}

const EventError AssistantEventType = "error"

type ErrorEvent struct {
	Reason StopReason        `json:"reason"`
	Error  *AssistantMessage `json:"error"`
}

func (ErrorEvent) EventType() AssistantEventType { return EventError }
func (v ErrorEvent) MarshalJSON() ([]byte, error) {
	type wire ErrorEvent
	return json.Marshal(struct {
		Type AssistantEventType `json:"type"`
		wire `json:",inline"`
	}{v.EventType(), wire(v)})
}
