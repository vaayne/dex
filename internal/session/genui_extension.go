package session

import (
	"context"
	_ "embed"
	"strings"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/recally-io/dex/internal/engine"
)

//go:embed genui_prompt_gen.txt
var genUICatalogPrompt string

// ChannelReplySuffix tells the model that a user message arrived from an external IM channel.
// It is appended per turn via ModelSuffix so tool definitions and the system prompt stay invariant for LLM caching.
const ChannelReplySuffix = "\n\n[Channel message: external IM clients cannot render spec interactive UI blocks. Reply in plain Markdown or use ask_user.]"

// GenUIExtension exposes the interactive UI catalog tool and brief routing guidance to interactive sessions.
func GenUIExtension(acp engine.AcpTools) *engine.Extension {
	prompt := strings.TrimSpace(genUICatalogPrompt)
	const description = "Return the Dex GenUI component catalog, actions, and ```spec JSONL syntax."
	schema := engine.ObjectSchema(nil, map[string]any{})
	tool := &durable.ToolRegistration{
		Name:        "genui_catalog",
		Description: description,
		Parameters:  schema,
		Replay:      durable.ReplaySafe,
		Execute: func(context.Context, any, durable.ToolExecutionApi) (durable.ToolExecutionResult, error) {
			return durable.ToolExecutionResult{
				Output: []ai.ToolResultMessageContent{ai.TextContent{Text: prompt}},
			}, nil
		},
	}
	acpTool := engine.NewContextTextTool("genui_catalog", description, schema, true,
		func(context.Context, engine.TaskContext, struct{}) (string, error) { return prompt, nil })
	return &engine.Extension{
		Name:  "genui",
		Tools: []*durable.ToolRegistration{acp.Expose(tool, acpTool, true)},
		Sections: []*durable.PromptSection{
			acp.ExposeSection(engine.DexSkillSection("genui", "genui", "")),
		},
	}
}
