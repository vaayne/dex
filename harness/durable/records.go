package durable

import "github.com/vaayne/dex/harness/ai"

type JSONValue = any
type JSONObject = map[string]any

type ConversationID int64
type EntryID int64
type TaskID int64
type SubmissionID int64
type DocumentID int64
type Seq int64

const RootConversationID ConversationID = 1

type ConversationOwnershipKind string

const (
	ConversationOwnerless   ConversationOwnershipKind = "ownerless"
	ConversationOwnedByTask ConversationOwnershipKind = "task"
)

type ConversationOwnership struct {
	Kind   ConversationOwnershipKind
	TaskID TaskID
}
type ConversationParent struct {
	ConversationID ConversationID `json:"conversationId"`
	At             EntryID        `json:"at"`
}
type ConversationOwner struct {
	ConversationID ConversationID `json:"conversationId"`
	TaskID         TaskID         `json:"taskId"`
}
type ConversationRecord struct {
	ID     ConversationID      `json:"id"`
	Parent *ConversationParent `json:"parent,omitempty"`
	Owner  *ConversationOwner  `json:"owner,omitempty"`
}
type EntryRecord struct {
	ID             EntryID        `json:"id"`
	ConversationID ConversationID `json:"conversationId"`
	Kind           string         `json:"kind"`
	Model          []ai.Message   `json:"model,omitzero"`
	Data           JSONValue      `json:"data,omitzero"`
	Head           *EntryID       `json:"head,omitempty"`
	ByTaskID       *TaskID        `json:"byTaskId,omitempty"`
}
type EntryDraft struct {
	Kind     string       `json:"kind"`
	Model    []ai.Message `json:"model,omitzero"`
	Data     JSONValue    `json:"data,omitzero"`
	Head     *EntryID     `json:"head,omitempty"`
	HeadSelf bool         `json:"-"`
	ByTaskID *TaskID      `json:"byTaskId,omitempty"`
}
type Entry[D any] struct{ Kind string }

func DefineEntry[D any](kind string) Entry[D]  { return Entry[D]{Kind: kind} }
func (e Entry[D]) Is(record *EntryRecord) bool { return record != nil && record.Kind == e.Kind }

var (
	UserEntry       = DefineEntry[struct{}]("pi.user")
	AssistantEntry  = DefineEntry[struct{}]("pi.assistant")
	SystemEntry     = DefineEntry[struct{}]("pi.system")
	ResetEntry      = DefineEntry[JSONObject]("pi.reset")
	ToolResultEntry = DefineEntry[JSONObject]("pi.tool-result")
	CompactionEntry = DefineEntry[JSONObject]("pi.compaction")
)

type SubmissionType string
type SubmissionStatus string

const (
	SubmissionTypeInput    SubmissionType   = "input"
	SubmissionTypeWrite    SubmissionType   = "write"
	SubmissionTypeContinue SubmissionType   = "continue"
	SubmissionQueued       SubmissionStatus = "queued"
	SubmissionPlaced       SubmissionStatus = "placed"
	SubmissionDone         SubmissionStatus = "done"
	SubmissionUnanswered   SubmissionStatus = "unanswered"
)

type SubmissionRecord struct {
	ID             SubmissionID     `json:"id"`
	ConversationID ConversationID   `json:"conversationId"`
	RequestID      *string          `json:"requestId,omitempty"`
	Type           SubmissionType   `json:"type"`
	Status         SubmissionStatus `json:"status"`
	Entry          *EntryID         `json:"entry,omitempty"`
	Answer         *EntryID         `json:"answer,omitempty"`
	Reason         *string          `json:"reason,omitempty"`
	Detail         JSONValue        `json:"detail,omitzero"`
}
type SubmissionCreate = SubmissionRecord
type SubmissionSettlement struct {
	Status SubmissionStatus
	Answer EntryID
	Reason string
	Detail JSONValue
}

type TaskOwnershipKind string

const (
	TaskOwnedByConversation TaskOwnershipKind = "conversation"
	TaskOwnedByTask         TaskOwnershipKind = "task"
)

type TaskOwnership struct {
	Kind   TaskOwnershipKind
	TaskID TaskID
}
type TaskOptions struct {
	Ownership      TaskOwnership
	ConversationID *ConversationID
	Background     bool
}

type TaskStatus string
type TaskOutcomeStatus string
type TaskAbortReason string

const (
	TaskPending      TaskStatus        = "pending"
	TaskRunning      TaskStatus        = "running"
	TaskTerminal     TaskStatus        = "terminal"
	OutcomeCompleted TaskOutcomeStatus = "completed"
	OutcomeFailed    TaskOutcomeStatus = "failed"
	OutcomeAborted   TaskOutcomeStatus = "aborted"
	OutcomeOrphaned  TaskOutcomeStatus = "orphaned"
	OutcomeFaulted   TaskOutcomeStatus = "faulted"
	AbortRestart     TaskAbortReason   = "restart"
)

type TaskOutcomeError struct {
	Message string    `json:"message"`
	Detail  JSONValue `json:"detail,omitzero"`
}
type TaskOutcome[R any] struct {
	Status TaskOutcomeStatus `json:"status"`
	Result *R                `json:"result,omitzero"`
	Error  *TaskOutcomeError `json:"error,omitempty"`
	Reason *string           `json:"reason,omitempty"`
}
type TaskState[S, R any] struct {
	Status     TaskStatus      `json:"status"`
	Checkpoint *S              `json:"checkpoint,omitempty"`
	Outcome    *TaskOutcome[R] `json:"outcome,omitempty"`
}
type TaskRecord[I, S, R any] struct {
	ID             TaskID          `json:"id"`
	ConversationID ConversationID  `json:"conversationId"`
	Kind           string          `json:"kind"`
	Version        int             `json:"version"`
	Input          I               `json:"input"`
	Owner          *TaskID         `json:"owner,omitempty"`
	Background     bool            `json:"background"`
	AbortRequested bool            `json:"abortRequested"`
	AbortReason    TaskAbortReason `json:"abortReason,omitempty"`
	State          TaskState[S, R] `json:"state"`
	Memos          JSONObject      `json:"memos,omitzero"`
	StartedAt      *float64        `json:"startedAt,omitempty"`
	EndedAt        *float64        `json:"endedAt,omitempty"`
	Restarts       int             `json:"restarts,omitzero"`
}
type RawTask = TaskRecord[JSONValue, JSONValue, JSONValue]
