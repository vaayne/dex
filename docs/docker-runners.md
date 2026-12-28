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
   includes git, a C/C++ toolchain, Python, and the matching `dex-agent`.
3. Start Dex with Owner token authentication and a trusted HTTPS console origin
   that containers can reach. Treat any legacy Bot with access to Local or an
   equivalent control-host shell as an Owner-trusted Bot. The control process
   and Local execution can use the same OS identity.
4. Save a new, dedicated HTTPS Outbound Runner. Before pairing it, call
   `PUT /api/settings/docker-runners/hosts/{runnerId}` with the exact ID of that
   Runner and a body such as
   `{"imageId":"sha256:<full-image-id>","origin":"https://dex.example.org"}`.
   Use the Owner's authenticated console session or Bearer token. Configure the
   management host before enrollment so it cannot acquire an ordinary execution
   lease. Pair the host with its own current Linux `dex-agent`.
5. Check that the host is online in **Settings → Runners**. Set `DOCKER_HOST`
   for the management agent if its Docker CLI does not use the dedicated socket
   by default. Keep the Docker CLI and its configuration under Owner control.

Dex keeps a management host reserved after configuration. Use the existing
Outbound Runner enrollment controls to revoke or renew its device identity. Keep the same Docker
daemon and data store when you renew. Destroy its managed Runners before you
replace the daemon or move the registration to another host.

A shell with the daemon owner's UID can use the rootless Docker socket directly.
A Dex policy check cannot stop a process that already has that OS access.
Ordinary Session execution rejects the management Runner by default and by
explicit ID or name. If the owner account or the management agent is
compromised, treat all of its containers as compromised.

## Create and share a workspace

Use the following Owner endpoints under `/api/settings/docker-runners`.

| Request                                             | Result                                                                                  |
| --------------------------------------------------- | --------------------------------------------------------------------------------------- |
| `POST /` with `{"hostId":"<management-runner-id>"}` | Creates the outbound Runner and its container.                                          |
| `GET /` or `GET /{runnerId}`                        | Reads the stored identity, operation phase, inspected container state and agent status. |
| `POST /{runnerId}/stop` or `POST /{runnerId}/start` | Stops or starts the same container.                                                     |
| `DELETE /{runnerId}`                                | Revokes the device identity and removes the container and its data.                     |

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
