# Teapot Precision

Use these visual rules for the shared workspace and the native UI around it.
Follow the [Web component rules](apps/web/AGENTS.md#components-and-theme) and
[Native Client boundaries](docs/dev/native-client.md#boundaries).

## Color and layers

Use warm taupe neutrals in light and dark. Use sage for the primary action
and focus. Give one action or active area the strongest emphasis. Keep
success, warning, and error colors for status. Pair each status color with
text or an icon with an accessible name.

Use `background` for the canvas, `card` for a surface on it, and `popover`
for an elevated overlay. These are existing token roles. Separate adjacent
areas with one tone change or a quiet 1 px border. Use rows and rules inside
a surface. Do not nest cards or use decorative gradients.

Text needs at least 4.5:1 contrast against its background, or 3:1 for large
text. Controls and focus indicators need at least 3:1 contrast when the
edge or indicator identifies their state. Quiet separators do not replace
visible focus.

## Type and layout

Use platform system sans for UI text and prose. Use JetBrains Mono only for
commands, tool arguments, logs, code, and timestamps. Use tabular figures
for times and counts that align or change. Use tight heading line height and
slightly tight tracking for Latin headings. Keep default tracking for CJK.
Give prose more line space than controls.

Align text edges and icon centers across adjacent rows. Use the space scale
for gaps. Keep desktop controls compact. On touch layouts, give each control
at least a 44 × 44 CSS px target, or 44 × 44 points for native controls. A
small icon can sit in a large target.

## Motion

Use motion to show where an overlay opens or what changed. Keep text and
controls in place while a stream or count updates. With reduced motion,
remove decorative movement and keep the same content, feedback, and actions.

Use the [Dex Design checklist](.agents/skills/dex-design/SKILL.md) to review
changes against these rules.
