package durable

import (
	"context"
	"encoding/json/jsontext"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable/env"
)

type ModelRef struct {
	Provider string `json:"provider"`
	ModelID  string `json:"modelId"`
}
type UserInput = ai.UserContent
type InputEntry struct {
	Kind string    `json:"kind"`
	Data JSONValue `json:"data,omitzero"`
}
type WhenBusy string
type WhenIdle string
type OnAbort string

const (
	WhenBusySteer    WhenBusy = "steer"
	WhenBusyFollowUp WhenBusy = "followUp"
	WhenBusyReject   WhenBusy = "reject"
	WhenIdleReject   WhenIdle = "reject"
	OnAbortKeep      OnAbort  = "keep"
	OnAbortWithdraw  OnAbort  = "withdraw"
)

type SubmissionDraft struct {
	RequestID  *string
	Type       SubmissionType
	Content    UserInput
	WhenBusy   WhenBusy
	WhenIdle   WhenIdle
	OnAbort    OnAbort
	Entry      *EntryDraft
	InputEntry *InputEntry
}
type SettledSubmissionRecord = SubmissionRecord
type SubmissionAbortResult string

const (
	SubmissionAborted       SubmissionAbortResult = "aborted"
	SubmissionAlreadyPlaced SubmissionAbortResult = "already_placed"
	SubmissionNotFound      SubmissionAbortResult = "not_found"
	SubmissionSettled       SubmissionAbortResult = "settled"
)

type Submission interface {
	ID() SubmissionID
	Status(context.Context) (SubmissionRecord, error)
	Wait(context.Context) (SettledSubmissionRecord, error)
	Abort(context.Context) (SubmissionAbortResult, error)
}
type WithdrawnInput struct {
	ID             SubmissionID   `json:"id"`
	Mode           string         `json:"mode"`
	Content        JSONValue      `json:"content,omitempty"`
	Entry          JSONObject     `json:"entry,omitempty"`
	OnAbort        OnAbort        `json:"onAbort,omitempty"`
	ConversationID ConversationID `json:"conversationId"`
}
type ConversationAbortOptions struct{ Background bool }
type ConversationAbortResult struct {
	Withdrawn []WithdrawnInput `json:"withdrawn"`
}
type ConversationHandle interface {
	ID() ConversationID
	Submit(context.Context, SubmissionDraft) (Submission, error)
	Admit(Tx, SubmissionDraft) (SubmissionID, error)
	Abort(context.Context, *ConversationAbortOptions) (ConversationAbortResult, error)
	WaitForIdle(context.Context) error
}
type Models interface {
	GetModel(provider, id string) *ai.Model
	StreamSimple(context.Context, *ai.Model, ai.Context, ...ai.StreamOptions) *ai.AssistantMessageEventStream
	CompleteSimple(context.Context, *ai.Model, ai.Context, ...ai.StreamOptions) *ai.AssistantMessage
}

type ToolExecutionMode string
type QueueMode string
type ToolReplay string
type ToolCaller string
type ToolOutputRetain string
type ToolDiagnosticSeverity string

const (
	ToolParallel      ToolExecutionMode      = "parallel"
	ToolSequential    ToolExecutionMode      = "sequential"
	QueueAll          QueueMode              = "all"
	QueueOneAtATime   QueueMode              = "one-at-a-time"
	ReplaySafe        ToolReplay             = "safe"
	ReplayUnsafe      ToolReplay             = "unsafe"
	CallerModel       ToolCaller             = "model"
	CallerTools       ToolCaller             = "tools"
	RetainHead        ToolOutputRetain       = "head"
	RetainTail        ToolOutputRetain       = "tail"
	DiagnosticInfo    ToolDiagnosticSeverity = "info"
	DiagnosticWarning ToolDiagnosticSeverity = "warning"
	DiagnosticError   ToolDiagnosticSeverity = "error"
)

type ToolControl struct {
	AddTools  []string `json:"addTools,omitempty"`
	Terminate bool     `json:"terminate,omitzero"`
}
type ToolDiagnostic struct {
	Severity ToolDiagnosticSeverity `json:"severity"`
	Message  string                 `json:"message"`
	Code     string                 `json:"code,omitempty"`
}
type ToolExecutionResult struct {
	Output              []ai.ToolResultMessageContent
	StructuredOutput    JSONValue
	HasStructuredOutput bool
	IsError             *bool
	Details             JSONValue
	HasDetails          bool
	Diagnostics         []ToolDiagnostic
	Usage               *ai.Usage
	Control             *ToolControl
}
type NestedCallOptions struct {
	Key           *string
	Progress      *bool
	ArgumentsJSON jsontext.Value
}
type NestedToolExecutionResult struct {
	Output              []ai.ToolResultMessageContent
	TaskID              TaskID
	StructuredOutput    JSONValue
	HasStructuredOutput bool
	Structured          bool
	IsError             bool
	Details             JSONValue
	HasDetails          bool
	Diagnostics         []ToolDiagnostic
	Usage               *ai.Usage
	DurationMs          *int64
}
type NestedToolCall struct {
	TaskID TaskID
	Result func(context.Context) (NestedToolExecutionResult, error)
}
type SettledTask[R any] = TaskRecord[JSONValue, JSONValue, R]

type ToolExecutionAPI interface {
	DocumentReader
	TaskID() TaskID
	ConversationID() ConversationID
	Agent(context.Context) (Agent, error)
	Env() env.ExecutionEnv
	Now() float64
	Output(any, ...env.ShellOutputSkip)
	OutputWindow() *env.ShellOutputWindow
	RetainedOutput() (string, bool)
	Commit(context.Context, func(Tx) (any, error), ...CommitOptions) (any, error)
	Memo(context.Context, string) (JSONValue, bool, error)
	MemoCandidate(context.Context, string, JSONValue) (JSONValue, error)
	ExecuteToolNoWait(context.Context, string, map[string]any, ...NestedCallOptions) (NestedToolCall, error)
}

type ToolOutputLimits struct {
	MaxBytes *int
	MaxLines *int
	Retain   ToolOutputRetain
}
type ToolRegistration struct {
	ai.ToolSchema
	Replay                 ToolReplay
	ExecutionMode          ToolExecutionMode
	PrepareArguments       func(any) (any, error)
	OutputLimits           *ToolOutputLimits
	StructuredOutputSchema map[string]any
	Callers                []ToolCaller
	Deferred               bool
	Execute                func(context.Context, any, ToolExecutionAPI) (ToolExecutionResult, error)
}
type PromptInput struct {
	ConversationID ConversationID
	Agent          Agent
	Env            env.ExecutionEnv
	Read           DocumentReader
}
type PromptSection struct {
	Key    string
	Render func(context.Context, PromptInput) (*string, error)
	Tag    *bool
}
type HookRegistration struct {
	Task     string
	Handlers any
}
type ToolWrap struct {
	Tool string
	Wrap func(*ToolRegistration) *ToolRegistration
}

type Extension struct {
	Name     string
	Tools    []*ToolRegistration
	Sections []*PromptSection
	Hooks    []HookRegistration
	Wraps    []ToolWrap
}
type RegistrySnapshot interface {
	Installed() []*Extension
	Extension(string) *Extension
}
type Agent struct {
	Model         *ModelRef
	ThinkingLevel ai.ModelThinkingLevel
	Extensions    []*Extension
	Tools         []*ToolRegistration
	Callable      []*ToolRegistration
	Deferred      []*ToolRegistration
	Sections      []*PromptSection
	Instructions  *string
	Cwd           *string
	MaxTurns      *int
	Compaction    *CompactionSettings
}
type ConversationStreamOptions struct {
	TimeoutMs *int
	Headers   map[string]string
}
type ConversationRetryPolicy struct {
	Enabled     bool
	MaxRetries  int
	BaseDelayMs int
}
type CompactionPolicy struct {
	Enabled          bool
	ReserveTokens    int
	KeepRecentTokens int
}
type CompactionSettings struct {
	Enabled          *bool
	ReserveTokens    *int
	KeepRecentTokens *int
}
type ProgressPolicy struct {
	PartialIntervalMs float64
}
type AfterFailedRun string

const (
	AfterFailedRunKeep     AfterFailedRun = "keep"
	AfterFailedRunContinue AfterFailedRun = "continue"
	AfterFailedRunWithdraw AfterFailedRun = "withdraw"
)

type CompactionReason string

const (
	CompactionManual    CompactionReason = "manual"
	CompactionThreshold CompactionReason = "threshold"
	CompactionOverflow  CompactionReason = "overflow"
)

type Settings struct {
	Extensions     []*Extension
	Stream         ConversationStreamOptions
	Retry          ConversationRetryPolicy
	Compaction     CompactionPolicy
	Progress       ProgressPolicy
	ToolExecution  ToolExecutionMode
	SteeringMode   QueueMode
	FollowUpMode   QueueMode
	AfterFailedRun AfterFailedRun
}
type ContextOptions struct{ At *EntryID }
type ContextView struct {
	Head          *EntryRecord
	Entries       []EntryRecord
	Contributions [][]ai.Message
	Messages      []ai.Message
}
