# Accounts

Dex starts with one administrator. Run `dex token` on the host and use the
access token to sign in. Existing installations keep their stored token.
The server links its digest to the initial administrator and verifies it
with the same account checks that apply to other credentials. The API
requires a user credential on loopback. Sign-in, sign-out, claims and
recovery have their own credential rules.

## Account claims

An administrator reserves a new name and role in Settings. The administrator
sends the one-time code privately to the recipient. In a signed-out browser,
the recipient selects **Use a claim code** and enters the code within 15
minutes. The recipient saves the personal token before signing in.

The [claim migration](../../internal/db/migrations/20261229100005_account_claims.sql)
adds `account_claims`. It stores the code digest, unique name, role, issuer
and expiry. A claim code cannot authenticate a request. The first browser
to redeem it receives the token. There is no separate identity check.
Anyone with an unused code can claim the new account first.

The server consumes the code, verifies the issuer still has administrator
access at the original login epoch, creates the account and personal Bot, and records the token digest
in one transaction. A failed transaction leaves the code available until
expiry. After expiry an administrator can issue a new code for that name.
The server never issues a claim code for an existing account.

Earlier previews gave administrators the initial member tokens. The migration
revokes those tokens and preserves the offline owner token. Existing preview
members cannot sign in again with the exposed tokens.

## Personal recovery

A signed-in holder can open **Settings → General → Account** and create
a one-time recovery code. The page uses `POST /api/session/recovery-code`.
The server stores only the digest. The code expires after one year. An
administrator cannot issue a code for another account. An account with no
live login or valid recovery code stays locked.

On the sign-in page, the holder selects **Use a recovery code**. The form
sends the code to `POST /api/recover`. Recovery requires an active account.
The server consumes the code, revokes old logins, and issues a replacement
token and recovery code in the same transaction. The holder signs in with
the replacement token.

## Browser sessions

`POST /api/session` exchanges the personal token for a separate browser
credential. A browser credential cannot start another session. **Sign out**
in **Settings → General → Account** revokes the credential in the current
cookie, clears the cookie, and reloads the Web console. Other browser
sessions can continue. If an earlier browser stored the access token itself
in the session cookie, sign-out clears the cookie. Recovery revokes the
access token and all its browser sessions.

## Ownership

The [account migration](../../internal/db/migrations/20261229100001_accounts.sql)
creates five tables in `control.sqlite`.

- `users` stores a unique name, a role, the default Bot and an optional
  disable time. The roles are `admin` and `user`. Triggers keep the user IDs
  and prevent removal of the last active administrator.
- `user_tokens` stores a SHA-256 digest and a revocation time for each token.
  New tokens expire after 400 days. A role change, suspension or
  reactivation revokes earlier login tokens and pending invitations
  from that user. A role change does not end a suspension. The server
  checks the token and current role on each request.
- `bot_workspaces` maps a user and a Bot to one unique runtime ID.
- `resource_grants` records access to a Bot, Provider or Runner. Partial
  unique indexes enforce one active grant per resource and user, and one
  active assignment per Runner.
- `audit_events` records the actor, subject, action, resource and time.
  It excludes messages and credentials.

Account migrations start after
[`20261228160000`](../../internal/db/migrations/20261228160000_provider_instances.sql).
That migration rebuilds the Provider table. The account migrations retain
its directory, legacy route and connection fields.

The migration adds `owner_id` and `shareable` to `bots`, `providers` and
`runners`. It adds `bots.deleted_at`, `providers.builtin_id` and
`runners.cleanup_required`. Existing resources belong to `owner`.
The migration keeps their IDs. The initial account is an administrator.
The default Bot for that account is `default`.

The [Session migration](../../internal/db/migrations/20261229100002_session_accounts.sql)
adds `sessions.user_id`. It preserves Session IDs, parent links and the ID
watermark. Channel keys and native execution IDs are unique within a user
and Bot. Event source keys are unique per user. Old Sessions belong to
`owner`. The migrations remove no application columns or files.

The [installation migration](../../internal/db/migrations/20261229100020_account_installation.sql)
removes the startup switch used by earlier Draft builds. Startup also bridges
earlier Draft databases that recorded account migrations under
`20261228160001` through `20261228160020` or `20261228200001` through
`20261228200020`, verifies schema and foreign-key integrity, and then applies
any missing `20261228180000`, `20261228190000`, `20261229100000`, and
remaining account migrations while preserving single- and multi-user data and
credentials. It retains existing
account credentials and workspace IDs. An earlier Draft might have deleted
the original access token when the operator enabled accounts. Sign in with
the remaining account credential or its recovery code in that case.
Recovery for the initial administrator installs a separate service
credential. The service uses it for health and maintenance checks.
Recovery revokes the previous bearer and browser devices.

On startup, an old pending Web input without an account grant settles as
unanswered. Its text stays in history. Review it before you send a new
message. An already dispatched CLI turn keeps its existing receipt.

Run an explicit schema rollback before you start a pre-account release.
Rollback checks for other user IDs and other owners before it removes
account data. A disabled account still blocks rollback. Archived Bots
also block rollback because an old release would open them as active Bots.
For a downgrade to the previous Draft, the migration restores its
account startup marker if account credentials exist. A rollback to the
pre-account schema retains the current stored installation token. Remove
any revoked `DEX_TOKEN` value from the service environment before you start
the old binary. The old binary cannot check account revocations.

## Access and execution

An owner can use a resource without a grant. The owner must first permit
sharing. An administrator can then grant use to a specific user. An
administrator can only read Sessions and uploads that belong to their account.
A user keeps read access to their own history, items and context after a
Bot or Provider grant ends. Session changes and new runs require current
access to the Bot and model. The server checks the signed-in user and token
before it sends transcript or change stream events. It rechecks idle change
streams and closes them when the account or token expires.

The Web client opens the signed-in user's Board, Sessions, Prompts,
Artifacts, Automations, Events and Integrations. It supports creating
Sessions and attaching files in the user's Bot workspace. The Board reads
Tasks, Sessions, Automations and Monitors for that user. The Work list and its
bulk seen action use the same user scope. Change events go
only to that user's stream. Personal Runner, Channel and user settings
use the same account scope. Administrators can manage Users and Sharing.

An administrator can discover the host's SSH configuration. The response
includes configured aliases and candidate identity file paths. It contains
no private key contents. A user cannot call this operation.
Administrators can use the host maintenance and update controls,
read system operation logs, create database snapshots and browse host
project directories outside Dex's private data directory. They can also
configure HTTPS Previews and manage Docker Runner hosts. A Preview link
can be opened by the administrator who created it in an authorized turn.
Administrators can configure host plugins and manage the Telegram Manager.
Managed Telegram setup is available on Bots they own. A pending setup keeps
the initiating administrator's login epoch and cannot install a credential
after that authorization changes.
The OpenAPI coverage table records route and permission coverage. A route
probe establishes that the request reaches the designated handler. Each
feature's tests establish the supported behavior. Earlier batch results
record the state at their respective commits.

The server checks execution access separately. Shared Runner assignments
require verified cleanup before the first handoff and every reassignment.
No backend in this preview provides that proof. The API returns a conflict
when an administrator tries to assign one. Personal Runners keep their
owner and credentials.

The [database guards](../../internal/db/migrations/20261229100004_account_guards.sql)
quarantine a Runner in the same statement that revokes its grant. The
[handoff guard](../../internal/db/migrations/20261229100008_runner_handoff_guard.sql)
revokes preview assignments, quarantines those Runners and removes their
machine credentials. It rejects new assignments while verified cleanup
is unavailable. A release or connection close does not prove cleanup.
A new Bot or Provider with a reused ID needs fresh grants.

## Application and host access

The application uses the caller's user ID for private Sessions, chats,
Tasks, Memory, uploads, Artifacts and workspaces. An administrator has the
same ownership checks as a user. These checks apply to the API, database
queries and tools that access application data.

The host operating system is a separate trust boundary. A local Runner or
host plugin runs with the Dex process user's OS permissions and can read
files that user can access. Dex provides no per-account OS sandbox for this
execution. An operator who can read host files can also read a control
database backup. An administrator can create a backup through the API. The response contains the snapshot name, size and creation time.
The snapshot file uses mode 0600 and stays on the host.

## Personal Runners

Personal Outbound Machines use the existing HTTPS connection protocol.
Only the owner can issue a code, revoke enrollment, delete the Runner or
read its connection, resources and desktop status. Outbound Machines do
not use SSH host keys. Host SSH discovery and probing require an
administrator.

A machine code and token belong to the personal Runner and the owner's
account epoch. Legacy enrollments require a new code. Deleting a Runner,
revoking enrollment or invalidating the owner's account closes the old
socket. A new enrollment uses a new credential. Machine release routes
verify the current credential. Machine CLI tools require the active
input's CLI grant. The machine credential does not authorize tool calls.
Legacy Tailcat configurations remain outside this path.

The Bot Runner list shows only the signed-in user's personal Outbound
Machines. Directory and recent project reads require an explicit personal
Runner ID with a current connection. The project list uses the user's own
Sessions for that Bot and Runner. These routes never use a host default
Runner. The user can set a personal Runner on an unused Session before
choosing a model. The user can select a project on that Runner after
choosing an authorized model. A saved location includes the current
enrollment. Re-pairing does not renew access to Sessions bound to an
earlier enrollment. The user's history remains available.

Reset prepares a fresh default workspace on the Runner of the user's Main
Session and closes the user's idle Bot runtime. Explicit project paths and
earlier workspace files stay on the personal Machine.

An account can configure an existing OAR runtime on its personal Outbound
Machine with the Provider API. It specifies the Runner ID, runtime ID and
model IDs. It must not specify a command, HTTP endpoint or API key. The
Main Session must be bound to the same current Runner before the account
selects a CLI model. The personal CLI Provider cannot be shared.

Dex saves the selected Bot, Provider and Runner enrollment with each input.
It checks them before it sends work to OAR, when it accepts output and
when the CLI invokes a tool. An unfinished dispatch receipt prevents a
repeat after a restart. The runtime view and task stop use the caller's
active CLI handle. With an HTTP-capable runtime, the CLI MCP grant permits
the personal Prompt tools during that input. The account's Dex transcript
supplies context to the next CLI input. Dex closes the OAR handle and
expires the grant when the input ends.

The host status and maintenance APIs require an administrator. Backup
and status responses list snapshot metadata. The host filesystem controls
access to the snapshot itself. Local OAR discovery and setup require an
administrator. Users can discover and set up OAR on their own enrolled
Runner.

Each user has one Engine with a separate catalog and Memory repository.
The original account uses the original data directory and Bot IDs.
Other accounts use `users/<user-id>` below that directory. The Engine
opens `agents/<runtime-id>/state.sqlite` and `agents/<runtime-id>/workspace/uploads`
relative to the account directory. The account chat engine installs Memory,
Prompt and Task tools, and a reader for uploaded files. HTTP and chat access
the same personal Prompt library through the settings service. The Prompt
transaction checks the grants of the original input and the model that
issued the call. The Web client uses the same Bot ID for all users. The
server resolves each runtime ID from the signed-in user.

The Task service scopes each list, lookup and change to the user. Task
tools use the initiating Session's user. The database requires Tasks,
linked Sessions and input receipts to have the same user. The operation
key is unique per user.

When a Task starts, the service creates its Delivery Session and saves
its Bot and Provider grants in the same transaction. The receipt worker
runs the Session in that user's Engine. Task tools check the saved grant
before a change. The worker checks it again before it saves the outcome.
A replacement grant does not authorize an old delivery. The user can read
the Delivery Session transcript and post guidance to the Task Timeline.

A Submission inherits its user from its Session. The database requires
parent inputs, sender Sessions and child results to belong to that user.
Source keys identify retries within one user. Two users can receive the
same source key without sharing a receipt. The migration keeps existing
receipt IDs, input order and Task links.

The server checks Bot and HTTP Provider access before admission and on
each outbound request. Each admitted input records the grant versions
and the selected model. Revoking and restoring a grant requires a new
input. The transport discards response bytes read after a grant changes.
It sets the credential only for the configured API endpoint and rejects redirects.
The [Provider migration](../../internal/db/migrations/20261229100006_pin_shared_provider.sql)
blocks changes to the connection or route while any grant is active. Account
mode accepts explicit HTTPS endpoints for the supported HTTP protocols. It
keeps directory, connection and session token data from the legacy server in
storage and excludes transport-specific credentials from account requests.
To change either field, revoke all grants or stop sharing first. The owner
can then save the new destination. An administrator must grant access again
before a member can use it. Shared Bot users select
their own authorized model. A temporary failure can use a backup selected
from the user's Bot settings. For a shared Bot, the user's default Bot
provides these settings. Both grants must still be valid before a backup
request. The account service limits host execution and Vault lookup. It
allows remote MCP connections from account-owned declarations.

The [record migration](../../internal/db/migrations/20261229100003_account_records.sql)
adds `user_id` to Tasks, Prompts, Automations, Dreams and Operations. It
assigns existing rows to the original administrator. Prompt names are
unique per user. The [Prompt ownership migration](../../internal/db/migrations/20261229100010_prompt_owner_required.sql)
requires a user on every write and preserves existing owners. Monitors
belong to their Session through a foreign key.
Task entries belong to their Task. Users can create ready Tasks, update
their own Tasks and post Timeline entries. Starting delivery checks Bot
and Provider access inside the write transaction.

Each account has its own Artifact store. The original owner keeps the
existing Artifacts and legacy links. Chat and Task delivery tools publish
from that account's Bot uploads. The account can read past Versions after
Bot or Provider access ends. Renames, deletes, and tool writes require
authorization.

Users can list, create, resume and stop quiet Task wait Monitors through
their own Delivery Sessions. The original delivery grant must still be
valid. The Monitor detail route can read a stored scheduled check command
for the same account and Session. Host command Monitors also require a
current administrator grant and an authorized local Runner.

Automation settings, runs and results belong to the account that creates
the Automation. Manual and scheduled runs use the account's Bot workspace
and authorized model. The schedule and each run store their grant versions.
Save the Automation after a grant changes to authorize future scheduled
runs. Old queued or running work cannot use the new grant. The Automation
keeps past runs and results for the account.

Automation results stay in the initiating account. An administrator can
choose a host project and send results to a paired channel for a Bot they
own. The run records its host and channel grant. Admission and channel
delivery check the initiating account and the recorded grant again.

Existing schedules keep their settings and history on upgrade. A due
schedule without a host or model grant needs the account owner to save
the Automation again. Check the run history for skipped work.

Event subscriptions, deliveries, credentials, preferences and Held Events
belong to the initiating account. The embedded webhook accepts signed
deliveries for that account. Realtime and scheduled processing use the
account's Event Session and authorized Bot model. A successful report adds
the selected Events to that account's Held Events. Attaching an Event adds
it to an open Task in the same account.

The subscription records the Bot and Provider grants. A replacement grant
does not authorize an old batch or Held Event decision. Save the settings
again to accept new deliveries. The account can still read its existing
deliveries and Event Session.

Account mode loads only the embedded webhook package for Event execution.
The original account can still read its stored RSS archive. Poll previews
require a poll handler. Archive refresh and retry require an isolated poll
runtime.

Dream execution and host maintenance require an administrator.
Maintenance responses expose operation status, logs and backup metadata.
The API does not serve the backup file.

## Recovery

Before migration, stop the service and back up the complete data directory.
To roll back, restore the complete pre-upgrade backup to a separate directory.
Never restore an old control database over a directory with newer private
files. A pre-upgrade backup can still contain the old access token. Keep
the upgraded directory separate for recovery.

The current server removes the stored token when the initial
administrator's login epoch changes. For example, recovery increments
the epoch and returns a replacement token. The original token remains
invalid after restart and is absent from a subsequent schema rollback.
The server rotates its separate maintenance credential in the same
transaction. The recovery response does not expose that credential.
The old release at `bf08c7b7` attempts to create the default Bot on startup.
The account schema rejects that insert when there is account data. This
guard also applies to snapshots from `VACUUM INTO`. Keep old binaries and
direct database readers away from an account data directory.

## Personal settings and Bot avatars

Model templates use the public built-in catalog. HTTP model discovery can
use a saved key only for a Provider that the caller owns. The submitted
endpoint and protocol must match the saved values exactly. Discovery does
not follow redirects. An account with a Provider grant can run its
authorized models. Only the owner can query quota status or delete the
Provider. HTTP Providers have no quota interface. Deletion revokes active
grants in the same transaction. Creating a Provider with the same ID does
not restore the old grant or credential.

Each account has a separate context limit, Quiet Hours schedule and Provider
group configuration. The limit applies to the account's API models. A
Provider group can reference an OAR Provider that the caller owns. Changing
a group does not start an OAR runtime.
Account channel delivery requires an authorized workspace binding. The
administrator can manage the host 1Password connection. Members cannot
query its status or change it.

A Bot owner can upload an avatar to the database. A user with an active
Bot grant can read the image. When the grant ends, the image request
returns 404. The image route reads no workspace files.

## Channels

Each account configures Telegram, Feishu, and WeChat in its own Bot
workspace. Other accounts that share the Bot cannot read or change those
settings or select its notification targets. The API omits credentials.
The control Vault stores new platform credentials under the workspace
runtime ID. Existing settings remain visible to the original owner. Dex
restores valid workspace channel connections on startup.

A verified Telegram or Feishu webhook goes to the workspace that installed
the credentials. WeChat uses the account's QR login and polling worker.
Each inbound submission pins the Bot and model grants. The service checks
them again before execution, outcome storage, and reply delivery. A later
grant cannot authorize an old submission. After a Bot grant changes,
save the channel configuration again to start its transport.

Channel approvals require the account that requested the change. The
confirmation checks its grants again before it writes settings. The
host Telegram Manager and managed setup require an administrator. Private
feedback uses a scoped delivery receipt and clears the draft after
terminal delivery. Legacy channel menus and automatic IM notifications
from Automations still require compatibility work.

## Skills and Vault

An account shares its personal Skills among its own Bot workspaces. Bot
Skills live under the caller's runtime ID. Each user of a shared Bot edits
and reads their own files. The Bot-level Skill can override a personal
Skill with the same name. The account runtime uses read-only Skill tools
with the same grants as the initiating input.

Each Bot workspace has a different Vault key. The control Vault encrypts
these keys. A workspace key encrypts that workspace's values in
`control.sqlite`. The Vault API and the runtime metadata tool return names
and timestamps. They never return values. The account Vault does not
inherit the host Vault or the shared Bot creator's Vault.

Reload targets only the caller's active Bot workspace. An in-use workspace
can return a conflict. The Skills and MCP catalogs are public discovery
services. A catalog search does not turn on an integration.

## Remote MCP

An account shares its personal MCP declarations with its own Bot
workspaces. A Bot declaration belongs to one account and one Bot
workspace. These scopes are separate from legacy host declarations and
credentials. A Bot declaration can read a reference from its workspace
Vault. Personal OAuth can use a public client or dynamic registration.
The personal scope has no Vault entry API for static credential references.

Account MCP uses the Streamable HTTP transport. Requests use public HTTPS
destinations and reject redirects. Host commands and stdio return an
error. Remote tools check the input's Bot and model grants and the current
MCP declaration. They discard results when access changes during execution.

OAuth binds the attempt to the initiating user, declaration and access
version. Native start and browser callback require that account's login.
The login cookie stays SameSite=Strict. OAuth uses a separate
SameSite=Lax cookie for the callback. The callback checks the original
host and the browser binding, then revalidates the initiating credential.
The commit checks the declaration and access version again before it
stores the encrypted token.
Host plugin installation, source, settings, secrets, and tools require
an administrator. The application checks the initiating account before
it opens host access.
