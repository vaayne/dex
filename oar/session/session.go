package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/internal/jsonx"
)

type compactionOp struct {
	request    contract.RequestRecord
	response   contract.ResponseRecord
	settled    bool
	doneClosed bool
	done       chan struct{}
	outcome    contract.CompactionOutcome
}

// Session is one OAR session stream: typed records, projected events, control
// admission, capability declarations and compaction lifecycle.
type Session struct {
	mu            sync.Mutex
	runtime       string
	id            string
	decl          contract.SessionCapabilityDeclaration
	caps          contract.SessionCapabilities
	nextSeq       int64
	records       []contract.RawEvent
	events        []contract.Event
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

func NewProviderSession(runtime, id string, decl contract.SessionCapabilityDeclaration, caps contract.SessionCapabilities) *Session {
	return &Session{
		runtime:     runtime,
		id:          id,
		decl:        decl,
		caps:        caps,
		held:        map[string]string{},
		pendingApps: map[string]bool{},
	}
}

func fullDeclaration() contract.SessionCapabilityDeclaration {
	return contract.SessionCapabilityDeclaration{
		SideQuestion:     new(false),
		Steer:            new(true),
		Images:           new(true),
		ManualCompaction: &contract.ManualCompaction{Kind: "supported", ActiveTurn: "queue"},
		StopTask:         new(true),
		FileChanges:      new(true),
	}
}

// Start opens a provider-neutral session that supports the full control set.
func Start(id string) *Session {
	return NewProviderSession("", id, fullDeclaration(), contract.SessionCapabilities{
		Queue: contract.QueueCapability{Durable: true}, Attribution: contract.AttributionAttributed, Images: true,
	})
}

// Resume reopens a session over an existing record transcript.
func Resume(id string, decl contract.SessionCapabilityDeclaration, caps contract.SessionCapabilities, raw []contract.RawEvent) *Session {
	s := NewProviderSession("", id, decl, caps)
	s.Restore(raw)
	return s
}

func (s *Session) ID() string { s.mu.Lock(); defer s.mu.Unlock(); return s.id }

func (s *Session) Capabilities() contract.SessionCapabilities { return s.caps }

func (s *Session) Declaration() contract.SessionCapabilityDeclaration { return s.decl }

func (s *Session) Transcript() []contract.RawEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]contract.RawEvent(nil), s.records...)
}

func (s *Session) RawEvents() []contract.RawEvent { return s.Transcript() }

func (s *Session) Events() []contract.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]contract.Event(nil), s.events...)
}

func (s *Session) Goal() json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return jsonx.Copy(s.goal)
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

func (s *Session) Restore(raw []contract.RawEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, record := range raw {
		s.records = append(s.records, record)
		if record.Seq > s.nextSeq {
			s.nextSeq = record.Seq
		}
		switch record.Kind {
		case contract.RecordKindFrame:
			var body contract.FrameBody
			if json.Unmarshal(record.Body, &body) == nil {
				s.projectFrameEventsLocked(record.RecordEnvelope, nil, body.Events)
			}
		case contract.RecordKindRequest:
			var body contract.RequestBody
			if json.Unmarshal(record.Body, &body) == nil && body.Kind == string(contract.ActionPrompt) {
				s.activeTurn = true
				s.activeRequest = record.ID
				s.emitLocked(record.RecordEnvelope, contract.EventBody{Kind: "turn_started", RequestID: record.ID, Input: body.Input})
			}
		case contract.RecordKindResponse:
			var body contract.ResponseBody
			if json.Unmarshal(record.Body, &body) == nil && body.Kind == "rejected" {
				s.emitLocked(record.RecordEnvelope, contract.EventBody{Kind: "control_rejected", RequestID: record.RequestID, Code: jsonx.Marshal(string(body.Code)), Reason: body.Reason})
			}
			if body.Kind == "exited" {
				s.exited = true
			}
		}
	}
}

func (s *Session) envelopeLocked(spanID string) contract.RecordEnvelope {
	s.nextSeq++
	return contract.RecordEnvelope{SessionID: s.id, AgentPath: []string{}, SpanID: spanID, Seq: s.nextSeq, ReceivedAt: time.Now().UnixMilli()}
}

func (s *Session) emitLocked(env contract.RecordEnvelope, body contract.EventBody) {
	s.events = append(s.events, contract.Event{RecordEnvelope: env, EventBody: body})
}

// AppendFrame records one runtime frame plus its projected events and folds
// lifecycle facts (turn, compaction, goal, selection) into session state.
func (s *Session) AppendFrame(spanID, typeName string, native json.RawMessage, events ...contract.EventBody) contract.Frame {
	s.mu.Lock()
	defer s.mu.Unlock()
	env := s.envelopeLocked(spanID)
	if events == nil {
		events = []contract.EventBody{}
	}
	body := contract.FrameBody{Type: typeName, Native: jsonx.Copy(native), Events: events}
	frame := contract.Frame{RecordEnvelope: env, Kind: contract.RecordKindFrame, Body: body}
	s.records = append(s.records, contract.RawEvent{
		RecordEnvelope: env, Kind: contract.RecordKindFrame, Body: jsonx.Marshal(body),
	})
	s.projectFrameEventsLocked(env, &frame, events)
	return frame
}

func (s *Session) projectFrameEventsLocked(env contract.RecordEnvelope, frame *contract.Frame, events []contract.EventBody) {
	for _, event := range events {
		s.emitLocked(env, event)
		s.foldEventLocked(frame, event)
	}
}

func (s *Session) foldEventLocked(frame *contract.Frame, event contract.EventBody) {
	switch event.Kind {
	case "turn_active":
		s.activeTurn = true
	case "turn_ended":
		s.activeTurn = false
		s.activeRequest = ""
	case "goal_changed":
		s.goal = jsonx.Copy(event.Goal)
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

func (s *Session) settleCompactionLocked(frame *contract.Frame, event contract.EventBody) {
	op := s.compaction
	if op == nil || op.settled {
		return
	}
	word := contract.OutcomeString(event.Outcome)
	outcome := contract.CompactionOutcome{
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
	op.outcome = contract.CompactionOutcome{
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

func (s *Session) appendRequestLocked(action contract.ControlAction, body contract.RequestBody) contract.RequestRecord {
	env := s.envelopeLocked("")
	request := contract.RequestRecord{
		RecordEnvelope: env,
		Kind:           contract.RecordKindRequest,
		ID:             fmt.Sprintf("req-%d", env.Seq),
		Direction:      contract.RequestToRuntime,
		Body:           body,
	}
	s.records = append(s.records, contract.RawEvent{
		RecordEnvelope: env, Kind: contract.RecordKindRequest, ID: request.ID, Direction: contract.RequestToRuntime, Body: jsonx.Marshal(body),
	})
	_ = action
	return request
}

func (s *Session) appendResponseLocked(request contract.RequestRecord, body contract.ResponseBody, events ...contract.EventBody) contract.ResponseRecord {
	env := s.envelopeLocked(request.SpanID)
	response := contract.ResponseRecord{
		RecordEnvelope: env,
		Kind:           contract.RecordKindResponse,
		RequestID:      request.ID,
		Body:           body,
	}
	s.records = append(s.records, contract.RawEvent{
		RecordEnvelope: env, Kind: contract.RecordKindResponse, RequestID: request.ID, Body: jsonx.Marshal(body),
	})
	for _, event := range events {
		if event.RequestID == "" {
			event.RequestID = request.ID
		}
		s.emitLocked(env, event)
	}
	return response
}

func (s *Session) refusalCodeLocked() (contract.RejectionCode, string, bool) {
	if s.exited {
		return contract.RejectRuntimeExited, "The runtime process has already exited", true
	}
	if s.closed {
		return contract.RejectDisposed, "The session has been disposed", true
	}
	return "", "", false
}

func refused(code contract.RejectionCode, reason string) contract.ResponseBody {
	return contract.ResponseBody{Kind: "rejected", Code: code, Reason: reason}
}

// Do records one toRuntime control request and its accepted/rejected response.
func (s *Session) Do(action contract.ControlAction, body contract.RequestBody) contract.ControlOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	body.Kind = string(action)
	if action == contract.ActionPrompt || action == contract.ActionSteer || action == contract.ActionQueue {
		if body.InputID == "" {
			s.nextInput++
			body.InputID = fmt.Sprintf("input-%d", s.nextInput)
		}
	}
	request := s.appendRequestLocked(action, body)

	reject := func(code contract.RejectionCode, reason string) contract.ControlOutcome {
		response := s.appendResponseLocked(request, refused(code, reason), contract.EventBody{
			Kind: "control_rejected", Action: action, Code: jsonx.Marshal(string(code)),
			Reason: reason,
		})
		return rejectedOutcome(request, response, code, reason, "")
	}

	if code, reason, blocked := s.refusalCodeLocked(); blocked {
		return reject(code, reason)
	}

	switch action {
	case contract.ActionPrompt:
		if s.activeTurn {
			return reject(contract.RejectBusy, "Another turn is active; prompt never queues implicitly")
		}
		if s.compaction != nil {
			return reject(contract.RejectBusy, "Native compaction is running")
		}
		if body.Input == "" && len(body.Images) == 0 {
			return reject(contract.RejectUnsupported, "prompt requires text or images")
		}
		if len(body.Images) > 0 && (s.decl.Images == nil || !*s.decl.Images) {
			return reject(contract.RejectUnsupported, "This runtime takes no images")
		}
		response := s.appendResponseLocked(request, contract.ResponseBody{Kind: "accepted"})
		s.activeTurn = true
		s.activeRequest = request.ID
		s.emitLocked(request.RecordEnvelope, contract.EventBody{Kind: "turn_started", RequestID: request.ID, Input: body.Input})
		return acceptedOutcome(request, response)

	case contract.ActionSteer:
		if s.decl.Steer == nil || !*s.decl.Steer {
			return reject(contract.RejectUnsupported, "This runtime does not support steer")
		}
		if !s.activeTurn {
			return reject(contract.RejectNoActiveTurn, "Nothing is running; steer needs an active turn")
		}
		response := s.appendResponseLocked(request, contract.ResponseBody{Kind: "accepted"})
		return acceptedOutcome(request, response)

	case contract.ActionQueue:
		queued := ""
		if !s.caps.Queue.Durable {
			queued = "adapter"
		}
		inputID := body.InputID
		if _, exists := s.held[inputID]; exists {
			return reject(contract.RejectError, "inputId is already queued")
		}
		response := s.appendResponseLocked(request, contract.ResponseBody{Kind: "accepted", Queued: queued})
		s.held[inputID] = request.ID
		s.heldOrder = append(s.heldOrder, inputID)
		return acceptedOutcome(request, response)

	case contract.ActionWithdraw:
		queueRequest, held := s.held[body.InputID]
		if !held {
			return reject(contract.RejectNotQueued, "No held input with this inputId is waiting")
		}
		delete(s.held, body.InputID)
		for i, id := range s.heldOrder {
			if id == body.InputID {
				s.heldOrder = append(s.heldOrder[:i], s.heldOrder[i+1:]...)
				break
			}
		}
		response := s.appendResponseLocked(request, contract.ResponseBody{Kind: "accepted"}, contract.EventBody{
			Kind: "input_withdrawn", RequestID: request.ID, InputID: body.InputID,
		})
		_ = queueRequest
		return acceptedOutcome(request, response)

	case contract.ActionStopTask:
		if s.decl.StopTask == nil || !*s.decl.StopTask {
			return reject(contract.RejectUnsupported, "This runtime exposes no native single-task control")
		}
		if body.TaskID == "" {
			return reject(contract.RejectUnsupported, "stop_task requires a taskId")
		}
		response := s.appendResponseLocked(request, contract.ResponseBody{Kind: "accepted"})
		return acceptedOutcome(request, response)

	case contract.ActionAbort:
		if !s.activeTurn {
			return reject(contract.RejectNoActiveTurn, "Nothing is running; a late abort is a normal race")
		}
		response := s.appendResponseLocked(request, contract.ResponseBody{Kind: "accepted"})
		return acceptedOutcome(request, response)

	case contract.ActionDispose:
		response := s.appendResponseLocked(request, contract.ResponseBody{Kind: "accepted"})
		s.closed = true
		s.resolveCompactionUnconfirmedLocked("disposed", "Native compaction completion was not observed before dispose")
		return acceptedOutcome(request, response)

	case contract.ActionConfigure:
		if body.Configuration == nil {
			return reject(contract.RejectUnsupported, "configure requires a configuration")
		}
		response := s.appendResponseLocked(request, contract.ResponseBody{Kind: "accepted"})
		if body.Configuration.Model != "" {
			s.model = body.Configuration.Model
		}
		if body.Configuration.Effort != nil {
			v := *body.Configuration.Effort
			s.effort = &v
		}
		return acceptedOutcome(request, response)

	case contract.ActionGoalSet, contract.ActionGoalRead, contract.ActionGoalClear:
		return s.goalActionLocked(action, body, request)

	case contract.ActionCompact:
		if s.decl.ManualCompaction == nil || s.decl.ManualCompaction.Kind != "supported" {
			reason := "This runtime exposes no manual compaction"
			if s.decl.ManualCompaction != nil && s.decl.ManualCompaction.Reason != "" {
				reason = s.decl.ManualCompaction.Reason
			}
			return reject(contract.RejectUnsupported, reason)
		}
		if s.compaction != nil {
			return reject(contract.RejectBusy, "Another native compaction is active")
		}
		if s.activeTurn && s.decl.ManualCompaction.ActiveTurn == "reject" {
			return reject(contract.RejectBusy, "A turn is active; codex manual compaction rejects during an active turn")
		}
		response := s.appendResponseLocked(request, contract.ResponseBody{Kind: "accepted"})
		return acceptedOutcome(request, response)

	default:
		return reject(contract.RejectUnsupported, "Unknown control action "+string(action))
	}
}

func acceptedOutcome(request contract.RequestRecord, response contract.ResponseRecord) contract.ControlOutcome {
	return contract.ControlOutcome{Kind: "accepted", Seq: request.Seq, RequestID: request.ID, Request: request, Response: response}
}

func rejectedOutcome(request contract.RequestRecord, response contract.ResponseRecord, code contract.RejectionCode, reason string, failure contract.FailureClass) contract.ControlOutcome {
	return contract.ControlOutcome{
		Kind: "rejected", Seq: request.Seq, RequestID: request.ID, Code: code, Reason: reason, Failure: failure,
		Request: request, Response: response,
	}
}

func (s *Session) goalActionLocked(action contract.ControlAction, body contract.RequestBody, request contract.RequestRecord) contract.ControlOutcome {
	reject := func(reason string) contract.ControlOutcome {
		response := s.appendResponseLocked(request, refused(contract.RejectUnsupported, reason), contract.EventBody{
			Kind: "control_rejected", Action: action, Reason: reason,
		})
		return rejectedOutcome(request, response, contract.RejectUnsupported, reason, "")
	}
	if reason, refusedGoal := s.decl.RefusedSessionOptions[contract.OptionGoals]; refusedGoal {
		return reject(reason)
	}
	switch action {
	case contract.ActionPrompt, contract.ActionSteer, contract.ActionQueue, contract.ActionWithdraw, contract.ActionStopTask, contract.ActionAbort, contract.ActionDispose, contract.ActionCompact, contract.ActionConfigure:
		return reject("Unknown goal action")
	case contract.ActionGoalSet:
		if body.Options == nil || body.Options.Objective == "" {
			return reject("codex goal.set requires an objective string")
		}
		status := body.Options.Status
		if status == "" {
			status = string(contract.GoalActive)
		}
		switch contract.KnownGoalStatus(status) {
		case contract.GoalActive, contract.GoalPaused, contract.GoalBlocked, contract.GoalUsageLimited, contract.GoalBudgetLimited, contract.GoalComplete:
		default:
			return reject("codex goal.set does not support the requested status")
		}
		if body.Options.TokenBudget != nil && *body.Options.TokenBudget <= 0 {
			return reject("codex goal tokenBudget must be a positive safe integer")
		}
		snapshot := contract.GoalSnapshot{Objective: body.Options.Objective, Status: status, TokenBudget: body.Options.TokenBudget}
		raw := jsonx.Marshal(snapshot)
		s.goal = raw
		response := s.appendResponseLocked(request, contract.ResponseBody{Kind: "accepted"})
		s.emitLocked(request.RecordEnvelope, contract.EventBody{Kind: "goal_changed", Goal: raw})
		return acceptedOutcome(request, response)
	case contract.ActionGoalClear:
		s.goal = json.RawMessage("null")
		response := s.appendResponseLocked(request, contract.ResponseBody{Kind: "accepted"})
		s.emitLocked(request.RecordEnvelope, contract.EventBody{Kind: "goal_changed", Goal: json.RawMessage("null")})
		return acceptedOutcome(request, response)
	case contract.ActionGoalRead:
		response := s.appendResponseLocked(request, contract.ResponseBody{Kind: "accepted"})
		return acceptedOutcome(request, response)
	default:
		return reject("Unknown goal action")
	}
}

// Compact drives the native manual compaction lifecycle: request, admission,
// running state, then completed/aborted/failed or unconfirmed(timeout|signal|disposed|runtime_exited).
func (s *Session) Compact(ctx context.Context, opts contract.CompactionOptions) contract.CompactionOutcome {
	s.mu.Lock()
	if opts.TimeoutMs < 0 {
		request := s.appendRequestLocked(contract.ActionCompact, contract.RequestBody{Kind: "compact"})
		response := s.appendResponseLocked(request, refused(contract.RejectError, "compact timeoutMs must be non-negative"), contract.EventBody{Kind: "control_rejected", Action: contract.ActionCompact, Reason: "compact timeoutMs must be non-negative"})
		out := contract.CompactionOutcome{Kind: "rejected", Request: request, Response: &response, Code: string(contract.RejectError), Reason: "compact timeoutMs must be non-negative"}
		s.mu.Unlock()
		return out
	}
	request := s.appendRequestLocked(contract.ActionCompact, contract.RequestBody{Kind: "compact"})
	decl := s.decl.ManualCompaction
	reject := func(code contract.RejectionCode, reason string) contract.CompactionOutcome {
		response := s.appendResponseLocked(request, refused(code, reason), contract.EventBody{Kind: "control_rejected", Action: contract.ActionCompact, Code: jsonx.Marshal(string(code)), Reason: reason})
		out := contract.CompactionOutcome{Kind: "rejected", Request: request, Response: &response, Code: string(code), Reason: reason}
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
		return reject(contract.RejectUnsupported, reason)
	}
	if ctx.Err() != nil {
		return reject(contract.RejectAborted, "The caller's signal was already aborted; no native compaction was sent")
	}
	if s.compaction != nil {
		return reject(contract.RejectBusy, "Another native compaction is active")
	}
	if s.activeTurn && decl.ActiveTurn == "reject" {
		return reject(contract.RejectBusy, "A turn is active; codex manual compaction rejects during an active turn")
	}
	body := contract.RequestBody{Kind: "compact"}
	if s.runtime == "codex" {
		body.SettledBy = "native_response"
	}
	request = s.appendRequestLocked(contract.ActionCompact, body)
	response := s.appendResponseLocked(request, contract.ResponseBody{Kind: "accepted"})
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
func (s *Session) compactionUnconfirmedLocked(op *compactionOp, code, reason string) contract.CompactionOutcome {
	out := contract.CompactionOutcome{Kind: "unconfirmed", Code: code, Reason: reason, Request: op.request, Response: &op.response}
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
	body := contract.ResponseBody{Kind: "exited", Reason: reason}
	rawCode := json.RawMessage("null")
	if code != nil {
		rawCode = jsonx.Marshal(*code)
	}
	body.ExitCode = rawCode
	raw := jsonx.Marshal(struct {
		Kind      string          `json:"kind"`
		RequestID string          `json:"requestId,omitempty"`
		Code      json.RawMessage `json:"code"`
		Reason    string          `json:"reason,omitempty"`
	}{"exited", "", rawCode, reason})
	s.records = append(s.records, contract.RawEvent{RecordEnvelope: env, Kind: contract.RecordKindResponse, Body: raw})
	s.emitLocked(env, contract.EventBody{Kind: "exited", Code: rawCode, Reason: reason})
	s.resolveCompactionUnconfirmedLocked("runtime_exited", "Native compaction completion was not observed before the runtime exited")
}

// AnswerApp records oar's reply to a runtime→app request (approval, question).
func (s *Session) AnswerApp(requestID string, native json.RawMessage) contract.ControlOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	env := s.envelopeLocked("")
	response := contract.ResponseRecord{RecordEnvelope: env, Kind: contract.RecordKindResponse, RequestID: requestID, Body: contract.ResponseBody{Kind: "answered", Native: jsonx.Copy(native)}}
	s.records = append(s.records, contract.RawEvent{RecordEnvelope: env, Kind: contract.RecordKindResponse, RequestID: requestID, Body: jsonx.Marshal(response.Body)})
	s.emitLocked(env, contract.EventBody{Kind: "app_answered", RequestID: requestID})
	return contract.ControlOutcome{Kind: "accepted", Seq: env.Seq, RequestID: requestID, Response: response}
}

// Abort is the runtime cancel path used by provider adaptors.
func (s *Session) Abort() contract.ControlOutcome {
	return s.Do(contract.ActionAbort, contract.RequestBody{})
}

// ErrSessionNotFound is returned when an operation requires an open session.
var ErrSessionNotFound = errors.New("oar: session not found")
