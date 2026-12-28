# Manage Docker Runners

A Docker Runner is a Debian development container on a dedicated Linux Outbound
Machine. Its agent connects to Dex over HTTPS. The Owner API uses fixed Docker
CLI operations on the management host. It uses a locally built image by full
image ID and never pulls an image during provisioning.

## Prepare a management host

1. Give the management agent a dedicated Linux account and its own rootless
   Docker daemon. Keep the host separate from the control host and from all
   ordinary execution accounts. Do not expose its socket over TCP. Do not
   register another Runner, SSH account, or MCP server that gives ordinary
   Sessions access to this account or socket.
2. Build a Runner image on the management host from the matching Dex
   checkout. Copy the full image ID from the last line of the build output.
3. Start Dex with Owner token authentication and a trusted HTTPS origin that
   the management host and containers can reach. Treat any legacy Bot with
   access to Local or an equivalent control-host shell as an Owner-trusted
   Bot. The control process and Local execution can use the same OS identity.
4. Open **Settings → Runners → Add Runner → Connect a Machine**. Choose
   **HTTPS** and **Save without pairing**. Under **Docker Runners**, choose
   **Configure Host**, select the new machine, and enter the full image ID
   and HTTPS origin. Save the configuration before you issue an install
   command. This reserves the management host and blocks ordinary execution.
5. Choose **Pair Host** and run the install command as the dedicated Linux
   user. Set `DOCKER_HOST` for the management agent if its Docker CLI uses a
   different socket by default. Keep the Docker CLI and its configuration under
   Owner control. Wait for the host to show **Online** before creating instances.

Keep the same Docker daemon and data store when you renew the device identity.
Destroy the managed Runners before you replace the daemon or move the
registration to another host.

A shell with the daemon owner's UID can use the rootless Docker socket directly.
A Dex policy check cannot stop a process that already has that OS access.
Ordinary Session execution rejects the management Runner by default and by
explicit ID or name. If the owner account or the management agent is
compromised, treat all of its containers as compromised.

## Choose a local image

- **Base**. Run `mise run docker:build-runner` or `mise run docker:build-runner base`.
  This builds `dex-runner:base` with Git, a C/C++ toolchain, Python, and the
  matching `dex-agent`.
- **Dex**. Run `mise run docker:build-runner dex`. This builds `dex-runner:dex`
  with mise and the Go, Bun, Node.js, golangci-lint, sqlc, Goose, dprint, and
  prek versions in [mise.toml](../mise.toml).
- **Custom**. Extend one of the templates on the management host. Keep
  `/usr/local/bin/dex-docker-runner`, the matching `dex-agent`, and the account
  with UID/GID 10001. Use the full local `sha256:…` ID in **Edit configuration**
  for future instances, or set it on one instance at creation.

## Create and manage a workspace

1. Choose **New Instance** next to an online Docker host.
2. Select the host and enter any custom name, local image ID, CPU quota, or
   memory limit in MiB. A blank image ID uses the host default.
3. Choose **Create Instance**. Wait for **Phase: ready**, **Container: running**,
   and **Agent online** before using the Runner.

CPU and memory limits require Docker support on the management host. Dex
returns a configuration error if Docker cannot enforce a requested limit.
On cgroup v2, CPU utilization measures usage against the CPU quota and memory
use measures usage against the memory limit. A resource with no limit is
shared and its reading comes from the host. Disk reports the filesystem that
backs the container workspace.

**Stop** keeps the files and Agent identity. **Start** restarts the same
container. **Destroy** permanently deletes the container filesystem, unpushed
changes, and Agent identity. Type the instance name or ID to confirm. If the
instance has active work, Dex returns HTTP 409 and keeps the instance intact.
Use **Force Destroy** and confirm again to interrupt active work and delete it.

Owner clients can use [the Docker Runners API](../api/openapi.yaml), including
`GET /api/settings/docker-runners/hosts` and
`DELETE /api/settings/docker-runners/{runnerId}?force=true`.

Set the Bot workdir in the Owner console or with the Owner bot settings
endpoint. Its saved Runner ID grants access. Session selections, child
sessions, and cross-Runner tools use the same authorization. A Bot with a
Docker Runner binding can execute only on that instance. Bot tools cannot
assign a Docker Runner or remove its binding. A Bot can use its settings tool
to edit another Bot only if it can access the target Bot's saved Runner.
CLI turns require access to both the project and the provider Runner. This
also applies to provider group members. Management hosts cannot run CLI
providers. Use Owner settings to change MCP declarations for a Docker Bot.
Choose another instance for a Bot that needs its own files and credentials.

To share a repository, set the same Runner ID **and** the same absolute workdir
on each Bot. Use the same path for each Session that needs that repository.
Each Session has its own execution and cancellation. Every Session in the
directory can change its files. Other Sessions see changes to tracked and
untracked files as soon as the filesystem makes them visible. Coordinate
writes and use Git when changes need review. Dex provides no automatic
workspace snapshot, rollback, or per-Session copy.

The development process uses UID/GID 10001, all capabilities dropped, and
`no-new-privileges`. Dex publishes no ports and supplies no host mounts or
Docker socket. A container's agent identity lives in its private state file.
A process with the same container UID can read that identity. Use a separate
instance for each trust boundary. Existing Session transcript sharing rules
apply. Use network controls appropriate to the host. This feature does not configure outbound network policy.

## Use a Task workspace

In **Board → New Task → Runner settings**, select **Bot Default**, **Existing
Runner**, or **New Docker Runner**. Select a Docker host for a new instance.
Use a full local image ID to override the host image. **Create as Ready** saves
the configuration. Starting the Task reserves, pairs, and prepares the
container. The assignee can also start a Ready Task from a writable
`task_update` call. **Start immediately** saves the Task before it starts the
Runner. If the start fails, the create response includes the Ready Task and
`startError`. Use **Retry Start** on Board to start that same Task.

The default workdir is `/home/dex/workspace/<task-key-lower>`. You can supply
an absolute path and a credential-free HTTPS repository URL with an optional
branch. Git prompts are disabled. The agent skips clone if the workdir has
a `.git` entry. If a delivered container is missing, Dex reports that its
workspace is missing.

Temporary Docker Runner access belongs to the current Task generation and
the real Session ID. Each generation uses a dedicated delivery Session.
A collaborating Bot can join through an authorized child Session. Ordinary
Sessions of either Bot have separate access checks. The Coder and Reviewer
share UID 10001 in the same container. Both can read and write the tracked
and untracked files. Give access only to Bots you trust with the worktree.

In Task details, remove a collaborator or revoke a Session. Removal revokes
that Bot's current grants. An old Session stays revoked if its Bot later
regains collaborator access. Stopping, reassigning, cancelling, or completing
the Task revokes the old generation and requests cancellation of its work.

The Owner-checked `TaskCreate.runnerConfig` field uses separate provisions and
grants from the `sessionSettings` work in #919. Creating a Task Docker Runner
requires Owner authentication even when the Task API runs without a token,
as required by the #907 field boundary. A temporary Runner cannot be the
default for a Bot or the global host of a CLI Provider. Settings-created
Docker Runners continue to use their normal Bot binding.

### Stop and recover

Idle stop defaults to 30 minutes. Use 0 to disable it. An idle stop keeps the
container, worktree, and original agent pairing. A new authorized Turn can
wake it. Resource samples and heartbeats do not extend the idle window.
**Stop** records manual intent even when the container already stopped for
idleness. Only **Start** in Settings clears manual intent. Both stop reasons
survive a control restart.

Before destruction, the dialog reports Git status and unpushed commit counts
for recorded workspace paths. It marks the result **Unverified** if it cannot
run a check, the Runner is offline, a path is outside Git, or the branch has
no upstream. Counts describe the time of the check. Destroy removes the
working layer even if a Git check cannot finish.

A same-host container provides workspace isolation on shared CPU. For
independent compute and the offload benchmark, see
[On-demand VM Runners](cloud-runners-vm.md).

## Choose where the CLI runs

- **Mode A**. The CLI and its credentials stay on the Provider
  Runner. Build and file tools run inside the container. Task authorization
  grants access to the container for those tools.
- **Mode B**. Install the CLI inside the container and log in there with
  credentials for that instance. Dex never mounts credentials from the host.
  Use an instance dedicated to the Bots that can share those credentials.

## Recover a Docker Runner

The control database saves the host and a unique ownership label before Docker
creates a container. Dex checks the label and the full container ID before it
stops, starts, or removes the container. A container with only a similar name
does not satisfy that check.

Dex checks that the configured image ID exists on the management host before
it records a new Runner. If the image is unavailable, build it on that host
and save its full ID before you retry.

If creation or destruction fails, check the collection for `creating` or
`deleting`. Dex retries cleanup when the management host reconnects, including
after a control restart. Use `DELETE /{runnerId}` to retry cleanup while the
host is online. If a create did not return a container ID and the container
does not exist yet, Dex retains the record so it can find a late create.
Check the management daemon before treating that record as inactive. If an
ID or label does not match, inspect the daemon on the dedicated host. Never
remove a container based on its name alone.

After destruction, update Bots and Sessions that still select the old ID.
Stop/start preserves the writable layer and agent token. Destruction removes
both. To change the image or origin for future instances, use **Edit configuration**. Existing instances keep their image and origin.

## Run the local acceptance test

On Linux with a local rootless Docker daemon from `dockerd-rootless.sh`, run
`mise run test:docker-runners`. The user who runs the test must own the daemon
and be able to enter its user and network namespaces. The test uses the
standard socket and rootlesskit PID file under `XDG_RUNTIME_DIR`. For another
local test daemon, set `DEX_DOCKER_TEST_SOCKET` and
`DEX_DOCKER_TEST_NAMESPACE_PID_FILE`. The test uses buildx to build the Debian
image and requires access to the public base image and Debian package mirror.

The test uses temporary homes, an authenticated control database, a bridge-only
TLS listener, synthetic credentials, and a synthetic Git repository. It uses a
unique buildx builder, image tag, and sentinel container. It removes its
resources and does not prune the daemon.
