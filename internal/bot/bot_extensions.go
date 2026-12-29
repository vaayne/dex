package bot

import (
	"context"
	"encoding/json/v2"
	"errors"

	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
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

// ReadExtension adds the read tools. Main, Session, and automation sessions have them.
func ReadExtension(botID string, cli engine.CLITools, h Handlers) *engine.Extension {
	return readExtension(botID, cli, h, false)
}

// AccountReadExtension binds bot read tools to each native call's persisted grants.
func AccountReadExtension(runtimeID string, cli engine.CLITools, h Handlers) *engine.Extension {
	return readExtension(runtimeID, cli, h, true)
}

func readExtension(botID string, cli engine.CLITools, h Handlers, accountScoped bool) *engine.Extension {
	return &engine.Extension{Name: "bots", Tools: []*durable.ToolRegistration{
		botTool(botID, cli, true, accountScoped, "bot_list", "List the owner's bots: ID, name, model, first line of the instructions, and running session count. Never shows vault values.", map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
			func(ctx context.Context, c engine.TaskContext, _ ToolPatch) (any, error) {
				if h.List == nil {
					return nil, errBotsUnavailable
				}
				bots, err := h.List(ctx, c)
				return struct {
					Bots []Info `json:"bots"`
				}{bots}, err
			}),
		botTool(botID, cli, true, accountScoped, "bot_get", "Read one bot by ID or name: model, thinking level, workdir, instructions, skill names, and MCP server names. Never shows vault values.", botIDSchema("bot"),
			func(ctx context.Context, c engine.TaskContext, a ToolPatch) (any, error) {
				if h.Get == nil {
					return nil, errBotsUnavailable
				}
				return h.Get(ctx, c, a.Bot)
			}),
	}}
}

// ManageExtension adds the tools that change bots. Only a user-input turn in Main or a Session has
// them, and control checks the source input again.
func ManageExtension(botID string, cli engine.CLITools, h Handlers) *engine.Extension {
	return manageExtension(botID, cli, h, false)
}

// AccountManageExtension binds bot mutation tools to each native call's persisted grants.
func AccountManageExtension(runtimeID string, cli engine.CLITools, h Handlers) *engine.Extension {
	return manageExtension(runtimeID, cli, h, true)
}

func manageExtension(botID string, cli engine.CLITools, h Handlers, accountScoped bool) *engine.Extension {
	str := map[string]any{"type": "string"}
	fields := func() map[string]any {
		return map[string]any{
			"name": str, "instructions": str, "mainInstructions": str, "workInstructions": str,
			"provider":         map[string]any{"type": "string", "description": "Provider of the model. Empty with an empty modelId means no model."},
			"modelId":          str,
			"thinkingLevel":    map[string]any{"type": "string", "description": "Choose with the model. Empty uses the model default.", "enum": []string{"", "off", "minimal", "low", "medium", "high", "xhigh", "max"}},
			"fallbackProvider": map[string]any{"type": "string", "description": "Provider of the fallback model. Empty with an empty fallbackModelId means no fallback."},
			"fallbackModelId":  str,
			"avatar":           map[string]any{"type": "string", "description": "Avatar: empty for the default Bloub avatar, bloub:plush:<character> (nexo, vita, cloe, malu, yoshi, fred), bloub:plush:<shape>:<color> or bloub:flat:<shape>:<color> (shapes: circle, pebble, squircle, capsule, triangle, hexagon, cloud, droplet, square, diamond, pentagon, ghost, jellyfish, octopus; colors: ink, brown, red, orange, amber, green, turquoise, blue, purple, pink, gray, cream), or upload for an uploaded image."},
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
		botTool(botID, cli, false, accountScoped, "bot_create", "Create a bot only on an explicit Owner request here. Resolve with bot_list or bot_get first. Never create to update. The checks are the same as in the web create dialog. The workdir and omitted models come from the default Bot. Only an inherited model copies its thinking level. It gets no bot-level channels, skills, MCP servers, or vault values.",
			map[string]any{"type": "object", "properties": fields(), "required": []string{"name"}, "additionalProperties": false},
			func(ctx context.Context, c engine.TaskContext, a ToolPatch) (any, error) {
				if h.Create == nil {
					return nil, errBotsUnavailable
				}
				return h.Create(ctx, c, a)
			}),
		botTool(botID, cli, false, accountScoped, "bot_update", "Change a bot only on an explicit Owner request here. Resolve with bot_list or bot_get first. The checks are the same as on its settings page. Use provider_get to look up exact model IDs. A model change clears the old thinking level. The workdir selects the Runner and directory for tools.",
			map[string]any{"type": "object", "properties": update, "required": []string{"bot"}, "additionalProperties": false},
			func(ctx context.Context, c engine.TaskContext, a ToolPatch) (any, error) {
				if h.Update == nil {
					return nil, errBotsUnavailable
				}
				return h.Update(ctx, c, a)
			}),
		botDeleteTool(botID, cli, h, accountScoped),
	}
	return &engine.Extension{Name: "bot-manage", Tools: tools}
}

// botDeleteTool asks the Owner to approve a deletion. Native Terminate ends the turn; a CLI
// call only tells the CLI to stop, and the open question blocks a second request.
func botDeleteTool(botID string, cli engine.CLITools, h Handlers, accountScoped bool) *durable.ToolRegistration {
	const description = "Request approval to delete a Bot only on an explicit Owner request here. Resolve with bot_list or bot_get first. Call alone and end the turn without text. Check the next input for the result. Only Owner approval permanently deletes private data. Shared Artifacts stay. The default Bot, this Bot, and a Bot with active work cannot be deleted."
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
			args, err := durable.FromJSONValue[DeleteArgs](raw)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			var call engine.TaskContext
			if accountScoped {
				call, err = invocation.AccountTurnEnding(ctx, "bot_delete")
			} else {
				call, err = invocation.TurnEnding(ctx, "bot_delete")
			}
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
func botTool(botID string, cli engine.CLITools, readOnly, accountScoped bool, name, description string, schema map[string]any, invoke func(context.Context, engine.TaskContext, ToolPatch) (any, error)) *durable.ToolRegistration {
	spec := engine.NewContextJSONTool(name, description, schema, true, invoke)
	var tool *durable.ToolRegistration
	if accountScoped {
		tool = cli.Expose(spec.AccountNative(botID), spec, readOnly)
	} else {
		tool = spec.CLINative(botID, cli, readOnly)
	}
	if !readOnly {
		tool.Replay = durable.ReplayUnsafe
	}
	return tool
}
