# UI

Follow [DESIGN.md](../../DESIGN.md) and [dex-design](../../.agents/skills/dex-design/SKILL.md).
Reuse shared primitives and semantic tokens. Keep only public files in `public/assets`.

## Cross-platform UI

Check Web desktop and mobile plus native desktop, tablet and mobile.
Explain platform exceptions in the PR. Web uses Pointer and Touch.
Keep OS-specific behavior in native clients. Use only `DexShell/2` for
native workspaces. Follow the [client contract](../../docs/dev/web.md)
for navigation, state and host messages.
