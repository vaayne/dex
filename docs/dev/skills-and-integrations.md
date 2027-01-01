# Skills and Integrations

This document describes how dex loads skills, MCP servers, vault secrets, and
`AGENTS.md` for a bot, and how it reloads them.

Dex finds skills in `<data dir>/.agents/skills/`, then the Bot's
`<data dir>/agents/<id>/.agents/skills/`, then `<cwd>/.agents/skills/` on the
Session's Runner. The narrowest level wins. Dex reads equal real paths once
at the narrower level. It does not search the user's home for skills.

Dex saves each Session's `cwd` in `control.sqlite`. Without a Session override,
Dex uses the Project location or the local Bot workspace. A child can inherit its parent's directory only
on the same Runner. At admission, Dex adds the directory's `AGENTS.md` after
the Bot's Shared and role instructions for API models. The `workdir` section names the execution directory. CLI hosts read rules from their working directory.

`GET /api/directories` lists visible host directories with the same path validation
as working directory changes. It follows directory symlinks, marks Git repositories, sorts
names without case, and returns at most 500 entries. It requires the same API
authentication and never returns file contents. `GET /api/bots/{botId}/workdirs`
returns `workdirs`, a list of distinct Session paths in activity order with one control query.
It checks each path and returns up to eight existing directories.
The Session picker uses these routes because a remote browser cannot select host paths.

`PUT /api/bots/{botId}/sessions/{sessionId}/workdir` changes the cwd for the
next message. Main, separate Web sessions, and child sessions can set it. The API and `session_update`
tool share one path validator: trim, expand `~` or `~/`, require an existing
absolute directory, and clean the path. Empty clears the override.
The foreground tool writes control state before it commits native
`harness.Configure`, so later tools in the same run use the new directory.
Sessions can update themselves or direct children. Main can also update a
Task delivery Session that it manages. With direct Owner input, Main can update
[a standalone Session of the same Bot](sessions.md#session-permissions).
Dreams cannot use the tool. Channel input
uses Main's saved working directory. The Session header refetches on tool
completion and run completion. For an explicit `cwd`, native input uses absolute
upload paths. The transcript keeps workspace-relative upload paths.

## Skills

A directory with `SKILL.md` is one skill. Discovery stops there and skips
hidden directories and `node_modules`. The YAML front matter needs a
`description` of 1 to 1024 characters. An optional `name` overrides the
directory name. At one level, the first path wins and Dex reports duplicates.

Dex embeds one read-only [Dex skill](../../internal/engine/builtin/dex/SKILL.md)
in the binary. `skill_list` lists it under the `builtin` scope. Read its index
with `skill_read` at `builtin/dex/SKILL.md`. The shared `dex-guide` lists the
workflow topics. Read details with `skill_read` at
`builtin/dex/references/<topic>.md`. These paths belong to the skill tool.
A working directory or managed skill named `dex`
keeps its own path and cannot replace the embedded files. Dex does not install,
sync, or commit built-in files. The same paths work through OAR `call_tool`
when the Dex bridge exposes `skill_read`.

The Web [catalog](../../apps/web/src/lib/genui/catalog.ts) generates
[`genui.md`](../../internal/engine/builtin/dex/references/genui.md). Run
`mise run generate genui` after a catalog change. A single `skill_read` returns
the inline JSON Patch format, components and actions. The Web chat pane,
including the pane in the native shell, renders assistant `spec` blocks outside
compact views. Only writable chats can send replies. The shared Dex guide
tells Dex chats, including Child sessions, to prefer GenUI when it makes the
answer clearer, read the reference before using `spec`, follow requested
formats, and keep external messaging on Markdown. External messaging apps
receive a per-turn Markdown instruction. The prompt and tools stay the same.

When you edit a built-in reference, put a short prose paragraph after its H1,
before the first section. Say when to consult the reference, which action it
must precede, and what similar work does not need it. Dex joins the paragraph's
physical lines and appends the `skill_read` path. It does not show the rest of
the reference. Keep the path list in `SKILL.md` in sync with `references/`; the
embedded skill test checks both sets.

Built-in skills use the [Agent Skills directory layout](https://agentskills.io/specification).
To add another built-in skill, add `internal/engine/builtin/<name>/SKILL.md`
with standard skill front matter. No other file is required. Put optional
reference documents in `references/` and link them from the index. Other text
resources can use their own relative paths. Dex embeds the directory tree at
build time; it serves only UTF-8 text, not executable or rendered assets.

`skill_list` enumerates top-level embedded indexes, and `skill_read` opens
files under the indexed directory at `builtin/<name>/<file>`. No Go
registration, extraction, or Runner sync is needed. The listed scope and
exact path distinguish built-in and managed skills with the same name.
Built-ins do not take part in working directory or managed skill precedence. Only the
Dex workflow sections add automatic reference introductions.

`GET /api/integrations` reads only `<data dir>/.agents/skills` on the control host.
It reports duplicate names and import warnings in `errors`. It does not open a
Bot or lease a Runner. Global Integrations shows these skills. Bot
Integrations shows the effective skills for that Bot.

Managed skill CRUD routes let the Owner inspect, create, update, and remove skills
directly from the Integrations workbench:

- `POST /api/integrations/skills` and `POST /api/bots/{botId}/integrations/skills`
  create a managed skill directory with validated `SKILL.md` front matter (400 on
  invalid name or front matter, 409 on collision) and commit the host skill repo.
- `GET /api/integrations/skills/{name}` and `GET /api/bots/{botId}/integrations/skills/{name}`
  return metadata, scope/override hierarchy, sorted relative files, and UTF-8 text
  content of `SKILL.md` or `?file=<rel>` (confined to the skill directory, capped at 256 KiB).
- `PUT /api/integrations/skills/{name}` and `PUT /api/bots/{botId}/integrations/skills/{name}`
  validate and update `SKILL.md` in place (409 if renaming collides at the same scope).
- `DELETE /api/integrations/skills/{name}` and `DELETE /api/bots/{botId}/integrations/skills/{name}`
  delete a managed skill directory at that scope; deleting a Bot override uncovers
  any shared skill with the same name.

**Add skill** opens the Skill catalog search on global Integrations.
`GET /api/integrations/catalog/skills` passes the search text and offset to
[Claude Plugins](https://claude-plugins.dev/). It returns a page of results and
the next offset if more results are available. It does not fetch skill files.

**Install** opens a dialog for the source, Bot, and install level. The Owner can
also set a directory name. The browser creates a new Web Session, sends the
install prompt, and opens the transcript. The Bot fetches the selected GitHub
folder on the Session's Runner, reads the files as untrusted data, and reports
a review with file and line evidence. The prompt tells the Bot to import a
safe skill and ask the Owner in the same Session about any other verdict. It
also tells the Bot to remove the temporary files before the turn ends. The
review is model-assisted. It is not a sandbox or a guarantee of safety.

The dex and bot stores are on the control host. Owner sessions use
`skill_list` and `skill_read` to inspect these stores. Use `skill_write`,
`skill_edit`, and `skill_delete` to change them.
Use a path such as `agent/deploy/run.sh`. Set `mode` to the octal string `0755`
for an executable script. To delete a whole skill, pass only its level and
directory name to `skill_delete`. Normal `write` and `edit` reject paths in the
stores or their remote copies. Bash has no such path check. Working directory skills
still use the normal file tools.

Run installers such as `npx skills add` in a temporary directory on the Session's
Runner. Call `skill_import` with the installed skill directory, the `level`,
and an optional new directory `name`. The import goes to the control host only.
Import and sync copy all files in a skill, including dotfiles and `node_modules`.
They skip nested `.git` entries. They copy a symlink as its target only if the
target is inside the skill. `skill_list` reports skipped external links.

A local session uses the stores directly. Each remote lease gets a read-only
copy at `<workspace>/.dex/skills/<scope>/`. A `.manifest.json` records the paths,
SHA-256 hashes, and host modes. A sync writes changed files with their host mode
minus write bits. It removes missing managed files and leaves other files in
place. It removes the whole directory when the host removes a skill. It reuses
a host file's hash until the size or modification time changes.

Sync runs when a lease opens or a runner reconnects, after a skill mutation in
the current session, and on prompt render when the host stamp changed. A mutation
returns the path on the current Session's Runner after sync. A later tool
call in the same Code Mode script can use this path without another prompt
render. If sync fails, dex logs the failure and keeps unrelated tools available.
A skill mutation reports a sync failure to its caller.

Run scripts from the skill directory on the Session's Runner. Every `bash`
call sets `DEX_SKILL_CACHE` to `<workspace>/.dex/cache/skills`. Create
`$DEX_SKILL_CACHE/<name>` with `mkdir -p` and put runtime files there. Keep
secrets in the vault. Pass references in the `env` argument of `bash` or
`monitor_create`.

Each host store is a Git repository. dex commits changes at submission settlement
as `Update skills from <source>`, with the same source as memory. On open, dex
recovers changes left by a crash. Git honors a skill's `.gitignore`; sync does not.

## Tool environment and MCP

Each bot has its own environment snapshot. Local tools and stdio MCP
start from the control host's login shell environment and configured
1Password credentials. Tools on a remote Runner inherit its process
environment and receive the configured 1Password credentials. Tools and stdio
MCP receive an explicit environment. A command or MCP declaration can add
variables. Dex does not modify its own environment. The local login shell starts with `PATH`, `HOME`, `TMPDIR`, `LANG`, `USER`, and `SHELL`.
Dex settings such as `DEX_TOKEN` enter tools only if you export them in a
shell startup file or pass them explicitly.
Skill and MCP tool writes, vault writes, and 1Password settings changes
request a reload. Runner settings changes request a reload for bots
that use the Runner. A machine reconnect requests a reload if the default
machine was offline at cold open or the last reload could not open it. Each open bot reloads
when it is idle. If validation fails, dex keeps the current resources and
does not try the same configuration again automatically.

Manual edits do not request a reload. Managed skills refresh when Dex detects
changed files on prompt render. Shell rc edits apply when Dex rebuilds the
login shell environment on reload or restart.

The [engine extension loader](../../internal/engine/extensions.go) connects
servers before it resumes the bot Harness. This is a shared wait for all
Sessions of a Bot, including Sessions that use another Runner. MCP servers
use control-host configuration and do not need a lease on the default Runner.
The native prompt lists skill triggers with scoped `skill_read` IDs for local
managed skills, relative workdir files where possible, and Runner paths for
remote skills. For example, `agent/review` opens `agent/review/SKILL.md`.
Nested skills keep the full file key. Use `skill_list` for managed disk paths.
The prompt omits installation directories.
MCP tools use the names `mcp__<server>__<tool>`. A call has a 600-second
limit. Cancellation stops the local wait but does not confirm remote exit. In owner sessions, `tool_search` searches the built-in
and MCP tools available to the current model. It adds only matching deferred
tools to the next model call. Code Mode does not list tool signatures in the
initial prompt. Use `searchTools()` or `describeTool()` inside the script for
signatures, and call tools directly for Owner approval and turn-ending calls.
Deferral changes tool discovery. The tool policies still apply.

An ordinary Main or Web request offers nine built-in tools up front: `read`,
`write`, `edit`, `bash`, `codemode`, `tool_search`, `skill_read`,
`notify_user`, and `ask_user`. The eager list also includes
`session_report` for children and [eligible reports to Main](sessions.md#independent-requests-and-reports),
`memory_source_read` for Dream, and
`automation_report` for Automation runs. Dex selects the report tool for the
input that started the active run, so a queued follow-up cannot change it.

Use `tool_search` proactively to find relevant tools, including `runner_*`,
`artifact_publish`, and the delegation and monitor tools, and use Code Mode
(`codemode`) to batch related calls efficiently. To attach a file, use
`artifact_publish`, then pass its Artifact ID and version to
`notify_user`. The eager list in
[tool_extensions.go](../../internal/engine/tool_extensions.go) applies to
native requests. Connected CLI uses its own MCP catalog.

### Secret vault

Use Integrations → Secrets to set shared values. Use a bot's Integrations →
Secrets tab to set values for that bot. A bot entry overrides a shared entry
with the same name. `GET /api/bots/{botId}/vault` returns names, scopes, and last change
times. `PUT` sets a value and `DELETE` removes it. Neither returns a value.
The bot has only `secret_list`, which shows effective names and metadata.

`bash` and `monitor_create` accept `vault:NAME` as an `env`
value. Prefer explicit references when you know the names. `vault: true`
gives the command, its child processes, and the Runner every effective secret
under its vault name. The default is `false`. Vault variables override Session
base variables. Explicit `env` takes priority and can rename a secret.

Dex resolves values on the control host. Local, SSH, and Outbound use the
same path. Remote targets need no extra program for vault access. A missing
explicit reference stops the command before it starts. For Monitors, see
[Session Monitors](execution.md#session-monitors).

A snapshot masks exact values of at least 8 characters as `[vault:NAME]` in final
top-level tool results and Process wake-ups. Values passed between
nested Code Mode tools are not masked. A long Bash call's full output file
and a Process's output file stay as written on the execution host. Masking
does not hide encoded values, or block another process of the same user from
reading a process environment. The vault is not a sandbox on the control host.

The vault stores each value as age ciphertext in the `vault_entries` table of
`control.sqlite`. Names, levels, and change times stay plain text, as in
`secret_list` and the vault API. A write commits in one SQLite transaction. dex
creates `<data dir>/vault/identity.txt` with mode `0600` on the first write.
A copy of `control.sqlite` without that identity cannot decrypt the values.
dex refuses to create a new identity while encrypted values exist. A process
that can read the identity and the database can read the vault. Keep the
identity separate from any copy that must not grant access to secrets. A
`control.sqlite` backup contains the encrypted values, so a restore needs the
original `identity.txt`.

The `credential` kind uses the same identity. It holds control-service
credentials, including Event subscription and Tool credentials and the Telegram
manager and managed Bot tokens. The `mcp` kind holds MCP OAuth grants. Tool resolution and
vault API routes do not read these kinds. Services write a credential in the
same transaction as the business rows that refer to it, so no restore step is
needed.

Every write to a `dex` or `agent` value increases `vault_revision`. A bot reads
that revision to decide whether its tool secrets are stale. Credential and MCP
grant writes do not change it.

Older builds stored one age file for each level in `<data dir>/vault/`. At
start, while `vault_revision` is 0, dex reads `dex.age`, `agent-<id>.age`,
`credentials.age`, and `mcp-<hex>.age`. It inserts their rows and increases the
revision in one transaction. A crash rolls back and the next start retries.
Dex never moves, renames, or deletes these files, and it ignores other files.
After the first import or any tool secret write, the revision is above 0, so
dex never imports again and a deleted secret does not return. If a known file
does not decrypt, the import fails and dex does not start. The error names the
file. Restore the matching `identity.txt` to fix it.

The old files decrypt with the live identity. Delete the old `*.age` files after
the upgrade. Always delete them after you rotate a leaked secret, or the old
value stays readable.

Store secrets in the vault. Put other values in shell rc files or in the
`env` of a call or MCP server.

### MCP declarations

The `mcp_servers` table in `control.sqlite` stores declarations at the Dex
and Bot levels. A Bot declaration replaces a Dex declaration with the same
name. Use `disabled: true`
at the bot level to turn off a dex server for that bot. The database backup
includes these declarations.

All owner sessions can use `mcp_server_list`, `mcp_server_get`,
`mcp_server_set`, and `mcp_server_remove` from any Runner.
`mcp_server_set` replaces one declaration. A stdio server runs on the control
host. Relative `cwd` values use the bot's control-host workspace.
`mcp_server_remove` deletes one level's declaration and can uncover a wider
declaration. Writes apply after
the current work ends and the affected bot reloads. A dex change marks all
open bots for reload.

The global Integrations API lists only Dex-level MCP declarations. It does not
connect to servers. It shows connection state `idle` or `disabled`, no tools,
and the OAuth grant state. It omits URLs and plain header and environment values.

**Official presets** fill in a known server URL and its authentication method.
The Google Workspace group includes Gmail, Drive, Docs, Sheets, Slides,
Calendar, Chat, and Tasks. Each uses an `oauth-client` preset with suggested
scopes and requires a pre-registered client. Follow the [Google Workspace
setup guide](https://developers.google.com/workspace/guides/configure-mcp-servers).
In Google Cloud, enable the services listed in the dialog and create a Web
application client for an AI-powered agent. Add the callback URL shown in the
form. Add the needed scopes to the consent screen. If the audience is External,
add test users. To use Chat write tools, also configure a Chat app.

The same Google client can serve all eight presets. Paste the client secret to
save it to the selected vault, or select an existing secret at that level.
Dex stores only `vault:NAME` in `oauth.clientSecret`. Edit the scope list to
request only the access you need. The presets use Google's `/mcp/v1` endpoints.
Some operations on those endpoints require Google form elicitation. The presets
do not add an approval flow for those operations.

**Search MCP Registry** uses `GET /api/integrations/catalog/mcp` to search the
[official registry](https://registry.modelcontextprotocol.io/) for the latest
versions. The API returns a cursor when another page is available. Only
Streamable HTTP remotes with concrete, valid URLs can be added. Local packages
cannot be added from this view. The Add dialog includes required headers from
the selected remote. A registry listing is not a security review. Check the
URL and the requested credentials before you add a server.

Both catalog endpoints use Owner authentication. Dex sends the search and page
parameters to the configured catalog origins with an eight-second limit. Dex
does not forward Owner credentials or follow redirects on catalog requests.

`POST /api/integrations/mcp` adds a Dex-level remote declaration. It returns 409
only for a name already declared at the Dex level. Bot overrides stay in place.
On the global Integrations page, the Add dialog can target Shared or one Bot.
Bot Integrations links to that dialog with its Bot selected.

The Integrations workbench manages existing declarations through scoped detail,
update, toggle, and delete endpoints:

- `GET /api/integrations/mcp/{name}` and `GET /api/bots/{botId}/integrations/mcp/{name}`
  return the redacted declaration (`url` query and plain `headers`/`env` values hidden
  as `[hidden]`, vault references preserved), `hasShared`, `overrides`, OAuth grant
  status, and live Bot connection state and tools when open.
- `PUT /api/integrations/mcp/{name}` and `PUT /api/bots/{botId}/integrations/mcp/{name}`
  strictly decode `McpServerUpdateInput` (rejecting unknown fields with 400), preserve
  `[hidden]` values, require vault references on credential headers, and mark idle reload.
- `PUT /api/integrations/mcp/{name}/enabled` and `PUT /api/bots/{botId}/integrations/mcp/{name}/enabled`
  toggle `disabled` without losing settings; disabling an inherited shared server on a
  Bot writes a Bot-level `{ disabled: true }` override, and re-enabling a disable-only
  override removes it to restore inheritance.
- `DELETE /api/integrations/mcp/{name}` and `DELETE /api/bots/{botId}/integrations/mcp/{name}`
  remove that scope's declaration and mark idle reload (removing a Bot override uncovers
  any shared declaration).

The owner can also add a Bot-level remote declaration from Web Integrations.
`POST /api/bots/{botId}/integrations/mcp` takes a name, a URL, and optional
`headers` or `oauth`. The `oauth` object can include `clientId`, `clientSecret`
as `vault:NAME`, and `scope`. Both create endpoints accept the same input. Dex saves
`type: "http"` (Streamable HTTP) through the same store and validation as
`mcp_server_set`, and it marks only that bot for idle reload. It never replaces
a declaration. The same name at the bot level or at the dex level returns 409,
so a Web add cannot mask an inherited server. The store lock orders the check
and the insert against all other declaration writes. The URL must use HTTPS,
or HTTP on loopback, without user information, a query, or a fragment. An unknown
field, also inside `oauth`, returns 400 and stores nothing. The create request
does not contact the server.

Choose **HTTP headers** for a server that needs a static token. For each secret
header, the browser saves the value with the vault API at the declaration's
level. It puts only a `${vault:NAME}` reference in the declaration. A preset
can keep a plain prefix, as in `Bearer ${vault:GITHUB_TOKEN}`. Plain non-secret
headers are allowed. For a custom credential header, turn on **Store in vault**.
Common credential headers such as `Authorization` and `X-API-Key` require a
vault reference in the Web create API. A connection with static headers does
not follow redirects to a different origin. Dex rejects headers with `oauth`
because browser authorization does not fall back to static credentials.

`mcp_server_get` hides plain `env` and `headers` values and the URL query.
dex resolves `vault:NAME` and inline `${vault:NAME}` in `env` and `headers`
when it starts the server. For example, an HTTP header can use
`Authorization: Bearer ${vault:NOTION_TOKEN}`. The declarations keep references,
not resolved values. `mcp_server_get`, `mcp_server_list`, and the Bot
Integrations API show those references as written. To keep a hidden `env` or `headers`
value, include `[hidden]` for that key in `mcp_server_set`. Do not paste
literal secrets into a declaration. A snippet can enter the transcript.
Plain values in declarations are stored as plain text.

`GET /api/bots/{botId}/integrations` reads file metadata and MCP status.
For an open Harness, the request uses the default Runner's lease to inspect
workspace skills. If the lease has not opened, this request can open it without
blocking admission on other Runners. Bot Integrations shows loaded MCP server
state and the current OAuth grant state. Reload is available from Bot
Integrations.
Before the bot opens, the API shows connection state `idle` for declarations
that are not disabled.

### MCP browser authorization

For an HTTP declaration, set `oauth: {}` to use browser authorization instead
of static headers. Use `oauth.clientId` for a pre-registered client. If the
client needs a secret, set `oauth.clientSecret` to `vault:NAME`. Put the secret
in the vault at the same level as the declaration. A bot secret cannot change
the client of a dex-level connection. `oauth.tokenEndpointAuthMethod` can
select `client_secret_basic` or `client_secret_post` for a confidential client.
If the provider does not advertise a registration endpoint, dex requires a
pre-registered client. Dex does not serve Client ID Metadata Documents.

For Web and remote workspaces, register `<dex origin>/mcp/oauth/callback` with
the provider. Open Dex over HTTPS or on loopback HTTP. For a local native
workspace, the provider must accept a temporary redirect on `127.0.0.1`.
For Google, use a **Desktop app** client for a local workspace and a
**Web application** client for Web or remote workspaces.

Select **Authorize** or **Reauthorize** in global or Bot Integrations. Dex
probes the MCP endpoint without credentials. Dex
uses the protected resource metadata and then discovers the issuer with
RFC 8414 or OIDC. Dex uses a challenged scope when present. Otherwise dex
uses `oauth.scope` or the scopes in the protected resource metadata, in that
order. Dex uses the first listed issuer. Discovered endpoints on other origins
must use public HTTPS. Discovery and token requests do not follow redirects.
For the `https://accounts.google.com` issuer, Dex requests `access_type=offline`
and `prompt=consent` so Google can issue a refresh token. Google ignores the
`offline_access` scope.

The authenticated start binds a 10-minute, one-time state to the initiating
browser, effective declaration, and MCP resource. Dex holds the PKCE verifier
in memory. The callback consumes state before exchange. Dex does not use the
regular session cookie on the cross-site return. It uses a separate Lax,
HttpOnly cookie for this attempt. Dex sends the resource indicator during
authorization, exchange, and refresh.

The one dex owner has one grant per declaration level and name. A dex-level
grant is shared across bots that use that declaration. A same-name bot
connection uses a separate grant. Dex stores grants as `mcp` entries in the
vault table of `control.sqlite`, encrypted with the vault identity. Vault listing and reference resolution do not
read these files. A declaration replacement that changes the OAuth settings
or URL cannot use the old grant. The server reads the current pre-registered
secret from its vault entry at exchange and refresh. To preserve grants,
back up `control.sqlite` together with `vault/identity.txt`.

A declaration with an OAuth identity and no OAuth settings is incomplete. Dex does not connect it, does
not treat it as plain HTTP, and does not infer settings or reuse a grant.
`mcp_server_get` and the loaded connection state report the problem. The row
stays unchanged until the owner replaces it with `mcp_server_set`. If the
owner selects OAuth again, Dex requires a fresh authorization. The change
applies at the next idle reload.

`POST /api/integrations/mcp/{name}/oauth` starts authorization for the Dex
level. Bot overrides do not affect this flow. In a browser, the start response
sets the binding cookie. Its callback opens `/integrations?section=mcp`.
A browser callback for a start from a Bot opens `/b/{botId}/integrations`.

A native client sends `native: true` to either start endpoint. It gets
`nativeStartUrl` and `nativeNonce` without a cookie. The system browser opens
`/mcp/oauth/start` with a single-use ticket that expires after two minutes.
That endpoint sets the binding cookie and redirects to the provider. Once Dex
verifies the callback state and cookie, it returns to
`dex-workspace:/mcp/oauth/callback` with the nonce and result. This scheme is
only for the return to the app. The provider redirects the system browser to
Dex's HTTP callback.

A successful callback marks the affected connections for idle reload.
Dex refreshes an expired token when a refresh token is available.
On HTTP 401, dex attempts at most one refresh and retry. If the grant no longer
works, Integrations shows **Reauthorize**. Dex does not fall back to static headers.

### Reload

`POST /api/bots/{botId}/integrations/reload`
validates the selected bot and requires idle execution of that bot only:
no open, task, submission, settlement, or tool call of the bot can be in
progress. Work of other bots does not block it. The idle check and
registration of the selected replacement are atomic. Reload does not hold the
global maintenance pause. A shutdown or a restore still waits for all bots. After preflight succeeds, other
bots can start work while the selected bot closes and opens its resources.
If the selected bot has not opened, Reload opens it and reports the MCP
connection results. A failed preflight keeps its current resources.
Dex does not reconnect an MCP server that drops its connection. The server
stays unavailable until the next reload of that bot.

Each bot has its own resource lock. Concurrent calls for that bot wait with
context cancellation. The global lock protects resource state; file access,
MCP connection, and resource close run outside it. The engine tracks opens and
reloads before resource work starts. Maintenance fails busy during an active
reload, and confirmed maintenance blocks Reload. Close waits for tracked
resource work and cannot leave replacement resources open. Recovery isolation
must be registered before a Harness resumes.

Session extensions select the role for each Session kind. Main uses the
front-desk section. Web, Automation, and Task sessions use work-loop guidance.
A child also receives the child section. All of these sessions share the
`dex-guide`. A Dream uses its own instructions, which include the memory
rules on authority and secrets. See [delegation](sessions.md#internal-delegation).

New native prompt baselines put the shared guide and Bot memory before the
role and session context. Existing native sessions keep their saved extension
selection and section positions until PiG makes a new baseline.
