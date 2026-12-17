package session

import (
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/recally-io/dex/internal/engine"
)

// ChannelReplySuffix tells the model that a user message arrived from an external IM channel.
// It is appended per turn via ModelSuffix so tool definitions and the system prompt stay invariant for LLM caching.
const ChannelReplySuffix = "\n\n[Channel message: external IM clients cannot render spec interactive UI blocks. Reply in plain Markdown or use ask_user.]"

// GenUIExtension adds the catalog introduction and skill path.
func GenUIExtension(cli engine.CLITools) *engine.Extension {
	return &engine.Extension{
		Name: "genui",
		Sections: []*durable.PromptSection{
			cli.ExposeSection(engine.DexSkillSection("genui", "genui", "")),
		},
	}
}
