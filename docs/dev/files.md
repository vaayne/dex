# Files and attachments

This document describes the bot artifacts directory, file results, channel
file delivery, and attachments.

## Artifacts and file delivery

Each Bot lists the regular files directly under `<data dir>/agents/<bot ID>/artifacts/`.
The list uses file names, sizes, and modification times. It excludes links
and subdirectories.

The Bot menu item Artifacts opens the dialog. Rename and delete use filesystem operations in
that bot directory. Existing target names are conflicts, not silent replacements.
Bot API routes keep the normal active-bot authorization and rooted path checks.
Only detected PNG, JPEG, GIF, and WebP bytes are inline; other files download.
Markdown is rendered as text by the client. HTML and SVG never run inline.
The open panel polls every three seconds, including in background tabs, and
updates after mutations and session reconnect/completion. Selection uses the current
file name. Modification time refreshes previews when bytes change.

Call `notify_user` with `content` and `path` to send a message with a file.
`path` names a regular file of at most 20 MiB relative to the Session workspace.
Dex copies it to the Bot's artifact directory under its original name. An
existing name is a conflict. Artifact rename and delete do not change the
workspace source.

Call `notify_user` with `path` and `publishOnly: true` to get the artifact URL
without notifying the user or ending the turn. Child sessions and Automation
runs can only use this mode. A run bound to Main or a Web Session sees the full
schema, but Dex denies sends based on the stored input source.
A child can report the URL to its parent, even across Bots. The file stays in
the child Bot's Artifacts. Dream sessions have neither mode. Continue editing
uses the current writable conversation, or creates a Session for a read-only
conversation.

### Delivery and recovery

Session selects one authorized channel route for both the text and the file.
It passes the text and the published artifact to `internal/notify`. The app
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
deletes, or replaces the artifact. SQLite removes the snapshot when delivery
completes, fails, or is canceled. If a topic update replaces text that has not
been frozen for sending, it also cancels the pending attachment. If a snapshot
is missing, delivery fails. The sender never reopens an artifact by name.

A committed notification replay uses its original receipt. It does not copy
the file again or enqueue another notice. The artifact copy is separate from
the Outbox transaction. If enqueue fails or Dex stops before commit, the
artifact can remain in Artifacts. A retry can then fail with a name conflict.
The same conflict can occur if Dex stops after a publish-only copy and before
the tool result is saved. Remove the unused artifact or choose a new name.
A restart does not send a confirmed file again. A crash after Telegram accepts
the file but before its receipt commits can repeat the file.

Dex keeps `deliver_file` in the legacy default extension list because saved
PiG runs can inherit that list. The first idle admission removes the tool from
the Session's selection. Follow-ups admitted while a legacy run is active may
still see the tool until the next idle admission.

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
