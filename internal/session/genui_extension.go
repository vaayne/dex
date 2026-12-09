package session

import (
	"context"
	_ "embed"
	"encoding/json"
	"strings"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
	"github.com/recally-io/dex/internal/engine"
)

//go:embed genui_prompt_gen.txt
var genUICatalogPrompt string

//go:embed genui_html_gen.txt
var genUIHtmlGuidePrompt string

const genUIRules = `For ordinary answers, use plain Markdown. Before creating structured interactive UI (` + "```spec" + ` blocks or *.ui.json Artifacts), call genui_catalog (track "spec"). Before publishing a standalone *.html Artifact for custom pages or visualizations, call genui_catalog (track "html") for sandbox rules and Dex Teapot tokens.`

type genUICatalogArgs struct {
	Track string `json:"track,omitempty"`
}

func parseGenUICatalogTrack(raw any) string {
	if raw == nil {
		return "spec"
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return "spec"
	}
	var args genUICatalogArgs
	if err := json.Unmarshal(b, &args); err != nil {
		return "spec"
	}
	if strings.EqualFold(strings.TrimSpace(args.Track), "html") {
		return "html"
	}
	return "spec"
}

// GenUIExtension exposes the interactive UI catalog tool and brief routing guidance to interactive sessions.
func GenUIExtension() *engine.Extension {
	specPrompt := strings.TrimSpace(genUICatalogPrompt)
	htmlPrompt := strings.TrimSpace(genUIHtmlGuidePrompt)
	tool := &durable.ToolRegistration{
		Name:        "genui_catalog",
		Description: "Return the Dex Generative UI guide: pass track 'spec' (default) for the ```spec / *.ui.json component catalog, or track 'html' for *.html Artifact sandbox constraints and Teapot Precision tokens.",
		Parameters: engine.ObjectSchema(nil, map[string]any{
			"track": map[string]any{
				"type":        "string",
				"enum":        []string{"spec", "html"},
				"description": "Guide to read: 'spec' (default) for json-render ```spec / *.ui.json UI, or 'html' for standalone *.html Artifacts.",
			},
		}),
		Replay: durable.ReplaySafe,
		Execute: func(_ context.Context, raw any, _ durable.ToolExecutionApi) (durable.ToolExecutionResult, error) {
			text := specPrompt
			if parseGenUICatalogTrack(raw) == "html" {
				text = htmlPrompt
			}
			return durable.ToolExecutionResult{
				Output: []ai.ToolResultMessageContent{ai.TextContent{Text: text}},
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
