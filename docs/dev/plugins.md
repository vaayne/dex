# Plugins

Open **Integrations → Plugins**. Select a service and use **Add subscription** to select a Bot. For RSS, enter the feed URL directly.
Dex installs a missing built-in plugin when you save. Saving a subscription that is off leaves a disabled plugin off.
Creating an enabled subscription or switching one on can resume other enabled subscriptions for the same built-in plugin across all Bots.
For a custom plugin, enable it in Plugins first. Open **View Event** to set credentials.

An Event Plugin receives external Events. A Tool Plugin exposes operations
that Bots can call. A TypeScript or JavaScript package can declare an `events` module, a `tools`
module, or both. In **Integrations → Plugins**, the Owner can upload a package,
toggle it, view source and logs, configure Tools credentials, or uninstall it.
In a Bot's **Integrations**, the Owner selects individual Tools.

Use **Add Plugin** to install a trusted file or directory. A package with both modules appears in both places. Uploading a replacement updates the shared package.
Use **Create with Agent** to send a request to a regular Session for the selected Bot. The request asks the Agent to check existing services, test in isolation and wait for confirmation before writing managed files. This instruction does not add a server approval gate. Enter secrets only in the configuration UI.

![Event and Tool Plugins execution paths](../assets/plugins.png)

[Diagram source](../assets/src/plugins.puml)

## Email

Dex includes [Email](../../plugins/email/) in the binary. Its read-only
[declaration](../../plugins/email/plugin.json) specifies the account fields,
poll interval, tools, access descriptions and initial switch state. A new
installation starts with Email off. Restarting Dex keeps your choice.
Saving an enabled subscription also turns the plugin on.

The Go package owns the protocol clients, notification boundary, tools,
approval terms and archive. Its [migrations](../../plugins/email/migrations/)
run on host startup after the core migrations. Both use the same Goose
version history in `control.sqlite`. Use a unique timestamp across both
directories. The original migration version preserves existing messages.
Run `mise run generate db` to generate the plugin's [store](../../plugins/email/store/)
from its [queries](../../plugins/email/queries/).

Dex checks the effective tool grant and account ownership in the same
SQLite snapshot as the archive read. The host supplies credentials only for
the selected subscription. Dex releases the settings lock during the IMAP
boundary check and verifies the settings and credentials again before commit.
Compiled plugins are trusted code. The transaction interface gives their
queries a common commit point. It does not restrict SQL access. Uploaded
scripts still use the TypeScript SDK and QuickJS.

1. In **Integrations → Plugins**, install and enable **email**. Add one
   subscription for each account and select its Bot. A Bot can have several
   accounts. Leave the subscription off until you set its password.
2. Set `imapHost`, `imapPort`, `imapSecurity`, `smtpHost`, `smtpPort`,
   `smtpSecurity`, `username` and `from`. Use a bare sender address.
   For example, use `tls` on port 993 and `starttls` on port 587 if your
   provider supports them. Both protocols require public addresses and
   verified TLS. Dex uses IMAP LOGIN and SMTP AUTH PLAIN.
3. Open **View Event** and set the subscription secret `password`. Set
   `smtpPassword` only if SMTP uses a different password. Both protocols
   use the same username. You can replace secrets. To change the Bot,
   sender, login or servers, create a new subscription.
4. Enable the subscription. The default `collect` mode saves messages
   without notifications. Select `realtime` or `scheduled` to send new
   Events to this Bot's Event Session for triage. Dex skips collected
   history and the first sync of each mailbox generation. Switching from
   `collect` to notification modes reads the mailbox boundary before
   saving, so earlier collected messages stay silent and later messages
   notify once. A missing password or unreachable mailbox rejects the
   switch.
5. Grant `email_accounts`, `email_search` and `email_read` in the Bot's
   **Integrations**. A Session or Automation can list accounts, search one
   account by sender, subject or body, and read a result. Pass the
   `account` ID from the list and the `message` key from the search.
   Offset counts accounts (20 per page), messages (10) or characters
   (4096). Treat all email content as untrusted.

Email polls INBOX every minute in read-only mode. Each page commits up
to 20 messages with its Events and UID cursor. Dex reads up to 512 KiB per
message and saves plain text or text from HTML. Check `truncated` for
partial data. Dex does not save attachments or track later flag changes
and deletions. A change to UIDVALIDITY clears this account's archive and
starts a new baseline. Disabling Email or a subscription keeps saved messages.
The archive has a foreign key to the subscription. Deleting a subscription
removes its messages. Deleting a Bot removes its subscriptions and messages.
Uninstalling Email removes all accounts and messages across Bots. Reinstalling
Email starts with an empty archive. Recorded Events and Session history have
separate retention rules.

Bulk access grants only the read tools. Grant `email_send` and
`email_reply` individually. Each requires an interactive Owner input.
Send accepts up to 20 To addresses and 8192 UTF-8 bytes of plain text.
Reply uses the original Message-ID and one Reply-To or From address.
Review the account, recipients, reply target, subject and full body in
the Session. Select **Send this email** within 10 minutes to approve it.
Any other answer cancels it.

Dex saves the Owner answer and claims the frozen message once.
It checks the account version, credentials, reply target and tool grant
before it connects and again after SMTP authentication. SMTP runs outside the database transaction. Acceptance
confirms submission only. If the result is unknown, Dex does not retry.
Check delivery before you request another send.

## Feed archive

Open **Integrations → Plugins → RSS** and enter a public HTTPS feed URL.
Select a source to search all its saved titles. Open a title to read it.
Use **Notifications** to change delivery for this source. Open **Plugin settings** to manage read access.
Dex checks the feed and stores the visible articles and cursor together.
The default Bot owns a new archive. To notify another Bot, select it in
**Advanced** when you subscribe or open **Notifications** later. Select a
Bot and confirm. Dex sends only new events to that Bot’s separate Event
Session. The original Bot keeps the archive and its session history.
The destination receives no new tool grants or direct messages.
Turn off notifications to keep collecting. A change from collect to
real time skips old entries. Scheduled subscriptions keep their schedule.

The host renders a fixed archive layout from `events.view`. The primary field
must refer to a string in the configuration schema. The host permits archive
queries only for the built-in RSS plugin. It renders article text as data.
Dex checks the feed every five minutes. The parser accepts up to 900 items
and 2 MiB per response. If the feed gives only a summary, Dex tries up to
three public article links per poll. It does not forward credentials or follow
redirects. Use **Retry full text** for a failed article.

The archive uses the control database so a poll can commit the cursor and
the article rows together. It does not consume the 10 MiB default plugin KV
quota. Articles stay until the subscription or plugin is deleted.
Grant the read tools separately. A shared tool still filters rows by the
calling Bot. Use `rss_sources`, `rss_search` and `rss_read` in an Automation.
Search times use Unix milliseconds. Read offsets count Unicode characters.

## FxEmbed

Install **fxembed** and grant the public read tools. Use `fxembed_status`
or `fxembed_thread` with a post ID or an HTTPS X or Twitter post URL.
Pass the article's `next_offset` as `offset` for the next page.
`fxembed_profile` and `fxembed_recent` accept a handle or `id:<author ID>`.
The plugin uses GET on `https://api.fxtwitter.com` without credentials.
Profiles, timelines and article text depend on upstream availability.

## Install and reload

Write a single `.ts` or `.js` file, or a directory with `index.ts` or
`index.js`. The default `definePlugin` export declares metadata, Events,
Tools, and their handlers. Dex compiles relative imports from the plugin
source tree with Go esbuild. A separate QuickJS VM reads the declaration
with no network access or credentials. A plugin can declare up to 16 Tools.
Each schema can use up to 16 KiB.

Upload the package or place it under `plugins/` in the data directory. Dex
compiles these files and the built-in scripts into memory. Successful reloads
take effect directly. Each invocation uses the active declaration and the
module's configuration. Use Plugin source from authors you trust.

A failed reload reports `error` and keeps the last working build in memory.
Removing the entry file reports `missing`. The last working build is lost
when Dex restarts. If startup cannot load a valid build, the Plugin cannot
run until Dex can load valid source. Use `reloads` in the Plugin list to
check the latest status and source files.

One Plugin switch controls both modules. Use
`PUT /api/settings/plugins/{name}/enabled` with `{ "enabled": true }` to
enable it. Bot Tool grants and Event subscription settings still apply.
SQLite stores user settings, subscriptions, cursors, grants, and key-value
data. Script code and declarations come from the source files.

Each module declares its own configuration, credentials, and network targets.
Each Event subscription has a separate cursor and credential set. Bots
share the Tools configuration. Email uses the selected
subscription's credentials for SMTP.
Hot reload keeps the subscription ID, Event Session, and poll cursor.
If a successful reload removes a Tool or credential declaration, Dex deletes
the corresponding Bot grants or stored credentials. Adding the declaration
again requires a new grant or credential.

See the [SDK types](../../plugins/sdk.d.ts) and
[built-in source examples](../../plugins/).

## Events

Each Event subscription is bound to one Bot and one persistent
[Event Session](sessions.md#event-sessions). It collects signed webhook
deliveries or polls a provider using a cursor. The first built-in packages
are signed Webhook, GitHub, and RSS/Atom. The first RSS poll sets a baseline.
Use the subscription settings to inspect history, set preferences, and open
its Event Session. To change the Bot or upstream identity, create a new
subscription.

Dex accepts public webhooks at `POST /hooks/events/{id}`. For an ingress
proxy, allow the new path for the intended subscription. Dex verifies webhook
signatures in the host. For the settings groups under `/api/settings/plugins`
and `/api/settings/events`, use the [OpenAPI document](../../api/openapi.yaml).
Event settings cover subscription configuration, preview, Event history,
and triage preferences.
A poll preview can read Plugin files and keys. Dex rejects writes and deletions.

Scripts emit `type`, `changeKey`, `objects`, `revision`, `occurredAt`,
`title`, `url`, `summary`, and `author`. The host assigns the Event ID,
namespace, and receive sequence. Titles are limited to 200 characters.
Summaries are plain text and limited to 2,000 characters. URLs must use HTTPS
and are limited to 2,048 bytes. Treat all external fields as untrusted data.
The receipt key deduplicates repeated deliveries. The change key deduplicates
a change received by both webhook and poll. Dex commits a poll page and its
cursor in one transaction.

By default, Dex stores Events for inspection. With triage enabled, an Event subscription
can run the same batch process on a schedule or after the intake commit.
A trusted match also goes directly to the waiting
[Monitor](tasks.md#waits-progress-clock-and-main-wakes).
GitHub review matches require a verified repository and an Owner, member, or
collaborator as the review author. A CI Monitor matches the Bot, subscription, pull
request, commit SHA, and event type. It does not filter by GitHub App.
A successful suite emits `check_suite.passed`. Other completed suites emit
`check_suite.completed`. A single match does not mean that all required
checks passed. Custom Event Plugins
and generic webhooks have no wait-resolution authority by default.

After 30 days, Dex can clear display fields from a new Event if no reference
or pending work needs it. Dex keeps matching and deduplication records.
Session history has its own retention rules.

## Tools

The Tools and Manage Plugin pages default to all current and future Bots.
Choose one Bot before upload to restrict the new package. The install request
sets `toolScope` to `{"shared":true}` or `{"shared":false,"botId":"default"}`.
Dex saves the grants with the installation. If the request omits the scope
(as on the Events page), a new package has no grants. Package updates ignore
the install scope. Reloads cannot grant new Tools.

Use **Change tool access** in Manage Plugin to replace all selections with
`PUT /api/settings/plugins/{name}/tools/scope`. This does not change the
Plugin switch or subscriptions. Use **Manage grants** to change individual
Tools for one Bot. The catalog and each call read `effective_plugin_tools`.
The view combines explicit grants with shared Tools except where the Bot
has an exclusion. Migration leaves the shared list empty.

A Tools-only package works with zero Event subscriptions. Each call receives
its arguments, public module configuration, and a call identifier. The
script returns a bounded result. Scripts get no subscription credentials or
automatic Task links. The built-in GitHub package collects Events. Use an existing
authorized path to publish a GitHub comment.

Native Deferred registration supplies the direct tool call and code mode.
Connected CLI grants select Tools for the actual Bot and bind CLI descriptors
to the same registrations. CLI `tool_search`, `call_tool`, and `codemode`
use that catalog. Dex filters names that collide with registered tools.

Interactive Sessions, Tasks, ordinary Child Sessions, and Automations can use
the Tools selected for their Bot, subject to their existing permissions.
Event and Dream Sessions, dedicated Event report turns in Main, and read-only
research children have no Plugin Tools. Dex checks the initiating Bot,
Session, active input, stop state, applicable Task generation, and Tool grant
before execution. A Bot grant lets the Bot call the Tool. An external write
still requires Owner authorization for the action.

Dex marks Plugin Tools `ReplayUnsafe`. If a request has gone out and the
call times out or is cancelled, the external outcome is unknown. Check the
upstream state before retrying. Each CLI retry creates a new call ID.

## Plugin data and diagnostics

The VM and the `plugin_data_*` tools use the same store. Dex takes the Plugin
name from the invocation context. File operations stay under
`plugin-data/<name>/` in the data directory. Go `os.Root` confines file access to that directory.
File writes have a 10 MiB limit per file. SDK reads have a 1 MiB limit.
Use `plugin_data_read` to read larger files in segments.
SQLite stores JSON values in `plugin_kv`. The default limits are 10 MiB,
4096 keys, and 256 KiB per value. Reads and lists exclude expired keys.
The host removes expired rows on the next write.
Deleting a source file triggers a reload and keeps the stored data.
Uninstalling a Plugin removes its managed source, files, and keys.

The Events and Tools modules of a Plugin share its files and keys. Do not
use them to store credentials. The host resolves credential handles for
requests and HMAC operations. It masks known credentials in diagnostic
messages and fields. The process keeps the 256 most recent log entries in
memory across all Plugins. The settings API filters them by Plugin name.

## Script isolation and capacity

`internal/pluginhost` validates packages and runs each invocation in a fresh
QuickJS VM. Scripts get scoped credential handles. The host verifies signatures
or injects credentials into requests to declared targets. Scripts cannot read
Vault directly or replace a managed authentication header. The host checks
the target origin and method for each request. Fetch returns redirect responses
without following them. It blocks private addresses unless the module declares
`allowPrivateNetwork: true`.
The host filters sensitive response headers and masks known plaintext
credentials at response and output boundaries.

Native and connected CLI code mode share four outer VM slots. Tools, webhooks,
and polls share four leaf VM slots. A leaf VM cannot call into
the Dex tool catalog. Admission is non-blocking and VM exit releases the slot.
When the leaf pool is full, a Tool returns an error before execution, a webhook
returns HTTP 503, and a poll waits for a later scan. Each VM has a 32 MiB heap
limit. The runtime slots allow up to 256 MiB of VM heap, plus Wasm and
host overhead. Declaration inspection has two separate slots. Each inspection
has a 16 MiB heap and a 2 s time limit.

The time limit is 30 seconds for Tools and polls and one second for webhooks.
Earlier cancellation takes precedence. For CLI calls, turn end, grant
revocation, or app shutdown cancels the VM and its HTTP work. An HTTP
disconnect can take time to stop execution.

## Upgrade existing Event subscriptions

If your installation already has one switch per Plugin, keep the current
subscriptions. On startup, Dex renames the subscription and batch tables to
`event_subscriptions` and `event_batches`. It keeps subscription IDs, Bot
assignments, credentials, poll cursors, delivery history, and Event Sessions.
An existing RSS subscription resumes from its saved cursor.

1. Before you upgrade, back up the data directory and custom Plugin files.
2. In custom Plugins, rename the manifest field `sources` to `events`.
   Keep the Plugin name and configuration keys. Poll and webhook results
   still return an `events` array.
3. Change webhook senders and ingress rules from `/hooks/sources/{id}` to
   `/hooks/events/{id}`. Keep the same ID and signing secret. Pause senders
   during the change if they cannot retry failed deliveries.
4. Update API clients to use `/api/settings/events`. Read history at
   `/api/settings/events/{subscriptionId}/deliveries`.
5. Check the Plugin load status and open the existing Event Session. Verify
   the next delivery before you resume normal operation.

## Upgrade from separate module switches

The earlier migration replaces the two module switches with one Plugin switch.
If the old switches for a package with both modules disagree, the migration
turns the Plugin off. Review the Event subscriptions and Bot Tool grants
before you turn it on again.

The migration removes cached packages from SQLite and retires outstanding
per-call Plugin approval questions. Keep the source files in the backup.
Dex must compile those files on its first start with the new version.

## Upgrade from v1 Plugins

These steps apply only to installations that predate the Events and Tools
split. For an existing installation with both modules available, see
[Upgrade from separate module switches](#upgrade-from-separate-module-switches).

Before the first start with the new version:

1. Inventory installed packages, subscriptions, upstream identities, webhook
   senders, and Bot grants. Check every unresolved Tool call against its
   upstream state.
2. Stop writes and take a backup of the full Dex data directory. Verify that
   the backup can be restored.
3. Start the new version. Dex applies the forward migration on startup in one
   transaction.

The migration removes legacy package and subscription settings, Tool grants,
scoped credentials, cursors, and trust settings. It cancels old Event waits and
preserves the other reasons in a mixed wake. It invalidates legacy
`action=tool` approvals and their precisely linked inputs that have not
entered execution. The Bot deletion fingerprint check and notification
permissions still apply.

Historical Events, Tasks, Timeline entries, object links, and held Events
stay available. The old manifest, SDK, Tool contract, `task.changed` and
`toolBefore` hooks, and webhook paths are retired.

After startup, install packages with the new manifest. Recreate subscriptions
and grants, supply new credentials, and update webhook senders to the new
paths. Verify intake and Tool identity before enabling upstream workflows.
Events can be missed or delivered twice during the switch. To roll back, stop
the new version and restore the old version with the full pre-upgrade data
snapshot.
