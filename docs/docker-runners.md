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
2. Run `mise run docker:build-runner` on the management host from the matching
   Dex checkout. Record the full `sha256:…` image ID from the last line. The image
   includes Git, a C/C++ toolchain, Python, and the matching `dex-agent`. Use
   `mise run docker:build-runner dex` to include the versions of Go, Bun, Node,
   golangci-lint, sqlc, Goose, dprint, and prek pinned in `mise.toml`. These
   tools are on the PATH in a login Bash shell for UID 10001.
3. Start Dex with Owner token authentication and a trusted HTTPS console origin
   that containers can reach. Treat any legacy Bot with access to Local or an
   equivalent control-host shell as an Owner-trusted Bot. The control process
   and Local execution can use the same OS identity.
4. In **Settings → Runners**, open an eligible unpaired Linux HTTPS Outbound
   Runner and set **Execution mode** to **Docker only** before pairing:
   - Dex atomically checks conversion safety in a database transaction before
     enabling Docker-only mode: the Runner must have no pending turns, no active
     monitors, no historical ordinary Session bindings, and no bound Bots,
     CLI/OAR Providers, or Automations.
   - Because remote checks only inspect `name=rootless` in `docker info` and
     cannot prove OS account or credential isolation on an already-paired
     machine, Dex refuses in-place conversion of already-paired Runners.
     Reserve a dedicated Linux Runner as **Docker only** before pairing it.
   - If the local image is not yet built, copy the build command
     (`mise run docker:build-runner` or `mise run docker:build-runner dex`)
     directly in the Runner drawer, run it on the Linux host inside the matching
     Dex checkout, and paste the full `sha256:…` image ID along with the HTTPS
     origin that containers use to reach Dex.
   - Once saved as **Docker only**, the host is reserved for ephemeral Task
     containers. Ordinary Sessions, tools, explicit IDs, default bindings, and
     CLI providers are blocked at both the application and database layers.
5. Host checks (**Host checks passed**) only verify Linux `dex-agent`,
   `name=rootless` in `docker info`, and pinned local image presence; they do
   not prove dedicated OS account isolation. Container callback to the
   configured HTTPS origin is verified when a Task pinned to that Runner starts
   delivery. Set `DOCKER_HOST` for the management agent if its Docker CLI does
   not use the dedicated socket by default. Keep the Docker CLI and its
   configuration under Owner control.

To switch a Docker-only Runner back to **Direct** mode, destroy all active
Docker instances on that host and finish or cancel any Tasks pinned to it, then
change **Execution mode** to **Direct** and save.

If an already-paired offline Docker-only Runner lost its local credential, use
**Revoke machine** inside its Runner drawer in **Settings → Runners** and
confirm the same-host/same-daemon warning, then request a new install command
manually (Dex never revokes or issues a new code automatically). Keep the same
Docker daemon and data store when you renew. Destroy its managed Runners before
you replace the daemon or move the registration to another host.

A shell with the daemon owner's UID can use the rootless Docker socket directly.
A Dex policy check cannot stop a process that already has that OS access.
Ordinary Session execution rejects the management Runner by default and by
explicit ID or name. If the owner account or the management agent is
compromised, treat all of its containers as compromised.

## Create and share a workspace

Use the following Owner endpoints under `/api/settings/docker-runners`.

| Request                                                                                  | Result                                                                                                      |
| ---------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------- |
| `GET /hosts`                                                                             | Lists configured hosts and HTTPS Outbound Runner candidates that have never received a pairing code.        |
| `PUT /hosts/{runnerId}` with `{"imageId":"sha256:…","origin":"https://dex.example.org"}` | Configures an eligible Linux Outbound Runner as Docker-only (verifies conversion safety and prerequisites). |
| `DELETE /hosts/{runnerId}`                                                               | Switches a Docker-only Runner back to Direct mode when it has no active instances or pinned Tasks.          |
| `POST /hosts/{runnerId}/check`                                                           | Verifies conversion blockers, online status, Linux `dex-agent`, rootless Docker, and pinned image.          |
| `POST /` with `{"hostId":"<management-runner-id>"}`                                      | Creates the outbound Runner and its container.                                                              |
| `GET /` or `GET /{runnerId}`                                                             | Reads the stored identity, operation phase, inspected container state and agent status.                     |
| `POST /{runnerId}/stop` or `POST /{runnerId}/start`                                      | Stops or starts the same container.                                                                         |
| `DELETE /{runnerId}`                                                                     | Revokes the device identity and removes the container and its data, including during active work.           |

**Active Docker Instances** in Settings shows each instance, its host, and
its phase, container state, and agent status. **Destroy** asks for confirmation
before it permanently removes the container and its local files.

For the collection, use the base path without a final slash. Wait for
`phase=ready`, `state=running`, and `online=true` before using the Runner. A
running container can be offline while the agent reconnects. An `unknown`
state means Dex could not verify the container on the management host.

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

Dex blocks new pending turns when destruction starts. Dex still records a
Process exit and its exit code if the Runner can no longer accept a wake-up.

After destruction, update Bots and Sessions that still select the old ID.
Stop/start preserves the writable layer and agent token. Destruction removes
both. To change the image or origin for future instances, call the host
configuration endpoint again. Existing instances keep their image and origin.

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

## Task ephemeral Runners

The Owner can enable a temporary workspace with `ephemeralRunner` on
`POST /api/tasks`. Set `enabled: true`, optionally set `hostId` to pin a
specific configured Docker-only Runner, optionally set an absolute Linux
`workdir`, and list review Bots in `collaboratorBotIds`. The default path
is `/home/dex/workspace`. A path cannot contain a `..` segment.

In the Board New Task dialog, selecting a Docker-only Runner pins `hostId` to
that Runner. Starting delivery always creates the container on that pinned
Runner; if it is offline or provisioning fails, delivery fails without
reassigning to another machine or falling back to Direct execution. If `hostId`
is omitted via the API, delivery selects an online configured Docker host with
the fewest creating and ready instances. Dex creates the directory as UID 10001.
The delivery Session can use `session_new` to open a child in the workspace.
The Assignee's Main can use `session_new` with `taskKey` to open a review
Session for a Task it manages. Each authorized Session in that generation
runs as UID 10001. A collaborator can read and write the shared working
tree, including uncommitted changes and untracked files.

Dex checks leases every minute. A Task in review keeps its container for
at least 10 minutes from the first review scan and 10 minutes from the
last business call. Heartbeats and resource probes do not extend the
deadline. Dex waits for in-flight calls, pending Turns, and active
Monitors to finish before review cleanup. Closing or deleting the Task
or replacing its generation triggers forced cleanup on the next scan.

Docker removes the writable layer when it destroys the container.
For work that must survive, record the work and evidence in the Timeline
and push the branch to an authorized remote. Restart delivery or open a
new review Session and use that history to resume. If provisioning fails
after the Task moves to `in_progress`, retry Start on the same Task.

`GET /api/tasks/{taskKey}/ephemeral-runner` reports the workspace,
collaborators, current lease, and review deadline. Owner DELETE on the
same path stops work and destroys the container. Owner DELETE on
`/api/tasks/{taskKey}/ephemeral-runner/collaborators/{botId}` removes that
Bot's grants for the current generation and stops affected work.
Task leases control the container lifecycle and grant access per Session.

When merging with #907, apply its Owner authorization to `POST /api/tasks`
when `ephemeralRunner` is present and to both Task Runner DELETE routes.
Verify unauthenticated and non-Owner requests, Owner requests, and Session
grant checks independently of route authorization.

See [Task Runners on remote hosts](cloud-runners-vm.md) for placement
and how to measure net offload.
