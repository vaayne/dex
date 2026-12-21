package contract

import "encoding/json"

// ControlResult is both records one control call produced (contracts/control.ts).
type ControlResult struct {
	Request  RequestRecord  `json:"request"`
	Response ResponseRecord `json:"response"`
}

// ControlOutcome is the API face of a control call: accepted or rejected with its records.
type ControlOutcome struct {
	Kind      string         `json:"kind"`
	Seq       int64          `json:"seq"`
	RequestID string         `json:"requestId"`
	Code      RejectionCode  `json:"code,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	Failure   FailureClass   `json:"failure,omitempty"`
	Request   RequestRecord  `json:"request"`
	Response  ResponseRecord `json:"response"`
}

// AttributionTier says how finely a runtime attributes events and usage.
type AttributionTier string

const (
	AttributionNone       AttributionTier = "none"
	AttributionOpaque     AttributionTier = "opaque"
	AttributionAttributed AttributionTier = "attributed"
	AttributionNested     AttributionTier = "nested"
)

// QueueCapability says where input held for a later turn lives.
type QueueCapability struct {
	Durable bool `json:"durable"`
}

// SessionCapabilities is reported by an open Session (contracts/session.ts).
type SessionCapabilities struct {
	Queue        QueueCapability `json:"queue"`
	Attribution  AttributionTier `json:"attribution"`
	Images       bool            `json:"images"`
	NativeMemory string          `json:"nativeMemory,omitempty"`
}

// RefusableSessionOption names an option a runtime may refuse before open.
type RefusableSessionOption string

const (
	OptionSystemPrompt       RefusableSessionOption = "systemPrompt"
	OptionAppendSystemPrompt RefusableSessionOption = "appendSystemPrompt"
	OptionEnv                RefusableSessionOption = "env"
	OptionMCPServers         RefusableSessionOption = "mcpServers"
	// #nosec G101 -- option name, not a credential value.
	OptionMCPServerCredentials     RefusableSessionOption = "mcpServerCredentials"
	OptionDisallowedTools          RefusableSessionOption = "disallowedTools"
	OptionLaunchArgs               RefusableSessionOption = "launchArgs"
	OptionEffortFallback           RefusableSessionOption = "effortFallback"
	OptionServiceTier              RefusableSessionOption = "serviceTier"
	OptionServiceTierFallback      RefusableSessionOption = "serviceTierFallback"
	OptionAdditionalDirectories    RefusableSessionOption = "additionalDirectories"
	OptionOutputSchema             RefusableSessionOption = "outputSchema"
	OptionName                     RefusableSessionOption = "name"
	OptionUserConfiguration        RefusableSessionOption = "userConfiguration"
	OptionPartialUserConfiguration RefusableSessionOption = "partialUserConfiguration"
	OptionEphemeral                RefusableSessionOption = "ephemeral"
	OptionGoals                    RefusableSessionOption = "goals"
	OptionEndTurnProcessesOnAbort  RefusableSessionOption = "endTurnProcessesOnAbort"
	OptionFork                     RefusableSessionOption = "fork"
	OptionNativeMemoryDefault      RefusableSessionOption = "nativeMemoryDefault"
	OptionSessionLogUpload         RefusableSessionOption = "sessionLogUpload"
	OptionNativePermissions        RefusableSessionOption = "nativePermissions"
	OptionModelRequests            RefusableSessionOption = "modelRequests"
	OptionUserQuestions            RefusableSessionOption = "userQuestions"
	OptionApprovals                RefusableSessionOption = "approvals"
	OptionMaxTokens                RefusableSessionOption = "maxTokens"
	OptionResumeCwdPageTimeoutMs   RefusableSessionOption = "resumeCwdPageTimeoutMs"
)

// RefusedSessionOptions maps each refused option to its prose reason.
type RefusedSessionOptions map[RefusableSessionOption]string

// ResumeOptionSemantics documents how a resume option is applied.
type ResumeOptionSemantics struct {
	Provided string `json:"provided"`
	Omitted  string `json:"omitted"`
}

// ResumedSessionOptions documents per-option resume semantics.
type ResumedSessionOptions map[string]ResumeOptionSemantics

// SessionCapabilityDeclaration mirrors contracts/runtime.ts SessionCapabilityDeclaration.
type SessionCapabilityDeclaration struct {
	SideQuestion          *bool                       `json:"sideQuestion,omitempty"`
	Steer                 *bool                       `json:"steer,omitempty"`
	Images                *bool                       `json:"images,omitempty"`
	RefusedSessionOptions RefusedSessionOptions       `json:"refusedSessionOptions,omitempty"`
	ManualCompaction      *ManualCompaction           `json:"manualCompaction,omitempty"`
	CompactionEvents      *CompactionEvents           `json:"compactionEvents,omitempty"`
	ContextUsage          *ContextUsageCapability     `json:"contextUsage,omitempty"`
	McpTransports         []McpTransport              `json:"mcpTransports,omitempty"`
	McpStartup            *McpStartupDeclaration      `json:"mcpStartup,omitempty"`
	TaskEventTypes        []TaskType                  `json:"taskEventTypes,omitempty"`
	SubagentResults       *SubagentResultsDeclaration `json:"subagentResults,omitempty"`
	StopTask              *bool                       `json:"stopTask,omitempty"`
	FileChanges           *bool                       `json:"fileChanges,omitempty"`
	NativeSessionFile     *bool                       `json:"nativeSessionFile,omitempty"`
}

type McpStartupDeclaration struct {
	Kind              string `json:"kind"`
	FirstModelRequest string `json:"firstModelRequest"`
}

type SubagentResultsDeclaration struct {
	Foreground string `json:"foreground,omitempty"`
	Background string `json:"background,omitempty"`
}

// ContextUsageCapability reports which context usage fields a runtime can supply.
type ContextUsageCapability struct {
	Tokens        bool `json:"tokens"`
	ContextWindow bool `json:"contextWindow"`
}

// ContextUsage is the native context fullness snapshot.
type ContextUsage struct {
	Tokens        *int64   `json:"tokens"`
	ContextWindow *int64   `json:"contextWindow"`
	Percent       *float64 `json:"percent"`
}

// ContextBreakdown itemizes what fills the context window.
type ContextBreakdown struct {
	Tokens        int64             `json:"tokens"`
	ContextWindow int64             `json:"contextWindow"`
	Categories    []ContextCategory `json:"categories"`
}

type ContextCategory struct {
	Name   string        `json:"name"`
	Tokens int64         `json:"tokens"`
	Kind   string        `json:"kind"`
	Items  []ContextItem `json:"items,omitempty"`
}

type ContextItem struct {
	Name   string `json:"name"`
	Tokens int64  `json:"tokens"`
}

type SessionPlacement string

const (
	PlacementSessionShared    SessionPlacement = "shared"
	PlacementSessionIsolated  SessionPlacement = "isolated"
	PlacementSessionInProcess SessionPlacement = "in_process"
)

type PlacementRequest string

const (
	PlacementAuto     PlacementRequest = "auto"
	PlacementShared   PlacementRequest = "shared"
	PlacementIsolated PlacementRequest = "isolated"
)

type SessionOpenContext struct {
	Requested     PlacementRequest `json:"requested"`
	OpenStartedAt *int64           `json:"openStartedAt,omitempty"`
	Placement     SessionPlacement `json:"placement"`
}

// McpTransport lists the MCP transports a runtime supports.
type McpTransport string

const (
	McpTransportStdio McpTransport = "stdio"
	McpTransportHTTP  McpTransport = "http"
)

// UserConfigurationCategory selects which native user configuration a session may read.
type UserConfigurationCategory string

const (
	UserConfigurationSettings     UserConfigurationCategory = "settings"
	UserConfigurationMCP          UserConfigurationCategory = "mcp"
	UserConfigurationInstructions UserConfigurationCategory = "instructions"
)

// McpServer is the stdio|http union a session attaches.
type McpServer struct {
	Name    string            `json:"name"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Type    McpTransport      `json:"type,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Origin  string            `json:"origin,omitempty"`
}

type SessionFork struct {
	Through string `json:"through,omitempty"`
}

// SessionOptions mirrors the complete options contract of contracts/session-options.ts.
type SessionOptions struct {
	ResumeCwdPageTimeoutMs  *int64             `json:"resumeCwdPageTimeoutMs,omitempty"`
	ModelRequests           string             `json:"modelRequests,omitempty"`
	RetainedBytes           *int64             `json:"retainedBytes,omitempty"`
	Ephemeral               *bool              `json:"ephemeral,omitempty"`
	Goals                   *bool              `json:"goals,omitempty"`
	EndTurnProcessesOnAbort *bool              `json:"endTurnProcessesOnAbort,omitempty"`
	Cwd                     string             `json:"cwd"`
	AdditionalDirectories   []string           `json:"additionalDirectories,omitempty"`
	Model                   string             `json:"model,omitempty"`
	MaxTokens               *int               `json:"maxTokens,omitempty"`
	Effort                  string             `json:"effort,omitempty"`
	EffortFallback          string             `json:"effortFallback,omitempty"`
	ServiceTier             string             `json:"serviceTier,omitempty"`
	ServiceTierFallback     string             `json:"serviceTierFallback,omitempty"`
	OutputSchema            json.RawMessage    `json:"outputSchema,omitempty"`
	Name                    string             `json:"name,omitempty"`
	Resume                  string             `json:"resume,omitempty"`
	Fork                    *SessionFork       `json:"fork,omitempty"`
	Env                     map[string]*string `json:"env,omitempty"`
	UserConfiguration       json.RawMessage    `json:"userConfiguration,omitempty"`
	SystemPrompt            string             `json:"systemPrompt,omitempty"`
	AppendSystemPrompt      string             `json:"appendSystemPrompt,omitempty"`
	McpServers              []McpServer        `json:"mcpServers,omitempty"`
	DisallowedTools         []string           `json:"disallowedTools,omitempty"`
	LaunchArgs              []string           `json:"launchArgs,omitempty"`
	NativeMemoryDefault     string             `json:"nativeMemoryDefault,omitempty"`
	SessionLogUpload        string             `json:"sessionLogUpload,omitempty"`
	NativePermissions       string             `json:"nativePermissions,omitempty"`
	UserQuestions           string             `json:"userQuestions,omitempty"`
	Approvals               string             `json:"approvals,omitempty"`
}

// SessionResources is the runtime process resource snapshot.
type SessionResources struct {
	Scope     string `json:"scope,omitempty"`
	RSS       int64  `json:"rss"`
	Processes int    `json:"processes"`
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

type SessionUsage struct {
	Total        *TokenTotals      `json:"total"`
	ByAgent      []AgentTokenUsage `json:"byAgent,omitempty"`
	Unattributed *TokenTotals      `json:"unattributed,omitempty"`
	WithChildren *TokenTotals      `json:"withChildren,omitempty"`
}

type AgentTokenUsage struct {
	AgentPath []string    `json:"agentPath"`
	Tokens    TokenTotals `json:"tokens"`
}

// InputImage is a local image path handed to the runtime.
type InputImage struct {
	Path      string `json:"path"`
	MediaType string `json:"mediaType,omitempty"`
}

type InputOrigin struct {
	Kind   string `json:"kind"`
	Source string `json:"source,omitempty"`
}

type InputReference struct {
	RequestID string `json:"requestId,omitempty"`
	InputID   string `json:"inputId,omitempty"`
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

// UserMessage is the runtime-said user message event.
type UserMessage struct {
	Kind            string `json:"kind"`
	Input           string `json:"input"`
	InputID         string `json:"inputId,omitempty"`
	NativeMessageID string `json:"nativeMessageId,omitempty"`
	TurnID          string `json:"turnId,omitempty"`
	Evidence        string `json:"evidence"`
}

type SessionConfiguration struct {
	Model  string  `json:"model,omitempty"`
	Effort *string `json:"effort,omitempty"`
}

// GoalStatus values; unknown runtime strings remain valid.
type KnownGoalStatus string

const (
	GoalActive        KnownGoalStatus = "active"
	GoalPaused        KnownGoalStatus = "paused"
	GoalBlocked       KnownGoalStatus = "blocked"
	GoalUsageLimited  KnownGoalStatus = "usageLimited"
	GoalBudgetLimited KnownGoalStatus = "budgetLimited"
	GoalComplete      KnownGoalStatus = "complete"
)

type GoalSnapshot struct {
	Objective       string `json:"objective"`
	Status          string `json:"status"`
	TokenBudget     *int64 `json:"tokenBudget,omitempty"`
	TokensUsed      *int64 `json:"tokensUsed,omitempty"`
	TimeUsedSeconds *int64 `json:"timeUsedSeconds,omitempty"`
	CreatedAt       *int64 `json:"createdAt,omitempty"`
	UpdatedAt       *int64 `json:"updatedAt,omitempty"`
}

type GoalSetOptions struct {
	Objective   string `json:"objective"`
	Status      string `json:"status,omitempty"`
	TokenBudget *int64 `json:"tokenBudget,omitempty"`
}

// Deliver types for Session.deliver.
type DeliverWhen string

const (
	DeliverNow       DeliverWhen = "now"
	DeliverAfterTurn DeliverWhen = "after_turn"
	DeliverWhenIdle  DeliverWhen = "when_idle"
	DeliverInterrupt DeliverWhen = "interrupt"
)

type DeliverMergeInput struct {
	InputID string `json:"inputId"`
	Input   string `json:"input"`
	InputOptions
}

type DeliverMergeResult struct {
	Input  string       `json:"input"`
	Images []InputImage `json:"images,omitempty"`
}

type DeliverOptions struct {
	InputOptions
	When      DeliverWhen                                  `json:"when,omitempty"`
	MaxWaitMs *int64                                       `json:"maxWaitMs,omitempty"`
	Merge     func([]DeliverMergeInput) DeliverMergeResult `json:"-"`
}

type DeliverResult struct {
	Landed              string          `json:"landed"`
	InputID             string          `json:"inputId"`
	Code                RejectionCode   `json:"code,omitempty"`
	Reason              string          `json:"reason,omitempty"`
	Failure             FailureClass    `json:"failure,omitempty"`
	Result              *ControlOutcome `json:"result,omitempty"`
	MergedInputIDs      []string        `json:"mergedInputIds,omitempty"`
	UndeliveredInputIDs []string        `json:"undeliveredInputIds,omitempty"`
}

type SteerOrQueueResult struct {
	Landed  string          `json:"landed"`
	Code    RejectionCode   `json:"code,omitempty"`
	Reason  string          `json:"reason,omitempty"`
	Failure FailureClass    `json:"failure,omitempty"`
	Result  *ControlOutcome `json:"result,omitempty"`
}

// ModelRequest captures the latest attributed provider request.
type ModelRequest struct {
	At       string          `json:"at"`
	Format   string          `json:"format"`
	Body     json.RawMessage `json:"body,omitempty"`
	Withheld []string        `json:"withheld,omitempty"`
	Provider string          `json:"provider,omitempty"`
	Model    string          `json:"model,omitempty"`
}

// Task types.
type TaskType string

const (
	TaskTypeShell    TaskType = "shell"
	TaskTypeAgent    TaskType = "agent"
	TaskTypeTool     TaskType = "tool"
	TaskTypeWorkflow TaskType = "workflow"
	TaskTypeOther    TaskType = "other"
)

type TaskStatus string

const (
	TaskPending   TaskStatus = "pending"
	TaskRunning   TaskStatus = "running"
	TaskPaused    TaskStatus = "paused"
	TaskCompleted TaskStatus = "completed"
	TaskFailed    TaskStatus = "failed"
	TaskStopped   TaskStatus = "stopped"
)

// TaskEventBody is the flat union of task_started|task_updated|task_ended.
type TaskEventBody struct {
	Kind           string     `json:"kind"`
	TaskID         string     `json:"taskId"`
	TaskType       TaskType   `json:"taskType,omitempty"`
	NativeType     string     `json:"nativeType,omitempty"`
	Description    string     `json:"description,omitempty"`
	ToolCallID     string     `json:"toolCallId,omitempty"`
	ChildSessionID string     `json:"childSessionId,omitempty"`
	Model          string     `json:"model,omitempty"`
	Background     *bool      `json:"background,omitempty"`
	Ambient        *bool      `json:"ambient,omitempty"`
	Status         TaskStatus `json:"status,omitempty"`
	Error          string     `json:"error,omitempty"`
	Output         string     `json:"output,omitempty"`
	Summary        string     `json:"summary,omitempty"`
	OutputFile     string     `json:"outputFile,omitempty"`
}

// Tool output facts.
type FileChange struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	MoveTo string `json:"moveTo,omitempty"`
}

// ToolOutputPart is the text|image|other union.
type ToolOutputPart struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	MediaType string          `json:"mediaType,omitempty"`
	Data      string          `json:"data,omitempty"`
	Value     json.RawMessage `json:"value,omitempty"`
}

type ToolCallProgress struct {
	Kind        string `json:"kind"`
	CallID      string `json:"callId"`
	Output      string `json:"output,omitempty"`
	OutputDelta string `json:"outputDelta,omitempty"`
}

// Approvals contract.
type ApprovalAction struct {
	Title      string          `json:"title,omitempty"`
	Kind       string          `json:"kind,omitempty"`
	ToolCallID string          `json:"toolCallId,omitempty"`
	ToolName   string          `json:"toolName,omitempty"`
	Input      json.RawMessage `json:"input,omitempty"`
}

type ApprovalOption struct {
	OptionID string `json:"optionId"`
	Label    string `json:"label,omitempty"`
	Kind     string `json:"kind"`
}

type ApprovalPrompt struct {
	Action  ApprovalAction   `json:"action"`
	Options []ApprovalOption `json:"options"`
}

type ApprovalDecision struct {
	Kind     string `json:"kind"`
	Reason   string `json:"reason,omitempty"`
	OptionID string `json:"optionId,omitempty"`
}

type AnswerApprovalOutcome struct {
	Kind      string          `json:"kind"`
	RequestID string          `json:"requestId"`
	Seq       *int64          `json:"seq,omitempty"`
	Response  *ResponseRecord `json:"response,omitempty"`
	Code      string          `json:"code,omitempty"`
	Reason    string          `json:"reason,omitempty"`
}

// User questions contract.
type UserQuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type UserQuestionItem struct {
	ID          string               `json:"id"`
	Question    string               `json:"question"`
	Header      string               `json:"header,omitempty"`
	Options     []UserQuestionOption `json:"options,omitempty"`
	MultiSelect bool                 `json:"multiSelect"`
	AllowOther  bool                 `json:"allowOther"`
	Secret      bool                 `json:"secret"`
}

type UserQuestionPrompt struct {
	Questions []UserQuestionItem `json:"questions"`
}

type UserQuestionAnswer struct {
	Kind    string                       `json:"kind"`
	Answers map[string]UserQuestionReply `json:"answers,omitempty"`
	Reason  string                       `json:"reason,omitempty"`
}

type UserQuestionReply struct {
	Selected []string `json:"selected,omitempty"`
	Text     string   `json:"text,omitempty"`
}

type AnswerQuestionOutcome struct {
	Kind      string          `json:"kind"`
	RequestID string          `json:"requestId"`
	Seq       *int64          `json:"seq,omitempty"`
	Response  *ResponseRecord `json:"response,omitempty"`
	Code      string          `json:"code,omitempty"`
	Reason    string          `json:"reason,omitempty"`
}
