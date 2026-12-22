package session

import "github.com/vaayne/dex/internal/engine"

// ChannelReplySuffix tells the model that a user message arrived from an external IM channel.
// It is appended per turn via ModelSuffix so tool definitions and the system prompt stay invariant for LLM caching.
const ChannelReplySuffix = "\n\n[Channel message: external IM clients cannot render spec interactive UI blocks. Reply in plain Markdown.]"

// GenUIExtension keeps the extension name used by saved sessions.
func GenUIExtension() *engine.Extension {
	return &engine.Extension{Name: "genui"}
}
