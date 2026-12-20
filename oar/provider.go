package oar

import (
	"encoding/json"
	"strconv"
	"strings"
)

// VersionNumber extracts the first x.y.z semantic version from provider --version output.
func VersionNumber(raw string) string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return (r < '0' || r > '9') && r != '.'
	})
	for _, field := range fields {
		parts := strings.Split(field, ".")
		if len(parts) < 3 {
			continue
		}
		ok := true
		for _, p := range parts[:3] {
			if _, err := strconv.Atoi(p); err != nil {
				ok = false
				break
			}
		}
		if ok {
			return strings.Join(parts[:3], ".")
		}
	}
	return ""
}

// semverAtLeast reports v >= want. Unknown versions never satisfy a gate.
func semverAtLeast(v, want string) bool {
	a := strings.Split(VersionNumber(v), ".")
	b := strings.Split(want, ".")
	if len(a) != 3 || len(b) != 3 {
		return false
	}
	for i := range 3 {
		ai, _ := strconv.Atoi(a[i])
		bi, _ := strconv.Atoi(b[i])
		if ai != bi {
			return ai > bi
		}
	}
	return true
}

// CodexSessionCapabilities is the static session capability shape codex reports on open.
func CodexSessionCapabilities() SessionCapabilities {
	return SessionCapabilities{
		Queue:       QueueCapability{Durable: true},
		Attribution: AttributionNested,
		Images:      true,
	}
}

// AgySessionCapabilities mirrors the antigravity session declaration.
func AgySessionCapabilities() SessionCapabilities {
	return SessionCapabilities{
		Queue:       QueueCapability{Durable: false},
		Attribution: AttributionOpaque,
		Images:      false,
	}
}

const codexRefusedEphemeral = "Codex ephemeral sessions need a verified installation of 0.169.0 or later"
const codexRefusedUserQuestions = "Codex user questions need a verified installation of 0.107.0 or later"

// CodexDeclaration mirrors runtimes/codex/index.ts sessionCapabilities plus its
// static manualCompaction and refusedSessionOptions declarations.
func CodexDeclaration(version string) SessionCapabilityDeclaration {
	decl := SessionCapabilityDeclaration{
		Steer:         new(true),
		Images:        new(true),
		McpTransports: []McpTransport{McpTransportStdio, McpTransportHTTP},
		StopTask:      new(true),
		ManualCompaction: &ManualCompaction{
			Kind:       "supported",
			ActiveTurn: "reject",
		},
		// #nosec G101 -- refused option map keys are option names, not credential values.
		RefusedSessionOptions: RefusedSessionOptions{
			OptionResumeCwdPageTimeoutMs: "This adapter does not page through sessions to verify the saved directory",
			OptionModelRequests:          "This adapter has no verified capture of the root agent's provider request",
			OptionEffortFallback:         "This adapter does not support effort fallback; an open requires the requested effort level",
			OptionUserConfiguration:      "codex isolated homes can persist temporary history paths in the shared index, breaking resume after cleanup; user-configuration exclusion is not supported",
			OptionNativeMemoryDefault:    "Codex has no verified settings layer below user config.toml for features.memories (which defaults to false)",
			OptionSessionLogUpload:       "This adapter has no verified switch to stop vendor session-log upload",
			OptionMaxTokens:              "This adapter has no verified per-session output token limit",
		},
	}
	if semverAtLeast(version, "0.158.0") {
		decl.TaskEventTypes = []TaskType{TaskTypeAgent}
	}
	if semverAtLeast(version, "0.169.0") {
		decl.SubagentResults = &SubagentResultsDeclaration{Background: "child_text"}
		decl.NativeSessionFile = new(true)
		decl.McpStartup = &McpStartupDeclaration{Kind: "per_server", FirstModelRequest: "may_start_pending"}
	}
	if semverAtLeast(version, "0.160.1") {
		decl.FileChanges = new(true)
	}
	if semverAtLeast(version, "0.151.0") {
		decl.ContextUsage = &ContextUsageCapability{Tokens: true, ContextWindow: true}
	}
	if !semverAtLeast(version, "0.107.0") {
		decl.RefusedSessionOptions[OptionUserQuestions] = codexRefusedUserQuestions
	}
	if !semverAtLeast(version, "0.169.0") {
		decl.RefusedSessionOptions[OptionEphemeral] = codexRefusedEphemeral
	}
	return decl
}

// AgyDeclaration mirrors runtimes/antigravity/index.ts and its static declarations.
func AgyDeclaration() SessionCapabilityDeclaration {
	return SessionCapabilityDeclaration{
		Steer:          new(true),
		McpTransports:  []McpTransport{McpTransportStdio, McpTransportHTTP},
		TaskEventTypes: []TaskType{},
		ContextUsage:   &ContextUsageCapability{Tokens: true, ContextWindow: true},
		StopTask:       new(false),
		ManualCompaction: &ManualCompaction{
			Kind:   "unsupported",
			Reason: "The CLI advertises /compact, but no structured completion and attribution contract has been verified.",
		},
		// #nosec G101 -- refused option map keys are option names, not credential values.
		// #nosec G101 -- refused option map keys are option names, not credential values.
		RefusedSessionOptions: RefusedSessionOptions{
			OptionModelRequests:           "This adapter has no verified capture of the root agent's provider request",
			OptionFork:                    "OAR has not verified a native Antigravity fork that opens a copy of a saved session under a new id, cut after a chosen turn",
			OptionGoals:                   "This runtime interface exposes no structured native goal controls",
			OptionEphemeral:               "This adapter has no verified switch to open an ephemeral session without native persistence",
			OptionEndTurnProcessesOnAbort: "OAR has not verified reading and ending one aborted Antigravity turn's processes while its session stays usable",
			OptionUserConfiguration:       "antigravity has no verified separation of user configuration from its native login",
			OptionAdditionalDirectories:   "agy CLI 1.5.0 can select an additional workspace as the command cwd instead of preserving the primary cwd",
			OptionOutputSchema:            "Antigravity ACP and launch configuration expose no final-output schema channel",
			OptionName:                    "antigravity exposes no verified session name setting",
			OptionServiceTier:             "antigravity exposes no verified per-session service-tier setting and readback",
			OptionEffortFallback:          "This adapter does not support effort fallback; an open requires the requested effort level",
			OptionSystemPrompt:            "agy CLI ACP exposes no verified system prompt replacement channel",
			OptionDisallowedTools:         "agy CLI ACP exposes no verified tool-denial channel; _meta.antigravity.disabledTools is ignored in 1.5.0",
			OptionMCPServerCredentials:    "antigravity stores a session's MCP servers, env and header values included, in plain text in its conversation database, where they outlive the session; it attaches no entry with env or headers (a stdio server inherits SessionOptions.env instead, which agy's own tools can read too: docs/runtimes/antigravity.md#session-mcp-servers)",
			OptionNativeMemoryDefault:     "Antigravity has no verified settings layer below user configuration for native memory",
			OptionSessionLogUpload:        "This adapter has no verified switch to stop vendor session-log upload",
			OptionMaxTokens:               "This adapter has no verified per-session output token limit",
			OptionNativePermissions:       "This adapter has no verified per-session switch to inherit native permission and sandbox settings",
			OptionApprovals:               "agy acp 1.6.1 exposes no per-session override or ACP readback for settings.json toolPermission: \"always-proceed\" (Turbo), which bypasses session/request_permission while user configuration shares native login storage (docs/runtimes/antigravity.md#native-concepts-and-calling-interfaces)",
			OptionUserQuestions:           "This adapter has no verified way for a host to answer the agent's questions",
		},
	}
}

// CodexAdaptor is the Codex provider adapter.
type CodexAdaptor struct{}

func NewCodexAdaptor() CodexAdaptor { return CodexAdaptor{} }

func (CodexAdaptor) Name() string { return "codex" }
func (CodexAdaptor) Declaration(version string) SessionCapabilityDeclaration {
	return CodexDeclaration(version)
}
func (CodexAdaptor) SessionCapabilities() SessionCapabilities { return CodexSessionCapabilities() }
func (a CodexAdaptor) Start(id, version string) *Session {
	return newProviderSession("codex", id, a.Declaration(version), a.SessionCapabilities())
}
func (a CodexAdaptor) Resume(id, version string, raw []RawEvent) *Session {
	s := newProviderSession("codex", id, a.Declaration(version), a.SessionCapabilities())
	s.replay(raw)
	return s
}

// AgyAdaptor is the Antigravity provider adapter.
type AgyAdaptor struct{}

func NewAgyAdaptor() AgyAdaptor { return AgyAdaptor{} }

func (AgyAdaptor) Name() string                              { return "agy" }
func (AgyAdaptor) Declaration() SessionCapabilityDeclaration { return AgyDeclaration() }
func (AgyAdaptor) SessionCapabilities() SessionCapabilities  { return AgySessionCapabilities() }
func (a AgyAdaptor) Start(id string) *Session {
	return newProviderSession("agy", id, a.Declaration(), a.SessionCapabilities())
}
func (a AgyAdaptor) Resume(id string, raw []RawEvent) *Session {
	s := newProviderSession("agy", id, a.Declaration(), a.SessionCapabilities())
	s.replay(raw)
	return s
}

// decodeParams decodes a JSON object and returns nil when it is absent or not an object.
func decodeParams(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asStringSlice(v any) []string {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func marshalRaw(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}
