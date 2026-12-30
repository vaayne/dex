package durable

import (
	"context"
	"encoding/json/jsontext"
	"slices"
	"strings"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/env"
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
	Notify     *SubmissionNotify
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

// DecisionAPI saves answers for a stable, task-local step. Use a distinct step
// for each logical round. Question and choice names must be safe to persist.
type DecisionAPI interface {
	Decide(ctx context.Context, step string, model ModelRef, input ai.DecisionInput) (map[string]ai.DecisionAnswer, error)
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
type ToolParkKind string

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
	ToolParkSleep     ToolParkKind           = "sleep"
	ToolParkWait      ToolParkKind           = "wait"
	DiagnosticInfo    ToolDiagnosticSeverity = "info"
	DiagnosticWarning ToolDiagnosticSeverity = "warning"
	DiagnosticError   ToolDiagnosticSeverity = "error"
)

type ToolControl struct {
	AddTools  []string `json:"addTools,omitempty"`
	Terminate bool     `json:"terminate,omitzero"`
	Handoff   *string  `json:"handoff,omitempty"`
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
	Park                *ToolPark
}
type ToolPark struct {
	Kind          ToolParkKind
	Checkpoint    JSONValue
	HasCheckpoint bool
	Until         *float64
	Signals       []SignalKey
	On            []TaskID
	Policy        JoinPolicy
}
type ToolTaskOptions struct {
	TaskOptions
	Key *string
}
type NestedCallOptions struct {
	Key           *string
	Progress      *bool
	Namespace     string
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
	DecisionAPI
	DocumentReader
	TaskID() TaskID
	ConversationID() ConversationID
	CallID() string
	MediaAPI
	ReadImage(context.Context, MediaReceipt) (ai.Image, error)
	Wake() *WakeReason
	Checkpoint() (JSONValue, bool)
	Registry() RegistrySnapshot
	Agent(context.Context) (Agent, error)
	Models() Models
	Env() env.ExecutionEnv
	Now() float64
	Output(any, ...env.ShellOutputSkip)
	OutputWindow() *env.ShellOutputWindow
	RetainedOutput() (string, bool)
	Diagnostic(ToolDiagnostic)
	Details(context.Context, JSONValue) error
	Commit(context.Context, func(Tx) (any, error), ...CommitOptions) (any, error)
	Memo(context.Context, string) (JSONValue, bool, error)
	MemoCandidate(context.Context, string, JSONValue) (JSONValue, error)
	ReadSignalErased(context.Context, AnySignalSource, string) (*ErasedSignalState, error)
	CreateTaskErased(context.Context, AnyTask, JSONValue, ToolTaskOptions) (TaskID, error)
	GetTask(context.Context, TaskID) (*RawTask, error)
	WaitForTask(context.Context, TaskID) (SettledTask[JSONValue], error)
	Conversation(context.Context, ConversationID) (ConversationHandle, error)
	ExecuteTool(context.Context, string, map[string]any, ...NestedCallOptions) (NestedToolExecutionResult, error)
	ExecuteToolNoWait(context.Context, string, map[string]any, ...NestedCallOptions) (NestedToolCall, error)
}

type ToolOutputLimits struct {
	MaxBytes *int
	MaxLines *int
	Retain   ToolOutputRetain
}
type ToolRegistration struct {
	// Binding pins a model call to the offered registration across restarts.
	// Use a non-secret identifier. Empty preserves ordinary unbound tools.
	Binding string `json:"-"`
	// Available filters discovery. The executor must also check authorization.
	Available func(context.Context) bool `json:"-"`
	ai.ToolSchema
	Namespace              *ToolNamespace
	Replay                 ToolReplay
	ExecutionMode          ToolExecutionMode
	PrepareArguments       func(any) (any, error)
	OutputLimits           *ToolOutputLimits
	StructuredOutputSchema map[string]any
	Callers                []ToolCaller
	Deferred               bool
	Composite              bool `json:"-"`
	Execute                func(context.Context, any, ToolExecutionAPI) (ToolExecutionResult, error)
	Cancel                 func(context.Context, any, ToolExecutionAPI) error
}
type PromptInput struct {
	ConversationID ConversationID
	Agent          Agent
	Env            env.ExecutionEnv
	Shown          map[string]string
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
type Wrap interface{ extensionWrap() }
type ToolWrap struct {
	Tool string
	Wrap func(*ToolRegistration) *ToolRegistration
}

func (ToolWrap) extensionWrap() {}

type SectionWrap struct {
	Section string
	Wrap    func(*PromptSection) *PromptSection
}

func (SectionWrap) extensionWrap() {}

type ToolNamespace struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	Instructions string `json:"instructions"`
	Pending      bool   `json:"pending"`
}
type Extension struct {
	Namespace  *ToolNamespace
	Namespaces []*ToolNamespace
	Tasks      []AnyTask
	Name       string
	Tools      []*ToolRegistration
	Sections   []*PromptSection
	Hooks      []HookRegistration
	Wraps      []Wrap
}
type RegistrySnapshot interface {
	Tasks() []AnyTask
	Task(string) AnyTask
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
	Enabled         bool
	MaxRetries      int
	BaseDelayMs     int
	MaxAgentDelayMs *int
}
type CompactionPolicy struct {
	Enabled          bool
	ReserveTokens    int
	KeepRecentTokens int
	BackgroundTokens int
	ModelOverrides   CompactionOverrides
}
type CompactionOverrides map[string]CompactionPolicyOverride
type CompactionPolicyOverride = CompactionSettings
type CompactionSettings struct {
	Enabled          *bool
	ReserveTokens    *int
	KeepRecentTokens *int
	BackgroundTokens *int
	ModelOverrides   CompactionOverrides
}
type ProgressPolicy struct {
	PartialIntervalMs float64
	OutputIntervalMs  float64
	PersistWithinMs   float64
	PersistWithinSet  bool // Distinguishes an explicit zero from the default window.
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
	Extensions          []*Extension
	Stream              ConversationStreamOptions
	Retry               ConversationRetryPolicy
	Compaction          CompactionPolicy
	Progress            ProgressPolicy
	ToolExecution       ToolExecutionMode
	SteeringMode        QueueMode
	FollowUpMode        QueueMode
	ContextRetentionMs  float64
	ContextRetentionSet bool // Distinguish an explicit zero from the default ten minutes.
	DocumentRetentionMs float64
	AfterFailedRun      AfterFailedRun
	RestartLimit        float64
}
type ContextOptions struct{ At *EntryID }
type ContextView struct {
	Head          *EntryRecord
	Entries       []EntryRecord
	Contributions [][]ai.Message
	Messages      []ai.Message
}

// DeclaredNamespaces returns the first declaration of each name, in name order.
func (a Agent) DeclaredNamespaces() []ToolNamespace {
	seen := map[string]bool{}
	var declared []ToolNamespace
	add := func(ns *ToolNamespace) {
		if ns != nil && ns.Name != "" && !seen[ns.Name] {
			declared = append(declared, *ns)
			seen[ns.Name] = true
		}
	}
	for _, ext := range a.Extensions {
		add(ext.Namespace)
		for _, ns := range ext.Namespaces {
			add(ns)
		}
		for _, tool := range ext.Tools {
			add(tool.Namespace)
		}
	}
	slices.SortFunc(declared, func(x, y ToolNamespace) int { return strings.Compare(x.Name, y.Name) })
	return declared
}
