# Plugins

JS plugins translate webhook deliveries and polled pages into Events. Dex validates the result
and commits it. A plugin can also give model tools to the Bots that select it,
a `task.changed` Hook can read each committed Task change, and a `toolBefore`
Hook can decide tool calls before they run. The Owner installs, enables, and configures a plugin in
**Integrations → Plugins**. A built-in package is available to install. Dex does
not install it automatically.

![JS plugin Trigger data flow and Event intake](../assets/plugins.png)

Source: [plugins.puml](../assets/src/plugins.puml).

## Packages

A plugin ZIP contains exactly two files at its root: `plugin.json` and one
UTF-8 IIFE bundle, `index.js`. The two files together can use at most 5 MiB
before compression. The script assigns a `webhook` function, a `poll`
function, or both to `globalThis.dexPlugin`. Each trigger in the manifest
needs its function. Each declared tool needs a function in
`globalThis.dexPlugin.tools`. Each declared Hook needs its function in
`globalThis.dexPlugin.hooks`, such as `hooks["task.changed"]`. Use the [SDK types](../../plugins/sdk/index.d.ts) as
the script contract. See the [built-in manifest](../../plugins/webhook/plugin.json)
for a complete example.

The manifest declares API version `1`, a lowercase name, a version, the
config JSON Schema and secret names, optional network origins, and a
trigger. The name `email` is reserved. The trigger
declares a webhook with `maxBody`, a poll with `intervalSeconds`, or both.
It also declares object types and an event type map with a `may` array for
each type. `fetch.origins` lists at most 16 HTTPS origins in the form
`https://host[:port]`, with no path. An optional `tools` array declares
model tools. See [Tools](#tools). An optional `hooks` array declares the
`task.changed` Hook, the `toolBefore` Hook, or both. See [Hooks](#hooks) and
[Tool policies](#tool-policies). Dex rejects unknown manifest fields. Config schemas can reference definitions in
the same schema, but Dex does not load files or remote schemas.

The [settings API](../../api/openapi.yaml) inspects an uploaded ZIP or
built-in name without running it. For install or update, the Owner submits
the same package, its SHA-256 digest, and the permission set from inspection.
A mismatch returns `409` and leaves the installed package unchanged. Dex
runs the script once to check its export before it saves the ZIP, manifest,
and digest in `control.sqlite`. A new install is disabled. An update keeps
its enabled choice, config, Sources, and credentials.

Run `mise run generate plugins` after a change to a built-in package source.
Commit `plugins/<name>/dist/index.js` with the source. The
`mise run generate --check plugins` command builds fresh bundles and compares them to the
committed files. The Go package embeds the manifest and bundle. The app receives
the embedded packages from `plugins/builtin` without importing plugin
implementations.

## Sources and routing

A Source is one feed with a display name, a random ID, and independent
settings. Dex sets the namespace to `<plugin>/<sourceId>` and the path to
`/hooks/<sourceId>`. A Source of a plugin without a webhook trigger has no
working hook path. A deleted Source ID is not reused. Use a new Source if
the upstream feed changes identity. Dex does not take a namespace or author
class from the handler result.

Source config overrides plugin config by top-level key. Dex validates the
merged config against the manifest. A plugin update can make stored config
invalid. Dex keeps the config and refuses deliveries until the Owner fixes
it. Secrets are write-only and stored in control-service vault credentials.
Dex gives a handler only the secrets listed in the current manifest for its
Source. Deleting a plugin also deletes its Sources and vault credentials.
`control.sqlite` backups retain packages, config, and the encrypted secrets.
After restoring without the original `vault/identity.txt`, set the secrets
again.

An exact event type key takes precedence over `"*"`. A `"*"` event rule
applies when there is no exact match. A single `"*"` in `trigger.objects`
permits any object type inside the Source namespace. Dex supports no other
pattern syntax. These declarations are part of the permissions the Owner
confirms.

A handler runs with the `source` author class. Each event type grants
`createTask`, `resolveWait`, both, or neither. An Event can give its own
`may` to narrow the rights of its type. It cannot add a right. An optional
`author` (login and association) is upstream data for the Timeline and
grants no right. Task creation also requires a
Source `taskBotId` and exactly one unmatched object. `resolveWait` permits
the Event to resolve a matching wait. An event type with either permission
can go to Board when `holdUnmatched` is on and no Task matches. For example,
a create-only event can go to Board even when the Source has no Task Bot.
Dex also holds an event with either permission when its objects match
different Tasks. With `may: []`, Dex records the Event and can add a Timeline
entry to an existing matching Task. It creates no Task, resolves no wait,
and creates no hold. This is also true for an Event that narrows its rights
to `may: []`. See [Task routing](tasks.md#sources-and-held-events).

A Source event with `resolveWait` can give `headObservedAt` for exactly one
object. Use the upstream time at which the Source independently observed
`revision` as current, not a completion timestamp or the receipt time. An
ordinary revisioned event needs no `headObservedAt` and cannot move the target.

## Runtime and delivery

`internal/pluginhost` owns the JS runtime, package settings, and Source
intake. `internal/vmbudget` gives it and the model code mode tool four VM
slots in the process. Slot acquisition does not wait. PiG releases the slot
when the worker exits. The host starts a fresh compiler VM per call and
uses a disk cache under the data directory. Each VM has a 32 MiB QuickJS
heap limit. Webhook and Hook execution have a 1,000 ms limit. Poll execution has a
30 s limit, which includes the time in `dex.fetch`. Dex never uses the
interpreter. The plugin host is unavailable on iOS, and its hooks return
`404`. Native local workspaces have no public listener. A custom macOS build
that enables the Hardened Runtime must sign with
`com.apple.security.cs.allow-unsigned-executable-memory` to use the compiler.
The Dex macOS release build uses an ad hoc signature without the Hardened
Runtime.

The public `POST /hooks/{sourceId}` route does not require the Dex access
token. A plugin authenticates its own deliveries. The host returns `404` if
the plugin or Source is missing or disabled. It returns `413` before VM
admission if the body exceeds `maxBody`, at most 1 MiB. If all four slots are
occupied, it returns `503`.

The script receives the method, lowercase headers, body, merged config,
and declared secrets. `bodyBase64` preserves the exact bytes. The `body`
field contains the UTF-8 text, or `null` for invalid UTF-8. Only the
[`dex` functions](../../plugins/sdk/index.d.ts) are available: HMAC-SHA256,
SHA-256, timing-safe comparison, rate-limited logging, and `dex.fetch`. A
webhook call cannot use `dex.fetch`. A plugin has no file or database API. Install only plugins that you trust with the
Source secrets. Dex does not log request bodies, script errors, or responses.

A result contains a final HTTP status, an optional plain-text response, and
at most 100 Events. Only a `2xx` result can carry Events. The Event gives a
stable `id`, an optional `changeKey` to deduplicate upstream changes, and
one to 16 declared object references. `occurredAt` uses RFC 3339. If present,
`sourceUrl` uses HTTPS. An invalid result, timeout, or failed commit returns
`500`. The Source's last error shows a diagnostic without script error text.

The host validates all Events of a result before it passes them to
`event.AcceptBatch`. If one Event is invalid, Dex writes none of them.
Intake commits the Event, receipt, routing, and any Task changes together.
A concurrent config, secret, enabled, or package change prevents an earlier
call from committing after the change. Dex sends a success response only
after commit. Duplicate deliveries succeed without adding Events. A handler
rejection without Events needs no commit.

## Poll

Dex checks for due polls every 15 seconds. A Source is due when its plugin
and the Source are enabled and `intervalSeconds` (60 to 86,400) has passed
since its last poll. Dex polls one Source at a time, so a Source never has
two polls at once. A full VM budget leaves the Source due for the next check.

The `poll` function receives the merged config, the declared secrets, and
the saved cursor (`null` at first). It returns at most 100 Events, an
optional cursor, and `again`. Dex commits the Events, the receipts, and the
new cursor in one `AcceptBatch` transaction. If the page is invalid or the
commit fails, Dex keeps the old cursor, writes nothing, and shows the error
on the Source. A page of duplicates still moves the cursor. Omit `cursor` to
keep the saved cursor, or return `null` to clear it. The cursor is at most
64 KiB of JSON. Dex keeps it across config changes, so the plugin must check
that it fits the config. With `again`, Dex runs the next page at once, at
most 10 pages in one run. The next run continues from the last cursor.

A config, secret, enabled, or package change during a poll discards the
result. A stop during a poll writes nothing. Use a stable `changeKey` so
that a webhook and a poll of the same upstream change make one Event.

### Fetch

`dex.fetch({url, method, headers, body})` is available only in a poll or a
tool call.
The URL must be on an origin in `fetch.origins`. The Owner confirms these
origins with the other permissions. Dex connects only to public addresses,
does not follow redirects, and ignores proxy settings. A request has at most
64 headers and a 1 MiB body. A response body above 2 MiB fails the call.
The result has the status, lowercase headers, and the body as UTF-8 text.
The plugin puts its Source secret in a header. Dex does not add credentials.

## Tools

A manifest declares at most 16 tools. Each tool has a name, a description
of at most 1,024 characters, and a JSON Schema for its arguments. A name
starts with a lowercase letter and uses only lowercase letters, digits, and
`_`. The model sees the tool as `<plugin>_<tool>`, at most 64 characters.
The schema must be an object schema of at most 16 KiB, and it must not
declare `sourceId`. The tool names are part of the permissions that the
Owner confirms.

The Owner selects plugins for each Bot on the Bot's **Integrations** page.
Only an installed and enabled plugin with tools can be selected. Deleting
the Bot or the plugin deletes the selection. Each selected plugin becomes
the native extension `plugin:<name>`. It is optional, like the Task tools,
and only Main and Sessions get it. Automations, child runs, and dreams do
not get plugin tools. A code mode script cannot call a plugin tool, so each
call is one model decision.

Dex adds a required `sourceId` argument to each tool. Its values are all the
enabled Sources of the plugin. **When the Owner selects a plugin for a Bot,
the Bot can use each enabled Source of that plugin**, with the config and
the declared secrets of that Source. Select a plugin only for Bots that can
use all of its Sources. The Source `taskBotId` routes Events. It does not
give or limit tool access. A plugin without an enabled Source gives no
extension.

Before each call, Dex reads the current state again. The call does not
start if the selection is removed, the plugin or the Source is disabled, or
the package or the Source changed after the Bot loaded its tools. Each of
these returns a tool error that says that nothing ran. The same check runs
again in the transaction that saves the result. **These checks stop only
new calls.** They do not undo a request that the plugin already sent. A
stop or a restart during a call ends the VM and the upstream connection,
but the other system can already have the request.

A tool call has a 30 s limit, which includes the time in `dex.fetch`. It
uses one of the four VM slots. If all slots are occupied, the call returns
a tool error and nothing runs. The script receives the tool name, the
arguments without `sourceId`, the `sourceId`, the merged config, the
declared secrets, and an `operationKey`. The operation key is the native
`botID/taskID` key of the call. Send it to the upstream system if it can
deduplicate requests.

The tool returns `{content, isError?, links?}`. `content` is at most 64 KiB
of text. A result without an error can have at most 16 links. Each link
names a Task, the `sourceId` of the call, and an object of a declared type.
Dex writes the links in the namespace `<plugin>/<sourceId>`. It saves the
result and the links in one transaction with a Task tool receipt for the
operation key. The links use the
[Task access rules](tasks.md#session-admission-and-access) for an external object link.
The Bot must be the Assignee of the Task, and the object must
not already belong to another Task. If Dex cannot
link or save the result, the model gets the plugin result with a tool error.
The upstream change stays.

Plugin tools do not repeat. After a restart during a call, the model gets a
tool error that says that the call was interrupted and may have partially
run. The model must check the other system before it tries again. A
receipt of a finished call returns the saved result. Dex keeps no other
receipt store.

Dex loads new tools and selection changes when the Bot is idle. This is a
reload, not a live change of a running turn. A Bot that is busy keeps its
old tool list until then, but each call still uses the checks above. A
plugin tool cannot replace a Dex tool. If its name is already in use, Dex
leaves it out and logs a warning.

## Hooks

A manifest can declare `"hooks": ["task.changed"]`. The Hook is part of the
permissions that the Owner confirms. A plugin with a Hook still needs a
trigger. **A Hook gets each committed Task change of all Bots**, with the
entry content and the current Task title, status, and Assignee. Install a
Hook only from a plugin that you trust with all Task content.

The Hook receives `type`, `entryId`, the plugin config, the Task, and the
entry. See the [SDK types](../../plugins/sdk/index.d.ts). The Task is the
Task when Dex calls the Hook, not when the change was committed. The Hook
gets no Source config, no secrets, and no `dex.fetch`. It has no Dex write
path. Dex ignores the result and does not write Events from it.

The `plugins` row keeps the Hook cursor, the failure count, and the last
error. The cursor is the last `task_entries.id` that the Hook got or
skipped. Entry IDs increase in commit order, so the Hook gets the changes
in order, one at a time. Dex calls the Hook after the commit and outside
the Task transaction, so a Task write never waits for a Hook. A commit
wakes the Hook worker. The worker also reads the cursors each minute.

The Hook starts at its first enable, after the newest entry. It does not
get the Task history from before the install or the first enable. Until
then, the cursor is empty. The migration leaves the cursor empty for each
installed plugin.

**A disable pauses the Hook. It does not skip changes.** Dex makes no Hook
calls while the plugin is disabled. When the Owner enables the plugin
again, the Hook continues from its cursor and gets each change from the
pause, in order. Settings shows this to the Owner when the plugin is
disabled. An update that keeps the Hook keeps the cursor. An update without
the Hook ends the Hook and empties the cursor. An update that adds the Hook
again starts a new Hook: after the newest entry if the plugin is enabled,
or at the next enable. A deleted and installed plugin is also a new Hook.

Delivery is at least once. Dex moves the cursor only after the call
returns. A stop or a restart during a call keeps the cursor, so the Hook
gets the change again. A config, enabled, or package change during a call
discards the result, and the next call uses the new state. Use `entryId` to
find a change that the Hook already got.

A thrown error or a timeout is a failure. Dex keeps the cursor, adds one to
the failure count, and saves a diagnostic without the entry content or the
script error text. It tries again after one second times the failure
count. The delay is in memory, so a restart or an Owner change tries again
at once. After 10 failures for the same change, Dex skips the change,
saves the diagnostic `Skipped Task change <id> after 10 failed attempts`,
and continues with the next change. A successful call clears a failure
diagnostic and keeps a skip diagnostic. A package update resets the
failure count and clears the last error.

A full VM budget is not a failure. Dex tries again after one second. Dex
gives each plugin at most one change at a time in turn, so a slow or
failing Hook does not hold the Hooks of the other plugins. **Integrations →
Plugins** shows the last Task change, the failure count, and the last error
of each Hook that started.

## Tool policies

A manifest can declare `"hooks": ["toolBefore"]` with
`"toolBefore": {"tools": [...]}`. The list names 1 to 32 distinct exact tool
names, such as `bash` or `notes_file`. A pattern is not a name. The list is
part of the permissions that the Owner confirms. **An enabled policy decides
each call of its tools by every Bot.** A disabled policy decides nothing.

Dex runs the policies of a call in the engine extension `tool-gate`. It is
the one native `beforeTool` hook, the last built-in extension of each
conversation, and no input removes it. A Bot does not open with another
`beforeTool` hook, so no hook changes the arguments after the gate or parks
the call. PiG validates the arguments and applies their defaults before the
hook. The policy gets these effective arguments, and the tool gets the same
arguments. The gate covers each model call and each call from a code mode
script.

The policy receives `type`, the tool name, the arguments, `botId`,
`caller`, and the plugin config. `caller` is `code` for a code mode call. It
gets no Source config, no secrets, and no `dex.fetch`. It has no Dex write
path. It returns `{decision, reason?}`, where the decision is `allow`,
`deny`, or `ask`, and the reason has at most 500 characters. See the
[SDK types](../../plugins/sdk/index.d.ts).

For `bash` and `monitor_create`, the policy sees the `env`
references and the `vault` flag before the tool resolves any values. Dex
does not send resolved vault values to plugins. `vault: true` gives the
command every effective vault secret. A policy that limits secret access
must return `ask` or `deny` for that flag.

Dex calls each enabled policy of the tool in plugin name order. **Any deny
wins. A thrown error, a timeout, an invalid result, or a full VM budget is
a deny.** Without a deny, any `ask` asks the Owner. Otherwise the call runs.
A deny is a tool error that says that nothing ran. The gate never waits for a
slot or an answer. A stop of the call during a policy stops the call. Where
the plugin host is unavailable, a tool with an enabled policy does not run.

`ask` denies the call and asks the Owner with a `tool` Question in the same
Session. The options are `Allow <tool> once` and `Deny`. See
[Tool approval](sessions.md#tool-approval). A code mode call that a policy
asks about is denied without a Question. The model must call the tool
directly.

For a plugin tool, the gate saves the package digest, the plugin
generation, and the Source generation of the call with the arguments digest
in the task memo. The tool compares this state when it starts and refuses a
call whose plugin or Source changed after the gate. A plugin tool without a
saved decision does not run while a policy names it. A native tool has only
the gate check. A policy that the Owner enables during a call applies to the
next call.

## Signed Webhook

Install the built-in `webhook`, enable it, and create a Source. Set the
write-only `webhookSecret`. Use the Source URL shown in Settings. Each
request supplies `X-Dex-Delivery` and `X-Dex-Signature`. The signature is
`sha256=<hex HMAC-SHA256 of the exact request body>`. The request body is
JSON with `type`, `objects` (references with `type` and `key`), and
`occurredAt`. Optional fields are `changeKey`, `revision`, `title`,
`content`, and `sourceUrl`. The plugin permits any event and object type
and declares both routing rights. The Source decides where the Events go.
It returns `204` after commit. An invalid signature returns `401`.

The Go Webhook Source API and the former `/hooks/webhook/{sourceId}` route
are removed. Dex drops both old Source tables and closes open waits in
`webhook/` namespaces with a Timeline reason. Events, links, and wait history
stay. The Owner must create a new Source and set its secret. Senders use the
new URL and secret with the same payload and signature format. Reduce any
body above the new 1 MiB limit before sending it.

## GitHub plugin

The built-in JS `github` plugin tracks pull request heads, reviews, and
completed check suites for one repository per Source. Set `repository` to
`owner/name` and `pulls` to the PR numbers to poll. Set the write-only
`webhookSecret` and `token` secrets. The plugin can fetch only
`https://api.github.com`.

- Webhook: Dex verifies `X-Hub-Signature-256` and uses `X-GitHub-Delivery`
  as the receipt key. Events of another repository get `400`. Other event
  types, such as `ping`, get `204` and write nothing.
- Poll: the plugin reads the review list of each PR, 100 reviews per page,
  with the Source token. It skips pending reviews.
- Subscribe to the Pull requests webhook for `pull_request.head`. Only
  signed `opened`, `reopened`, and `synchronize` events supply a head
  snapshot from `pull_request.head.sha` and `pull_request.updated_at`.
  A snapshot is for one PR and uses the existing `resolveWait` right.
- `review.submitted` uses the change key `review:<id>`, so a review from
  the webhook and from the poll makes one Event. Only a review from an
  `OWNER`, `MEMBER`, or `COLLABORATOR` with a login keeps `resolveWait`.
  Other reviews are record-only, so they never go to Board. A review's
  `commit_id` identifies its evidence, never the current PR head.
- Tool `github_comment`: the plugin posts a comment on a PR of the Source
  repository with the Source token. The token needs the rights to comment.
  With a `taskId`, Dex links the PR to that Task. The tool is not repeated
  after a restart, so the model must check for the comment.
- `check_suite.completed` is record-only. Its change key includes the suite
  ID and its update time. Dex does not hold a suite whose PRs match
  different Tasks. The JS plugin gets no new right for this.

The JS plugin does not create Tasks from issues. Attach its held Events from
Board, or link a PR to a Task with `github_comment`.

## Removed Go plugins

Dex no longer has the Go GitHub and Email adapters or the `internal/plugin`
seam. Their routes, polls, tools, settings API, and **Settings →
Integrations** page are gone. The old page opens **Integrations → Plugins**.
`/api/health` no longer lists plugins. The name `email` stays reserved, so a
JS plugin cannot use the old `email/<sourceId>` namespaces.

Migration `20261129180000_retire_go_plugins` runs once at start:

- It closes each open wait in a `github.com/repository/*` or `email/*`
  namespace. Each affected Task gets one system note for each plugin, such
  as "Closed waits because Dex removed the legacy GitHub plugin." Waits that
  are resolved or already closed stay as they are. Waits of JS plugins, such
  as `github/<sourceId>` and `webhook/<sourceId>`, stay open.
- It drops the `plugin_github_*` and `plugin_email_*` tables, their older
  names without the prefix, `enabled_plugins`, and `applied_plugin_migrations`.
  This deletes the old Webhook secrets, review pull tokens, Email Sources,
  and IMAP passwords. Back up `control.sqlite` before the upgrade if you need
  them. A downgrade does not restore them.
- It keeps the Events, receipts, holds, Task links, and Timeline entries of
  the old namespaces. Task detail shows those links and their closed waits,
  and Board still shows held old Events.

Dex does not copy old settings or credentials to the JS `github` plugin and
does not install it. To continue, the Owner installs the JS plugin, adds a
Source, and enters a new secret and token. The JS plugin does not create
Tasks from `issues.opened`, and no production path adds a Task wait. Dex has
no Email plugin.
