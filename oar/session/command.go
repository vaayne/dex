package session

import (
	"encoding/json"
	"errors"

	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/internal/jsonx"
)

func EncodeCommand(c Command) ([]byte, error) { return json.Marshal(c) }

func DecodeCommand(b []byte) (Command, error) {
	var c Command
	if err := json.Unmarshal(b, &c); err != nil {
		return c, err
	}
	if c.Action == "" || c.RequestID == "" {
		return c, errors.New("oar: command action and requestId are required")
	}
	return c, nil
}

func DispatchCommand(s *Session, b []byte) ([]byte, error) {
	c, err := DecodeCommand(b)
	if err != nil {
		return nil, err
	}
	return json.Marshal(s.Command(c))
}

// Command adapts the small JSON command envelope onto Do for wire dispatch.
func (s *Session) Command(c Command) Result {
	action := contract.ControlAction(c.Action)
	var body contract.RequestBody
	switch action {
	case contract.ActionPrompt, contract.ActionSteer, contract.ActionQueue:
		switch v := c.Input.(type) {
		case string:
			body.Input = v
		case map[string]any:
			if text, ok := v["input"].(string); ok {
				body.Input = text
			}
			if id, ok := v["inputId"].(string); ok {
				body.InputID = id
			}
		}
	case contract.ActionWithdraw:
		if v, ok := c.Input.(map[string]any); ok {
			body.InputID, _ = v["inputId"].(string)
		}
	case contract.ActionStopTask:
		if v, ok := c.Input.(map[string]any); ok {
			body.TaskID, _ = v["taskId"].(string)
		}
	case contract.ActionGoalSet:
		if v, ok := c.Input.(map[string]any); ok {
			raw := jsonx.Marshal(v)
			var opts contract.GoalSetOptions
			if json.Unmarshal(raw, &opts) == nil {
				body.Options = &opts
			}
		}
	case contract.ActionAbort, contract.ActionDispose, contract.ActionCompact, contract.ActionGoalRead, contract.ActionGoalClear, contract.ActionConfigure:
		// These actions need no input and are decided by Do.
	}
	outcome := s.Do(action, body)
	result := Result{Accepted: outcome.Kind == "accepted", Code: string(outcome.Code), Reason: outcome.Reason, SessionID: s.ID()}
	if outcome.Kind == "rejected" && result.Code == "" {
		result.Code = "rejected"
	}
	return result
}

// Command is the small JSON control envelope accepted by DispatchCommand.
type Command struct {
	Action    string `json:"action"`
	RequestID string `json:"requestId"`
	Input     any    `json:"input,omitempty"`
}

// Result is the legacy accepted/rejected summary returned by Command.
type Result struct {
	Accepted  bool   `json:"accepted"`
	Code      string `json:"code,omitempty"`
	Reason    string `json:"reason,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
}

func Unsupported(capability string) Result {
	return Result{Code: "unsupported", Reason: "OAR capability is unsupported: " + capability}
}
