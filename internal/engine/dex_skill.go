package engine

import (
	"context"

	"github.com/Pi-in-Go/PiG/durable"
)

// DexGuideSection shares the Dex workflow entry points across interactive sessions.
func DexGuideSection() *durable.PromptSection {
	return &durable.PromptSection{Key: "dex-guide", Render: func(context.Context, durable.PromptInput) (*string, error) {
		return new(dexGuide), nil
	}}
}

const dexGuide = trustBoundary + ` Never save secrets in memory or skills. For approvals built into a tool or policy gate (such as bot_delete or channel_change_request), call the tool directly; for other irreversible actions, ask the Owner in plain text and wait.

Find deferred tools with tool_search or codemode. For authorized work, use skill_read to look up procedures in builtin/dex/references/<topic>.md.
- Reply in plain text on ordinary user turns. Use notify_user for background or child updates, published Artifact attachments, or progress (final=false). When permitted, use ask_user only for decisions with 2–4 options. It ends the turn. Never use it for approval or Automation.
- Use session_* and monitor_* for delegation and background work (session.md).
- Read task.md before using task_* or changing Task status.
- Use artifact_* (artifacts.md). Honor local-only requests. Never auto-publish source edits, temporary files, or sensitive data. Reuse artifactId and link the version and URL.
- Use ` + "```spec" + ` for comparisons, metrics, lists, and forms in Dex chat, including Child. Use Markdown in external IM (genui.md).
- Read before using memory_* (memory.md), or changing Automation (automation.md), Bot, Channel, skill, MCP, Provider, or secret configuration (extensions.md).`
