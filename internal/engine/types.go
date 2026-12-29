package engine

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
	"github.com/vaayne/dex/internal/vault"
)

var (
	ErrBusy            = errors.New("conversation is busy")
	ErrRunnerResetting = errors.New("environment reset in progress")
	ErrOriginBusy      = errors.New("follow-up queue holds another origin")
	ErrMaintenance     = errors.New("engine admission is paused")
	ErrClosed          = errors.New("engine is closed")
	ErrInvalidInput    = errors.New("invalid engine input")
	ErrNotFound        = errors.New("conversation not found")
	ErrItemNotFound    = errors.New("transcript item not found")
	ErrNoModel         = errors.New("the bot has no model; choose one in Settings")
)

// IndependentRequestOrigin prefixes the native merge key of an internal request.
const IndependentRequestOrigin = "session-request:"

type Ref struct {
	BotID string
	ID    int64
}
type RunningTool struct {
	Name            string `json:"name"`
	FirstObservedAt int64  `json:"firstObservedAt"`
}

type Activity struct {
	LastActivityAt *int64
	ToolStartedAt  *int64
	RunningTools   []RunningTool
}
type ModelRef struct {
	Provider string `json:"provider"`
	ModelID  string `json:"modelId"`
}
type Options struct {
	CLIRunnerID   string
	CLI           bool
	Cwd           string
	Model         ModelRef
	ThinkingLevel string
	Instructions  string
	RunnerID      string
}
type Attachment struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	MimeType string `json:"mimeType"`
	Path     string `json:"path"`
}

type Input struct {
	// ChatGrant binds an account input to the grants checked at admission.
	ChatGrant string
	// BeforeAdmission checks receipt state after environment preparation, before a new native commit.
	BeforeAdmission func(context.Context) error
	// ValidateAdmission checks the input before a new native commit.
	ValidateAdmission func(context.Context, Ref) error
	// RefreshContent replaces Content after the admission checks, inside the native transaction.
	// The native write can still fail. Replay of an admitted request does not call it.
	RefreshContent func(context.Context) (string, error)
	// RequireRunner delays admission until the selected environment is online.
	RequireRunner bool
	// Changed wakes content-free execution subscribers. It must not block.
	Changed                                  func()
	RequestID, Content, Kind, Origin, Source string
	Attachments                              []Attachment
	Options
	// Child marks an input to a conversation that has a parent.
	Child bool
	// ReportToMain makes session_report available to a standalone or Automation input.
	ReportToMain bool
	// FrontDesk selects communication guidance, not an execution mode or authority.
	FrontDesk bool
	// OwnerInput reports whether the initiating receipt came from the Owner.
	OwnerInput bool
	// AccountChannel marks an input with a checked workspace delivery receipt.
	AccountChannel bool
	AccountMonitor bool
	// TaskDelivery marks the current responsible Session of an active Task.
	TaskDelivery bool
	// TaskAttention marks a checked account Task wake for the assignee Main.
	TaskAttention bool
	// Title overrides the transcript label for an input linked to a Task.
	Title string
	// TaskContext is model context. It is not part of the owner's message.
	TaskContext string
	// ModelSuffix adds guidance to the model input without changing the saved message.
	ModelSuffix string
	// WhenBusy says what admission does while the conversation runs: "followUp" (the default)
	// waits for the run to end, "steer" joins the run after its current tool step, and "reject"
	// returns ErrBusy.
	WhenBusy string
}
type inputMetadata struct {
	RequestID string `json:"requestId"`
	At        int64  `json:"at,omitzero"`
	ChatGrant string `json:"chatGrant,omitempty"`
	Content   string `json:"content"`
	// The field name is part of saved PiG transcripts.
	HasTask     bool         `json:"hasTask,omitzero"`
	HasSuffix   bool         `json:"hasSuffix,omitzero"`
	Kind        string       `json:"kind,omitempty"`
	Origin      string       `json:"origin"`
	Source      string       `json:"source"`
	Attachments []Attachment `json:"attachments"`
	// Keep the saved metadata key for the labels of old inputs.
	Title     string     `json:"taskTitle,omitempty"`
	Reason    string     `json:"reason,omitempty"`
	LegacyCLI bool       `json:"-"`
	CLI       *CLITarget `json:"cli,omitempty"`
}
type Outcome struct {
	Status, Answer, Reason, CLIFailure string
	AnswerID                           int64
	// RunInputIDs lists the request IDs of inputs answered by AnswerID, in PiG placement order.
	RunInputIDs []string
}

func (o Outcome) Equal(other Outcome) bool {
	return o.Status == other.Status &&
		o.Answer == other.Answer &&
		o.Reason == other.Reason &&
		o.AnswerID == other.AnswerID &&
		slices.Equal(o.RunInputIDs, other.RunInputIDs)
}

type Config struct {
	// ChatClient supplies the HTTP transport authorized by the stored input grant.
	ChatClient func(ctx context.Context, runtimeID string, model ModelRef, grant string) *http.Client
	// ChatFallback returns only the backup model selected when the input was admitted.
	ChatFallback func(grant string) ModelRef
	// AccountTools provides only the tools authorized for the account chat engine.
	AccountTools         func(runtimeID string) []*Extension
	AccountCLITools      func(runtimeID string, cli CLITools) []*Extension
	AccountVaultMetadata func(ctx context.Context, runtimeID string) ([]vault.Metadata, error)
	AccountVaultSnapshot func(ctx context.Context, runtimeID string) (vault.Snapshot, error)
	MCPServers           *MCPStore
	// BotExists prevents a stale native reference from reopening deleted Bot state.
	BotExists func(context.Context, string) (bool, error)
	// Vault is the shared secret store on control.sqlite.
	Vault         *vault.Store
	DataDir, Home string
	// BaseEnv is the tool environment when LoginEnv is nil or fails.
	BaseEnv map[string]string
	// LoginEnv captures the login shell environment for tools, started from BaseEnv; nil keeps
	// BaseEnv.
	LoginEnv func(ctx context.Context, base map[string]string) (map[string]string, error)
	// ExecEnv configures bot workspace and execution backends. Nil defaults to a host-local provider.
	ExecEnv runner.Provider
	// SessionRunner returns the explicit execution environment of a session, or
	// empty when the session follows its bot. Nil makes every session follow its bot.
	SessionRunner func(ctx context.Context, ref Ref) (string, error)
	// RunnerSession resolves an execution Ref to its control database Session ID.
	RunnerSession func(context.Context, Ref) (int64, error)
	// RunnerToolSource resolves and validates the control receipt of a tool call.
	RunnerToolSource func(context.Context, TaskContext) (int64, error)

	// FallbackModel returns the current fallback model for a bot, or an empty ModelRef.
	FallbackModel func(ctx context.Context, botID string) ModelRef
	// ContextWindow returns the current context window cap, or zero for no cap.
	ContextWindow func(ctx context.Context, botID string) int
	// OnModelsDiscovered runs when an asynchronous model catalog refresh ends.
	OnModelsDiscovered func()
	// ModelsDevURL replaces https://models.dev/api.json for tests.
	ModelsDevURL string
	FakeModel    bool
	// FakeInputSuffixes lists model guidance suffixes that faux command fixtures omit from arguments.
	FakeInputSuffixes []string
	BashTimeout       time.Duration
	CLITimeout        time.Duration
	CLIRunners        *runner.Runners
	// AccountRemoteCLI resolves only the configured account's current enrollment.
	AccountRemoteCLI func(context.Context, string) (*outbound.Client, error)
	// OpenUpload opens a Bot upload by ID and reports the type detected from its content.
	OpenUpload func(botID, uploadID string) (io.ReadCloser, Attachment, error)
	// CLITurn runs or recovers the claimed CLI turn for one admitted request.
	CLITurn func(ctx context.Context, request CLIRequest, stream CLIStream) (answer, failure string)
	// Extensions supplies application extensions at bot open and reload. ctx ends with the open.
	Extensions func(ctx context.Context, rt ExtensionRuntime) ExtensionSet
	// InputExtensions selects application extensions before each fresh admission.
	InputExtensions func(Input) ExtensionEdit
	// HideToolArguments omits sensitive arguments from history and live events.
	HideToolArguments func(string) bool
}
