# Files and attachments

This document describes the Artifact store, file results, channel
file delivery, and attachments.

## Artifacts and file delivery

An Artifact is a stable file deliverable that Dex manages in one place for all
Bots. It has an ID, a name, and numbered Versions. It belongs to the Owner, not
to a Bot. [`internal/artifact`](../../internal/artifact/store.go) owns the layout
under `<data dir>/artifacts/`:

```text
<artifact UUIDv7>/artifact.json        name, legacy name
<artifact UUIDv7>/<n>/meta.json        file name, size, type, Bot, Session, request, source path, time
<artifact UUIDv7>/<n>/file/<name>      the bytes
.staging/                              unfinished changes
```

There is no database table. All access goes through one `os.Root` for that
directory, so no path or symlink leaves it. A Version never changes after Dex
commits it. Dex builds a new Artifact or Version in `.staging/` in the same
root and commits it with one rename, so a stop leaves no partial Version.
Startup removes only `.staging/`. Unknown entries in `artifacts/` stay in place
and do not appear in the list. A missing directory is an empty store. Opening one
Version reads only that Version. List, lookup, and old links scan `*/*/meta.json`.
If the scan is slow at tens of thousands of Versions, add a read-only index. The directory
stays the source of truth. Deleting or archiving a Bot keeps its Artifacts.

Three tools use Artifacts. They are available to Main, Web, Child, and
Automation sessions, and not to Dream sessions. Any Artifact is in reach of a
caller that passes the active input source and channel revocation checks. Bots
cannot rename or delete Artifacts.

- `artifact_publish {path, artifactId?}` copies a regular file of at most
  20 MiB from the working directory of the Session and returns
  `{id, version, name, size, url}`. The working directory is the Bot Workspace,
  or the project directory of the ACP grant. With `artifactId`, the file becomes
  the next Version of that Artifact. Without it, Dex uses the Artifact that the
  same Session published from the same path before. Otherwise Dex creates a new
  Artifact named like the file. Dex does not compare bytes, so a second publish
  always adds a Version.
- `artifact_list {botId?, sessionId?, limit?}` lists the latest Artifacts of all
  Bots. Each row names the Bot and Session of its latest Version. It is read-only.
- `artifact_get {id, version?}` copies a Version into the working directory of
  the Session under `uploads/` and returns the path relative to it. Dex stages the
  Upload to the Runner of the Session with the existing Runner file staging, and
  to the ACP project directory when that is the working directory. Outbound
  Machines have a 16 MiB staging limit. The Bot can open the path and pass it
  unchanged to `artifact_publish`.

Edit the copy and publish it with `artifactId` to add the next Version.

Artifact routes need the authenticated Owner:

- `GET /api/artifacts?botId=&sessionId=` lists Artifacts that have a Version from
  that Bot or Session. The list is empty when nothing is published.
- `GET /api/artifacts/{id}/versions/{n}` returns bytes. `GET .../versions` lists
  Versions with the Bot and Session of each.
- `PATCH` on `/api/artifacts/{id}` renames the Artifact and `DELETE` removes it
  with all Versions. Links by ID keep working after a rename.
- `GET /api/bots/{botId}/artifacts/{name}` is the legacy URL. It returns Version 1
  of the Artifact that upgrade created from that Bot and file name, with status
  200 and no redirect. The Bot ID is only a lookup key, so the link works after
  that Bot is archived.

Every byte response sets `X-Content-Type-Options: nosniff` and
`Content-Security-Policy: sandbox allow-scripts; connect-src 'none'; form-action 'none'`.
The sandbox gives the page an opaque origin, and `connect-src 'none'` blocks
fetch, XHR, and WebSocket calls from the page to the Dex API. It does not block
scripts, styles, or images from other origins.
Detected PNG, JPEG, GIF, and WebP bytes are inline. Files with the stored
extension `.html`, `.htm`, or `.svg` are also inline, as `text/html` and
`image/svg+xml`. Other files download. The sandbox header above is the
protection for HTML and SVG. Markdown is rendered as text by the client.
Limit: an HTML Artifact in a new tab shows under the Dex URL. Its script
cannot read Dex data, but it can draw a fake form and send typed text out
through an image request. To remove this risk, serve Artifact bytes from a
separate origin.

Task Detail lists the Version URLs of `artifact` entries as Deliverables. See
[Tasks](tasks.md).

The Chat header includes an Artifacts popover that lists Artifacts published in
the active Session, with an **All artifacts** link that opens `/b/$botId/artifacts`.
The Artifacts page lists all workspace Artifacts (with an optional Bot filter
when multiple Bots exist) in a master-detail layout on desktop and a drill-down
list on mobile. A selected Artifact shows its Version selector, newest first,
with time, Bot, and a link to the Session. The selected Version drives the
preview, Download, Quick Look, Reveal in Finder, and Continue editing. The
preview shows Markdown, `*.ui.json` Generative UI specs (rendered safely in-app
across Web and native clients with the Teapot Precision catalog), images
(including SVG, in `<img>`), and the first 256 KiB of plain-text and source
files. Web shows HTML in
`<iframe sandbox="allow-scripts" referrerPolicy="no-referrer">` with a `Source`
toggle and an `Open in new tab` link. Native hosts never frame Artifact HTML;
they offer `Source` inspection alongside Quick Look or Save. The
reason: a native host injects its bridge into frames (Android `dexLocal` needs
no token), and the CSP sandbox does not remove an injected object. The page uses
the Artifact ID (and optional `version` search param) for selection. The control
stream invalidates the list after changes.

The transcript shows one compact card for each Version that an
`artifact_publish` or native `notify_user` call returned. The card has the
file-type icon, file name, `v{n}`, an in-app `Open` link to
`/b/$botId/artifacts?artifact={id}&version={n}`, and a direct Download action.
It stays visible when the step run is folded and in a silent System Turn.

In Web chat, an HTML card offers a collapsed preview of that fixed Version.
Opening the preview reads up to 512 KiB and runs the page in a sandboxed frame
separate from the Dex page. It can run scripts and make network requests under
the browser's normal cross-origin rules. Use absolute URLs for external
resources, or set an external base URL in the HTML; relative URLs do not
resolve against Dex. The sandbox does not add authentication to a Dex server
that runs without an access token. The preview does not change the original
file or the Artifacts page preview. The same card is available in authenticated
remote chat on supported Apple clients. Apple local workspaces, anonymous
connections, Android, and older clients keep Open and Download only.

Upgrade: at start, Dex reads each old directory `<data dir>/agents/<bot>/artifacts/`.
For each flat file it stages a full Artifact with the file as Version 1, the Bot
ID, and `legacyName`, renames it into place, and then removes the old file. If
Dex stops after the rename, the next start finds the committed Version 1 with that
Bot and `legacyName` and only removes the old file. No old directory means
nothing to do. Any other upgrade error stops startup and keeps the old files.
An installed native app from before this change cannot use the new routes.
Upgrade it together with the server.

Call `notify_user` with `content` and optionally `path` to send a notice and
publish its file in one step. A notice result has `artifact: {id, version, url}`.
A replay has no `artifact`. `notify_user` does not take `publishOnly`. A saved
call with `publishOnly` gets a tool error, and the model uses `artifact_publish`.
Dex cannot send an earlier Version with `notify_user`.

Child sessions and Automation runs publish and read Artifacts, but they cannot
send. A run bound to Main or a Web Session sees the full `notify_user` schema,
but Dex denies sends based on the stored input source. A child can report the
URL to its parent. Continue editing uses the current writable conversation, or
creates a Session for a read-only conversation.

### Delivery and recovery

Session returns an existing receipt first. Otherwise it checks the stored
source and the route before it publishes the file. It does that
file work outside the transaction, then checks the source and route again when
it enqueues the notice. It passes the text and exact bytes to `internal/notify`.
The app
selects the channel's notice format from the peer. This step uses artifact
metadata only and does not need a running channel bot. Telegram requests a
native attachment for a nonempty file. For an empty Telegram file, Feishu, and
WeChat, the notice directs the user to Dex Artifacts and gives a Dex-relative
reference. Dex has no trusted public base URL for external notices. The queue
puts a download link in Web notices. The channel sender still uses the
adapter's `Parts` to render text and `Send` to deliver text and files.

A native attachment and its message have separate Outbox rows and platform
receipts. Dex queues both in one transaction, with the same route and delivery
time. `outbox_files` holds the bytes, with at most ten pending snapshots per
input and 20 MiB per file. A snapshot does not change when a user renames,
deletes the Artifact, or adds a Version. SQLite removes the snapshot when delivery
completes, fails, or is canceled. If a topic update replaces text that has not
been frozen for sending, it also cancels the pending attachment. If a snapshot
is missing, delivery fails. The sender never reopens an Artifact.

A committed notification replay uses its original receipt. It does not publish
the file again or enqueue another notice. Publishing is separate from the Outbox
transaction. If enqueue fails or Dex stops after publication and before the
transaction commits, the Version can stay in Artifacts. A retry with `path`
can add another Version.
A restart does not send a confirmed file again. A crash after Telegram accepts
the file but before its receipt commits can repeat the file.

Dex no longer registers `deliver_file`. Use `artifact_publish` to publish files
and `notify_user` to send them. Before upgrading, wait for any turn that uses the
old tool to end. Saved Sessions can continue after the upgrade. Dex still settles
and cleans up file snapshots that were already staged.

### Telegram

Telegram sends valid PNG and JPEG results as photos when they meet the photo limits:
at most 10 MiB, width plus height at most 10,000, and aspect ratio at most 20.
Other files use documents. A definitive photo rejection can fall back to a document
with the same bytes. Network failures are retried without an immediate fallback.

Each Telegram input stores the sender and public bot account ID. Unpairing fails pending deliveries and removes their byte snapshots. A later pairing does not revive the failed deliveries. Flood control keeps the account cooldown and Outbox retry time across restart.

See [Telegram input](channels.md#telegram) for accepted media, quotes, and
optional audio transcription.

Explicit file results use native MP3/M4A audio, Opus voice, MP4 video and GIF animation
methods when the detected container supports that route. A definitive media rejection
falls back to a document with the original bytes. The platform still checks the codec;
container routing does not prove that a real Telegram service can decode the file.

Album members commit their upload references to `telegram_album_members` before
polling ACK. Collection closes after 800 ms without a new member, at three seconds,
or at ten files. The session service freezes membership before it creates the normal
business input. Later members form an explicit continuation instead of changing a
submitted payload. A restart restores collection and sealed batches from SQLite;
raw member source keys resolve to the same stored input without downloading again.
Captions keep their text for Question matching. Album captions are input data, not
shared commands, even when a caption is `/clear` or `/stop`.

These rows track collection and upload ownership.
After a business receipt owns the files, their temporary input JSON is removed;
source aliases remain for replay detection. Native admission and reconciliation
still use the existing submission path. The receipt transaction checks that the
batch is still sealed. Stop, Clear, authorization revocation and bot archive can
discard unsubmitted batches without deleting files owned by an existing input.
An interrupted cleanup retries from the retained references. Rejected files use
the existing attachment error reply and do not enter the native album.

## Attachments

1. The browser sends each file as `POST /api/bots/{botId}/uploads` (multipart, one file,
   at most 20 MiB). [`upload.Store`](../../internal/upload/upload.go) writes
   it to `workspace/uploads/<UUIDv7>/<name>` and returns its ID, name, size,
   type (from the content) and workspace path. The directory is the only
   record of an upload.
2. A message carries at most 10 upload IDs. Control checks each ID and stores
   the attachments as JSON with the submission, so a replay sends the same
   list.
3. The engine gives the model the text and then `Attached files:` with one
   workspace path per line. The model reads a file with the read tool, which
   also prepares images for a model with image input. The `dex.user` entry
   keeps the attachments, so the transcript shows the files and the text
   without the list.
4. `GET /api/bots/{botId}/uploads/{uploadId}` serves the file. Only PNG,
   JPEG, GIF, and WebP are inline. Other files use `application/octet-stream`
   and `Content-Disposition: attachment`. Responses set `nosniff`.

Upload IDs must be canonical UUIDs. Names cannot contain path separators or
control characters and may use at most 255 bytes. Removing a composer
attachment does not delete the upload. Bot tools can change or delete files
in the workspace; the transcript can then show changed content or a broken link.
