# Web UI

`src/main.tsx` registers routes; `src/routes/` has the pages. The server and
the native app embed `dist/`. `public/assets` points to `apps/assets/`; keep
only public files there. `mise run check:web` runs types, lint, format, the Web
tests, and the UI guards.

## Native hosts

The [Native Client](../../docs/dev/native-client.md) owns the host contract.

- `src/lib/native-host.ts` owns access to `dexHost`. Do not use `dexLocal`
  for OS services. Gate Finder and Quick Look on macOS and a local workspace.
- Keep native shell styles under `.dex-native` or `.dex-mobile` in
  `src/styles.css`.
- Main can stay mounted while hidden, so browser tests must skip `[inert]`
  subtrees.
- Do not add menu routes to the external deep-link allowlist.

## Components and theme

Compose the stock shadcn components in `src/components/ui/` in domain
components. Keep route logic outside `ui/`. Do not add new primitives, icon
packages, or token aliases. Place pages in `FramedPage` or `MainPane` from
`src/components/page.tsx`. Use `src/components/dialog.tsx`, `confirm.tsx`, and
`icon-button.tsx` for focus, Escape, and Back behavior. `src/styles.css` owns
the semantic tokens.

For a PR that changes how the UI looks, run
`mise run dev:screenshots -- <out-dir> [<before-dir>]` on the base branch and
on the PR branch, and attach the `compare-<name>.png` files to the PR.

To update the shadcn foundation, review `components.json` and the stock
`b4XKfdbOnQ` (`base-luma`) preset, then run from `apps/web/`:

```sh
bunx --bun shadcn@latest apply b4XKfdbOnQ -y
bunx --bun shadcn@latest add button badge switch toggle-group dialog popover command tooltip skeleton input textarea label -y
bunx --bun shadcn@latest add ./theme/dex-teapot.json -y
```

Then restore `package.json`, `bun.lock`, and `src/lib/utils.ts`, and remove
the `shadcn/tailwind.css` import. Keep the code marked `dex:` in
`popover.tsx` and `command.tsx`. Put the `/* oxlint-disable */` header back at
the top of each `src/components/ui/` file, run `bunx --no-install vp fmt`, and
review the diff.
