package oar

import "encoding/json"

// RecordEnvelope is the common identity and ordering envelope from OAR 0.155.2.
type RecordEnvelope struct {
	SessionID  string   `json:"sessionId"`
	AgentPath  []string `json:"agentPath,omitempty"`
	SpanID     string   `json:"spanId,omitempty"`
	Seq        int64    `json:"seq"`
	ReceivedAt int64    `json:"receivedAt"`
}

// FrameBody preserves the runtime-native frame and its typed event projection.
type FrameBody struct {
	ResponseTo string            `json:"responseTo,omitempty"`
	Type       string            `json:"type"`
	Native     json.RawMessage   `json:"native"`
	Events     []json.RawMessage `json:"events,omitempty"`
	Elided     bool              `json:"elided,omitempty"`
}

// RequestRecord and ResponseRecord model the request/response protocol layers.
type RequestRecord struct {
	RecordEnvelope
	Kind      string          `json:"kind"`
	ID        string          `json:"id"`
	Direction string          `json:"direction"`
	Body      json.RawMessage `json:"body"`
}

type ResponseRecord struct {
	RecordEnvelope
	Kind      string          `json:"kind"`
	RequestID string          `json:"requestId"`
	Body      json.RawMessage `json:"body"`
}

// TokenTotals and UsageReport preserve reported usage without deriving absent fields.
type TokenTotals struct {
	Input      int64  `json:"input"`
	Output     int64  `json:"output"`
	Reasoning  *int64 `json:"reasoning,omitempty"`
	CacheRead  *int64 `json:"cacheRead,omitempty"`
	CacheWrite *int64 `json:"cacheWrite,omitempty"`
}

type UsageReport struct {
	Context         json.RawMessage `json:"context,omitempty"`
	Tokens          *TokenTotals    `json:"tokens,omitempty"`
	Total           *TokenTotals    `json:"total,omitempty"`
	CacheWriteByTTL json.RawMessage `json:"cacheWriteByTtl,omitempty"`
}

// TurnOutcome is the runtime-owned terminal classification.
type TurnOutcome struct {
	Kind             string          `json:"kind"`
	Reason           string          `json:"reason,omitempty"`
	Message          string          `json:"message,omitempty"`
	Failure          FailureClass    `json:"failure,omitempty"`
	StructuredOutput json.RawMessage `json:"structuredOutput,omitempty"`
}

// Compaction lifecycle types keep running, completed, failed, and cancelled states explicit.
type CompactionOptions struct {
	Trigger string `json:"trigger,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

type CompactionOutcome struct {
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

type CompactionEvent struct {
	Kind         string             `json:"kind"`
	CompactionID string             `json:"compactionId,omitempty"`
	Outcome      *CompactionOutcome `json:"outcome,omitempty"`
}

// SessionOptions carries provider-neutral session capabilities and resources.
type SessionOptions struct {
	Model        string            `json:"model,omitempty"`
	Effort       string            `json:"effort,omitempty"`
	ServiceTier  string            `json:"serviceTier,omitempty"`
	Capabilities map[string]bool   `json:"capabilities,omitempty"`
	Resources    []json.RawMessage `json:"resources,omitempty"`
	Graph        []json.RawMessage `json:"graph,omitempty"`
	MCPServers   []json.RawMessage `json:"mcpServers,omitempty"`
}

var CoreControlActions = []string{
	"prompt", "steer", "queue", "withdraw", "stop_task", "abort",
	"dispose", "compact", "goal_set", "goal_read", "goal_clear", "configure",
}
