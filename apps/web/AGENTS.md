# UI

Follow [DESIGN.md](../../DESIGN.md) and [dex-design](../../.agents/skills/dex-design/SKILL.md).
Reuse shared primitives and semantic tokens. Keep only public files in `public/assets`.

## Cross-platform UI

All platforms (Web, PWA, macOS, iOS/iPadOS, and Android) share one UI
implementation with exactly two layout modes switched at `64rem` (`1024px`):
`desktop` and `mobile` (`src/lib/layout.ts`). Never duplicate business UI per
platform, device, or host. Touch ergonomics follow `@media (pointer: coarse)`.
Keep OS-specific behavior in thin native adapters using `DexShell/2` and the
isolated `DexShellWebView` (`shell.html`). Follow the
[client contract](../../docs/dev/web.md) for navigation, state, Back, and host
messages. Use `useHostFeatures()` instead of raw platform helpers outside the
host bridge modules (`check-design-lint` enforces this).
