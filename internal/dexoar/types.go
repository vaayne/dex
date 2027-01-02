package dexoar

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
)

// RPCError represents a JSON-RPC 2.0 error returned by dex-oar.
type RPCError struct {
	Code    int            `json:"code"`
	Message string         `json:"message"`
	Data    jsontext.Value `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("dex-oar rpc error %d: %s", e.Code, e.Message)
}

func (e *RPCError) errorData() (name, code, reason string) {
	if len(e.Data) == 0 {
		return "", "", ""
	}
	var payload struct {
		Name   string `json:"name"`
		Code   string `json:"code"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(e.Data, &payload); err != nil {
		return "", "", ""
	}
	return payload.Name, payload.Code, payload.Reason
}

// ErrorName returns the JavaScript error name included in Data, if present.
func (e *RPCError) ErrorName() string {
	name, _, _ := e.errorData()
	return name
}

// ErrorCode returns the runtime error code included in Data, if present.
func (e *RPCError) ErrorCode() string {
	_, code, _ := e.errorData()
	return code
}

// ErrorReason returns the structured failure reason included in Data, if present.
func (e *RPCError) ErrorReason() string {
	_, _, reason := e.errorData()
	return reason
}

// PingResult is returned by the ping RPC method.
type PingResult struct {
	OK          bool     `json:"ok"`
	NodeVersion string   `json:"nodeVersion"`
	BunVersion  *string  `json:"bunVersion,omitempty"`
	OARVersion  string   `json:"oarVersion"`
	Runtimes    []string `json:"runtimes"`
}

// Installation describes the installation probe result for a runtime.
type Installation struct {
	Kind             string `json:"kind"`
	Command          string `json:"command,omitempty"`
	Version          string `json:"version,omitempty"`
	InstalledVersion string `json:"installedVersion,omitempty"`
	Reason           string `json:"reason,omitempty"`
}

// ManualCompaction describes whether manual compaction is supported by a runtime.
type ManualCompaction struct {
	Kind       string `json:"kind"`
	ActiveTurn string `json:"activeTurn,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// DeclaredCapabilities represents static and version-specific capabilities reported before session open.
type DeclaredCapabilities struct {
	Steer                 bool              `json:"steer,omitzero"`
	Images                bool              `json:"images,omitzero"`
	StopTask              bool              `json:"stopTask,omitzero"`
	MCPTransports         []string          `json:"mcpTransports,omitempty"`
	RefusedSessionOptions map[string]string `json:"refusedSessionOptions,omitempty"`
	ManualCompaction      *ManualCompaction `json:"manualCompaction,omitempty"`
}

// InstallationReport is one entry returned by runtime.installation.
type InstallationReport struct {
	Actions      []string              `json:"actions,omitempty"`
	Source       string                `json:"source,omitempty"`
	Target       string                `json:"target,omitempty"`
	RuntimeID    string                `json:"runtimeId"`
	Installation *Installation         `json:"installation,omitempty"`
	Capabilities *DeclaredCapabilities `json:"capabilities,omitempty"`
	Error        string                `json:"error,omitempty"`
}

// AccountStatus describes a runtime authentication status.
type AccountStatus struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason,omitempty"`
}

// AccountStatusReport is one entry returned by runtime.accountStatus.
type AccountStatusReport struct {
	RuntimeID string         `json:"runtimeId"`
	Status    *AccountStatus `json:"status,omitempty"`
	Error     string         `json:"error,omitempty"`
}

// AccountUsageReport is returned by runtime.accountUsage.
type AccountUsageReport struct {
	RuntimeID    string         `json:"runtimeId"`
	AccountUsage jsontext.Value `json:"accountUsage,omitempty"`
}

// ModelProvider identifies the upstream provider serving a multi-provider runtime model.
type ModelProvider struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName,omitempty"`
}

// ModelEntry describes one model reported by runtime.models.
type ModelEntry struct {
	ID              string         `json:"id"`
	ResolvedID      string         `json:"resolvedId,omitempty"`
	DisplayName     string         `json:"displayName,omitempty"`
	Default         bool           `json:"default,omitzero"`
	Disabled        jsontext.Value `json:"disabled,omitempty"`
	EffortLevels    []string       `json:"effortLevels,omitempty"`
	Provider        *ModelProvider `json:"provider,omitempty"`
	ContextWindow   int            `json:"contextWindow,omitzero"`
	MaxOutputTokens int            `json:"maxOutputTokens,omitzero"`
}

// ModelsResult contains the outcome of listing models for a runtime.
type ModelsResult struct {
	Kind   string       `json:"kind"`
	Reason string       `json:"reason,omitempty"`
	Models []ModelEntry `json:"models,omitempty"`
}

// ModelsReport is returned by runtime.models.
type ModelsReport struct {
	RuntimeID string        `json:"runtimeId"`
	Models    *ModelsResult `json:"models,omitempty"`
}

// SessionFork requests a native copy of the resumed session, optionally cut through one turn anchor.
type SessionFork struct {
	Through string `json:"through,omitempty"`
}

// OpenParams configures a session.open request.
type OpenParams struct {
	HandleID           string         `json:"handleId,omitempty"`
	RuntimeID          string         `json:"runtimeId"`
	Cwd                string         `json:"cwd"`
	Model              string         `json:"model,omitempty"`
	Effort             string         `json:"effort,omitempty"`
	Resume             string         `json:"resume,omitempty"`
	Fork               *SessionFork   `json:"fork,omitempty"`
	AppendSystemPrompt string         `json:"appendSystemPrompt,omitempty"`
	MCPServers         jsontext.Value `json:"mcpServers,omitempty"`
}

// SessionCapabilities describes per-session facts established at open.
type SessionCapabilities struct {
	Images bool `json:"images,omitzero"`
}

// SessionMethodFlags indicates which optional methods exist on an opened session.
type SessionMethodFlags struct {
	Steer            bool `json:"steer"`
	Compact          bool `json:"compact"`
	Configure        bool `json:"configure"`
	StopTask         bool `json:"stopTask"`
	ContextBreakdown bool `json:"contextBreakdown"`
	Resources        bool `json:"resources"`
}

// OpenedCapabilities bundles runtime, declared, and method capabilities for an opened session.
type OpenedCapabilities struct {
	Session  SessionCapabilities   `json:"session"`
	Declared *DeclaredCapabilities `json:"declared,omitempty"`
	Methods  SessionMethodFlags    `json:"methods"`
}

// OpenResult is returned by session.open.
type OpenResult struct {
	HandleID     string             `json:"handleId"`
	SessionID    string             `json:"sessionId"`
	RuntimeID    string             `json:"runtimeId"`
	Capabilities OpenedCapabilities `json:"capabilities"`
}

// InputImage references an image file on the runtime host.
type InputImage struct {
	Path      string `json:"path"`
	MediaType string `json:"mediaType,omitempty"`
}

// InputParams configures a session.input request.
type InputParams struct {
	HandleID string       `json:"handleId"`
	Text     string       `json:"text"`
	Mode     string       `json:"mode,omitempty"`
	InputID  string       `json:"inputId,omitempty"`
	Images   []InputImage `json:"images,omitempty"`
}

// ControlOutcome represents the result of prompt, steer, compact, configure, stopTask, or abort.
type ControlOutcome struct {
	Failure string `json:"failure,omitempty"`
	Kind    string `json:"kind"`
	Code    string `json:"code,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// CompactParams configures a session.compact request.
type CompactParams struct {
	HandleID  string `json:"handleId"`
	TimeoutMS int64  `json:"timeoutMs,omitzero"`
}

// ConfigureParams configures a session.configure request.
type ConfigureParams struct {
	HandleID string `json:"handleId"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
}

// StopTaskParams configures a session.stopTask request.
type StopTaskParams struct {
	HandleID string `json:"handleId"`
	TaskID   string `json:"taskId"`
}

// SessionEvent is delivered by the session.event JSON-RPC notification.
type SessionEvent struct {
	// Disconnected follows all events received before the Runner connection closed.
	Disconnected bool           `json:"-"`
	HandleID     string         `json:"handleId"`
	SessionID    string         `json:"sessionId"`
	Event        jsontext.Value `json:"event"`
}

// InstallParams configures a runtime.install request.
type InstallParams struct {
	HandleID  string `json:"handleId,omitempty"`
	Target    string `json:"target,omitempty"`
	RuntimeID string `json:"runtimeId"`
	Line      string `json:"line,omitempty"`
	TimeoutMS int64  `json:"timeoutMs,omitzero"`
}

// InstallResult is the outcome of runtime.install.
type InstallResult struct {
	Latest          string `json:"latest,omitempty"`
	UpdateAvailable bool   `json:"updateAvailable,omitempty"`
	Kind            string `json:"kind"`
	Reason          string `json:"reason,omitempty"`
}

// InstallReport is returned by runtime.install.
type InstallReport struct {
	RuntimeID string        `json:"runtimeId"`
	Result    InstallResult `json:"result"`
}

// LoginParams configures a runtime.login request.
type LoginParams struct {
	RuntimeID   string `json:"runtimeId"`
	HandleID    string `json:"handleId,omitempty"`
	OpenBrowser bool   `json:"openBrowser,omitzero"`
	TimeoutMS   int64  `json:"timeoutMs,omitzero"`
}

// LoginResult is the outcome of runtime.login.
type LoginResult struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason,omitempty"`
}

// LoginReport is returned by runtime.login.
type LoginReport struct {
	RuntimeID string      `json:"runtimeId"`
	Result    LoginResult `json:"result"`
}

// ContextItem is one itemized entry inside a context breakdown category.
type ContextItem struct {
	Name   string `json:"name"`
	Tokens int64  `json:"tokens"`
}

// ContextCategory describes one category reported by session.contextBreakdown.
type ContextCategory struct {
	Name   string        `json:"name"`
	Tokens int64         `json:"tokens"`
	Kind   string        `json:"kind"`
	Items  []ContextItem `json:"items,omitempty"`
}

// ContextBreakdown describes what currently fills a session's context window.
type ContextBreakdown struct {
	Tokens        int64             `json:"tokens"`
	ContextWindow int64             `json:"contextWindow"`
	Categories    []ContextCategory `json:"categories"`
}

// SessionResources reports host memory and process count for a runtime session.
type SessionResources struct {
	Scope     string `json:"scope,omitempty"`
	RSS       int64  `json:"rss"`
	Processes int    `json:"processes"`
}

// RunningPhase represents OAR's string | { tool, callId, writing? } union.
type RunningPhase struct {
	Kind string `json:"kind"`
	Tool string `json:"tool,omitempty"`
}

// UnmarshalJSON decodes either a string phase or a tool-phase object.
func (p *RunningPhase) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || string(data) == "null" {
		*p = RunningPhase{}
		return nil
	}
	if data[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*p = RunningPhase{Kind: s}
		return nil
	}
	var obj struct {
		Tool string `json:"tool"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	*p = RunningPhase{Kind: "tool", Tool: obj.Tool}
	return nil
}

// AgentStatus describes the root agent's folded state returned by session.status.
type AgentStatus struct {
	Kind  string        `json:"kind"`
	Phase *RunningPhase `json:"phase,omitempty"`
}

// StatusResult wraps AgentStatus with the stream sequence it reflects.
type StatusResult struct {
	Value AgentStatus `json:"value"`
	Seq   int64       `json:"seq"`
}
