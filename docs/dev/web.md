# Web client

## Routes and state

Use the [router](../../apps/web/src/main.tsx) for paths and redirects.
The [control stream](architecture.md#web-cache-updates) invalidates cached
data. The [engine](execution.md) owns transcript order across live updates
and history.

- Serialize Bot saves and read the latest Bot before each write. This keeps
  one editor from overwriting changes to other fields.
- Keep the revision from the start of a Task edit. On conflict, ask the
  Owner to load the current values.
- Keep native file shares in memory for the target Bot. Never put shared
  files in browser storage.
- Main can stay mounted while hidden. Browser tests must skip inert subtrees.
  Hidden Main and Board cards must not load [Artifact previews](files.md#artifacts-and-file-delivery).

## Embedded pane contract

With `DexEmbedded/1`, the native shell owns navigation around the Web pane.
Keep the Web pane mounted across native pages so drafts survive. Preserve
query parameters when the host and Web exchange routes.

- Send readiness after event listeners and the Bot list are ready. Repeat
  the handshake when Android supplies a page token.
- Report the current route, child Session title, and open overlays to the
  host. Back closes the top Web overlay before it changes the route.
- Use the [native bridge](../../apps/web/src/lib/native-host.ts) for host
  services. Follow the [native client contract](native-client.md#navigation-and-os-services)
  for route ownership, shortcuts, and platform capabilities.
