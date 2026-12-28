package session

import (
	"context"
	"encoding/json/v2"
	"errors"

	"github.com/vaayne/dex/internal/engine"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

// AskUserArgs is the input of the ask_user tool.
type AskUserArgs struct {
	PlanEntryID int64    `json:"planEntryId,omitzero"`
	Question    string   `json:"question"`
	Options     []string `json:"options"`
}

// QuestionInfo is a saved question. The tool returns it to the model.
type QuestionInfo struct {
	ID      string   `json:"id"`
	Text    string   `json:"text"`
	Options []string `json:"options"`
}

// AskUserExtension adds the question tool. Only Main and top-level Web sessions have it. The question is
// saved in control; the engine only ends the turn.
func AskUserExtension(botID string, cli engine.CLITools, ask func(context.Context, engine.TaskContext, AskUserArgs) (QuestionInfo, error)) *engine.Extension {
	return askUserExtension(botID, cli, ask, false)
}

// AccountPlanQuestionExtension sends plan decisions from a pinned Task delivery.
func AccountPlanQuestionExtension(runtimeID string, ask func(context.Context, engine.TaskContext, AskUserArgs) (QuestionInfo, error)) *engine.Extension {
	return askUserExtension(runtimeID, engine.CLITools{}, ask, true)
}

func askUserExtension(botID string, cli engine.CLITools, ask func(context.Context, engine.TaskContext, AskUserArgs) (QuestionInfo, error), accountPlan bool) *engine.Extension {
	description := "Ask the user to decide between 2 to 4 options when this input permits questions. Never use for Automation runs or side-effect approvals. Call alone and end the turn without text. Replies start with \"Answer to:\". The user can pick an option or write another answer."
	required := []string{"question", "options"}
	if accountPlan {
		description = "Ask the Task owner to decide on the current plan in this delivery. Supply its planEntryId and 2 to 4 options. Call alone and end the turn without text."
		required = append(required, "planEntryId")
	}
	schema := map[string]any{
		"type": "object", "additionalProperties": false, "required": required,
		"properties": map[string]any{
			"planEntryId": map[string]any{"type": "integer", "minimum": 1},
			"question":    map[string]any{"type": "string", "minLength": 1},
			"options":     map[string]any{"type": "array", "minItems": 2, "maxItems": 4, "items": map[string]any{"type": "string", "minLength": 1}},
		},
	}
	questionJSON := func(ctx context.Context, call engine.TaskContext, args AskUserArgs) (string, error) {
		question, err := ask(ctx, call, args)
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(question)
		return string(data), err
	}
	native := &durable.ToolRegistration{
		Name: "ask_user", Description: description, Parameters: schema,

		Replay: durable.ReplaySafe,
		Execute: engine.BindTool(botID, func(ctx context.Context, raw any, invocation engine.ToolCall) (durable.ToolExecutionResult, error) {
			if ask == nil {
				return durable.ToolExecutionResult{}, errors.New("question service is unavailable")
			}
			args, err := durable.FromJSONValue[AskUserArgs](raw)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			call, err := invocation.TurnEnding(ctx, "ask_user")
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			if accountPlan {
				call, err = invocation.AccountContext(ctx)
				if err != nil {
					return durable.ToolExecutionResult{}, err
				}
			}
			data, err := questionJSON(ctx, call, args)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			return durable.ToolExecutionResult{
				Output:  []ai.ToolResultMessageContent{ai.TextContent{Text: "The question is sent to the user. Your turn ends now. " + data}},
				Control: &durable.ToolControl{Terminate: true},
			}, nil
		}),
	}
	cliTool := engine.NewContextTextTool("ask_user", description, schema, ask != nil, func(ctx context.Context, call engine.TaskContext, args AskUserArgs) (string, error) {
		data, err := questionJSON(ctx, call, args)
		if err != nil {
			return "", err
		}
		return "The question is sent to the user. " + data + CLITurnEnds, nil
	})
	return &engine.Extension{Name: "ask-user", Tools: []*durable.ToolRegistration{cli.Expose(native, cliTool, false)}}
}
