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

const genUIRules = "For ordinary answers, use plain Markdown. When structured interactive UI helps (forms, decision cards, metric dashboards, tabbed summaries, or comparison tables), call genui_catalog first to read the exact component catalog and ```spec JSONL format, or publish a *.ui.json file with artifact_publish for a persistent view. For free-form custom pages or bespoke visualizations outside the catalog, publish an *.html Artifact instead."

// GenUIExtension exposes the interactive UI catalog tool and brief routing guidance to interactive sessions.
func GenUIExtension() *engine.Extension {
	prompt := strings.TrimSpace(genUICatalogPrompt)
	tool := &durable.ToolRegistration{
		Name:        "genui_catalog",
		Description: "Return the Dex Generative UI component catalog, actions, and ```spec JSONL syntax before emitting an interactive UI block or *.ui.json Artifact.",
		Parameters:  engine.ObjectSchema(nil, map[string]any{}),
		Replay:      durable.ReplaySafe,
		Execute: func(context.Context, any, durable.ToolExecutionApi) (durable.ToolExecutionResult, error) {
			return durable.ToolExecutionResult{
				Output: []ai.ToolResultMessageContent{ai.TextContent{Text: prompt}},
			}, nil
		},
	}
	return &engine.Extension{
		Name:  "gen-ui",
		Tools: []*durable.ToolRegistration{tool},
		Sections: []*durable.PromptSection{
			harness.Section("gen-ui", func(context.Context, durable.PromptInput) (*string, error) {
				return new(genUIRules), nil
			}, harness.SectionOptions{Tag: new(false)}),
		},
	}
}
