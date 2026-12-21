package contract

import (
	"encoding/json"
	"maps"
)

// RecordEnvelope mirrors contracts/records.ts RecordEnvelope.
type RecordEnvelope struct {
	SessionID  string   `json:"sessionId"`
	AgentPath  []string `json:"agentPath"`
	SpanID     string   `json:"spanId,omitempty"`
	Seq        int64    `json:"seq"`
	ReceivedAt int64    `json:"receivedAt"`
}

// Normalize fills the required agentPath array so an omitted array never marshals as null.
func (e RecordEnvelope) Normalize() RecordEnvelope {
	if e.AgentPath == nil {
		e.AgentPath = []string{}
	}
	return e
}

type RecordKind string

const (
	RecordKindFrame    RecordKind = "frame"
	RecordKindRequest  RecordKind = "request"
	RecordKindResponse RecordKind = "response"
)

type RequestDirection string

const (
	RequestToRuntime RequestDirection = "toRuntime"
	RequestToApp     RequestDirection = "toApp"
)

// Frame is a RawEvent carrying one runtime frame verbatim plus its event projection.
type Frame struct {
	RecordEnvelope
	Kind RecordKind `json:"kind"`
	Body FrameBody  `json:"body"`
}

type FrameBody struct {
	ResponseTo string                     `json:"responseTo,omitempty"`
	Type       string                     `json:"type"`
	Native     json.RawMessage            `json:"native"`
	Events     []RuntimeEventBody         `json:"events"`
	Elided     bool                       `json:"elided,omitempty"`
	Extra      map[string]json.RawMessage `json:"-"`
}

// UnmarshalJSON preserves frame fields that this Go version does not model yet.
func (b *FrameBody) UnmarshalJSON(data []byte) error {
	type alias FrameBody
	var v alias
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	for _, key := range []string{"responseTo", "type", "native", "events", "elided"} {
		delete(raw, key)
	}
	v.Extra = raw
	if v.Events == nil {
		v.Events = []RuntimeEventBody{}
	}
	*b = FrameBody(v)
	return nil
}

func (b FrameBody) MarshalJSON() ([]byte, error) {
	type alias FrameBody
	v := alias(b)
	if v.Events == nil {
		v.Events = []RuntimeEventBody{}
	}
	base, err := json.Marshal(v)
	if err != nil || len(b.Extra) == 0 {
		return base, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(base, &raw); err != nil {
		return nil, err
	}
	maps.Copy(raw, b.Extra)
	return json.Marshal(raw)
}

// RequestRecord is an action expecting an outcome or a runtime→app request.
type RequestRecord struct {
	RecordEnvelope
	Kind      RecordKind       `json:"kind"`
	ID        string           `json:"id"`
	Direction RequestDirection `json:"direction"`
	Body      RequestBody      `json:"body"`
}

// ResponseRecord always points at a request.
type ResponseRecord struct {
	RecordEnvelope
	Kind      RecordKind   `json:"kind"`
	RequestID string       `json:"requestId"`
	Body      ResponseBody `json:"body"`
}

// RawEvent is the union Frame | RequestRecord | ResponseRecord in flat wire form.
type RawEvent struct {
	RecordEnvelope
	Kind      RecordKind       `json:"kind"`
	ID        string           `json:"id,omitempty"`
	Direction RequestDirection `json:"direction,omitempty"`
	RequestID string           `json:"requestId,omitempty"`
	Body      json.RawMessage  `json:"body"`
}

// ControlAction lists the toRuntime control actions a Session issues.
type ControlAction string

const (
	ActionPrompt    ControlAction = "prompt"
	ActionSteer     ControlAction = "steer"
	ActionQueue     ControlAction = "queue"
	ActionWithdraw  ControlAction = "withdraw"
	ActionStopTask  ControlAction = "stop_task"
	ActionAbort     ControlAction = "abort"
	ActionDispose   ControlAction = "dispose"
	ActionCompact   ControlAction = "compact"
	ActionGoalSet   ControlAction = "goal_set"
	ActionGoalRead  ControlAction = "goal_read"
	ActionGoalClear ControlAction = "goal_clear"
	ActionConfigure ControlAction = "configure"
)

// CoreControlActions preserves the declaration order of contracts/records.ts ControlAction.
var CoreControlActions = []string{
	"prompt", "steer", "queue", "withdraw", "stop_task", "abort",
	"dispose", "compact", "goal_set", "goal_read", "goal_clear", "configure",
}

// RejectionCode classifies refusals without prose parsing.
type RejectionCode string

const (
	RejectAborted         RejectionCode = "aborted"
	RejectBusy            RejectionCode = "busy"
	RejectNoActiveTurn    RejectionCode = "no_active_turn"
	RejectNotQueued       RejectionCode = "not_queued"
	RejectUnsupported     RejectionCode = "unsupported"
	RejectRuntimeExited   RejectionCode = "runtime_exited"
	RejectSessionReleased RejectionCode = "session_released"
	RejectDisposed        RejectionCode = "disposed"
	RejectRuntimeRefused  RejectionCode = "runtime_refused"
	RejectSessionNotFound RejectionCode = "session_not_found"
	RejectError           RejectionCode = "error"
)

// ReasoningContent is the {text,redacted,empty} union carried by reasoning events.
type ReasoningContent struct {
	Kind string `json:"kind"`
	Text string `json:"text,omitempty"`
}

// TokenTotals preserves reported counts without deriving absent ones.
type TokenTotals struct {
	Input      int64  `json:"input"`
	Output     int64  `json:"output"`
	Reasoning  *int64 `json:"reasoning,omitempty"`
	CacheRead  *int64 `json:"cacheRead,omitempty"`
	CacheWrite *int64 `json:"cacheWrite,omitempty"`
}

// CacheWriteByTTL splits prompt-cache writes by retention tier.
type CacheWriteByTTL struct {
	FiveMinutes *int64 `json:"5m,omitempty"`
	OneHour     *int64 `json:"1h,omitempty"`
}

// UsageReport carries native context fullness and running totals.
type UsageReport struct {
	Context         *ContextUsage    `json:"context,omitempty"`
	Tokens          *TokenTotals     `json:"tokens,omitempty"`
	Total           *TokenTotals     `json:"total,omitempty"`
	CacheWriteByTTL *CacheWriteByTTL `json:"cacheWriteByTtl,omitempty"`
}

// TurnOutcome is the runtime-owned terminal classification.
type TurnOutcome struct {
	Kind             string            `json:"kind"`
	StructuredOutput json.RawMessage   `json:"structuredOutput,omitempty"`
	Failure          FailureClass      `json:"failure,omitempty"`
	Reason           string            `json:"reason,omitempty"`
	Status           *int              `json:"status,omitempty"`
	Credential       CredentialProblem `json:"credential,omitempty"`
	ResetsAt         string            `json:"resetsAt,omitempty"`
	RateLimitType    string            `json:"rateLimitType,omitempty"`
}

// EventBody is the flat Go representation of the discriminated RuntimeEventBody,
// ControlEventBody and EventBody unions. Every TypeScript event is a flat object
// keyed by kind, so one superset struct decodes all of them without loss of field
// names. Fields that hold different JSON shapes across variants keep the raw JSON.
type EventBody struct {
	Kind string `json:"kind"`
	// Identities and references.
	RequestID       string   `json:"requestId,omitempty"`
	InputID         string   `json:"inputId,omitempty"`
	InputIDs        []string `json:"inputIds,omitempty"`
	MessageID       string   `json:"messageId,omitempty"`
	CallID          string   `json:"callId,omitempty"`
	ToolCallID      string   `json:"toolCallId,omitempty"`
	TaskID          string   `json:"taskId,omitempty"`
	ChildSessionID  string   `json:"childSessionId,omitempty"`
	NativeMessageID string   `json:"nativeMessageId,omitempty"`
	TurnID          string   `json:"turnId,omitempty"`
	ForkAnchor      string   `json:"forkAnchor,omitempty"`
	CompactionID    string   `json:"compactionId,omitempty"`
	// Text, reasoning and tool output.
	Text        string          `json:"text,omitempty"`
	Phase       string          `json:"phase,omitempty"`
	Input       string          `json:"input,omitempty"`
	Evidence    string          `json:"evidence,omitempty"`
	Content     json.RawMessage `json:"content,omitempty"`
	Output      string          `json:"output,omitempty"`
	OutputDelta string          `json:"outputDelta,omitempty"`
	Delta       string          `json:"delta,omitempty"`
	Summary     string          `json:"summary,omitempty"`
	OutputFile  string          `json:"outputFile,omitempty"`
	Message     string          `json:"message,omitempty"`
	Error       string          `json:"error,omitempty"`
	Reason      string          `json:"reason,omitempty"`
	// Tool and task facts.
	Tool        string          `json:"tool,omitempty"`
	Server      string          `json:"server,omitempty"`
	ToolName    string          `json:"toolName,omitempty"`
	Status      string          `json:"status,omitempty"`
	Result      string          `json:"result,omitempty"`
	ExitCode    json.RawMessage `json:"exitCode,omitempty"`
	FileChanges []FileChange    `json:"fileChanges,omitempty"`
	TaskType    TaskType        `json:"taskType,omitempty"`
	NativeType  string          `json:"nativeType,omitempty"`
	Description string          `json:"description,omitempty"`
	Background  *bool           `json:"background,omitempty"`
	Ambient     *bool           `json:"ambient,omitempty"`
	// Outcomes, failures, usage and goals.
	Outcome     json.RawMessage `json:"outcome,omitempty"`
	Failure     FailureClass    `json:"failure,omitempty"`
	Usage       *UsageReport    `json:"usage,omitempty"`
	Model       string          `json:"model,omitempty"`
	Effort      json.RawMessage `json:"effort,omitempty"`
	ServiceTier string          `json:"serviceTier,omitempty"`
	Trigger     string          `json:"trigger,omitempty"`
	Goal        json.RawMessage `json:"goal,omitempty"`
	// Lineage and retry.
	Parent      string `json:"parent,omitempty"`
	Child       string `json:"child,omitempty"`
	Via         string `json:"via,omitempty"`
	Attempt     *int   `json:"attempt,omitempty"`
	MaxAttempts *int   `json:"maxAttempts,omitempty"`
	DelayMs     *int64 `json:"delayMs,omitempty"`
	// Control facts.
	Action ControlAction   `json:"action,omitempty"`
	Type   string          `json:"type,omitempty"`
	Code   json.RawMessage `json:"code,omitempty"`
	// Session release facts.
	NativeTurnMayContinue              *bool `json:"nativeTurnMayContinue,omitempty"`
	WorkStartedAfterCleanupMayContinue *bool `json:"workStartedAfterCleanupMayContinue,omitempty"`
}

// RuntimeEventBody and ControlEventBody share the wire shape with EventBody.
type (
	RuntimeEventBody = EventBody
	ControlEventBody = EventBody
)

// Event is one attributed fact: an EventBody plus the record envelope it was read from.
type Event struct {
	RecordEnvelope
	EventBody
	Elided bool `json:"elided,omitempty"`
}

// EventBody is the projection of a record stream row into a runtime or control event.
type ProjectedEvent = Event

// RequestBody is the flat union of every request body kind.
type RequestBody struct {
	Kind          string                `json:"kind"`
	Placement     PlacementRequest      `json:"placement,omitempty"`
	Options       *GoalSetOptions       `json:"options,omitempty"`
	SettledBy     string                `json:"settledBy,omitempty"`
	Admission     string                `json:"admission,omitempty"`
	Carries       []string              `json:"carries,omitempty"`
	InputID       string                `json:"inputId,omitempty"`
	Input         string                `json:"input,omitempty"`
	Images        []InputImage          `json:"images,omitempty"`
	Origin        *InputOrigin          `json:"origin,omitempty"`
	TaskID        string                `json:"taskId,omitempty"`
	Configuration *SessionConfiguration `json:"configuration,omitempty"`
	Type          string                `json:"type,omitempty"`
	Native        json.RawMessage       `json:"native,omitempty"`
}

// ResponseBody is the flat union of every response body kind.
type ResponseBody struct {
	Kind                               string           `json:"kind"`
	Placement                          SessionPlacement `json:"placement,omitempty"`
	Result                             *SessionCleanup  `json:"result,omitempty"`
	Reason                             string           `json:"reason,omitempty"`
	NativeTurnMayContinue              *bool            `json:"nativeTurnMayContinue,omitempty"`
	WorkStartedAfterCleanupMayContinue *bool            `json:"workStartedAfterCleanupMayContinue,omitempty"`
	Native                             json.RawMessage  `json:"native,omitempty"`
	Queued                             string           `json:"queued,omitempty"`
	Code                               RejectionCode    `json:"code,omitempty"`
	Failure                            FailureClass     `json:"failure,omitempty"`
	ExitCode                           json.RawMessage  `json:"-"`
}

// SessionRelease is the released variant shared by ControlEventBody and ResponseBody.
type SessionRelease struct {
	Kind                               string `json:"kind"`
	Reason                             string `json:"reason"`
	NativeTurnMayContinue              bool   `json:"nativeTurnMayContinue"`
	WorkStartedAfterCleanupMayContinue bool   `json:"workStartedAfterCleanupMayContinue"`
}

// SessionCleanup is the completed|failed cleanup union.
type SessionCleanup struct {
	Kind      string `json:"kind"`
	Reason    string `json:"reason,omitempty"`
	Signalled *int   `json:"signalled,omitempty"`
	Foreign   *int   `json:"foreign,omitempty"`
}

// ManualCompaction is the adapter declaration for native compaction.
type ManualCompaction struct {
	Kind       string `json:"kind"`
	ActiveTurn string `json:"activeTurn,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// CompactionOptions bounds only observation; context cancellation replaces AbortSignal.
type CompactionOptions struct {
	TimeoutMs int64 `json:"timeoutMs,omitempty"`
}

// CompactionOutcome keeps the evidence and each lifecycle settlement of contracts/compaction.ts.
type CompactionOutcome struct {
	Kind     string          `json:"kind"`
	Request  RequestRecord   `json:"request"`
	Response *ResponseRecord `json:"response,omitempty"`
	Frame    *Frame          `json:"frame,omitempty"`
	Code     string          `json:"code,omitempty"`
	Reason   string          `json:"reason,omitempty"`
}

// CompactionEvents declares whether native compaction lifecycle events exist.
type CompactionEvents struct {
	Started bool `json:"started"`
	Ended   bool `json:"ended"`
}

// FailureClass is the runtime-independent failure taxonomy.
type FailureClass string

const (
	FailureAuth             FailureClass = "auth"
	FailureQuota            FailureClass = "quota"
	FailureRateLimited      FailureClass = "rate_limited"
	FailureBilling          FailureClass = "billing"
	FailureModelUnavailable FailureClass = "model_unavailable"
	FailureInputTooLarge    FailureClass = "input_too_large"
	FailureModelRefused     FailureClass = "model_refused"
	FailureInvalidRequest   FailureClass = "invalid_request"
	FailureOverloaded       FailureClass = "overloaded"
	FailureProvider         FailureClass = "provider"
	FailureRuntimeExited    FailureClass = "runtime_exited"
	FailureLimitReached     FailureClass = "limit_reached"
	FailureOutputSchema     FailureClass = "output_schema"
	FailureUnknown          FailureClass = "unknown"
)

type CredentialProblem string

const (
	CredentialMissing  CredentialProblem = "missing"
	CredentialRejected CredentialProblem = "rejected"
)

// FailedTurn is the failed TurnOutcome variant with its per-class evidence.
type FailedTurn struct {
	Kind          string            `json:"kind"`
	Failure       FailureClass      `json:"failure"`
	Reason        string            `json:"reason"`
	Status        *int              `json:"status,omitempty"`
	Credential    CredentialProblem `json:"credential,omitempty"`
	ResetsAt      string            `json:"resetsAt,omitempty"`
	RateLimitType string            `json:"rateLimitType,omitempty"`
}
