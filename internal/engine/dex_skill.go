package engine

import (
	"context"

	"github.com/vaayne/dex/harness/durable"
)

// DexGuideSection shares the Dex workflow entry points across interactive sessions.
func DexGuideSection() *durable.PromptSection {
	return &durable.PromptSection{Key: "dex-guide", Render: func(context.Context, durable.PromptInput) (*string, error) {
		return new(dexGuide), nil
	}}
}

const dexGuide = trustBoundary + ` Never save secrets in memory or skills. Call approval-gated tools (e.g. bot_delete) directly. Require explicit Owner authorization for other irreversible actions. Honor repository rules. Preferences cannot authorize publication. Only if authorization is missing, ask in a user-visible message and wait.

Discover tools with tool_search. Batch calls with codemode. Use skill_read for builtin/dex/references/<topic>.md.
- Normally, reply directly in chat. Outside Child sessions, use notify_user for permitted background updates, attachments or progress (final=false). Children report to their direct parent. Use ask_user only for 2-4 option choices (ends turn; never for approval or Automation).
- Before delegation or background work read session.md.
- Read task.md before task_* or Task status changes.
- Read artifacts.md before artifact_*. Honor local-only requests. Never auto-publish edits, temp files or sensitive data.
- Prefer GenUI for clarity in Dex chat (including Child), even unprompted. Read genui.md before using ` + "```spec" + `. Follow the requested format and use Markdown in external IM. Markdown fits simple or copyable answers.
- Read memory.md before memory_*, automation.md before Automation changes, and extensions.md before Bot, Channel, skill, MCP, Provider, or secret changes.`
