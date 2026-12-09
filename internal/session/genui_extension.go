package session

import (
	"context"
	_ "embed"
	"strings"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
	"github.com/recally-io/dex/internal/engine"
)

//go:embed genui_prompt_gen.txt
var genUICatalogPrompt string

const genUIRules = "Use Markdown by default. For structured UI (forms, decision cards, KPIs, tables), call genui_catalog first to emit ```spec JSONL or publish *.ui.json; use *.html Artifacts for custom pages. Specs render only in Dex, not external IM channels (use Markdown or ask_user there)."

// ChannelReplySuffix tells the model that a user message arrived from an external IM channel.
// It is appended per turn via ModelSuffix so tool definitions and the system prompt stay invariant for LLM caching.
const ChannelReplySuffix = "\n\n[Channel message: external IM clients cannot render spec interactive UI blocks. Reply in plain Markdown or use ask_user.]"

// GenUIExtension exposes the interactive UI catalog tool and brief routing guidance to interactive sessions.
func GenUIExtension() *engine.Extension {
	prompt := strings.TrimSpace(genUICatalogPrompt)
	tool := &durable.ToolRegistration{
		Name:        "genui_catalog",
		Description: "Return the Dex GenUI component catalog, actions, and ```spec JSONL syntax.",
		Parameters:  engine.ObjectSchema(nil, map[string]any{}),
		Replay:      durable.ReplaySafe,
		Execute: func(context.Context, any, durable.ToolExecutionApi) (durable.ToolExecutionResult, error) {
			return durable.ToolExecutionResult{
				Output: []ai.ToolResultMessageContent{ai.TextContent{Text: prompt}},
			}, nil
		},
	}
	return &engine.Extension{
		Name:  "genui",
		Tools: []*durable.ToolRegistration{tool},
		Sections: []*durable.PromptSection{
			harness.Section("genui", func(context.Context, durable.PromptInput) (*string, error) {
				return new(genUIRules), nil
			}, harness.SectionOptions{Tag: new(false)}),
		},
	}
}
