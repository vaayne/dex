# Web UI

## Development

Follow [Development](../../docs/dev/development.md) to run the server and the
Web UI. The server and the native app embed `dist/`; Git does not track it.
`public/assets` points to `apps/assets/`. Keep only public files there.

For changes to routes, state, host handshakes, or previews, read the
[Web client contract](../../docs/dev/web.md). Follow the
[implementation rules](../../.agents/rules/implementation.md)
for API changes and the [verification rules](../../.agents/rules/verification.md)
for `mise run check web`, browser tests, and screenshots.

## Components and theme

Apply the [mandatory UI principles](../../DESIGN.md#mandatory-ui-principles) to every Web UI change. Use the
[dex-design](../../.agents/skills/dex-design/SKILL.md) skill for visual
direction and review criteria. Use the [design prototype](../../docs/design/prototype.html)
as a visual reference. Follow the
[cross-platform UI parity rule](../../.agents/rules/implementation.md#cross-platform-ui)
to keep Web and native clients in sync.

The Web primitive contract is machine-checkable. `Button` variants are exactly `accent`, `default`, `secondary`, `outline`, `ghost`, `destructive`, and `link`, mapped to `data-emphasis` values `accent`, `primary`, `secondary`, `outline`, `quiet`, `negative`, and `link`. Every Button emits `data-slot="button"`; a visible screen has at most one `data-emphasis="accent"`. Use `accent` only for the single primary CTA or human approval gate. Use `default` for regular high-contrast actions.

`StatusBadge` accepts only `neutral`, `positive`, `notice`, `negative`, and `accent`. Keep its text tone and status-dot class as separate slots. Status dots must use solid status tokens, while badge text uses status text tokens. Web content has exactly Pointer and Touch density modes. Do not add iOS or Android branches in Web CSS or business components. HIG and Material differences belong in `apps/native`.

Compose the stock shadcn components in `src/components/ui/` (including
`collapsible.tsx`, `trace.tsx`, `button.tsx`, and `status-badge.tsx`) in
domain components. Use `Button` for actions. Reserve `StatusBadge` for task
and session exceptions that need attention. Pass a state label when business wording differs from
the shared default. Keep shared control styles in one place. The Button variants
select the primary and secondary skins in `src/styles.css` for both buttons
and links. Use `dex-hit` on positioned compact controls for a 44 × 44px
touch target. Reserve space around the control so that the target stays
clear of adjacent actions. Use `dex-touch-row` for full-height touch rows.
Switch geometry lives in CSS. The default track measures 38 × 22px and
the small track measures 30 × 18px. Both use a 3px thumb inset.
Use the shared field styles in `ui/input.tsx` for Input, Textarea and Select.
All standalone controls (`Button`, `Input`, `Textarea`, `Select`, `Toggle`,
`SegmentedControl` track, `QuickAddTask`, Sidebar `Search`) share
`rounded-dex-field` (`8px` pointer / `12px` touch); inner row/chip controls
use `rounded-dex-row` (`6px` / `10px`); cards and overlays (`InsetCard`,
`Panel`, `Dialog`, `Popover`, `DropdownMenu`, `Command`) share
`rounded-dex-group` (`12px` / `16px`). Standard toolbar controls align at
`h-9` (`h-8` compact, `44px` touch).
Use SegmentedControl for pressed buttons and RadioSegments for form choices.

Keep `InsetCard`, `Panel`, `ScrollFade`, and route logic in the business
component layer outside `ui/`. Do not add new primitives,
direct icon packages, or token aliases. Place pages in `FramedPage` or
`MainPane` from `src/components/page.tsx`. Use the wrappers in
`src/components/dialog.tsx`, `confirm.tsx`, `shell.tsx`, and `icon-button.tsx`
for focus, Escape, and navigation behavior. Automation forms use `AdaptiveOverlay`:
Dialog on desktop, the stock Base UI Drawer on narrow screens. Choose the
presentation when the form opens. A pending save blocks all dismissal paths.
Keep the stock Tailwind scale for browsers and macOS. In native iOS and Android
views at every width, use the generated sizes under `.dex-mobile` with utilities
such as `dex-touch:text-dex-body` and `dex-touch:rounded-dex-group`. Do not use arbitrary pixel sizes such as `text-[13px]`. Use semantic color
tokens only. Status tones must come from `StatusBadge` or `Button` variants.
Do not use palette colors such as `bg-blue-500` or raw colors such as
`text-[#fff]` in product styles. The Web check enforces import, token, color,
font size, and radius rules.

`BotAvatar` renders a Bloub canvas (`BloubBot` from `@meowsora/bloub-react`)
or an uploaded image (`upload`). Empty or unknown values use a deterministic
Bloub preset (`bloub:plush:squircle:orange` for the default Bot).
If the canvas cannot render, the avatar shows the Bot’s initial.

The design lint (`.mise/scripts/check-design-lint.mjs`, run by
`mise run check web`) enforces the statically decidable rules from
[DESIGN.md](../../DESIGN.md) §3: no arbitrary font-size/weight/leading, no
off-grid spacing or sizes, and no arbitrary radius utilities. These checks
include `components/ui`, CSS declarations and literal JSX styles. Use whole
or half steps for Tailwind spacing and 4px multiples for px/rem literals.
Use named animations in `styles.css`. Use durations from `theme/tokens.json`
or zero for Tailwind durations and delays. Only Button sets `data-emphasis`.
Pair `outline-none` with a `focus-visible` treatment on controls. The dev-only
`/design-preview` route composes the shipped primitives for review and is
absent from production builds.

Use `font-display` for large page titles, the Chat welcome heading, Board
group titles and KPI numbers, and Markdown h1–h3. Use the UI sans stack for
forms, buttons, sidebar rows, body text, and Trace.

Use `shadow-pane` on the inset desktop browser and macOS desktop canvas,
`shadow-inset-card` on single-layer `InsetCard` and `Panel` surfaces, and
`shadow-composer` on the floating composer. Apply `shadow-primary` in the
shared primary and accent Button skin. Reserve `shadow-card` for the
floating surfaces that the design lint permits. Use generated shadow
variables for CSS shadow declarations.

`src/styles.css` owns shared styles and imports generated semantic colors. Use
its tokens and the font stacks in [DESIGN.md](../../DESIGN.md). `src/components/theme.tsx` applies the system
theme until the Owner chooses a theme. The ready native Shell also sends
`appearance` with the saved `light`, `dark`, or `system` choice. Send it again
when the choice changes or Android installs the page token.

Review `components.json` and the stock `b4XKfdbOnQ` (`base-luma`) preset before
updating the foundation. Use the official CLI from `apps/web/`:

```sh
bunx --bun shadcn@latest apply b4XKfdbOnQ -y
bunx --bun shadcn@latest add button badge switch toggle-group dialog popover command tooltip skeleton input textarea label -y
```

The apply step adds packages and rewrites `src/lib/utils.ts`, the `cn`
imports, and the fonts in `src/styles.css`. Revert those changes: restore
`package.json`, `bun.lock`, and `src/lib/utils.ts`, and remove the
`shadcn/tailwind.css` import. Keep the `anchor` prop of `PopoverContent` and
the `data-[selected=true]` styles in `command.tsx` (marked `dex:`). Put the `/* oxlint-disable */` header back
at the top of each `src/components/ui/` file, then run `bunx --no-install vp fmt`.
Keep the stock radius in `src/styles.css`. Do not copy preset colors into it.

Edit `theme/tokens.json` to change shared colors or the two size tiers. Run `mise run generate theme`
from the repository root and review the generated Web CSS and native sRGB tokens.
Run `mise run generate --check theme` to check both outputs without rewriting them.
Edit `src/lib/genui/catalog.ts` to change the Generative UI component catalog,
then run `mise run generate genui` to update `internal/engine/builtin/dex/references/genui.md`
and `mise run generate --check genui` to check for drift.

## Session activity

Keep the activity island in the Session footer when a question hides the composer.
Use the shared Web surface for native clients. On Mobile, use the stock Drawer
with the native Back bridge and restore focus to the trigger. Keep commands
and masked output behind Show command. Confirm Stop for a process and cancel
a scheduled monitor in one action.
