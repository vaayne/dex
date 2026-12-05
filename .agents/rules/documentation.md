# Documentation

Read this before you write or change a document or a diagram.

`docs/dev/architecture.md`, the subsystem documents that it links,
`apps/web/AGENTS.md`, and the figures in `docs/assets/` describe the current
design. They are the single source of truth.

- When a change makes one of these documents wrong, update it in the same
  commit. When a figure shows the changed part, edit its source in
  `docs/assets/src/` and render it with `mise run documd <source> <png>`. Look
  at the PNG before you commit.
- Describe how the system works now. Put the reason for a decision in the
  commit message or the PR body; do not add ADRs or decision logs.
- Write English in ASD-STE100 style. Link to the source of truth instead of
  copying it. Put plans and reports in `.local/` (ignored by Git).
