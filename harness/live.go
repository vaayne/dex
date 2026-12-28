package harness

import (
	"slices"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

type ToolSlotStatus string

const (
	ToolSlotPending  ToolSlotStatus = "pending"
	ToolSlotRunning  ToolSlotStatus = "running"
	ToolSlotSleeping ToolSlotStatus = "sleeping"
	ToolSlotWaiting  ToolSlotStatus = "waiting"
	ToolSlotDone     ToolSlotStatus = "done"
)

type SlotProgress struct {
	CallID       string                   `json:"callId"`
	Name         string                   `json:"name"`
	Status       ToolSlotStatus           `json:"status"`
	Output       *string                  `json:"output,omitempty"`
	DroppedBytes int                      `json:"droppedBytes,omitzero"`
	DroppedLines int                      `json:"droppedLines,omitzero"`
	Details      durable.JSONValue        `json:"details,omitzero"`
	Diagnostics  []durable.ToolDiagnostic `json:"diagnostics,omitempty"`
}

type ToolSlot struct {
	SlotProgress
	TaskID    *durable.TaskID  `json:"taskId,omitempty"`
	Unoffered bool             `json:"unoffered,omitzero"`
	Entry     *durable.EntryID `json:"entry,omitempty"`
}

type NestedToolSlot struct {
	SlotProgress
	ParentCallID string             `json:"parentCallId"`
	ParentTaskID durable.TaskID     `json:"parentTaskId"`
	TaskID       durable.TaskID     `json:"taskId"`
	Arguments    durable.JSONObject `json:"arguments"`
	Summary      *NestedToolSummary `json:"summary,omitempty"`
}

type NestedToolSummary struct {
	IsError    bool      `json:"isError"`
	DurationMs *int64    `json:"durationMs,omitempty"`
	Usage      *ai.Usage `json:"usage,omitempty"`
	Error      string    `json:"error,omitempty"`
}

type RetryStatus struct {
	From  float64 `json:"from"`
	At    float64 `json:"at"`
	Error string  `json:"error"`
}

type DeferredStatus struct {
	PollAt float64 `json:"pollAt"`
}

type LiveGeneration struct {
	Attempt  int                  `json:"attempt"`
	Message  *ai.AssistantMessage `json:"message,omitempty"`
	Retry    *RetryStatus         `json:"retry,omitempty"`
	Deferred *DeferredStatus      `json:"deferred,omitempty"`
}

type CompactionStatus struct {
	TaskID   durable.TaskID           `json:"taskId"`
	Trigger  durable.CompactionReason `json:"trigger"`
	Blocking bool                     `json:"blocking"`
	Attempt  int                      `json:"attempt"`
	Retry    *RetryStatus             `json:"retry,omitempty"`
}

type CompactionFailure struct {
	TaskID  durable.TaskID           `json:"taskId"`
	Trigger durable.CompactionReason `json:"trigger"`
	Error   string                   `json:"error"`
}

type RunFailureReason string

const (
	RunModelError      RunFailureReason = "model_error"
	RunNoModel         RunFailureReason = "no_model"
	RunAborted         RunFailureReason = "aborted"
	RunReset           RunFailureReason = "reset"
	RunFaulted         RunFailureReason = "faulted"
	RunOrphaned        RunFailureReason = "orphaned"
	RunInterrupted     RunFailureReason = "interrupted"
	RunRestartLimit    RunFailureReason = "restart_limit"
	RunNothingToAnswer RunFailureReason = "nothing_to_answer"
	RunTurnLimit       RunFailureReason = "turn_limit"
)

type RunFailure struct {
	TaskID durable.TaskID         `json:"taskId"`
	Inputs []durable.SubmissionID `json:"inputs"`
	Reason RunFailureReason       `json:"reason"`
	Detail *string                `json:"detail,omitempty"`
	First  *durable.EntryID       `json:"first,omitempty"`
}

type RunSummary struct {
	Reason string          `json:"reason"`
	First  durable.EntryID `json:"first"`
	Answer durable.EntryID `json:"answer"`
	Last   durable.EntryID `json:"last"`
}

type LiveRunYield struct {
	Answer durable.EntryID  `json:"answer"`
	Tasks  []durable.TaskID `json:"tasks"`
}

type LiveRunAfterRun struct {
	Tasks   []durable.TaskID `json:"tasks,omitempty"`
	Summary *RunSummary      `json:"summary,omitempty"`
}

type LiveRun struct {
	TaskID   durable.TaskID         `json:"taskId"`
	Inputs   []durable.SubmissionID `json:"inputs"`
	Turns    int                    `json:"turns"`
	First    *durable.EntryID       `json:"first,omitempty"`
	AfterRun *LiveRunAfterRun       `json:"afterRun,omitempty"`
	Yield    *LiveRunYield          `json:"yield,omitempty"`
}

type LiveState struct {
	Run               *LiveRun           `json:"run,omitempty"`
	Generation        *LiveGeneration    `json:"generation,omitempty"`
	Tools             []ToolSlot         `json:"tools,omitempty"`
	NestedTools       []NestedToolSlot   `json:"nestedTools,omitempty"`
	Compactions       []CompactionStatus `json:"compactions,omitempty"`
	CompactionFailure *CompactionFailure `json:"compactionFailure,omitempty"`
	RunFailure        *RunFailure        `json:"runFailure,omitempty"`
}

var LiveDoc = durable.DefineDoc(durable.DocDefinition[LiveState]{
	Kind:    "pi.live",
	Version: 4,
	History: durable.HistoryLatest,
	Fork:    durable.ForkInitial,
	Initial: func() LiveState { return LiveState{} },
	Migrate: migrateLive,
	CheckpointWhen: func(value durable.JSONObject, ops []durable.Op, info durable.CheckpointInfo) bool {
		if info.DeltasSinceBase >= 16 {
			return true
		}
		for _, op := range ops {
			if len(op) >= 2 {
				if path, ok := op[1].([]any); ok && len(path) == 1 && path[0] == "generation" {
					return true
				}
			}
		}
		_, generating := value["generation"]
		return !generating && !runningSlot(value["tools"]) && !runningSlot(value["nestedTools"])
	},
})

func runningSlot(value any) bool {
	slots, _ := value.([]any)
	return slices.ContainsFunc(slots, func(item any) bool {
		slot, _ := item.(durable.JSONObject)
		return slot["status"] == string(ToolSlotRunning)
	})
}

func migrateLive(value durable.JSONObject, _ int) (LiveState, error) {
	if run, ok := value["run"].(durable.JSONObject); ok {
		if _, ok := run["turns"].(float64); !ok {
			run["turns"] = float64(0)
		}
	}
	if generation, ok := value["generation"].(durable.JSONObject); ok {
		restoreRetryStart(generation)
	}
	if statuses, ok := value["compactions"].([]any); ok {
		for _, raw := range statuses {
			if status, ok := raw.(durable.JSONObject); ok {
				renameCompactionReason(status)
				restoreRetryStart(status)
			}
		}
	}
	if failure, ok := value["compactionFailure"].(durable.JSONObject); ok {
		renameCompactionReason(failure)
	}
	return durable.FromJSONValue[LiveState](value)
}

func renameCompactionReason(status durable.JSONObject) {
	if reason, ok := status["reason"]; ok {
		status["trigger"] = reason
		delete(status, "reason")
	}
}

func restoreRetryStart(status durable.JSONObject) {
	if retry, ok := status["retry"].(durable.JSONObject); ok {
		if _, present := retry["from"]; !present {
			retry["from"] = retry["at"]
		}
	}
}
