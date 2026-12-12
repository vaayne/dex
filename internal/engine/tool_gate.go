package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
	"github.com/recally-io/dex/internal/vault"
)

// ToolGateExtension is the name of the built-in extension with the one beforeTool hook.
const ToolGateExtension = "tool-gate"

// gatePin is the memo of the state that the gate allowed a call for.
const gatePin = "dex.toolGate"

// ToolGate decides each model and code mode tool call after its arguments are valid and before it
// runs. A non-empty block denies the call and is what the model reads. An error denies the call too.
// The gate never parks a call.
type ToolGate func(ctx context.Context, call GateCall) (block string, err error)

// GateCall carries the validated arguments that the tool receives if the gate allows the call.
type GateCall struct {
	Tool      string
	Arguments map[string]any
	// Digest is ArgumentsDigest of Arguments.
	Digest string
	// Nested is a call from a code mode script.
	Nested      bool
	api         callAPI
	botID       string
	executionID int64
	secrets     vault.Snapshot
	context     func(context.Context) (TaskContext, error)
}

// ArgumentsContainKnownSecret checks the complete validated values before a policy can see them.
func (c GateCall) ArgumentsContainKnownSecret() bool {
	if !c.secrets.HasMask() {
		return false
	}
	data, err := json.Marshal(c.Arguments)
	if err != nil {
		return true // Fail closed, without reporting the arguments or marshal error.
	}
	text := string(data)
	return maskJSONOrText(text, c.secrets.Mask) != text
}

// BotID is the Bot of the call.
func (c GateCall) BotID() string { return c.botID }

// Ref identifies the execution independently of its input.
func (c GateCall) Ref() Ref { return Ref{BotID: c.botID, ID: c.executionID} }

// Context names the source input, the run inputs, and the operation key of the call.
func (c GateCall) Context(ctx context.Context) (TaskContext, error) {
	return c.context(ctx)
}

// Pin saves the state that the gate allowed the call for. The tool can compare it with its state
// when it starts. A call that runs its gate again after a restart must pin the same state.
func (c GateCall) Pin(ctx context.Context, state string) error {
	if c.api == nil {
		return errors.New("ACP tool calls cannot pin plugin state")
	}
	winner, err := c.api.MemoCandidate(ctx, gatePin, state)
	if err != nil {
		return err
	}
	if got, ok := winner.(string); !ok || got != state {
		return errors.New("the gate allowed this call for other arguments or plugin state")
	}
	return nil
}

func pinned(ctx context.Context, api callAPI) (string, bool, error) {
	value, ok, err := api.Memo(ctx, gatePin)
	if err != nil || !ok {
		return "", false, err
	}
	state, isString := value.(string)
	if !isString {
		return "", false, errors.New("the gate memo is invalid")
	}
	return state, true, nil
}

// ArgumentsDigest is the SHA-256 of the deterministic JSON of the arguments.
func ArgumentsDigest(args any) (string, error) {
	data, err := json.Marshal(args, json.Deterministic(true))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

type toolRuntime = durable.TaskRuntime[harness.ToolTaskInput, harness.ToolTaskCheckpoint, harness.ToolTaskResult, *harness.ToolHooks]

// hookCallAPI gives a beforeTool hook the reads of a tool call. Its commit changes no task state.
type hookCallAPI struct{ toolRuntime }

func (a hookCallAPI) Commit(ctx context.Context, change func(tx durable.Tx) (any, error), options ...durable.CommitOptions) (any, error) {
	var result any
	err := a.toolRuntime.Commit(ctx, func(tx durable.Tx, _ durable.RunningTask[harness.ToolTaskInput, harness.ToolTaskCheckpoint, harness.ToolTaskResult]) (*durable.NextTaskState[harness.ToolTaskCheckpoint, harness.ToolTaskResult], error) {
		var err error
		result, err = change(tx)
		return nil, err
	}, options...)
	return result, err
}

// toolGateExtension holds the one beforeTool hook. Each conversation selects it by default, and no
// input removes it. It never returns new arguments.
func toolGateExtension(botID string, gate ToolGate, secrets vault.Snapshot) *Extension {
	extension := &Extension{Name: ToolGateExtension}
	if gate == nil {
		return extension
	}
	extension.Hooks = []durable.HookRegistration{harness.Hook(harness.ToolTask, &harness.ToolHooks{
		BeforeTool: func(ctx context.Context, call harness.ToolHookCall, api harness.HookApi) (*harness.BeforeToolResult, error) {
			runtime, ok := api.(toolRuntime)
			if !ok {
				return block("Dex could not check this tool call. Nothing ran."), nil
			}
			digest, err := ArgumentsDigest(call.Arguments)
			if err != nil {
				return nil, err
			}
			callAPI := hookCallAPI{runtime}
			reason, err := gate(ctx, GateCall{
				Tool: call.Name, Arguments: call.Arguments, Digest: digest, Nested: call.Parent != nil, api: callAPI, botID: botID, executionID: int64(callAPI.ConversationId()), secrets: secrets,
				context: func(ctx context.Context) (TaskContext, error) { return toolCall(ctx, callAPI, botID) },
			})
			if err != nil {
				return nil, err
			}
			if reason != "" {
				return block(reason), nil
			}
			return nil, nil
		},
	})}
	return extension
}

func block(reason string) *harness.BeforeToolResult { return &harness.BeforeToolResult{Block: &reason} }

// checkToolHooks refuses a beforeTool hook outside the gate. Another hook could change the
// arguments after the gate or park the call.
func checkToolHooks(extensions []*Extension) error {
	for _, extension := range extensions {
		if extension.Name == ToolGateExtension {
			continue
		}
		for _, hook := range extension.Hooks {
			if handlers, ok := hook.Handlers.(*harness.ToolHooks); ok && hook.Task == harness.ToolTask.AnyDefinition().Name && handlers != nil && handlers.BeforeTool != nil {
				return fmt.Errorf("extension %s has a beforeTool hook; only %s decides tool calls", extension.Name, ToolGateExtension)
			}
		}
	}
	return nil
}
