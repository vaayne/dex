package contract

import (
	"encoding/json"
	"fmt"
)

// CacheWriteByTtl is the TypeScript-facing name of CacheWriteByTTL.
//
//revive:disable-next-line:var-naming
type CacheWriteByTtl = CacheWriteByTTL

// GoalStatus allows unknown runtime status words alongside KnownGoalStatus.
type GoalStatus = string

type RuntimePlatform string

const (
	PlatformLinux  RuntimePlatform = "linux"
	PlatformDarwin RuntimePlatform = "darwin"
	PlatformWin32  RuntimePlatform = "win32"
)

// McpToolsListChanged says how a runtime reports MCP tool list changes.
type McpToolsListChanged string

const (
	McpToolsListChangedFull      McpToolsListChanged = "full"
	McpToolsListChangedAdditions McpToolsListChanged = "additions"
	McpToolsListChangedNone      McpToolsListChanged = "none"
)

// EventsOptions configures Session.events observation.
type EventsOptions struct {
	Cursor       *Cursor         `json:"cursor,omitempty"`
	CoalesceText json.RawMessage `json:"coalesceText,omitempty"`
}

// QueryResult pairs a value with the stream seq it was read at.
type QueryResult[T any] struct {
	Value T     `json:"value"`
	Seq   int64 `json:"seq"`
}

// UnsupportedOptionError mirrors contracts/errors.ts UnsupportedOptionError.
type UnsupportedOptionError struct {
	Option  string
	Message string
}

func (e *UnsupportedOptionError) Error() string {
	return fmt.Sprintf("unsupported session option %s: %s", e.Option, e.Message)
}

func (e *UnsupportedOptionError) Name() string { return "UnsupportedOptionError" }

// RuntimeFailureCode names verified runtime configuration failures.
type RuntimeFailureCode string

const (
	RuntimeProjectPackagesBlocked RuntimeFailureCode = "project_packages_blocked"
	RuntimeOutdated               RuntimeFailureCode = "runtime_outdated"
	RuntimeConfigInvalid          RuntimeFailureCode = "runtime_config_invalid"
)

// RuntimeFailureError mirrors contracts/runtime-failure-error.ts RuntimeFailureError.
type RuntimeFailureError struct {
	Failure    FailureClass
	ReasonText string
	Code       RuntimeFailureCode
	Credential CredentialProblem
	Status     *int
}

func (e *RuntimeFailureError) Error() string { return e.ReasonText }

func (e *RuntimeFailureError) Name() string { return "RuntimeFailureError" }

// AnswerApprovalRejectionCode and AnswerQuestionRejectionCode are the
// one-word refusal codes of the approvals and user question controls.
type (
	AnswerApprovalRejectionCode = string
	AnswerQuestionRejectionCode = string
)
