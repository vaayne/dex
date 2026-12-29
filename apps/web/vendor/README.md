# Words no-math snapshot

Dex uses the official `escapeHtml` option from [Pierre PR 1328](https://github.com/pierrecomputer/pierre/pull/1328).
The private archive contains only the no-math entry point from
[commit c31665f42552237377efec6897d37cef8c83d812](https://github.com/pierrecomputer/pierre/tree/c31665f42552237377efec6897d37cef8c83d812/packages/words)
and its required files. The upstream monorepo needs workspace dependencies and does not ship its build output in Git.

The archive keeps the original TypeScript, Apache 2.0 license and third-party notices
(`package/LICENSE.md` and `package/NOTICE.md`). Dex supplies a private manifest and
extracts the module declaration from upstream `lib/wasm.d.ts`. Do not publish this archive.

## Verify the snapshot

From the repository root on Linux with GNU tar and gzip, run
`mise exec -- bash .mise/scripts/verify-words`. The script downloads the pinned source,
checks its SHA-256 and builds the Wasm module in a temporary directory with Bun 1.5.0,
the same commit's wat-tools source, binaryen 132.0.0 and wabt 1.0.39.
It checks the Wasm digest and compares the rebuilt archive byte for byte.
The archive SHA-256 is `fd95c222042c0d8764a1de86842626e147d97f7e93a6bf51623ace8ad3afde32`.
Normal frozen installs use the checked-in archive and its lockfile integrity hash.

## Return to the registry

When a stable `@pierre/words/no-math` release supports `escapeHtml` in both its
types and runtime, pin that package version and refresh the Bun lockfile.
Verify a clean frozen install, the Markdown regressions, Web checks, the production
build and browser coverage for literal HTML, code copying and footnotes.
Remove this archive, this note and the verification script in the same change.
