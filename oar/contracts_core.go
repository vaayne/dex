package oar

import "encoding/json"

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

type Frame struct {
	RecordEnvelope
	Kind string    `json:"kind"`
	Body FrameBody `json:"body"`
}
type RuntimeEventBody struct {
	Kind         string          `json:"kind"`
	Text         string          `json:"text,omitempty"`
	MessageID    string          `json:"messageId,omitempty"`
	CallID       string          `json:"callId,omitempty"`
	Tool         string          `json:"tool,omitempty"`
	InputID      string          `json:"inputId,omitempty"`
	CompactionID string          `json:"compactionId,omitempty"`
	Outcome      json.RawMessage `json:"outcome,omitempty"`
	Usage        *UsageReport    `json:"usage,omitempty"`
	Data         json.RawMessage `json:"data,omitempty"`
}
type ControlEventBody struct {
	Kind      string `json:"kind"`
	RequestID string `json:"requestId,omitempty"`
	Action    string `json:"action,omitempty"`
	Code      string `json:"code,omitempty"`
	Reason    string `json:"reason,omitempty"`
	ExitCode  *int   `json:"codeValue,omitempty"`
}
type ControlResult struct {
	Kind      string          `json:"kind"`
	RequestID string          `json:"requestId,omitempty"`
	Accepted  bool            `json:"accepted,omitempty"`
	Code      string          `json:"code,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Native    json.RawMessage `json:"native,omitempty"`
}
type ControlOutcome struct {
	Kind    string          `json:"kind"`
	Code    string          `json:"code,omitempty"`
	Reason  string          `json:"reason,omitempty"`
	Failure string          `json:"failure,omitempty"`
	Native  json.RawMessage `json:"native,omitempty"`
}
type ResponseBody struct {
	Kind     string          `json:"kind"`
	Accepted *bool           `json:"accepted,omitempty"`
	Code     string          `json:"code,omitempty"`
	Reason   string          `json:"reason,omitempty"`
	ExitCode *int            `json:"codeValue,omitempty"`
	Native   json.RawMessage `json:"native,omitempty"`
}
type SessionNode struct {
	ID string `json:"id"`
}
type SessionEdge struct {
	Parent string `json:"parent"`
	Child  string `json:"child"`
	Via    string `json:"via"`
}
type SessionGraph struct {
	Nodes []SessionNode `json:"nodes"`
	Edges []SessionEdge `json:"edges"`
}
type Cursor struct {
	SessionID string `json:"sessionId"`
	AfterSeq  int64  `json:"afterSeq"`
}
type SessionCapabilities struct {
	QueueDurable bool              `json:"queueDurable"`
	Attribution  string            `json:"attribution,omitempty"`
	Images       bool              `json:"images"`
	NativeMemory string            `json:"nativeMemory,omitempty"`
	Controls     map[string]bool   `json:"controls,omitempty"`
	Compaction   *CompactionEvents `json:"compaction,omitempty"`
	Refused      map[string]string `json:"refusedSessionOptions,omitempty"`
}
type CompactionEvents struct {
	Started string `json:"started,omitempty"`
	Ended   string `json:"ended,omitempty"`
}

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

type FailedTurn struct {
	Kind       string       `json:"kind"`
	Failure    FailureClass `json:"failure"`
	Reason     string       `json:"reason"`
	Status     *int         `json:"status,omitempty"`
	Credential string       `json:"credential,omitempty"`
}
type ContextUsage struct {
	Tokens        *int64   `json:"tokens"`
	ContextWindow *int64   `json:"contextWindow"`
	Percent       *float64 `json:"percent"`
}
type InputImage struct {
	Path      string `json:"path"`
	MediaType string `json:"mediaType,omitempty"`
}
type InputOrigin struct {
	Kind   string `json:"kind"`
	Source string `json:"source,omitempty"`
}
type InputOptions struct {
	InputID string       `json:"inputId,omitempty"`
	Images  []InputImage `json:"images,omitempty"`
	Origin  *InputOrigin `json:"origin,omitempty"`
}
type PromptOptions struct {
	InputOptions
	Carries []string `json:"carries,omitempty"`
}
type SessionConfiguration struct {
	Model  string  `json:"model,omitempty"`
	Effort *string `json:"effort,omitempty"`
}
type McpServer struct {
	Name    string            `json:"name"`
	Type    string            `json:"type,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

type RequestBody struct {
	Kind          string                `json:"kind"`
	Action        string                `json:"action,omitempty"`
	Input         string                `json:"input,omitempty"`
	InputID       string                `json:"inputId,omitempty"`
	TaskID        string                `json:"taskId,omitempty"`
	Configuration *SessionConfiguration `json:"configuration,omitempty"`
	Options       json.RawMessage       `json:"options,omitempty"`
	Native        json.RawMessage       `json:"native,omitempty"`
}

type EventBody struct {
	Kind    string            `json:"kind"`
	Runtime *RuntimeEventBody `json:"runtime,omitempty"`
	Control *ControlEventBody `json:"control,omitempty"`
}

type SessionResources struct {
	Scope     string `json:"scope,omitempty"`
	RSS       int64  `json:"rss"`
	Processes int    `json:"processes"`
}

type ReasoningContent struct {
	Kind string `json:"kind"`
	Text string `json:"text,omitempty"`
}

type TaskEventBody struct {
	Kind        string `json:"kind"`
	TaskID      string `json:"taskId"`
	TaskType    string `json:"taskType,omitempty"`
	Status      string `json:"status,omitempty"`
	Description string `json:"description,omitempty"`
	Output      string `json:"output,omitempty"`
}
