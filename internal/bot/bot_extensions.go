package bot

import (
	"context"
	"encoding/json/v2"
	"errors"

	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/session"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
)

// Info is what bot_list and bot_get return. It holds no vault values.
type Info struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Provider         string `json:"provider,omitempty"`
	ModelID          string `json:"modelId,omitempty"`
	ThinkingLevel    string `json:"thinkingLevel,omitempty"`
	FallbackProvider string `json:"fallbackProvider,omitempty"`
	FallbackModelID  string `json:"fallbackModelId,omitempty"`
	// Instructions is the first line in bot_list and the full text in bot_get.
	Instructions     string   `json:"instructions"`
	Avatar           string   `json:"avatar"`
	MainInstructions string   `json:"mainInstructions,omitempty"`
	WorkInstructions string   `json:"workInstructions,omitempty"`
	Workdir          Workdir  `json:"workdir"`
	Skills           []string `json:"skills,omitempty"`
	McpServers       []string `json:"mcpServers,omitempty"`
	RunningSessions  *int64   `json:"runningSessions,omitempty"`
}

// ToolPatch is the input of bot_create and bot_update. Omitted fields stay as they are.
type ToolPatch struct {
	Bot              string   `json:"bot,omitempty"`
	Name             *string  `json:"name,omitempty"`
	Instructions     *string  `json:"instructions,omitempty"`
	Avatar           *string  `json:"avatar,omitempty"`
	MainInstructions *string  `json:"mainInstructions,omitempty"`
	WorkInstructions *string  `json:"workInstructions,omitempty"`
	Provider         *string  `json:"provider,omitempty"`
	ModelID          *string  `json:"modelId,omitempty"`
	ThinkingLevel    *string  `json:"thinkingLevel,omitempty"`
	FallbackProvider *string  `json:"fallbackProvider,omitempty"`
	FallbackModelID  *string  `json:"fallbackModelId,omitempty"`
	Workdir          *Workdir `json:"workdir,omitempty"`
}

// DeleteArgs is the input of bot_delete.
type DeleteArgs struct {
	Bot    string `json:"bot"`
	Reason string `json:"reason"`
}

// Handlers binds the bot tools to business services without a transport.
type Handlers struct {
	List   func(context.Context, engine.TaskContext) ([]Info, error)
	Get    func(context.Context, engine.TaskContext, string) (Info, error)
	Create func(context.Context, engine.TaskContext, ToolPatch) (Info, error)
	Update func(context.Context, engine.TaskContext, ToolPatch) (Info, error)
	// Delete saves the approval question; only the Owner can approve deletion.
	Delete func(context.Context, engine.TaskContext, DeleteArgs) (session.QuestionInfo, error)
}

var errBotsUnavailable = errors.New("bot service is unavailable")

const botReadRules = `bot_list and bot_get show the owner's bots. They never show vault values.`

const botManageRules = `Create, change, or delete Bots only on an explicit Owner request here. Resolve with bot_list or bot_get first. Never create to update. Call bot_delete alone and end without text. Only Owner approval permanently deletes private data. Shared Artifacts stay. Check the next input for the result.`

// ReadExtension adds the read tools. Main, Session, and automation sessions have them.
func ReadExtension(botID string, cli engine.CLITools, h Handlers) *engine.Extension {
	return &engine.Extension{Name: "bots", Tools: []*durable.ToolRegistration{
		botTool(botID, cli, true, "bot_list", "List the owner's bots: ID, name, model, first line of the instructions, and running session count.", map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
			func(ctx context.Context, c engine.TaskContext, _ ToolPatch) (any, error) {
				if h.List == nil {
					return nil, errBotsUnavailable
				}
				bots, err := h.List(ctx, c)
				return struct {
					Bots []Info `json:"bots"`
				}{bots}, err
			}),
		botTool(botID, cli, true, "bot_get", "Read one bot by ID or name: model, thinking level, workdir, instructions, skill names, and MCP server names.", botIDSchema("bot"),
			func(ctx context.Context, c engine.TaskContext, a ToolPatch) (any, error) {
				if h.Get == nil {
					return nil, errBotsUnavailable
				}
				return h.Get(ctx, c, a.Bot)
			}),
	}, Sections: []*durable.PromptSection{cli.ExposeSection(harness.Section("bot-read-rules", func(context.Context, durable.PromptInput) (*string, error) { return new(botReadRules), nil }, harness.SectionOptions{Tag: new(false)}))}}
}

// ManageExtension adds the tools that change bots. Only a user-input turn in Main or a Session has
// them, and control checks the source input again.
func ManageExtension(botID string, cli engine.CLITools, h Handlers) *engine.Extension {
	str := map[string]any{"type": "string"}
	fields := func() map[string]any {
		return map[string]any{
			"name": str, "instructions": str, "mainInstructions": str, "workInstructions": str,
			"provider":         map[string]any{"type": "string", "description": "Provider of the model. Empty with an empty modelId means no model."},
			"modelId":          str,
			"thinkingLevel":    map[string]any{"type": "string", "description": "Choose with the model. Empty uses the model default.", "enum": []string{"", "off", "minimal", "low", "medium", "high", "xhigh", "max"}},
			"fallbackProvider": map[string]any{"type": "string", "description": "Provider of the fallback model. Empty with an empty fallbackModelId means no fallback."},
			"fallbackModelId":  str,
			"avatar":           map[string]any{"type": "string", "description": "Avatar: empty for the default mascot, mascot:<name> for a built-in mascot (cat, dog, fox, bear, panda, red-panda, rabbit, owl, penguin, frog, koala, capybara, axolotl, raccoon, hamster, hedgehog, octopus, duck, robot, corgi, polar-bear, dolphin, parrot, cloud), or upload for an uploaded image."},
		}
	}
	update := fields()
	update["bot"] = map[string]any{"type": "string", "description": "Bot ID or name."}
	update["workdir"] = map[string]any{
		"required":    []string{"runnerId", "path"},
		"type":        "object",
		"description": "Working directory of the Bot. A changed path must exist on that Runner and an empty path uses the Bot workspace.",
		"properties": map[string]any{
			"runnerId": map[string]any{"type": "string", "description": "Registered Runner ID or unique Runner name. Empty or \"local\" selects this computer."},
			"path":     map[string]any{"type": "string", "description": "Existing directory on that Runner. Empty uses the Bot workspace."},
		},
		"additionalProperties": false,
	}
	tools := []*durable.ToolRegistration{
		botTool(botID, cli, false, "bot_create", "Create a bot with the same checks as the web create dialog. The workdir and omitted models come from the default Bot. Only an inherited model copies its thinking level. It gets no bot-level channels, skills, MCP servers, or vault values.",
			map[string]any{"type": "object", "properties": fields(), "required": []string{"name"}, "additionalProperties": false},
			func(ctx context.Context, c engine.TaskContext, a ToolPatch) (any, error) {
				if h.Create == nil {
					return nil, errBotsUnavailable
				}
				return h.Create(ctx, c, a)
			}),
		botTool(botID, cli, false, "bot_update", "Change a bot with the same checks as its settings page. Use provider_get to look up exact model IDs. A model change clears the old thinking level. The workdir selects the Runner and directory for tools.",
			map[string]any{"type": "object", "properties": update, "required": []string{"bot"}, "additionalProperties": false},
			func(ctx context.Context, c engine.TaskContext, a ToolPatch) (any, error) {
				if h.Update == nil {
					return nil, errBotsUnavailable
				}
				return h.Update(ctx, c, a)
			}),
		botDeleteTool(botID, cli, h),
	}
	return &engine.Extension{Name: "bot-manage", Tools: tools, Sections: []*durable.PromptSection{cli.ExposeSection(harness.Section("bot-manage-rules", func(context.Context, durable.PromptInput) (*string, error) { return new(botManageRules), nil }, harness.SectionOptions{Tag: new(false)}))}}
}

// botDeleteTool asks the Owner to approve a deletion. Native Terminate ends the turn; a CLI
// call only tells the CLI to stop, and the open question blocks a second request.
func botDeleteTool(botID string, cli engine.CLITools, h Handlers) *durable.ToolRegistration {
	const description = "Ask the Owner to permanently delete a Bot and its private data, then end this turn. Shared Artifacts stay. The default Bot, this Bot, and a Bot with active work cannot be deleted."
	schema := map[string]any{"type": "object", "properties": map[string]any{
		"bot": map[string]any{"type": "string", "description": "Bot ID or name."}, "reason": map[string]any{"type": "string", "minLength": 1, "maxLength": 500},
	}, "required": []string{"bot", "reason"}, "additionalProperties": false}
	requestJSON := func(ctx context.Context, call engine.TaskContext, args DeleteArgs) (string, error) {
		question, err := h.Delete(ctx, call, args)
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(struct {
			Status   string               `json:"status"`
			Question session.QuestionInfo `json:"question"`
		}{"pending_approval", question})
		return string(data), err
	}
	native := &durable.ToolRegistration{
		Name: "bot_delete", Description: description, Parameters: schema,
		// The question row has the tool operation key, so a replay returns the same question.
		Replay: durable.ReplaySafe,
		Execute: engine.BindTool(botID, func(ctx context.Context, raw any, invocation engine.ToolCall) (durable.ToolExecutionResult, error) {
			if h.Delete == nil {
				return durable.ToolExecutionResult{}, errBotsUnavailable
			}
			args, err := durable.FromJsonValue[DeleteArgs](raw)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			call, err := invocation.TurnEnding(ctx, "bot_delete")
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			data, err := requestJSON(ctx, call, args)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			return durable.ToolExecutionResult{
				Output:  []ai.ToolResultMessageContent{ai.TextContent{Text: "The owner must approve. Your turn ends now. " + data}},
				Control: &durable.ToolControl{Terminate: true},
			}, nil
		}),
	}
	cliTool := engine.NewContextTextTool("bot_delete", description, schema, h.Delete != nil, func(ctx context.Context, call engine.TaskContext, args DeleteArgs) (string, error) {
		data, err := requestJSON(ctx, call, args)
		if err != nil {
			return "", err
		}
		return "The owner must approve. " + data + session.CLITurnEnds, nil
	})
	return cli.Expose(native, cliTool, false)
}

func botIDSchema(field string) map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{field: map[string]any{"type": "string", "description": "Bot ID or name."}}, "required": []string{field}, "additionalProperties": false}
}

// botTool wraps one JSON tool. A change that is interrupted is not run again, because the tool has
// no receipt: PiG reports the interruption and the model reads the bot list again.
func botTool(botID string, cli engine.CLITools, readOnly bool, name, description string, schema map[string]any, invoke func(context.Context, engine.TaskContext, ToolPatch) (any, error)) *durable.ToolRegistration {
	tool := engine.NewContextJSONTool(name, description, schema, true, invoke).CLINative(botID, cli, readOnly)
	if !readOnly {
		tool.Replay = durable.ReplayUnsafe
	}
	return tool
}
