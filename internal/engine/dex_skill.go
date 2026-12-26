package engine

import (
	"context"

	"github.com/vaayne/dex/internal/durable"
)

// DexGuideSection shares the Dex workflow entry points across interactive sessions.
func DexGuideSection() *durable.PromptSection {
	return &durable.PromptSection{Key: "dex-guide", Render: func(context.Context, durable.PromptInput) (*string, error) {
		return new(dexGuide), nil
	}}
}

const dexGuide = trustBoundary + ` Never save secrets in memory or skills. For approvals built into a tool or policy gate (for example, bot_delete), call the tool directly. For other irreversible actions, require explicit Owner authorization; if missing, ask in a user-visible message and wait.

Proactively use tool_search to find relevant tools and use codemode to batch related calls efficiently. For authorized work, use skill_read to look up procedures in builtin/dex/references/<topic>.md.
- On ordinary user turns, reply directly in chat. Outside Child sessions, use notify_user for permitted background updates, published attachments, or progress (final=false). Children report to their direct parent. Use ask_user only for 2-4 option choices (ends turn; never for approval or Automation).
- Use session_* and monitor_* for delegation and background work (session.md).
- Read task.md before using task_* or changing Task status.
- Use artifact_* (artifacts.md). Honor local-only requests. Never auto-publish edits, temp files, or sensitive data. Reuse artifactId and link the version and URL.
- In Dex chat (including Child), prefer GenUI when it makes the answer clearer, even if the user did not ask for it. Read genui.md before using ` + "```spec" + `. Follow the requested format and use Markdown in external IM. Simple answers and copyable content can stay Markdown when that fits better.
- Read memory.md before memory_*, automation.md before Automation changes, and extensions.md before Bot, Channel, skill, MCP, Provider, or secret changes.`
