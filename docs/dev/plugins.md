# Plugins

A Plugin is TypeScript or JavaScript code with a Sources module, a Tools
module, or both. **Integrations → Plugins** is where the Owner installs and
inspects packages. A package's details show its declared modules. In a Bot's
**Integrations**, the Owner selects individual Tools.

![Plugin Sources and Tools execution paths](../assets/plugins.png)

[Diagram source](../assets/src/plugins.puml)

## Package and permissions

Write a single `.ts` or `.js` file, or a directory with `index.ts` or
`index.js`. The default `definePlugin` export declares metadata, Sources,
Tools, and their handlers. Dex compiles relative imports from the plugin
source tree with Go esbuild. A separate QuickJS VM extracts metadata without
network or credentials. Each invocation gets its permissions from the approved
SQLite snapshot. A plugin can declare up to 16 Tools, and each schema can be up
to 16 KiB.

The managed directory under the data directory is `plugins/`. Local edits,
API saves, and startup scans share the same reload service. The file watcher
waits for 250 ms of inactivity before it reloads changed Plugins. API saves
return the reload result directly. Dex keeps the last
approved manifest and script if compilation fails or a draft adds permissions.
The Owner confirms the exact candidate digest to activate an expanded draft.
New modules start disabled and new Tools require separate Bot grants. For
existing installations, Dex checks the stored ZIP once to initialize the
approved snapshot. The built-in Sources ship with Dex and use the same
compiler.

Each module declares its own configuration, credentials, and network targets.
A Source has a separate cursor and credential set. All Bots granted a Tool in
the same plugin share its Tools configuration and upstream identity.
Hot reload keeps the Source identity, Event Session, and poll cursor.
An in-flight invocation can settle after a same-permission reload. A call
must pass new admission checks before it uses the next snapshot.

See the [SDK types](../../plugins/sdk/index.d.ts) and
[built-in source examples](../../plugins/).

## Sources

A Source is a subscription bound to one Bot and one persistent
[Event Session](sessions.md#event-sessions). It collects signed webhook
deliveries or polls a provider using a cursor. The first built-in packages
are signed Webhook, GitHub, and RSS/Atom. The first RSS poll sets a baseline.
Use the subscription settings to inspect history, set preferences, and open
its Event Session. To change the Bot or upstream identity, create a new
subscription.

Dex accepts public webhooks at `POST /hooks/sources/{id}`. For an ingress
proxy, allow the new path for the intended subscription. Dex verifies webhook
signatures in the host. For the settings groups under `/api/settings/plugins`
and `/api/settings/sources`, use the [OpenAPI document](../../api/openapi.yaml).
Source settings cover subscription configuration, preview, Event history,
and triage preferences.
A poll preview can read Plugin files and keys. Dex rejects writes, deletions,
and Artifact publication during a preview.

Scripts emit `type`, `changeKey`, `objects`, `revision`, `occurredAt`,
`title`, `url`, `summary`, and `author`. The host assigns the Event ID,
namespace, and receive sequence. Titles are limited to 200 characters.
Summaries are plain text and limited to 2,000 characters. URLs must use HTTPS
and are limited to 2,048 bytes. Treat all external fields as untrusted data.
The receipt key deduplicates repeated deliveries. The change key deduplicates
a change received by both webhook and poll. Dex commits a poll page and its
cursor in one transaction.

By default, Dex stores Events for inspection. With triage enabled, a Source
can run the same batch process on a schedule or after the intake commit.
A trusted match also goes directly to the waiting
[Monitor](tasks.md#waits-progress-clock-and-main-wakes).
GitHub review matches require a verified repository and an Owner, member, or
collaborator as the review author. A CI Monitor matches the Bot, Source, pull
request, commit SHA, and event type. It does not filter by GitHub App.
A successful suite emits `check_suite.passed`. Other completed suites emit
`check_suite.completed`. A single match does not mean that all required
checks passed. Custom Sources
and generic webhooks have no wait-resolution authority by default.

After 30 days, Dex can clear display fields from a new Event if no reference
or pending work needs it. Dex keeps matching and deduplication records.
Session history has its own retention rules.

## Tools

A Tools-only package works with zero Source subscriptions. Each call receives
its arguments, public module configuration, and a call identifier. The
script returns a bounded result. Tools have no Source selector or automatic
Task links. The built-in GitHub package collects Events. Use an existing
authorized path to publish a GitHub comment.

Native Deferred registration supplies the direct tool call and code mode.
Connected CLI grants select Tools for the actual Bot and bind CLI descriptors
to the same registrations. CLI `tool_search`, `call_tool`, and `codemode`
use that catalog. Dex filters names that collide with registered tools.

Interactive Sessions, Tasks, ordinary Child Sessions, and Automations can use
the Tools selected for their Bot, subject to their existing permissions.
Event and Dream Sessions, dedicated Event report turns in Main, and read-only
research children have no Plugin Tools. Dex checks the initiating Bot,
Session, active input, stop state, applicable Task generation, Tool grant,
package digest, and configuration version before execution. An earlier grant
cannot override a revocation. Selecting a Tool grants availability. An
external write requires Owner authorization for the action.

A Tool with `approval: "always"` requires an Owner answer for each call.
Dex binds the answer to the Session, call, arguments, approved snapshot,
and grant. Dex checks the grant again before it consumes the answer.

Dex records call receipts and marks Plugin Tools `ReplayUnsafe`. If a request
has gone out and the call times out or is cancelled, the external outcome is
unknown. Check the upstream state before retrying. Dex does not automatically
replay these calls. Each CLI retry creates a new call ID.

## Plugin data and diagnostics

The VM and the `plugin_data_*` tools use the same store. Dex takes the Plugin
name from the invocation context. File operations stay under
`plugin-data/<name>/` in the data directory. They reject symbolic links and
parent paths. The default limits are 50 MiB and 4096 entries per Plugin.
SQLite stores JSON values in `plugin_kv`. The default limits are 10 MiB,
4096 keys, and 256 KiB per value. Reads and lists exclude expired keys.
The host removes expired rows on the next write.
Uninstalling a Plugin removes its files and keys. A new installation with
the same name cannot update or cite the previous installation's Artifacts.

A module needs the approved `artifacts: { write: true }` permission to
publish a file of up to 10 MiB. Events contain references to specific
versions. Dex checks ownership before it accepts the references.

The Sources and Tools modules of a Plugin share its files and keys. Do not
use them to store credentials. The host resolves credential handles for
requests and HMAC operations. It masks known credentials in diagnostic
messages and fields. The process keeps the 256 most recent log entries in
memory across all Plugins. The settings API filters them by Plugin name.

## Script isolation and capacity

`internal/pluginhost` validates packages and runs each invocation in a fresh
QuickJS VM. Scripts get scoped credential handles. The host verifies signatures
or injects credentials into requests to approved targets. Scripts cannot read
Vault directly or replace a managed authentication header. The host checks
the target origin and method for each request. Redirects require an explicit
request and a new check at each hop. Access to private addresses requires
the Owner to approve the module's private network permission. The host
filters sensitive response headers and redacts secrets at the response and
output boundaries, including errors, logs, and persisted results.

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

## Upgrade from v1 Plugins

These steps apply only to installations that predate the Sources and Tools
split. For an existing installation with both modules available, see
[Package and permissions](#package-and-permissions).

Before the first start with the new version:

1. Inventory installed packages, subscriptions, upstream identities, webhook
   senders, and Bot grants. Check every unresolved Tool call against its
   upstream state.
2. Stop writes and take a backup of the full Dex data directory. Verify that
   the backup can be restored.
3. Start the new version. Dex applies the forward migration on startup in one
   transaction.

The migration removes legacy package and subscription settings, Tool grants,
scoped credentials, cursors, and Source trust. It cancels old Source waits and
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
