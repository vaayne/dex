# Email Plugin (`mail`)

This directory contains a standalone Dex plugin package for Gmail-backed email sync plus its offline tests and a temporary-Dex host test. It does not change built-in plugin registration or host code.

## Package layout

- Install-only package: `plugins/email/mail/`
  - Entry: `plugins/email/mail/index.ts`
  - Implementation: `plugins/email/mail/lib/*.ts`
- Tests: `plugins/email/test/`
- This guide: `plugins/email/README.md`

Dex reserves the plugin name `email`, so the manifest name is `mail`. Tools are `mail_search`, `mail_read`, `mail_send`, and `mail_reply`.

## Install and configure

1. In **Integrations → Plugins → Add Plugin**, choose the `plugins/email/mail/` directory. Upload or install only `index.ts` and `lib/*.ts` from that directory. Uploading a package with the same manifest updates the shared installed copy.
2. Enable `mail` in **Integrations → Plugins**.
3. Add one Event subscription per Gmail account for the Bot that should receive notifications:

```json
{
  "plugin": "mail",
  "botId": "<subscription bot ID>",
  "name": "Work Gmail",
  "enabled": false,
  "config": {
    "account": "user@example.com",
    "notify": false
  }
}
```

4. Set the subscription secret `gmailAccessToken` with `PUT /api/settings/events/{subscriptionId}/secrets/gmailAccessToken` and body `{"value": "<OAuth access token>"}`. Create the token in the settings UI or Vault. Do not put secrets in files, logs, or command lines.
5. Update the subscription to `enabled: true`. The Events module owns the credential reference; the Tools module declares no secrets and no network permissions.

### Web tool grants

Dex's Tools and Manage Plugin pages can default to sharing tools with all current and future Bots; an install API request controls initial grants. This package's HTTP install test omits `toolScope`, so a new install starts with no tool grants. Adding or enabling an Event subscription does not grant tools. When installing from the Web UI, do not treat the default shared selection as a grant limited to the subscription Bot: choose the intended single Bot, or install with no grants and select tools per Bot under **Integrations**. Even with a grant, these tools refuse while the host lacks a trusted call scope.

### Subscription options

- `account`: Required Gmail address. Every poll checks `users/me/profile`; a changed account or a credential for another account fails before writes. Changing accounts requires a new subscription.
- `notify`: Optional boolean, default `false`. When off, the subscription still syncs and advances its cursor but returns no events. When on, qualifying new messages produce `email.received` events. Initial baseline and rebuild are always silent.
- Notifications route to the subscription's own Bot in `realtime` processing mode. Custom Plugins cannot set `notifyBotId`; Dex rejects that field for this package. Use separate subscriptions for separate accounts or Bots.

### Notification filter

All matching messages continue to be stored locally, including drafts, sent copies, spam, and trash. Event delivery filters on Gmail `labelIds`:

- Suppress `DRAFT`, `SPAM`, and `TRASH`.
- Suppress a message carrying `SENT` without `INBOX` (outbound-only copy).
- Keep a message carrying both `SENT` and `INBOX` (self-addressed mail).

Event links locate the bound account with `https://mail.google.com/mail/u/?authuser=<subscription account>#all/<messageId>` instead of a fixed `/u/0/` account slot.

## Sync and storage

The Event module requires `fetch` permission only for `GET https://gmail.googleapis.com` and fixes requests under `https://gmail.googleapis.com/gmail/v1/users/me`.

1. Initial baseline: read `profile` for the address and `historyId`, page through `messages.list` (20 IDs per request) with `messages.get`, store metadata and body, then read `history.list` from the baseline history ID to include messages that arrived during paging. The baseline stays silent.
2. Incremental sync: paginate `history.list` for `messagesAdded` and `messagesDeleted`. One history page can contain many messages. A plugin poll page processes at most 20 message fetches, 200 work items, and 100 Events; the cursor keeps the page token and in-page `skip`, and advances `historyId` only after the page completes.
3. Failures: a 404 for one `messages.get` removes or skips that message. Only a `history.list` 404 starts a silent rebuild in a new cache namespace. Transient HTTP, network, or a response over Dex's 2 MiB `dex.fetch` limit fails the page without saving the cursor; the next poll retries. If the cache write succeeds but the host event/cursor transaction fails, replay from the committed history page emits the same stable change key (`mail:<messageId>`) once.
4. Cache layout: `plugin-data/mail/<namespace>/meta/<id>.json` stores metadata. Body text is split into chunks of at most 100,000 Unicode code points at `plugin-data/mail/<namespace>/body/<id>/<digest>/<n>.txt`, below the host's 1 MiB file-read limit. Each subscription gets a random UUID namespace stored with its cursor.
5. Mail content and headers are untrusted data. Event titles clip at 200 characters and summaries at 2,000. Search and read results wrap data in `untrustedData`. Logs contain no message bodies, subjects, requests, or credentials; only safe status values and save-state messages.
6. Limits: the host's 2 MiB response limit can block a history page containing an oversized message. The page stays unsaved and logs a safe failure instead of dropping the message. Attachments are not stored; HTML is reduced to plain text. Search scans cached metadata and bodies without a separate index.

## Tools and sending boundary

The installed package's four Tools always refuse before reading the cache or touching the network. Current Dex host APIs do not give Plugin Tools a trusted per-call Bot, active subscription, account binding, credential revision, or revocation scope; the Tools configuration is also shared across Bots. Adding a `botId` field would not be enough. Consequently:

- Positive Agent and Automation search/read mail is not available in the installed package and returns unavailable.
- Real sending and replies are not available and return unavailable.
- Deleting a subscription or revoking a grant does not remove plugin cache files in the current host. The tools still refuse and do not leak old cache, but the Owner-facing `plugin_data_*` tools can inspect those files; uninstalling the plugin clears plugin data. Rebuilds and new subscriptions use new namespaces and do not read old data.
- The preview endpoint forbids cache writes, so this package's poll preview fails safely. Test sync through real polling.
- OAuth refresh does not exist: `gmailAccessToken` is a static Vault string. An expired token fails with 401 and keeps the cursor. The Owner must update it.

Shared search/read and MIME/send logic lives in `lib/cache.ts`, `lib/mime.ts`, and `lib/send.ts`. Only isolated tests pass a synthetic trusted scope or confirmation. `sendWithConfirmation` is disabled by default, requires separate `host.sendEnabled`, binds the exact account, recipients, subject, body, thread ID, and reply headers in a single-use confirmation, and does not retry an unknown delivery outcome. The installed package exposes no enable switch.

## Host gaps and minimal changes

1. **Tool scope**: pass a trusted call context (Bot, active enabled subscription ID, account binding, credential revision) to Plugin Tools and re-check grant, deletion, and credential changes before returning content.
2. **Credential lifecycle**: let the host manage Gmail OAuth refresh/rotation per subscription and invalidate old grants/cache on credential changes.
3. **Send authorization**: add a separate send grant, per-message Owner confirmation binding the final account, all recipients, final MIME/body, and reply target; make confirmations single-use, expiring, and replay-safe; track unknown outcomes; grant the Tools module a minimal `POST` fetch permission for the Gmail send endpoint.
4. **Cache lifecycle**: purge or isolate a subscription's namespace on delete or revoke, with an API for per-subscription cleanup.

## Tests

Offline Bun tests use an in-memory `dex.fs` adapter and synthetic scopes/capture:

```sh
mise exec -- bun test plugins/email/test/cache.test.mjs plugins/email/test/mime-send.test.mjs plugins/email/test/plugin.test.mjs
```

The temporary-Dex host test uses the real `app.Start` host, SQLite, Vault, plugin host, HTTP API, Event Session, and polling. It installs from `plugins/email/mail/` over HTTP, checks stored source bytes equal the local files, routes only the fixed `https://gmail.googleapis.com` origin to a local synthetic Gmail server, and verifies the cache, notifications, permissions, revocation, sync recovery, label filtering, and zero Gmail send requests. `PluginHTTPClient` is a host test hook, not production behavior. Test cases run sequentially because the host plugin VM budget is process-wide.

```sh
go test ./plugins/email/test -count=1
go test -race ./plugins/email/test -count=1
```
