package oar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

type compactionOp struct {
	request    RequestRecord
	response   ResponseRecord
	settled    bool
	doneClosed bool
	done       chan struct{}
	outcome    CompactionOutcome
}

// Session is one OAR session stream: typed records, projected events, control
// admission, capability declarations and compaction lifecycle.
type Session struct {
	mu            sync.Mutex
	runtime       string
	id            string
	decl          SessionCapabilityDeclaration
	caps          SessionCapabilities
	nextSeq       int64
	records       []RawEvent
	events        []Event
	closed        bool
	exited        bool
	activeTurn    bool
	activeRequest string
	held          map[string]string
	heldOrder     []string
	nextInput     int
	goal          json.RawMessage
	model         string
	effort        *string
	compaction    *compactionOp
	pendingApps   map[string]bool
}

func newProviderSession(runtime, id string, decl SessionCapabilityDeclaration, caps SessionCapabilities) *Session {
	return &Session{
		runtime:     runtime,
		id:          id,
		decl:        decl,
		caps:        caps,
		held:        map[string]string{},
		pendingApps: map[string]bool{},
	}
}

func fullDeclaration() SessionCapabilityDeclaration {
	return SessionCapabilityDeclaration{
		SideQuestion:     new(false),
		Steer:            new(true),
		Images:           new(true),
		ManualCompaction: &ManualCompaction{Kind: "supported", ActiveTurn: "queue"},
		StopTask:         new(true),
		FileChanges:      new(true),
	}
}

// Start opens a provider-neutral session that supports the full control set.
func Start(id string) *Session {
	return newProviderSession("", id, fullDeclaration(), SessionCapabilities{
		Queue: QueueCapability{Durable: true}, Attribution: AttributionAttributed, Images: true,
	})
}

// Resume reopens a session over an existing record transcript.
func Resume(id string, decl SessionCapabilityDeclaration, caps SessionCapabilities, raw []RawEvent) *Session {
	s := newProviderSession("", id, decl, caps)
	s.replay(raw)
	return s
}

func (s *Session) ID() string { s.mu.Lock(); defer s.mu.Unlock(); return s.id }

func (s *Session) Capabilities() SessionCapabilities { return s.caps }

func (s *Session) Declaration() SessionCapabilityDeclaration { return s.decl }

func (s *Session) Transcript() []RawEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]RawEvent(nil), s.records...)
}

func (s *Session) RawEvents() []RawEvent { return s.Transcript() }

func (s *Session) Events() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Event(nil), s.events...)
}

func (s *Session) Goal() json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return rawCopy(s.goal)
}

func (s *Session) Selection() (string, *string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var effort *string
	if s.effort != nil {
		v := *s.effort
		effort = &v
	}
	return s.model, effort
}

func (s *Session) Compacting() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.compaction != nil
}

func (s *Session) replay(raw []RawEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, record := range raw {
		s.records = append(s.records, record)
		if record.Seq > s.nextSeq {
			s.nextSeq = record.Seq
		}
		switch record.Kind {
		case RecordKindFrame:
			var body FrameBody
			if json.Unmarshal(record.Body, &body) == nil {
				s.projectFrameEventsLocked(record.RecordEnvelope, nil, body.Events)
			}
		case RecordKindRequest:
			var body RequestBody
			if json.Unmarshal(record.Body, &body) == nil && body.Kind == string(ActionPrompt) {
				s.activeTurn = true
				s.activeRequest = record.ID
				s.emitLocked(record.RecordEnvelope, EventBody{Kind: "turn_started", RequestID: record.ID, Input: body.Input})
			}
		case RecordKindResponse:
			var body ResponseBody
			if json.Unmarshal(record.Body, &body) == nil && body.Kind == "rejected" {
				s.emitLocked(record.RecordEnvelope, EventBody{Kind: "control_rejected", RequestID: record.RequestID, Code: marshalRaw(string(body.Code)), Reason: body.Reason})
			}
			if body.Kind == "exited" {
				s.exited = true
			}
		}
	}
}

func (s *Session) envelopeLocked(spanID string) RecordEnvelope {
	s.nextSeq++
	return RecordEnvelope{SessionID: s.id, AgentPath: []string{}, SpanID: spanID, Seq: s.nextSeq, ReceivedAt: time.Now().UnixMilli()}
}

func (s *Session) emitLocked(env RecordEnvelope, body EventBody) {
	s.events = append(s.events, Event{RecordEnvelope: env, EventBody: body})
}

// AppendFrame records one runtime frame plus its projected events and folds
// lifecycle facts (turn, compaction, goal, selection) into session state.
func (s *Session) AppendFrame(spanID, typeName string, native json.RawMessage, events ...EventBody) Frame {
	s.mu.Lock()
	defer s.mu.Unlock()
	env := s.envelopeLocked(spanID)
	if events == nil {
		events = []EventBody{}
	}
	body := FrameBody{Type: typeName, Native: rawCopy(native), Events: events}
	frame := Frame{RecordEnvelope: env, Kind: RecordKindFrame, Body: body}
	s.records = append(s.records, RawEvent{
		RecordEnvelope: env, Kind: RecordKindFrame, Body: marshalRaw(body),
	})
	s.projectFrameEventsLocked(env, &frame, events)
	return frame
}

func (s *Session) projectFrameEventsLocked(env RecordEnvelope, frame *Frame, events []EventBody) {
	for _, event := range events {
		s.emitLocked(env, event)
		s.foldEventLocked(frame, event)
	}
}

func (s *Session) foldEventLocked(frame *Frame, event EventBody) {
	switch event.Kind {
	case "turn_active":
		s.activeTurn = true
	case "turn_ended":
		s.activeTurn = false
		s.activeRequest = ""
	case "goal_changed":
		s.goal = rawCopy(event.Goal)
	case "model":
		s.model = event.Model
	case "effort":
		var effort *string
		if len(event.Effort) > 0 && string(event.Effort) != "null" {
			var value string
			if json.Unmarshal(event.Effort, &value) == nil {
				effort = &value
			}
		}
		s.effort = effort
	case "compaction_ended":
		s.settleCompactionLocked(frame, event)
	case "compaction_started":
		// The native start event only records that compaction is running; the
		// admitted compact request owns the operation state.
	}
}

func eventOutcomeString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var word string
	if json.Unmarshal(raw, &word) == nil {
		return word
	}
	return ""
}

func (s *Session) settleCompactionLocked(frame *Frame, event EventBody) {
	op := s.compaction
	if op == nil || op.settled {
		return
	}
	word := eventOutcomeString(event.Outcome)
	outcome := CompactionOutcome{
		Kind:     word,
		Request:  op.request,
		Response: &op.response,
		Frame:    frame,
	}
	switch word {
	case "completed", "aborted":
	case "failed":
		outcome.Kind = "failed"
		outcome.Code = "native_failed"
		outcome.Reason = event.Reason
	default:
		outcome.Kind = "failed"
		outcome.Code = "native_failed"
		outcome.Reason = fmt.Sprintf("compaction ended with outcome %q", word)
	}
	op.outcome = outcome
	op.settled = true
	s.compaction = nil
	if !op.doneClosed {
		op.doneClosed = true
		close(op.done)
	}
}

func (s *Session) resolveCompactionUnconfirmedLocked(code, reason string) {
	op := s.compaction
	if op == nil || op.settled {
		return
	}
	op.outcome = CompactionOutcome{
		Kind:     "unconfirmed",
		Code:     code,
		Reason:   reason,
		Request:  op.request,
		Response: &op.response,
	}
	op.settled = true
	s.compaction = nil
	if !op.doneClosed {
		op.doneClosed = true
		close(op.done)
	}
}

func (s *Session) appendRequestLocked(action ControlAction, body RequestBody) RequestRecord {
	env := s.envelopeLocked("")
	request := RequestRecord{
		RecordEnvelope: env,
		Kind:           RecordKindRequest,
		ID:             fmt.Sprintf("req-%d", env.Seq),
		Direction:      RequestToRuntime,
		Body:           body,
	}
	s.records = append(s.records, RawEvent{
		RecordEnvelope: env, Kind: RecordKindRequest, ID: request.ID, Direction: RequestToRuntime, Body: marshalRaw(body),
	})
	_ = action
	return request
}

func (s *Session) appendResponseLocked(request RequestRecord, body ResponseBody, events ...EventBody) ResponseRecord {
	env := s.envelopeLocked(request.SpanID)
	response := ResponseRecord{
		RecordEnvelope: env,
		Kind:           RecordKindResponse,
		RequestID:      request.ID,
		Body:           body,
	}
	s.records = append(s.records, RawEvent{
		RecordEnvelope: env, Kind: RecordKindResponse, RequestID: request.ID, Body: marshalRaw(body),
	})
	for _, event := range events {
		if event.RequestID == "" {
			event.RequestID = request.ID
		}
		s.emitLocked(env, event)
	}
	return response
}

func (s *Session) refusalCodeLocked() (RejectionCode, string, bool) {
	if s.exited {
		return RejectRuntimeExited, "The runtime process has already exited", true
	}
	if s.closed {
		return RejectDisposed, "The session has been disposed", true
	}
	return "", "", false
}

func refused(code RejectionCode, reason string) ResponseBody {
	return ResponseBody{Kind: "rejected", Code: code, Reason: reason}
}

// Do records one toRuntime control request and its accepted/rejected response.
func (s *Session) Do(action ControlAction, body RequestBody) ControlOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	body.Kind = string(action)
	if action == ActionPrompt || action == ActionSteer || action == ActionQueue {
		if body.InputID == "" {
			s.nextInput++
			body.InputID = fmt.Sprintf("input-%d", s.nextInput)
		}
	}
	request := s.appendRequestLocked(action, body)

	reject := func(code RejectionCode, reason string) ControlOutcome {
		response := s.appendResponseLocked(request, refused(code, reason), EventBody{
			Kind: "control_rejected", Action: action, Code: marshalRaw(string(code)),
			Reason: reason,
		})
		return rejectedOutcome(request, response, code, reason, "")
	}

	if code, reason, blocked := s.refusalCodeLocked(); blocked {
		return reject(code, reason)
	}

	switch action {
	case ActionPrompt:
		if s.activeTurn {
			return reject(RejectBusy, "Another turn is active; prompt never queues implicitly")
		}
		if s.compaction != nil {
			return reject(RejectBusy, "Native compaction is running")
		}
		if body.Input == "" && len(body.Images) == 0 {
			return reject(RejectUnsupported, "prompt requires text or images")
		}
		if len(body.Images) > 0 && (s.decl.Images == nil || !*s.decl.Images) {
			return reject(RejectUnsupported, "This runtime takes no images")
		}
		response := s.appendResponseLocked(request, ResponseBody{Kind: "accepted"})
		s.activeTurn = true
		s.activeRequest = request.ID
		s.emitLocked(request.RecordEnvelope, EventBody{Kind: "turn_started", RequestID: request.ID, Input: body.Input})
		return acceptedOutcome(request, response)

	case ActionSteer:
		if s.decl.Steer == nil || !*s.decl.Steer {
			return reject(RejectUnsupported, "This runtime does not support steer")
		}
		if !s.activeTurn {
			return reject(RejectNoActiveTurn, "Nothing is running; steer needs an active turn")
		}
		response := s.appendResponseLocked(request, ResponseBody{Kind: "accepted"})
		return acceptedOutcome(request, response)

	case ActionQueue:
		queued := ""
		if !s.caps.Queue.Durable {
			queued = "adapter"
		}
		inputID := body.InputID
		if _, exists := s.held[inputID]; exists {
			return reject(RejectError, "inputId is already queued")
		}
		response := s.appendResponseLocked(request, ResponseBody{Kind: "accepted", Queued: queued})
		s.held[inputID] = request.ID
		s.heldOrder = append(s.heldOrder, inputID)
		return acceptedOutcome(request, response)

	case ActionWithdraw:
		queueRequest, held := s.held[body.InputID]
		if !held {
			return reject(RejectNotQueued, "No held input with this inputId is waiting")
		}
		delete(s.held, body.InputID)
		for i, id := range s.heldOrder {
			if id == body.InputID {
				s.heldOrder = append(s.heldOrder[:i], s.heldOrder[i+1:]...)
				break
			}
		}
		response := s.appendResponseLocked(request, ResponseBody{Kind: "accepted"}, EventBody{
			Kind: "input_withdrawn", RequestID: request.ID, InputID: body.InputID,
		})
		_ = queueRequest
		return acceptedOutcome(request, response)

	case ActionStopTask:
		if s.decl.StopTask == nil || !*s.decl.StopTask {
			return reject(RejectUnsupported, "This runtime exposes no native single-task control")
		}
		if body.TaskID == "" {
			return reject(RejectUnsupported, "stop_task requires a taskId")
		}
		response := s.appendResponseLocked(request, ResponseBody{Kind: "accepted"})
		return acceptedOutcome(request, response)

	case ActionAbort:
		if !s.activeTurn {
			return reject(RejectNoActiveTurn, "Nothing is running; a late abort is a normal race")
		}
		response := s.appendResponseLocked(request, ResponseBody{Kind: "accepted"})
		return acceptedOutcome(request, response)

	case ActionDispose:
		response := s.appendResponseLocked(request, ResponseBody{Kind: "accepted"})
		s.closed = true
		s.resolveCompactionUnconfirmedLocked("disposed", "Native compaction completion was not observed before dispose")
		return acceptedOutcome(request, response)

	case ActionConfigure:
		if body.Configuration == nil {
			return reject(RejectUnsupported, "configure requires a configuration")
		}
		response := s.appendResponseLocked(request, ResponseBody{Kind: "accepted"})
		if body.Configuration.Model != "" {
			s.model = body.Configuration.Model
		}
		if body.Configuration.Effort != nil {
			v := *body.Configuration.Effort
			s.effort = &v
		}
		return acceptedOutcome(request, response)

	case ActionGoalSet, ActionGoalRead, ActionGoalClear:
		return s.goalActionLocked(action, body, request)

	case ActionCompact:
		if s.decl.ManualCompaction == nil || s.decl.ManualCompaction.Kind != "supported" {
			reason := "This runtime exposes no manual compaction"
			if s.decl.ManualCompaction != nil && s.decl.ManualCompaction.Reason != "" {
				reason = s.decl.ManualCompaction.Reason
			}
			return reject(RejectUnsupported, reason)
		}
		if s.compaction != nil {
			return reject(RejectBusy, "Another native compaction is active")
		}
		if s.activeTurn && s.decl.ManualCompaction.ActiveTurn == "reject" {
			return reject(RejectBusy, "A turn is active; codex manual compaction rejects during an active turn")
		}
		response := s.appendResponseLocked(request, ResponseBody{Kind: "accepted"})
		return acceptedOutcome(request, response)

	default:
		return reject(RejectUnsupported, "Unknown control action "+string(action))
	}
}

func acceptedOutcome(request RequestRecord, response ResponseRecord) ControlOutcome {
	return ControlOutcome{Kind: "accepted", Seq: request.Seq, RequestID: request.ID, Request: request, Response: response}
}

func rejectedOutcome(request RequestRecord, response ResponseRecord, code RejectionCode, reason string, failure FailureClass) ControlOutcome {
	return ControlOutcome{
		Kind: "rejected", Seq: request.Seq, RequestID: request.ID, Code: code, Reason: reason, Failure: failure,
		Request: request, Response: response,
	}
}

func (s *Session) goalActionLocked(action ControlAction, body RequestBody, request RequestRecord) ControlOutcome {
	reject := func(reason string) ControlOutcome {
		response := s.appendResponseLocked(request, refused(RejectUnsupported, reason), EventBody{
			Kind: "control_rejected", Action: action, Reason: reason,
		})
		return rejectedOutcome(request, response, RejectUnsupported, reason, "")
	}
	if reason, refusedGoal := s.decl.RefusedSessionOptions[OptionGoals]; refusedGoal {
		return reject(reason)
	}
	switch action {
	case ActionPrompt, ActionSteer, ActionQueue, ActionWithdraw, ActionStopTask, ActionAbort, ActionDispose, ActionCompact, ActionConfigure:
		return reject("Unknown goal action")
	case ActionGoalSet:
		if body.Options == nil || body.Options.Objective == "" {
			return reject("codex goal.set requires an objective string")
		}
		status := body.Options.Status
		if status == "" {
			status = string(GoalActive)
		}
		switch KnownGoalStatus(status) {
		case GoalActive, GoalPaused, GoalBlocked, GoalUsageLimited, GoalBudgetLimited, GoalComplete:
		default:
			return reject("codex goal.set does not support the requested status")
		}
		if body.Options.TokenBudget != nil && *body.Options.TokenBudget <= 0 {
			return reject("codex goal tokenBudget must be a positive safe integer")
		}
		snapshot := GoalSnapshot{Objective: body.Options.Objective, Status: status, TokenBudget: body.Options.TokenBudget}
		raw := marshalRaw(snapshot)
		s.goal = raw
		response := s.appendResponseLocked(request, ResponseBody{Kind: "accepted"})
		s.emitLocked(request.RecordEnvelope, EventBody{Kind: "goal_changed", Goal: raw})
		return acceptedOutcome(request, response)
	case ActionGoalClear:
		s.goal = json.RawMessage("null")
		response := s.appendResponseLocked(request, ResponseBody{Kind: "accepted"})
		s.emitLocked(request.RecordEnvelope, EventBody{Kind: "goal_changed", Goal: json.RawMessage("null")})
		return acceptedOutcome(request, response)
	case ActionGoalRead:
		response := s.appendResponseLocked(request, ResponseBody{Kind: "accepted"})
		return acceptedOutcome(request, response)
	default:
		return reject("Unknown goal action")
	}
}

// Compact drives the native manual compaction lifecycle: request, admission,
// running state, then completed/aborted/failed or unconfirmed(timeout|signal|disposed|runtime_exited).
func (s *Session) Compact(ctx context.Context, opts CompactionOptions) CompactionOutcome {
	s.mu.Lock()
	if opts.TimeoutMs < 0 {
		request := s.appendRequestLocked(ActionCompact, RequestBody{Kind: "compact"})
		response := s.appendResponseLocked(request, refused(RejectError, "compact timeoutMs must be non-negative"), EventBody{Kind: "control_rejected", Action: ActionCompact, Reason: "compact timeoutMs must be non-negative"})
		out := CompactionOutcome{Kind: "rejected", Request: request, Response: &response, Code: string(RejectError), Reason: "compact timeoutMs must be non-negative"}
		s.mu.Unlock()
		return out
	}
	request := s.appendRequestLocked(ActionCompact, RequestBody{Kind: "compact"})
	decl := s.decl.ManualCompaction
	reject := func(code RejectionCode, reason string) CompactionOutcome {
		response := s.appendResponseLocked(request, refused(code, reason), EventBody{Kind: "control_rejected", Action: ActionCompact, Code: marshalRaw(string(code)), Reason: reason})
		out := CompactionOutcome{Kind: "rejected", Request: request, Response: &response, Code: string(code), Reason: reason}
		s.mu.Unlock()
		return out
	}
	if code, reason, blocked := s.refusalCodeLocked(); blocked {
		return reject(code, reason)
	}
	if decl == nil || decl.Kind != "supported" {
		reason := "This runtime exposes no manual compaction"
		if decl != nil && decl.Reason != "" {
			reason = decl.Reason
		}
		return reject(RejectUnsupported, reason)
	}
	if ctx.Err() != nil {
		return reject(RejectAborted, "The caller's signal was already aborted; no native compaction was sent")
	}
	if s.compaction != nil {
		return reject(RejectBusy, "Another native compaction is active")
	}
	if s.activeTurn && decl.ActiveTurn == "reject" {
		return reject(RejectBusy, "A turn is active; codex manual compaction rejects during an active turn")
	}
	body := RequestBody{Kind: "compact"}
	if s.runtime == "codex" {
		body.SettledBy = "native_response"
	}
	request = s.appendRequestLocked(ActionCompact, body)
	response := s.appendResponseLocked(request, ResponseBody{Kind: "accepted"})
	op := &compactionOp{request: request, response: response, done: make(chan struct{})}
	s.compaction = op
	s.mu.Unlock()

	var timer <-chan time.Time
	var cancelTimer func() bool
	if opts.TimeoutMs > 0 {
		t := time.NewTimer(time.Duration(opts.TimeoutMs) * time.Millisecond)
		timer = t.C
		cancelTimer = t.Stop
	}
	select {
	case <-op.done:
		if cancelTimer != nil {
			cancelTimer()
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		return op.outcome
	case <-ctx.Done():
		if cancelTimer != nil {
			cancelTimer()
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.compactionUnconfirmedLocked(op, "signal", "The caller's signal stopped observation; the native operation may still be running")
	case <-timer:
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.compactionUnconfirmedLocked(op, "timeout", "Compaction observation timed out before native completion")
	}
}

// compactionUnconfirmedLocked releases the caller's wait without claiming the
// native operation stopped: the operation stays active until its native end,
// dispose, or runtime exit settles it.
func (s *Session) compactionUnconfirmedLocked(op *compactionOp, code, reason string) CompactionOutcome {
	out := CompactionOutcome{Kind: "unconfirmed", Code: code, Reason: reason, Request: op.request, Response: &op.response}
	if s.compaction == op && !op.settled {
		op.outcome = out
		if !op.doneClosed {
			op.doneClosed = true
			close(op.done)
		}
	}
	return out
}

// MarkExited records a runtime process exit, answering as an exited response
// record and folding any running compaction to unconfirmed(runtime_exited).
func (s *Session) MarkExited(code *int, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exited {
		return
	}
	s.exited = true
	env := s.envelopeLocked("")
	body := ResponseBody{Kind: "exited", Reason: reason}
	rawCode := json.RawMessage("null")
	if code != nil {
		rawCode = marshalRaw(*code)
	}
	body.ExitCode = rawCode
	raw := marshalRaw(struct {
		Kind      string          `json:"kind"`
		RequestID string          `json:"requestId,omitempty"`
		Code      json.RawMessage `json:"code"`
		Reason    string          `json:"reason,omitempty"`
	}{"exited", "", rawCode, reason})
	s.records = append(s.records, RawEvent{RecordEnvelope: env, Kind: RecordKindResponse, Body: raw})
	s.emitLocked(env, EventBody{Kind: "exited", Code: rawCode, Reason: reason})
	s.resolveCompactionUnconfirmedLocked("runtime_exited", "Native compaction completion was not observed before the runtime exited")
}

// AnswerApp records oar's reply to a runtime→app request (approval, question).
func (s *Session) AnswerApp(requestID string, native json.RawMessage) ControlOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	env := s.envelopeLocked("")
	response := ResponseRecord{RecordEnvelope: env, Kind: RecordKindResponse, RequestID: requestID, Body: ResponseBody{Kind: "answered", Native: rawCopy(native)}}
	s.records = append(s.records, RawEvent{RecordEnvelope: env, Kind: RecordKindResponse, RequestID: requestID, Body: marshalRaw(response.Body)})
	s.emitLocked(env, EventBody{Kind: "app_answered", RequestID: requestID})
	return ControlOutcome{Kind: "accepted", Seq: env.Seq, RequestID: requestID, Response: response}
}

// Abort is the runtime cancel path used by provider adaptors.
func (s *Session) Abort() ControlOutcome {
	return s.Do(ActionAbort, RequestBody{})
}

// Command adapts the small JSON command envelope onto Do for wire dispatch.
func (s *Session) Command(c Command) Result {
	action := ControlAction(c.Action)
	var body RequestBody
	switch action {
	case ActionPrompt, ActionSteer, ActionQueue:
		switch v := c.Input.(type) {
		case string:
			body.Input = v
		case map[string]any:
			if text, ok := v["input"].(string); ok {
				body.Input = text
			}
			if id, ok := v["inputId"].(string); ok {
				body.InputID = id
			}
		}
	case ActionWithdraw:
		if v, ok := c.Input.(map[string]any); ok {
			body.InputID, _ = v["inputId"].(string)
		}
	case ActionStopTask:
		if v, ok := c.Input.(map[string]any); ok {
			body.TaskID, _ = v["taskId"].(string)
		}
	case ActionGoalSet:
		if v, ok := c.Input.(map[string]any); ok {
			raw := marshalRaw(v)
			var opts GoalSetOptions
			if json.Unmarshal(raw, &opts) == nil {
				body.Options = &opts
			}
		}
	case ActionAbort, ActionDispose, ActionCompact, ActionGoalRead, ActionGoalClear, ActionConfigure:
		// These actions need no input and are decided by Do.
	}
	outcome := s.Do(action, body)
	result := Result{Accepted: outcome.Kind == "accepted", Code: string(outcome.Code), Reason: outcome.Reason, SessionID: s.ID()}
	if outcome.Kind == "rejected" && result.Code == "" {
		result.Code = "rejected"
	}
	return result
}

// ErrSessionNotFound is returned when an operation requires an open session.
var ErrSessionNotFound = errors.New("oar: session not found")
