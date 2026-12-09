# Files and attachments

This document describes the bot artifacts directory, file results, channel
file delivery, and attachments.

## Artifacts and file delivery

An Artifact is a stable file deliverable of one Bot. It has an ID, a name, and
numbered Versions. [`internal/artifact`](../../internal/artifact/store.go)
owns the layout under `<data dir>/agents/<bot ID>/artifacts/`:

```text
<artifact UUIDv7>/artifact.json        name, creation time, legacy name
<artifact UUIDv7>/<n>/meta.json        file name, size, SHA-256, type, source
<artifact UUIDv7>/<n>/file/<name>      the bytes
```

There is no database table. A Version never changes after Dex commits it.
Dex writes a Version in `<bot>/.artifacts-staging/` on the same file system and
commits it with one rename, so a stop leaves no partial Version. Startup removes
abandoned staging entries. Unknown entries in `artifacts/` stay in place and do
not appear in the list. List and lookup scan Version metadata. If a Bot has tens
of thousands of Versions and the scan is slow, add a read-only index. The
directory stays the source of truth.

Three tools use Artifacts. They are available to Main, Web, Child, and
Automation sessions, and not to Dream sessions.

- `artifact_publish {path, artifactId?, name?}` copies a regular file of at most
  20 MiB from the Session workspace and returns `{id, version, name, size, url}`.
  With `artifactId`, the file becomes the next Version of that Artifact of this
  Bot. Without it, Dex uses the Artifact that the same Session published from the
  same path before. Otherwise Dex creates a new Artifact. Dex does not compare
  bytes, so a second publish always adds a Version.
- `artifact_list {sessionId?, query?, limit?}` lists the Artifacts of this Bot
  with the latest Version. It is read-only.
- `artifact_get {ref, version?}` copies a Version into the Session workspace
  under `uploads/` and returns the path. Dex stages the Upload to the Session's
  Runner. Outbound Machines have a 16 MiB staging limit. `ref` is an Artifact ID
  of this Bot or a fixed Version URL. A URL of another Bot works only for a
  Version that a direct child Session published, while that Bot is active. The
  URL is a locator, not a credential. ACP can use all three tools in eligible
  Sessions.

Edit the copy and publish it with `artifactId` to add the next Version.

Artifact routes keep the normal active-bot authorization:

- `GET /api/bots/{botId}/artifacts` lists Artifacts. `sessionId` filters the list
  to Artifacts with a Version published by that Session.
- `GET /api/bots/{botId}/artifacts/{id}/versions/{n}` and `.../latest` return bytes.
- `GET .../versions` lists Versions. `PATCH` on `.../artifacts/{id}` renames the
  Artifact and `DELETE` removes it with all Versions. Links by ID keep working
  after a rename.
- `POST .../versions/{n}/attach` copies a Version to an upload for a message.
- `GET .../artifacts/{name}` is the legacy single-segment URL. It returns Version 1
  of the Artifact that upgrade created from that file name, without a redirect.

Every byte response sets `X-Content-Type-Options: nosniff` and
`Content-Security-Policy: sandbox allow-scripts; connect-src 'none'; form-action 'none'`.
Only detected PNG, JPEG, GIF, and WebP bytes are inline; other files download.
Markdown is rendered as text by the client. HTML and SVG never run inline.
The Web dialog uses the Artifact ID for selection. The control stream
invalidates the list after changes.

Upgrade: at start, Dex moves each old flat file `artifacts/<name>` to an Artifact
with `legacyName` and Version 1. It stages the full Artifact, renames it into
place, and then removes the old file. A crash between the steps repeats safely.

Call `notify_user` with `content` and `path` to publish and send in one step.
Call it with `content`, `artifactId`, and `version` to send a Version that is
already published. Dex then reads the stored Version, so a later change of the
workspace file does not change what the user gets. A notice result has
`artifact: {id, version, url}`. A replay has no `artifact`. `notify_user` does
not take `publishOnly` any more. Use `artifact_publish`. Dex still runs a saved
call with `publishOnly` as a publish.

Child sessions and Automation runs publish and read Artifacts, but they cannot
send. A run bound to Main or a Web Session sees the full `notify_user` schema,
but Dex denies sends based on the stored input source. A child can report the
URL to its parent, even across Bots. The file stays in the child Bot's
Artifacts. Continue editing uses the current writable conversation, or creates a
Session for a read-only conversation.

### Delivery and recovery

Session returns an existing receipt first. Otherwise it checks the stored
source and the route before it publishes or reads the Version. It does that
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
