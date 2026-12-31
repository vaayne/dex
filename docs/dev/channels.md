# Channels

This document describes the channel adapters and how they share delivery.

## Capabilities

The [root `channel` package](../../internal/channel/contract.go) defines the transport
contract and frozen delivery values. It depends only on the Go standard library.
Each adapter implements `Bot` and defines its own inbound interface. The manager
uses these optional capabilities:

- `Reactor`: Telegram and Feishu can show status on incoming messages. The app
  binds their reaction authorizers. Without an authorizer, the manager sends no
  reactions for that platform.
- `WebhookReceiver`: Telegram and Feishu can receive HTTP callbacks. A nil
  `InboundWebhook` result means webhooks are off for the current configuration.
- `InboundWaker`: Telegram can wake its album collector. The manager calls
  `WakeInbound` under a lock, so it must not block.

## Telegram

[`telegram.Bot`](../../internal/channel/telegram/telegram.go) is on when the settings
have a bot token. By default, it reads messages with `getUpdates` long polling,
so dex needs no public URL. To use webhooks, see [Inbound webhooks](#inbound-webhooks).
The [Telegram setup service](../../internal/channel/telegram/setup.go) owns saved
settings, pairing codes, and managed setup. The app connects it to the runtime.

- Paired private chats share Main. The adapter accepts messages, edits, and
  callbacks only from private chats. A token with no allowed user waits for pairing.
- The Telegram channel page creates a link with the bot username from `getMe` and a
  random code. The code expires after 10 minutes. `telegram_settings` stores
  the code and expiry. Pairing is available only while the allowlist is empty. One atomic SQLite
  update sets the owner as the only allowed user and clears the code.
  Invalid or expired codes create no user or session. A new link or settings
  change cancels the previous code. Manual user-ID entry remains available.
  An allowed user who repeats a pairing command receives an already-paired
  reply, including after a lost acknowledgement or restart.
- Managed setup uses one dedicated manager bot per Dex server. The owner sets
  its token on the Telegram channel page. The manager cannot also be a channel
  bot and must have no other poller or webhook. SQLite stores its credential
  reference. Dex checks `getMe.can_manage_bots` before it offers setup and again
  when setup starts. It polls for `message` and `managed_bot` updates. A change
  to the manager cancels pending setups without changing saved channels.
- A managed setup lasts 10 minutes. The owner taps Start in the manager's
  private chat through a one-time link. Dex records that sender as the owner
  and then shows the official `t.me/newbot` link. Telegram sends no setup ID
  in `managed_bot`, so Dex matches `user.id` and the exact random bot username.
  The owner can change the display name. A different username does not connect.
- SQLite binds the new `bot.id` to one setup. Dex calls `getManagedBotToken` and
  checks the returned token with `getMe`. It commits the encrypted token
  with the channel and setup state in one transaction. Duplicate
  updates for a finished setup do not fetch the token again. The replacement
  keeps the saved transport and webhook settings. Before reusing a webhook URL
  and secret, Dex stops the old receiver and removes its registration. If removal
  or the local commit fails, Dex restarts the saved receiver only if the bot is
  still active. A canceled, expired, or failed setup does not change saved
  settings. A manual save cancels the pending setup. Only a confirmed setup
  starts the channel with the new bot and
  its verified owner as sole sender.
  A crash before the SQLite commit can leave an unused encrypted credential.
- The bot registers `/menu`, `/status`, `/settings`, `/sessions`, `/workflows`,
  `/question`, `/clear`, `/stop`, `/feedback`, and `/help` with `setMyCommands`.
  The channel manager owns command execution and deduplication.
- Each update has a stable source key: `telegram:<bot id>:<update id>`.
  A repeated update does not create another submission. An edited message creates
  a new correction input. It does not replace the earlier input or undo its actions.
  Reply, quote, and forward context cannot change sender authorization. Attachments
  and forwarded or edited command text do not execute session controls. Feedback
  discards captions and forwarded text from its draft.
- Each text part uses a Rich Message. Headings, lists, quotes, and tables use native
  blocks. Tables with more than 20 columns use labeled paragraphs. Dex limits
  a message to 32,768 characters, 500 blocks, and 16 levels. It escapes raw HTML
  and removes invalid XML characters. Markdown images keep linked alt text and
  do not fetch remote media. Temporary errors retry the frozen part.
- Telegram refreshes native typing status every 4 seconds while an input is pending. `options.typing` can turn it off. Telegram does not send drafts or edit temporary answer messages. `options.silent` applies to new text and media. `options.reactions` is on by default for private chats.
- Incoming rich messages keep bounded text from paragraphs, inline formatting,
  tables and nested blocks. The iterative reader caps text at 65536 characters,
  work at 20000 steps and JSON nesting at 64; a limit adds an explicit note.
  Rich input has a content label so embedded slash commands stay text. It does
  not fetch embedded media. Full rich quote fidelity is not implemented.
- Photos use the largest size. Documents, photos, voice, audio, video, video notes,
  animations, and stickers pass through `upload.Store`, with a 20 MiB limit.
  Captions become message text. The bot and web transcript use the same upload
  record. Location, contact, and poll inputs keep their available fields as text.
  Quoted files are not downloaded. Media bytes alone do not prove that a model
  can understand their content.
- The Telegram policy stores each album member in its own write transaction.
  It takes the SQLite writer before checking the global source, the member
  receipt, and the current bot and sender grant. Polling can advance and the
  webhook worker can finish the row after the member commits.
- The Telegram transport wakes an independent collector. The policy seals
  members in receive order after 800 ms of silence, after 3 s from the first
  member, or when 10 files are ready, whichever comes first. Later members
  form a separate input with a continuation note. Only a committed Session
  receipt transfers ownership to the input. Native admission can come later.
  See [file delivery and albums](files.md#telegram) for replay and outgoing
  file snapshots.
- Transcription is off by default. `options.stt` requires a saved custom
  provider, an audio model, and consent to send audio. The provider must have
  an explicit base URL and support OpenAI-compatible `/audio/transcriptions`.
  Its chat model does not prove audio support. Provider credentials use the catalog
  resolver; explicit `op://` provider keys use the configured 1Password CLI and
  stay references in storage. Channel settings contain no second API key. HTTPS is required except
  for loopback HTTP. Redirects, provider fallback, and automatic provider retries
  are disabled. Audio can leave the host and can incur provider charges.
- Transcription defaults to 30 seconds per request, 20 MiB per input, and
  300 seconds of Telegram-reported duration. The response limit is the smaller
  of 64 KiB and the configured byte limit. Dex does not decode the audio to
  verify duration. The Telegram policy commits an `stt:<source>` claim in
  `telegram_effects` before it calls the provider outside the transaction.
  The claim owns the staged upload but does not acknowledge the source. The
  policy clears the staged reference after a business or album receipt owns
  the upload. Recovery uses a saved transcript and marks an interrupted call
  as unknown without sending it again. Empty, failed, or unknown transcription
  keeps the original audio and an explicit note.
- Polling checks the token through `getUpdates`. A transient startup failure
  does not stop the bot. Poll errors and recovery update runtime status in
  bot settings. Tokens do not appear in status reasons.
- Pairing and attachment-rejection replies skip permanent 400/403 failures
  so later updates can proceed. Transient failures leave the update for retry.
  A failed input attempt removes its new uploads when no stored receipt owns
  them. An uncertain receipt lookup keeps the files.

### Private controls

Telegram `/menu`, `/status`, `/settings`, `/sessions`, `/question` and
`/workflows` use Main. The session list shows the bot's direct child sessions.
`/run <child ID> [message]` queues another parent-owned turn in a saved child.
Only the Telegram sender who started the child can resume it.

Inline buttons carry a 96-bit HMAC reference signed with the current bot token. An immutable
server row binds the actor, account, private chat, confirmed message, conversation,
native ID, context-reset receipt, object, action and a 15-minute expiry. The claim
transaction checks current authority and consumes the nonce with its durable command intent.
The Telegram policy checks the stored command before dispatch. Session calls the
same check under its own SQLite writer before it stores an answer, Stop, Clear,
or child turn. The check covers the current grant, expiry, actor, confirmed
message, object, execution ID, and context revision. A definite 400 or 403
rejection of the final `answerCallbackQuery` does not hold the polling offset; network, 5xx
and 429 errors retry the same update, and the consumed nonce cannot queue a second intent.
Clear does not change the native conversation ID, so callbacks also bind the latest
`context_reset` receipt. Replays cannot queue another action. A matching actor's rejected grant cancels its
button permanently. Command parts and button labels stay frozen across delivery retries.
Message delivery stays at least once; only the bound confirmed remote message accepts its
buttons. A stale Question button cannot become ordinary model input.

## Inbound webhooks

Webhooks are optional for Telegram and Feishu/Lark. Existing installations do
not need a public listener. Set the transport separately for each bot's channel
through its authenticated settings API. If a request omits `transport`, dex
keeps the saved transport for the same platform account. The Channels page can
still update the other settings without changing the transport.

### HTTPS and reverse proxy

Keep dex on its private address (default `127.0.0.1:8787`). Use a public DNS
name and a TLS reverse proxy with a trusted certificate. Expose only the
needed callback paths. This example does not expose the admin API. To serve the
admin API over HTTPS, follow the [authenticated HTTPS setup](../../README.md#deploy-an-https-entry-point). For example, for the `default` bot, a Caddy site can
use these rules:

```caddyfile
hooks.example.net {
    @channelHooks path /hooks/channels/telegram/default /hooks/channels/feishu/default
    handle @channelHooks {
        reverse_proxy 127.0.0.1:8787
    }
    handle {
        respond 404
    }
}
```

Replace `default` with the target bot ID. Remove paths for channels you do
not use. Forward the POST body and provider headers without changes. Do not
require the dex access token on callback paths. Dex authenticates those requests
with the platform credentials. Do not log callback bodies, security headers,
or settings requests. Allow callback bodies up to 4 MiB, the dex limit. Feishu
allows 3 seconds for the response. Do not add a proxy authentication redirect
or wait for a bot result.

### Telegram setup and rollback

1. Configure the public HTTPS route. Use port 443 with a trusted certificate.
   Telegram also lists ports 80, 88, and 8443 for webhooks. Dex does not upload
   a self-signed certificate.
2. Send `PUT /api/bots/{botId}/channels/telegram` with the following fields.
   Keep the current `allowedUsers` list. An empty `token` keeps the saved bot
   token. Generate a random `secretToken` that meets the
   [Bot API requirements](https://core.telegram.org/bots/api#setwebhook).

   ```json
   {
     "token": "",
     "allowedUsers": [123456789],
     "transport": "webhook",
     "webhook": {
       "url": "https://hooks.example.net/hooks/channels/telegram/default",
       "secretToken": "REPLACE_WITH_A_RANDOM_SECRET"
     }
   }
   ```

3. Check the Telegram runtime status and send a message from an allowed user.
   Dex stops polling before it registers the callback with `setWebhook`. The
   settings response confirms the saved configuration. The runtime retries
   registration on failure and registers again on restart. It checks
   `X-Telegram-Bot-Api-Secret-Token` on each POST.

To roll back, send the same settings request with `"transport": "polling"`
and omit `webhook`. Dex stops the HTTP receiver and calls `deleteWebhook`
before it saves the change and starts polling. If Telegram does not confirm
teardown, the request fails and dex restores the webhook receiver. If the
outcome is uncertain, check `getWebhookInfo` and retry the settings change.
When you remove a webhook-enabled Telegram integration, dex also deregisters
it. A normal process stop leaves the registration in place for restart.

Both registration and teardown use `drop_pending_updates: false`. Dex requests
one callback connection to limit concurrent delivery. Retries can still arrive
out of order. Telegram
keeps undelivered updates for at most 24 hours and limits webhook delivery
attempts. A switch does not replay updates that Telegram already confirmed or
expired. If another client registered the bot before dex owned it, remove that
registration without dropping updates before you start dex in polling mode.

### Feishu and Lark setup and rollback

1. In the platform's developer console, open **Events & Callbacks** for the
   app. Copy its Verification Token. If you set an Encrypt Key, copy that key
   as well. Use the same security settings on both sides. Prefer encryption
   because the token is in the body of unencrypted events.
2. Send `PUT /api/bots/{botId}/channels/feishu`. Keep the app ID and
   brand (`feishu` or `lark`). An empty `appSecret` keeps the secret for the
   same app. Use `"transport": "webhook"` and
   `"webhook": {"verificationToken": "REPLACE_WITH_PLATFORM_TOKEN"}`.
   Include `encryptKey` in `webhook` only if the platform uses one. Dex stops
   the WebSocket when it applies this configuration.
3. In **Event Subscriptions**, select the option that sends events to your
   server. Use `https://hooks.example.net/hooks/channels/feishu/default` as
   the Request URL. Keep the `im.message.receive_v1` subscription. Save the
   settings and release the app version if the console requires it. Dex
   answers the platform's `challenge` only after it verifies the token. With
   an Encrypt Key, the challenge must also be encrypted. Event requests in
   this mode must have a valid `X-Lark-Signature`. Dex uses the Lark SDK for
   signature calculation and decryption.

To roll back, send the settings request with `"transport": "websocket"`
and omit `webhook`. Dex closes the HTTP receiver and starts the WebSocket
receiver after it drains accepted events. In the developer console, switch
**Event Subscriptions** to persistent connection and remove the developer
server URL. Save and release the change as required. Dex does not change the
Feishu or Lark console on your behalf. If you remove the integration, also
remove its webhook in the console.

Schedule the switch during low traffic. Feishu retries a failed event up to
four times, at intervals of 15 seconds, 5 minutes, 1 hour, and 6 hours. The
platform does not promise to replay those events across subscription mode
changes. Check the platform's event logs after a switch. See the
[Feishu event overview](https://open.feishu.cn/document/server-docs/event-subscription-guide/overview).

### Intake and recovery

Dex commits each authenticated event to `channel_webhook_queue` in
`control.sqlite` before it returns HTTP 200. A failed commit gets HTTP 503.
The ACK does not wait for message processing, downloads, or bot execution.
Telegram uses the bot ID and update ID. Feishu uses the app ID and
`header.event_id`. The unique key also includes the platform. Valid retries
within the deduplication window get HTTP 200 without adding another item, even
after a restart. A URL verification challenge does not enter the queue.

One worker per integration processes committed events in intake order. The
worker calls the same receive function as polling or WebSocket. The current
sender grants, pairing, and routing rules still apply. A transient failure can
delay later events. On success, dex clears the payload. A background job runs at
startup and every hour. It prunes handled IDs more than 7 days and 5 minutes
after intake. This covers both platforms' retry windows and Feishu's clock skew.
The job never prunes pending events.

Feishu webhook events can be at most 7 days old or 5 minutes ahead of the
host clock. Dex checks the signed request timestamp in encrypted mode and also
checks `header.create_time` when present. Token-only mode requires
`header.create_time`. For Telegram, the secret header is the security boundary. Dex cannot use the update timestamp to reject replays
once the deduplication record expires. Keep the secret private and rotate it
if exposed.

The Webhook Queue recovers accepted events without platform replay
after restart. The default transport drains the existing queue before it starts
receiving from the platform. It skips events already processed from the queue
when the platform sends the same event ID again. Pending payloads stay bound to the bot that
accepted them and are not transferred when credentials move to another bot.
Back up and restrict access to `control.sqlite`: it can contain pending
message bodies and channel credentials.

## Shared channels

### Select a Main

Open a Bot's channel settings. Choose **Bot Main** or a **Project Main**
before you connect an account. Each Bot has one slot for Telegram, one for
Feishu, and one for WeChat. Each slot has one destination. Several slots can
use the same Project. Two accounts on the same platform need two Bots with
free slots. The Bot owns the credentials, pairing, and runtime. The Project
uses its own Main session ID, even when two Projects share the Coordinator.

If you deleted the Dex and Cherry Bots, use a remaining Bot with a free slot.
For example, select Dex for Telegram and Cherry for Feishu. Enter the Telegram
token and pair again. Register the Feishu app or enter its credentials and
pair again. For WeChat, select the Project before you scan the login code.
You do not need a Bot with the Project name. Do not replace an occupied slot.
Deletion removes the Bot's settings. Dex cannot recover deleted credentials.
The default Bot and the Coordinator cannot be deleted. Active work or
scheduled Automations can also block deletion of other Bots.
Move the destination to Bot Main before you remove a referenced Project.
The database prevents deletion of a referenced Main.

Use `PUT /api/bots/{botId}/channels` with `platform` and `targetSessionId`.
GET returns `botMainSessionId` and the selected `targetSessionIds` by platform.
Use the Bot's own Main ID or a Project's `mainSessionId`. Dex checks the
Session before it saves the binding and again before delivery. Each binding
stores the owner Bot ID, platform, Session ID and version. The upgrade sets
existing slots to Bot Main at version zero. If the Bot has no Main yet,
Dex fills only unbound slots when it creates Main.
A switch preserves credentials and existing pairings. It clears unused
Telegram and Feishu pairing codes in the same transaction. Request a new
code even if you switch back. The switch also invalidates pending setup,
old source receipts, open channel questions, and pending deliveries for that
slot. The adapter records the binding version before it downloads media.
The sender checks the version, Main, and current pairing before each part,
including retries. A switch cannot recall a part that the platform accepted.
An invalid Project blocks delivery. It cannot redirect input to Bot Main.
Dex hashes the platform, external account ID and message or update ID together.
After Bot deletion, the receipt keeps only this digest, the platform and the
binding version. Dex removes the Bot reference and the WeChat runtime.
A new login skips recorded inputs before it saves a WeChat reply token.
A different account can use the same message ID.

On upgrade, Dex creates these receipts from existing Telegram, Feishu and
WeChat submissions and commands. It also checks Telegram album members and
speech inputs. If a Bot was deleted before the upgrade and no source records
remain, Dex cannot recognize those old messages when the platform sends
them again.

A direct reply uses the original account and peer. For notifications, Dex
limits the search to the selected Main. An explicit destination must match
one paired address. Without a destination, Dex uses the latest source.
If the Main has no source, exactly one primary address must match.
For a Web notice with external delivery, the session Bot owns the timeline
entry. The Bot with the paired account owns the external delivery.
A Task question wakes the assigned Bot Main. The wake alone sends no
channel message. The assigned Bot Main can call `notify_user` within its
own scope. A Project Task session can send a notice to the Project channel.

After you return to Bot Main, a child can ask questions through its parent,
even if another Bot runs the child. Dex checks the original sender, account,
and binding version before it accepts an answer.
Use the Web session for Project controls. Bot commands cannot control a
Project through its shared Coordinator.

The app creates one Manager for each active Bot. The Manager runs that Bot's
configured channels. Shutdown stops all Managers before the database closes.
Uploads use the Bot's workspace. Session notifications
wake all Managers; each Manager reads only its bot's replies and commands. This fan-out
is a limit: route notifications by bot if wakeups become costly.

Channel settings use `bot_id` as their primary key. Telegram bot IDs, WeChat bot IDs,
and Feishu app IDs cannot be assigned to multiple bots. A duplicate returns 409 and names the
bot that owns the credential. QR login and registration sessions are also per bot.
WeChat runtime state is keyed by bot ID and owner.

The app shares one channel settings lock across all bots and platforms.
[`pairing.Service`](../../internal/channel/pairing/channels.go) combines the
platform settings views and owns approvals, notification targets, and channel
stop after Bot deletion. Each platform owns its credentials and setup state.

The question receipt commits the Bot deletion before the app stops its
channels. The app holds the settings lock while it stops the runtimes, cancels
Feishu registration, and invalidates WeChat login. An in-flight save or pairing
must still find the Bot under the SQLite writer before it can change state.

[`delivery.Manager`](../../internal/channel/delivery/manager.go) owns bot lifetime,
commands, and reply delivery. Settings changes stop the old bot
before they start its replacement. Settings expose runtime status: `off`,
`running`, `error` with a reason, or `needs_login`.

The app passes the manager to Feishu and WeChat. For Telegram, the app
combines the manager with the [Telegram policy](../../internal/channel/telegram/policy/)
and registers that policy with the manager. Feishu and WeChat do not register
a policy. The delivery package and the Telegram policy do not import each other.
The policy owns Telegram command rules, buttons, callback claims, album member
and seal transactions, speech claims, upload cleanup, file queueing, and queued
reaction acknowledgements. Telegram rich text,
buttons, and files keep their shared frozen encoding. The Telegram transport
owns receive, wake, flush, and the wire format. The Telegram policy can use
the transport's sealed `Album` type.
The transport does not import the policy. Only the app imports the policy.
Outside the channel tree, only app, server, and generated API code can import
platform packages. Inside that tree, pairing can import platforms. Platform
packages do not import each other. Bot and Session do not depend on channel
packages, call platform SQL, or interpret platform peer prefixes.

`session.Service.ReceivedSource` reports the global stored input fact. Channel
and platform adapters use it for duplicate input and attachment replay, including
when a bot credential moves between bots. `LookupSource` returns the
business-owned `SourceReceipt` for typing and upload cleanup. Its
references belong to the requested bot. A stored receipt means control
received the input, even when native admission is pending. Adapters do not infer
this state from `admitted_at` or terminal status. Native admission remains the
execution authority; reconciliation still retries pending input with its
stable request ID. Channel intake advances after an ordinary input commits its
source receipt. It does not wait for a native admission attempt. Deferred input
uses the same authorization and Session queue. Commands still use their own
receipts and acknowledgements. Polling and the outbox serialize replays of the
same command by source key. They do not hold a Bot-wide command lock. The
manager checks the policy's peer constraint before source deduplication. It
looks up a command receipt after source deduplication. The Telegram policy
checks the actor, target, and context revision in the callback claim
transaction. The bound Telegram policy checks them again in the Session effect transaction.
A native rejection settles the input receipt without setting `admitted_at`.

Before recovery, the app binds channel peer, input, and command checks to
Session. It also binds the rules for owner input, quoted answers, and file
routing. Channel operations fail if their policy is absent. Web and internal
operations do not need a channel policy. None of these checks need a running
transport. For enqueue, Stop, Clear, and Resume, Session passes the queries
from the original write transaction. The checks do not start a transaction
or call the network. The platform adapter owns its SQL.

The app also binds Telegram's staged source lookup and write checks. Album
member receipts count as received globally. Speech claims report upload
ownership only to their own bot. Session checks staged input in the receipt
transaction. Main Stop and Clear discard staged input in their own write
transaction. Session writes reply Outbox rows in the same transaction as
settlement.

A peer names a remote destination, such as `telegram:7`. Owner input from all
channels enters the selected Main with that peer as the origin. Session checks current
pairing in the input transaction. Telegram uses its private peer and sender
rules. Feishu and WeChat use the common account and peer check from `pairing`.
The receipt saves the account and peer. Ordinary channel input cannot select
a Session. See [reply routing](sessions.md#input-and-replies).

`/clear`, `/new`, `/stop`, and `/help` use durable command
receipts. `/clear` and its alias `/new` use `channel:<source key>` as the stable
reset request ID.
A crash after reset admission but before command completion reuses that reset.
A busy refusal is saved in the command receipt; replay cannot clear it later.
The effect writer checks whether the command was canceled by revocation.
Pairing again does not restore canceled commands. The command sends one short
notice. Reset submissions have no model reply.
`/stop` requests Session cancellation on Main. It withdraws queued input and
pending results. The command saves its answer in the same transaction as the
withdrawal. For the distinction from Main foreground Stop, see [Sessions](sessions.md). If command completion fails,
replay uses that answer without another withdrawal or native abort. The reply
confirms the cancellation request and states that processes and remote
work can continue. A stop error does not block later messages or other replies.

`/feedback` is independent of the model and conversation. In a paired private
chat, send `/feedback Title` on the first line and the description on the lines
below. The reply shows only those fields and gives a clean link to the public
`vaayne/dex` new-issue page. The user copies the draft and submits it in
GitHub. Drafts with Markdown code fences
or drafts too large for one reply can use the Web form instead.

The delivery package builds the private draft. It uses the existing command receipt
to deduplicate incoming updates and retry delivery. Until delivery ends, the
pending receipt holds the private reply in `control.sqlite`. Dex clears the
reply from the receipt when delivery succeeds or is skipped permanently. The
source key and routing facts remain. There is no feedback store, model input,
or GitHub write. The reply remains on the messaging platform like any other
message.

Each platform has one durable sender. All platform message bodies, including command acknowledgements and Automation alerts, go through the Outbox. Direct channel inputs can queue final replies or a short error. Ordinary Web and background output stay in the transcript. Background runs can call `notify_user` to queue a message before the run ends. An explicit channel must be paired. If a platform has multiple targets, specify `channel:target`. With no channel, the tool uses the exact peer and account of the selected Main's latest authorized channel input, whatever input started the turn. That input is a direct message or a shared command, such as `/help`, that completed. Order is durable receipt order. An input is received when Dex writes it under the Session writer, or earlier when a verified webhook queue row, a Telegram album member, or a speech note stored it first. Platform timestamps are not used. In the same millisecond, the later write wins, and a message wins over a command. Web, system, and outbound messages, rejected commands, and duplicate deliveries do not change this route. A command stored before this rule has no receipt time and does not select the route. A Main with no channel message can use one matching primary notification target. If the latest channel message is no longer authorized, the tool does not use an older channel or the primary target: a Web or system turn keeps only the Web notice, and other turns get an error.

The key `(event_id, channel, target)` identifies one delivery. An event can
have independent deliveries to different destinations. The sender freezes the
platform payloads before it sends. For long messages, `rendered_message` holds the remaining parts, the next part index, and the last progress time. Each confirmation updates that same row and appends any platform ID to `remote_ids` atomically. Older frozen single-message rows keep their
saved payload and delivery identity.

Dex commits each part's confirmation before it advances. It resumes at the
first unconfirmed part after a retry or restart. It marks the Outbox row
`sent` only after the last part is confirmed. A temporary error keeps the row
`pending` and delays the next attempt by 5 to 320 seconds, or by the platform
wait if it is longer. Progress resets that backoff. A permanent rejection
marks the row `failed`. A temporary failure also expires after at least 20
attempts and 24 hours without progress. No failure changes the destination.

Each platform sender sends up to five parts of one delivery per pass. It waits
200 ms between parts in a batch and at least one second before its next batch.
Later replies and attachments for that peer wait until the earlier delivery
ends. Other peers can make progress between batches. Command replies have
priority on the next pass, but must obey any platform-wide rate limit. The
sender checks that the Outbox row can still send immediately before each part.

Retries use the same frozen part and delivery identity. Feishu deduplicates the
same UUID within one hour. WeChat reuses the same `client_id`; this does not
promise permanent deduplication. Telegram can send an unconfirmed part again
if the platform accepts it before Dex commits the receipt. Dex does not resend
parts with a committed confirmation. These rules do not guarantee end-to-end
exactly-once delivery.

Telegram attaches reply buttons only to the last part and binds them to its
remote message ID when it commits that confirmation. A retry does not extend
the 15-minute button lifetime. A file attached by `notify_user` waits for the
complete text. If the text fails permanently, Dex cancels its pending file
and releases the file snapshot. Separate file deliveries are not affected.

The [shared Markdown parser](../../internal/channel/markdown) reads the text
with Goldmark. It limits table and reference processing. It recognizes short,
standalone numbered sections in bold. The channel root does not import it.
New Automation alerts use a separate block for the status line. The stored
body does not change.

If the text fits the platform limits, Dex sends one message. Otherwise, it
sends the complete text in consecutive parts. Dex splits at block boundaries
where possible. It splits long blocks into smaller units and keeps useful
structure, such as code fences and table headers, when it fits. If a structure
cannot fit, Dex keeps its content as visible text. Link targets that cannot
fit as native links remain visible. Repeated oversized targets appear once in
an end section with numbered references. The independent `/feedback` draft
limit is 4,000 bytes. Interactive `spec` blocks still use a short summary.

Global Quiet Hours are off by default. Read them in `GET /api/settings` and set
an `HH:MM` window and IANA time zone with `PUT /api/settings/quiet-hours`. Empty
start and end times turn the window off. The start is inclusive and the end is
exclusive. A window can span midnight.

For new Automation alerts and proactive notices that can wait, Dex saves the end
of the current window as `deliver_after` in Unix milliseconds. A settings change
does not change existing rows. A native file attached by `notify_user` has the
same delivery time as its text. Replies, questions, controls, and feedback do
not wait. The sender skips deferred rows so they do not hold later
replies to the same peer. Once a row can send, the existing retry order applies.

Telegram and Feishu/Lark can show status on an authorized incoming message.
`delivery` starts observing only after the input intent commits. The native
submission must enter a run before processing appears. Success needs a settled
input and confirmation of its required reply, if any. Failure and cancellation use distinct reactions.
Access is checked again before any reaction. A short-lived observer serializes
changes for its message; slow, rejected, and unknown reaction requests never
control intake or the reply sender's retries. Commands and Telegram edits do not
reset a message's status. Dex can drop reactions under load or when the bot stops.
Only Telegram private-chat queued acknowledgements retry. Telegram must return a
429 that confirms rejection. Dex makes at most 3 attempts, with backoff of 1 s
and 2 s. Telegram's `retry_after` can extend either delay. No retry starts after
30 s or after the input leaves the native Inbox. Each retry checks current
sender authorization and the private reaction setting. If a request has an
unknown outcome, Dex stops sending reactions for that input. Dex does not replay
reactions after restart.

To inspect an acknowledgement, join `submissions.id` to
`telegram_queue_acknowledgements.submission_id` in `control.sqlite`. Find the
submission by its `source_key`. A missing acknowledgement row means no attempt
was recorded. Dex saves `unknown` before each request, including retries. A
crash at that boundary cannot leave the outcome of an earlier attempt in place.
`failed` records a definite rejection. `accepted` means Telegram confirmed the
request. It does not prove the user saw the reaction. `updated_at` is Unix time
in milliseconds.

### Background results and delivery diagnostics

Child results enter the parent Session as `session_result`. Monitors and
Processes send `wake` to their own Session. [Task wakes](tasks.md#waits-progress-clock-and-main-wakes)
enter the delivery Session as `task_wake`. These inputs have no automatic channel reply route.
The receiving Session can use `notify_user` to send an explicit notification.

For delivery diagnostics, read `control.sqlite`:

```sql
SELECT source_submission_id, disposition, peer, remote_ids
FROM outbox_delivery_diagnostics
WHERE id = :outbox_id;
```

- `platform_confirmed`: Dex saved at least one provider-returned remote ID
  for the recorded peer. A terminal multipart delivery can have these receipts
  even if later parts did not send.
- `revoked_or_skipped_unconfirmed`: the send was revoked or skipped and
  there is no provider receipt.
- `unconfirmed`: there is no terminal evidence. Neither a pending send nor
  a `sent` status on a platform that does not return a remote ID proves confirmation. If a provider accepts a
  request and Dex stops before it saves the receipt, a retry can send again.

### Pairing and pending deliveries

Replies to one peer follow input order. Earlier pending inputs and replies
waiting for retry hold later replies. A terminal reply in `outbox_messages`, a
revoked input, or a settled input with no reply does not hold the queue.

The channel settings hold the current pairing. Unpairing marks pending
deliveries to the removed destination `failed` in the same transaction. A
new pairing for the same account has no generation ID. It does not revive
cancelled deliveries. A request already in flight can still reach the platform.
For a multipart delivery, Dex records a late receipt without changing the
`failed` status or sending the remaining parts.

## Owner channel tools

`channel_status`, `channel_pairing`, and `channel_notification_targets` read
one active bot at a time. The current bot is the default. The owner can use a
bot ID to select another active bot. The tools return runtime states, pairing
flags, and authorized notification destinations. They omit runtime error text,
credentials, pairing codes, and login details. The transcript omits raw tool
arguments. Argument errors do not echo rejected values.

A live Owner turn in a writable Session can use these tools, including in a
child Session. Web and paired private input have the same Owner access. A
steer does not change that access. A delegated or background turn cannot use
these tools.

`channel_request_change` can request a Telegram or Feishu pairing revocation,
a disconnect, or a change to the primary notification destination. WeChat
pairing ends when the owner disconnects the channel. Use Channels settings to
enter credentials, get a pairing link or code, or scan a login QR code.

The change tool has no apply operation. It returns a link to a server-rendered
review page. The page shows the stored operation, bot, and target. A same-origin
POST from the owner surface applies that request. When dex requires sign-in,
the review page requires the web session cookie. A session message or a tool call
cannot approve a request. The request belongs to its originating session and
expires after 10 minutes. Control consumes it once and checks that the session,
bots, and target are still valid. A notification destination must still map to
the peer shown on the page. Changed credentials or pairing make an earlier
request invalid. A new Feishu registration invalidates an earlier request to
revoke pairing or disconnect Feishu. A new WeChat login invalidates an earlier
request to disconnect WeChat. A restart clears all pending requests.

The pairing coordinator uses the same channel settings operations as the web UI.
It holds the
settings lock from approval consumption through the fingerprint check and the
change. It logs the outcome of applied and denied changes with the verified bot
and operation when available. It omits credentials, raw arguments, remote peer
IDs, and approval links. The approval link is a bearer capability given to
the model. The link does not isolate the owner on a no-token install or from
code that runs as the dex OS user.

## Feishu and Lark

[`feishu.Bot`](../../internal/channel/feishu/bot.go) receives private messages through
one WebSocket long connection by default. It needs no public callback URL unless
you select [webhooks](#inbound-webhooks). The REST
client uses the official Lark Go SDK for token requests, message creation,
card edits, and reactions. Dex owns the token cache for each client, response
limits, and retries. It passes an explicit token to the SDK so that the SDK
does not refresh tokens and replay mutations. Dex streams message resources
without buffering them in the SDK.

The transport uses `coder/websocket` and the SDK's protobuf frame codec.
Dex reads one event at a time and acknowledges it on the same socket after
processing. Dex also handles ping, pong, fragmented events, and reconnect hints.
Startup failures report an error and retry with the REST backoff, up to
2 seconds between attempts. A configured bot retries until cancellation,
even if the server sends a finite `ReconnectCount`. After a disconnect, the
first reconnect waits only for the server's jitter. Later failures use the
server's reconnect interval. A socket with no data for two ping intervals
reconnects. A pong that changes the ping interval also resets the next ping.
The ping timer and read deadline use the same interval.
Fragment buffers expire after 5 seconds. One connection allows at most 64
fragmented events, 256 fragments per event, and 4 MiB per event.

The Feishu channel page shows runtime status and supports QR app creation and
manual credentials. The form keeps the saved Feishu or Lark brand unless the
user changes it. QR setup requests `im:message`, `im:message.p2p_msg:readonly`, `im:resource`, and the
`im.message.receive_v1` event. The server keeps the device code in a session
until approval or expiry. Registration requests release the settings lock
while they wait for the accounts service. Cancellation or replacement rejects
late responses. Lark tenants use the Lark accounts service. The
[Feishu setup service](../../internal/channel/feishu/setup.go) owns credentials,
registration, and pairing. It saves the creator's `open_id` with the app
credentials. Manual setup requires a one-time code sent in a private message.
The code expires after 10 minutes. A credential change clears owner
authorization. The settings API never returns the saved app secret.

Private status reactions are on unless `reactions` is explicitly false. The
existing `im:message` permission covers adding and deleting reactions. Dex does
not request new scopes. When a permission or a message does not allow a
reaction, replies still work. Feishu and Lark need a delete followed by an add
to replace a reaction. Dex uses the ID returned by the add; it does not list
reactions or remove a user's reaction. Restart can leave the old reaction in
place.

The bot ignores groups and other users. Text mentions are removed. Rich posts
become text and image attachments. Code blocks keep their text and language
in Markdown fences. Repeated `/pair` messages never reach the bot.
Message resources pass through `upload.Store` with a 20 MiB limit per file
and 10 attachments per message. The shared manager handles ordinary commands.
The source key is `feishu:<app ID>:<message ID>`. The WebSocket receiver
acknowledges valid input after the business receipt commits. Invalid content, rejected resource access,
and files with invalid names or excessive size are acknowledged and ignored.
Storage and temporary platform failures get a 500 acknowledgement for retry.
A rejected resource removes uploads already saved by that attempt. After input
admission, cleanup removes files only when no stored receipt owns them. An
uncertain receipt lookup keeps the files.

Feishu sends each final part as a Schema 2.0 card. Clients need version 7.20 or
later. The card uses separate Markdown elements and rules, up to 150 elements. Dex
limits the card JSON to 28,000 bytes and the escaped request body to 29,000 bytes.
This keeps the request below the platform's 30 KB limit. The Outbox stores the
exact card JSON in `Part.Card`. Retries use it with the same UUID. Older frozen
rows without a card keep their original send format. A definite card rejection
with code `230001` permits a plain text fallback for that part with the same
UUID. Dex limits the fallback request body to 140,000 bytes. Other errors do
not change the format. Outbound media are not supported.
Network failures, server errors and rate limits get at most
3 attempts per token. JSON calls and downloads share authorization and one
token refresh. A token rejection can therefore cause up to 6 API attempts,
plus token requests. Downloads wait at most 30 seconds for response headers;
each complete download has a 5-minute deadline, including error body reads.
WebSocket downloads use the socket session context. Webhook downloads use the
bot context.
Durable admission uses the bot lifetime, so a disconnect cannot cancel a stored
message while it waits for queue space. JSON responses remain
bounded to 4 MiB and download error responses to 1 MiB. Retry delays are
200 ms and 800 ms. `Retry-After` can extend either delay to 2 seconds. A
longer wait stops local retries. If the last attempt still specifies a wait,
Dex also returns it to the caller. The Outbox honors that wait for delivery.

## WeChat

WeChat sends each text part with at most 2,000 Unicode characters. Dex
separates visible Markdown blocks with one blank line. It preserves code blocks
and appends the link definitions that each part uses. It filters unsupported
markup before it adds definitions or rewrites references. An HTTP 429 or 503
response with a valid `Retry-After` delays the next delivery attempt.

[`wechat.Bot`](../../internal/channel/wechat/bot.go) connects one iLink bot to its
owner's private messages. The WeChat channel page starts QR login and polls each
state. It asks for a phone verification code when required. A region redirect
changes the poll host. An expired or blocked QR code gets a replacement, with
at most three replacements per login attempt. The backend queries QR status only
when the page requests a poll. Closing the page stops new polls; an in-flight
request ends within 35 s. There is no fixed deadline for the whole login attempt.

The [WeChat setup service](../../internal/channel/wechat/setup.go) owns saved
credentials and QR login state. It releases the settings lock during remote QR
requests. Only a confirmed result with a bot token, bot ID, base URL, and owner
ID can activate the bot. Invalid confirmation stays failed on later polls.
Valid candidate credentials remain available if local activation fails.

Activation stops and joins the old bot before it changes shared runtime state.
It checks credential ownership, saves credentials, initializes the runtime row,
and clears the runtime pause in one transaction. A scan for the same bot and
owner keeps the same destination. If the write fails, the service restarts the
previous account only if the bot is still active. A successful save ends the
live login. A repeated poll can read its confirmation without saving again.
A new login, disconnect, or Bot deletion invalidates older requests.

The bot ignores other senders, group messages, bot echoes, and unfinished
messages. It stores the owner's latest context token before it admits a
submission. Each source key uses the bot ID and message ID. The bot advances
the durable update cursor only after every message in the batch is stored or
explicitly rejected. A repeated batch therefore cannot run a submission twice.
Cursor, context token, and pause time are runtime state in `control.sqlite`.
The settings API does not return them. Login initializes the runtime row; bot
reads use SELECT. A missing row is a storage invariant error and retries with
an error status.

Message IDs use the full `uint64` range. SQLite compares zero-padded
20-digit text watermarks. Dex assumes that larger IDs are newer. Platform
ordering is unverified.

Text and voice transcription become message text. Quoted text gets a
`[引用: ...]` prefix. A video becomes a placeholder. Images and files pass
through CDN download and AES-128-ECB decryption into `upload.Store`, with the
same limits as Web uploads: 10 files per message and 20 MiB per file. Invalid
media is rejected. CDN HTTP 408 and 429 are temporary failures. A temporary
download or storage error keeps the batch cursor unchanged. Existing submission
and command receipts are checked before attachment downloads. An interrupted
command still completes through the shared manager. A failed or rejected attempt
removes its new uploads before admission. Admitted submissions keep their files.

While a submission is pending, the bot sends typing status every 5 s. Final
answers keep supported Markdown. Long answers continue in the same chat.
Unanswered submissions send a short error message. The durable sender reads
the saved context token before each send, including after a restart. A temporary
receive or runtime read error retries after 5 seconds. Either `ret == -14` or
`errcode == -14` pauses calls for one hour, sets `needs_login`, and keeps pending
replies. The pause survives restart. A fresh QR login clears it and wakes the sender.
