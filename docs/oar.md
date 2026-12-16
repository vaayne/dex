# OAR CLI providers

Dex and `dex-agent` include [OAR 0.155.1](https://github.com/vaayne/oar/commit/309b9e72)
from `dex/run-flags`. The bundled executable runs without a separate
installation of OAR, Bun or Node.js. On Linux, it requires glibc.
Install the CLI for your runtime, such as Codex or Claude Code, and sign in
with the account that runs Dex or `dex-agent`.

With the default command `oar`, Dex uses the executable on the Runner's
PATH first. If it cannot find one, it runs the bundled CLI. The Runner
account needs a writable user cache that permits execution.
A custom command or absolute path always selects an external executable.
For Cursor, use an external OAR installation with `@cursor/sdk`.

1. Open Settings, select Providers, and add a **CLI** provider.
2. Select the Runner. Enter a name and a unique provider ID.
3. Use `oar` or the path to the executable for **CLI command**. Enter one
   runtime name, such as `claude`, `codex`, or `antigravity`, in **Runtime**. Do not enter flags,
   spaces, or control characters.
4. Save the provider. Select its model in a Session.

The API uses `api: "oar"` and stores the runtime in `args`. An empty command
selects `oar`. Add a new provider to change the API or Runner. Dex reads models
and effort levels from OAR. It checks the installation on first use if you
specify model IDs. Dex uses `oar account usage` for quota when available.
Update Dex for the bundled CLI on Local. For a Machine, update
[`dex-agent`](remote-machines.md). Update external installations separately.

The provider quota API returns `supported`, an optional `plan`, the account
flag `rateLimited`, and `windows`. A runtime can report an account with no
windows. Each window reports `usedPercent` and can include a label, a
duration in milliseconds (`durationMs`), and an RFC 3339 reset time
(`resetsAt`). A full window alone does not set the account flag.

## Access and limits

OAR has one mode, **Full access**. Native tools can run commands and change
files without a Dex prompt. Use a Runner and project that you trust. Dex
still applies its server permissions and approval rules to Dex MCP calls.
Dex omits the MCP configuration if the runtime rejects servers or credentials.

Dex starts one process per turn. It passes the prompt as one argument and
uses `--resume` only for a matching [Session target](dev/sessions.md#oar-cli-providers). Other processes
with access to the command line can read the prompt. On Linux with 4 KiB
pages, `MAX_ARG_STRLEN` limits this argument to 128 KiB, including the final
null byte. Shorten long prompts or handoffs if the process cannot start.
Dex writes instructions, images, and MCP configuration to a private temporary
directory and removes it after the turn.

## Local verification

On 2026-12-16, a local Dex HTTP server on Netcup used a temporary database
and project for each runtime. Both runs used low effort and exposed only
Full access. The counts reflect the accounts available during the test.

| Runtime | Model                      | Models | Effort levels in Dex          | First-turn append events | Quota       |
| ------- | -------------------------- | -----: | ----------------------------- | -----------------------: | ----------- |
| codex   | `gpt-6.3-astra`            |      9 | low, medium, high, xhigh, max |                        8 | Available   |
| pi      | `tokenflux/deepseek-flash` |     17 | low, high, max                |                        1 | Unsupported |

Both runs streamed text. Dex MCP returned an empty list for `task_list`.
The server policy denied `task_new`. The Board stayed empty. The next turn
returned the code from the first turn. Each message appeared once in the
transcript. The third turn used `--resume` with the same session ID.

Stop interrupted the third reply. Dex sends SIGTERM to the OAR process and
allows 5 seconds for exit before it kills the group. After the abort event,
Dex cleared the process group in about 104 ms for codex and 42 ms for pi.
For both runs, `pgrep` found no match for the group or the session ID.
