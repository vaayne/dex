package codex

import (
	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/runtime"
	"github.com/vaayne/dex/oar/session"
)

const RuntimeID = "codex"

// SessionCapabilities is the static session capability shape codex reports on open.
func SessionCapabilities() contract.SessionCapabilities {
	return contract.SessionCapabilities{
		Queue:       contract.QueueCapability{Durable: true},
		Attribution: contract.AttributionNested,
		Images:      true,
	}
}

const codexRefusedEphemeral = "Codex ephemeral sessions need a verified installation of 0.169.0 or later"
const codexRefusedUserQuestions = "Codex user questions need a verified installation of 0.107.0 or later"

// Declaration mirrors runtimes/codex/index.ts sessionCapabilities plus its
// static manualCompaction and refusedSessionOptions declarations.
func Declaration(version string) contract.SessionCapabilityDeclaration {
	decl := contract.SessionCapabilityDeclaration{
		Steer:         new(true),
		Images:        new(true),
		McpTransports: []contract.McpTransport{contract.McpTransportStdio, contract.McpTransportHTTP},
		StopTask:      new(true),
		ManualCompaction: &contract.ManualCompaction{
			Kind:       "supported",
			ActiveTurn: "reject",
		},
		// #nosec G101 -- refused option map keys are option names, not credential values.
		RefusedSessionOptions: contract.RefusedSessionOptions{
			contract.OptionResumeCwdPageTimeoutMs: "This adapter does not page through sessions to verify the saved directory",
			contract.OptionModelRequests:          "This adapter has no verified capture of the root agent's provider request",
			contract.OptionEffortFallback:         "This adapter does not support effort fallback; an open requires the requested effort level",
			contract.OptionUserConfiguration:      "codex isolated homes can persist temporary history paths in the shared index, breaking resume after cleanup; user-configuration exclusion is not supported",
			contract.OptionNativeMemoryDefault:    "Codex has no verified settings layer below user config.toml for features.memories (which defaults to false)",
			contract.OptionSessionLogUpload:       "This adapter has no verified switch to stop vendor session-log upload",
			contract.OptionMaxTokens:              "This adapter has no verified per-session output token limit",
		},
	}
	if runtime.SemverAtLeast(version, "0.158.0") {
		decl.TaskEventTypes = []contract.TaskType{contract.TaskTypeAgent}
	}
	if runtime.SemverAtLeast(version, "0.169.0") {
		decl.SubagentResults = &contract.SubagentResultsDeclaration{Background: "child_text"}
		decl.NativeSessionFile = new(true)
		decl.McpStartup = &contract.McpStartupDeclaration{Kind: "per_server", FirstModelRequest: "may_start_pending"}
	}
	if runtime.SemverAtLeast(version, "0.160.1") {
		decl.FileChanges = new(true)
	}
	if runtime.SemverAtLeast(version, "0.151.0") {
		decl.ContextUsage = &contract.ContextUsageCapability{Tokens: true, ContextWindow: true}
	}
	if !runtime.SemverAtLeast(version, "0.107.0") {
		decl.RefusedSessionOptions[contract.OptionUserQuestions] = codexRefusedUserQuestions
	}
	if !runtime.SemverAtLeast(version, "0.169.0") {
		decl.RefusedSessionOptions[contract.OptionEphemeral] = codexRefusedEphemeral
	}
	return decl
}

// Adaptor implements the Codex OAR runtime.
type Adaptor struct{}

func NewAdaptor() Adaptor { return Adaptor{} }

func (Adaptor) ID() string { return RuntimeID }
func (Adaptor) Declaration(version string) contract.SessionCapabilityDeclaration {
	return Declaration(version)
}
func (Adaptor) SessionCapabilities() contract.SessionCapabilities { return SessionCapabilities() }
func (a Adaptor) Start(id, version string) *session.Session {
	return session.NewProviderSession(a.ID(), id, a.Declaration(version), a.SessionCapabilities())
}
func (a Adaptor) Resume(id, version string, raw []contract.RawEvent) *session.Session {
	s := session.NewProviderSession(a.ID(), id, a.Declaration(version), a.SessionCapabilities())
	s.Restore(raw)
	return s
}
