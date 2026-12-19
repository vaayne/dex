---
name: stitch
description: >-
  Use when the user invokes /stitch, collaborates on a Stitch Canvas project
  (files, canvas nodes, and anchored comments), turns an existing app or
  codebase into Stitch designs, captures or uploads screens, generates screens
  or variants, edits screens, extracts or uploads DESIGN.md, manages design
  systems, reviews a running app against DESIGN.md, or runs stitch CLI commands.
---

# Stitch

Route the user's request to the matching workflow or reference below, and run the `stitch` CLI directly for every action. Run `stitch status --flow=design --json` first when repository, dev server, or project state matters.

## Route by intent

- Create a new Stitch project, design or iterate on screens with the Stitch agent, pull or save project files (`DESIGN.md`, HTML, assets) with ETag concurrency, place or resize canvas nodes, or read/reply/resolve comments (**default whenever `canvas` is enabled**): [references/canvas-projects.md](references/canvas-projects.md)
- Turn an existing app or codebase into a Stitch project with captured screens and `DESIGN.md`: [references/code-to-design.md](references/code-to-design.md)
- Discover routes or capture HTML snapshots from a dev server, browser, or built file: [references/capture-screens.md](references/capture-screens.md)
- Upload captured HTML, images, or `DESIGN.md` to a Stitch project: [references/upload.md](references/upload.md)
- Extract a `DESIGN.md` specification from existing frontend code: [references/design-md.md](references/design-md.md)
- Author, validate, or sync `DESIGN.md` with the design flow state machine: [flows/design.md](flows/design.md)
- List, inspect, create, update, or apply Stitch design systems (on Canvas projects, edit `DESIGN.md` and ask the Stitch agent to apply it: [references/canvas-projects.md](references/canvas-projects.md)): [references/design-system.md](references/design-system.md)
- Legacy screen generation (`stitch generate screen`, `edit screen`, `generate variants`) — use **only** for existing classic/non-Canvas projects or when `canvas` is disabled: [references/generate-screens.md](references/generate-screens.md)
- Enhance a rough UI prompt with design vocabulary and style terms: [references/prompt-keywords.md](references/prompt-keywords.md)
- Map product types, component patterns, and layouts before generating screens: [references/design-mappings.md](references/design-mappings.md)
- Review a running local app against `DESIGN.md` using a captured snapshot: [flows/review.md](flows/review.md)
- Run a specific command or inspect flags and input schemas: `stitch --help`, `stitch <command> --help`, `stitch <command> <resource> --schema`

## Operational rules

- **Default to Canvas projects when `canvas` is enabled**: Check `experiments.canvas` in `stitch status --json`. When `canvas` is on, always follow [references/canvas-projects.md](references/canvas-projects.md) (create a Canvas project, save files, place nodes, and message the Stitch agent) for new projects, screen design, and agent iteration. Do **not** call `stitch generate screen` (or `--newProject`) by default — reserve `stitch generate screen` / `stitch edit screen` / `stitch generate variants` for existing legacy/classic projects or when `canvas` is off.
- **Use optimistic concurrency on Canvas writes**: Pass `--etag` when updating existing Canvas project files or nodes; on `ETAG_CONFLICT`, re-fetch the latest `etag`, reconcile changes, and retry (see [references/canvas-projects.md](references/canvas-projects.md)).
- **Check flow state first**: `stitch status --flow=design --json` evaluates the design state machine (`data.state`, `data.nextAction`, `data.facets.capture.devServerUrl`, `data.facets.design`). Bare `stitch status --json` checks sign-in and `canvas.present` only and returns no flow state.
- **Capture rather than generate when importing code**: When turning an existing app into Stitch designs, capture real views with `stitch capture` and upload them with `stitch upload screen`. Never call `stitch generate screen` during code import.
- **Keep the repository clean during capture**: Never edit files in `src/` to bypass login screens or write capture scripts into the repo. `stitch capture browser --url="http://localhost:PORT/ROUTE" -o .stitch/captured-dom.html --json` also writes `.stitch/verify-capture.png` and never uploads automatically. If an auth gate or modal blocks the view, drive the live tab with `chrome-devtools` (`take_snapshot`, `click`, `fill`, `navigate`) and re-run `stitch capture browser --page 1 -o .stitch/captured-dom.html --json` to capture without reloading.
- **Pause before binding or batch uploads**: Confirm with the user before binding a project (`stitch config set project <project-id>`) or uploading a batch of screens.
- **Resolve and link Canvas URLs**: Resolve links with `stitch url project <project-id>` or `stitch url screen <screen-id> --project <project-id>` (for screens and other nodes on Canvas projects, use the node URL command in [references/canvas-projects.md](references/canvas-projects.md)) rather than constructing Canvas URLs by hand, and present them to the user as clickable Markdown links (for example `[Open in Stitch Canvas](<url>)`) instead of inline bare URLs wrapped mid-sentence.
