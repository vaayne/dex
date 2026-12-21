package antigravity

import (
	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/session"
)

const RuntimeID = "antigravity"

// Executable is the native Antigravity CLI command name.
const Executable = "agy"

// SessionCapabilities mirrors the antigravity session declaration.
func SessionCapabilities() contract.SessionCapabilities {
	return contract.SessionCapabilities{
		Queue:       contract.QueueCapability{Durable: false},
		Attribution: contract.AttributionOpaque,
		Images:      false,
	}
}

// Declaration mirrors runtimes/antigravity/index.ts and its static declarations.
func Declaration(_ string) contract.SessionCapabilityDeclaration {
	return contract.SessionCapabilityDeclaration{
		Steer:          new(true),
		McpTransports:  []contract.McpTransport{contract.McpTransportStdio, contract.McpTransportHTTP},
		TaskEventTypes: []contract.TaskType{},
		ContextUsage:   &contract.ContextUsageCapability{Tokens: true, ContextWindow: true},
		StopTask:       new(false),
		ManualCompaction: &contract.ManualCompaction{
			Kind:   "unsupported",
			Reason: "The CLI advertises /compact, but no structured completion and attribution contract has been verified.",
		},
		// #nosec G101 -- refused option map keys are option names, not credential values.
		RefusedSessionOptions: contract.RefusedSessionOptions{
			contract.OptionModelRequests:           "This adapter has no verified capture of the root agent's provider request",
			contract.OptionFork:                    "OAR has not verified a native Antigravity fork that opens a copy of a saved session under a new id, cut after a chosen turn",
			contract.OptionGoals:                   "This runtime interface exposes no structured native goal controls",
			contract.OptionEphemeral:               "This adapter has no verified switch to open an ephemeral session without native persistence",
			contract.OptionEndTurnProcessesOnAbort: "OAR has not verified reading and ending one aborted Antigravity turn's processes while its session stays usable",
			contract.OptionUserConfiguration:       "antigravity has no verified separation of user configuration from its native login",
			contract.OptionAdditionalDirectories:   "agy CLI 1.5.0 can select an additional workspace as the command cwd instead of preserving the primary cwd",
			contract.OptionOutputSchema:            "Antigravity ACP and launch configuration expose no final-output schema channel",
			contract.OptionName:                    "antigravity exposes no verified session name setting",
			contract.OptionServiceTier:             "antigravity exposes no verified per-session service-tier setting and readback",
			contract.OptionEffortFallback:          "This adapter does not support effort fallback; an open requires the requested effort level",
			contract.OptionSystemPrompt:            "agy CLI ACP exposes no verified system prompt replacement channel",
			contract.OptionDisallowedTools:         "agy CLI ACP exposes no verified tool-denial channel; _meta.antigravity.disabledTools is ignored in 1.5.0",
			contract.OptionMCPServerCredentials:    "antigravity stores a session's MCP servers, env and header values included, in plain text in its conversation database, where they outlive the session; it attaches no entry with env or headers (a stdio server inherits SessionOptions.env instead, which agy's own tools can read too: docs/runtimes/antigravity.md#session-mcp-servers)",
			contract.OptionNativeMemoryDefault:     "Antigravity has no verified settings layer below user configuration for native memory",
			contract.OptionSessionLogUpload:        "This adapter has no verified switch to stop vendor session-log upload",
			contract.OptionMaxTokens:               "This adapter has no verified per-session output token limit",
			contract.OptionNativePermissions:       "This adapter has no verified per-session switch to inherit native permission and sandbox settings",
			contract.OptionApprovals:               "agy acp 1.6.1 exposes no per-session override or ACP readback for settings.json toolPermission: \"always-proceed\" (Turbo), which bypasses session/request_permission while user configuration shares native login storage (docs/runtimes/antigravity.md#native-concepts-and-calling-interfaces)",
			contract.OptionUserQuestions:           "This adapter has no verified way for a host to answer the agent's questions",
		},
	}
}

// Adaptor implements the Antigravity OAR runtime.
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
