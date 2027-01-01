# Web UI

Follow [UI principles](../../DESIGN.md#mandatory-ui-principles),
[dex-design](../../.agents/skills/dex-design/SKILL.md) and
[platform parity](../../.agents/rules/implementation.md#cross-platform-ui).
For routes, state, host messages or previews read the [client contract](../../docs/dev/web.md).
Keep only public files in `public/assets`. Build embedded `dist/` locally.

- Compose existing `src/components/ui/` primitives. Keep business logic outside.
  No new primitives, direct icon packages or token aliases. Use FramedPage
  or MainPane and shared dialog, shell and focus wrappers.
- Use Button for actions. Only Button sets `data-emphasis`. Reserve accent
  for one primary action or approval per screen. Use StatusBadge for exceptions.
  Separate solid dot tokens from text tones. Pair removed outlines with visible focus.
- Follow [design checks](../../docs/dev/design-system.md#design-lint-gates-and-preview).
  Use semantic colors, shared field styles and named animations. Keep Pointer
  and Touch only. Use generated `dex-touch:` sizes under `.dex-mobile` at all
  native mobile widths. Keep OS differences in native. Reserve clear 44 px
  targets with `dex-hit` and use `dex-touch-row` for rows.
- Choose the Automation AdaptiveOverlay layout at open. Block dismissal during save.
  Keep Session activity visible during questions. On mobile use Drawer,
  native Back and focus return. Hide commands and masked output until requested.
  Confirm process Stop. Cancel monitors directly.
- Sync the saved appearance with the ready native host, on changes and
  when Android installs its page token. Default to the system theme.
- When refreshing shadcn, check `components.json`. Preserve dependencies,
  imports, fonts, tokens, lint headers, Popover anchor and Command selection.
- For `theme/tokens.json` run `mise run generate theme` and review Web and
  native outputs. For `src/lib/genui/catalog.ts` run `mise run generate genui`.
  Verify with `mise run generate --check theme` or `mise run generate --check genui`.
