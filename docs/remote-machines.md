# Connect a remote machine

An Outbound Machine runs tools on a host that Dex cannot reach over SSH. The machine opens an
connection to Dex, so it needs no `sshd` and no inbound port.

HTTPS is the default for new and existing Runners. For HTTPS, follow [Deploy an HTTPS entry point](../README.md#deploy-an-https-entry-point)
first. Keep Dex authentication enabled on the loopback upstream. The machine
must trust the proxy certificate through its system CA bundle. The proxy must
forward WebSocket upgrades on `/machine/`.

A machine runs work as an account of a person by default, so a bot on that machine can read the
files and the credentials of that person. Use a Machine Runner only with Bots you trust.

## Use Tailcat (experimental)

Choose **Connect a Machine** and select **Tailcat** if the machine cannot reach
a Dex HTTPS URL. The choice applies to one Runner. To change it, create a new
Runner. Neither endpoint changes to the other transport on failure.

Use a regular account on Linux with an active systemd user session or a
logged-in macOS desktop account. The installer supports amd64 and arm64.
It needs Bash, curl, tar, install, sed, awk, grep, mktemp and sha256sum or
shasum. The machine needs HTTPS access to raw.githubusercontent.com, GitHub
Releases and its asset hosts. It needs no public Dex endpoint, VPN,
preinstalled agent or local relay configuration.

1. Enter a name and select Tailcat. Open Advanced settings to set a fixed ID
   or description. Get the private install command. Work can use this
   account's files and credentials.
2. Open a trusted Bash session without recording or clipboard sync. Run
   `set +o history; set +x` **before** you paste. Bash can save a command
   before it runs. Paste the command once without sudo. Clear the clipboard
   and close the private shell. Never put the command in a ticket, a shell
   argument or a build log.
3. Check the Runner in Dex. Both hosts need access to the same DERP relay
   for setup. Tailcat uses direct UDP when possible. Otherwise it uses DERP.
   Public relays have rate limits and no uptime guarantee. The operator can
   withdraw access. Get network administrator approval on managed networks.

Dex supplies the release tag and the SHA-256 of its embedded installer.
The command checks the script from that tag. The script detects the platform,
checks the release archive against checksums.txt from the same release and
checks the agent version and Tailcat support. This trusts Dex and the GitHub
release publisher. Only the local enrollment needs the address and code.
The installer registers and starts a systemd user service or a LaunchAgent.
On Linux it requests linger so the agent can run after logout.

If the matching tag, archive or checksum is missing or invalid, stop.
Do not substitute a different release. Development builds and older servers
without installer metadata require manual installation. Use a verified
Tailcat-capable binary from the same build on PATH. Select Manual installation
and run its private command with the same precautions. Leave the process in
the foreground. The manual command does not register a service.

The private installer refuses an existing agent binary, service or enrolled
device at the installation paths. Keep existing HTTPS services in place.
Use another machine or account for a separate installation. A failed
pairing removes the new binary and service file. Check relay access and get
a fresh command. If startup fails after pairing, keep the device state.
On Linux run `systemctl --user daemon-reload` and
`systemctl --user enable --now dex-agent.service`. On macOS log out and
back in to load the LaunchAgent. Check the service log before you retry.

WireGuard authenticates Dex with the server key in the address. The tunnel
does not use a second TLS certificate. Dex stores the server key, shared
secret and relay region in control storage. The first enrollment selects
the region. The agent keeps its address and token in private machine state.
Protect database backups and the install command. The code expires in
10 minutes. The shared address does not expire. Revocation ends the session
and invalidates the machine token. It cannot remove a shared address from a
machine. To replace a compromised address, revoke all Tailcat enrollments,
stop Dex, back up control storage, remove the singleton row from
`tailcat_server`, restart Dex and enroll each machine again.

If the Runner is offline, check the agent log and relay access on both hosts.
Dex cannot determine the cause of a remote outage from a missing session.
Self-update uses the tunnel. If a Tailcat wire change prevents setup,
transfer a verified matching agent again. The HTTPS installer below only
applies to HTTPS Runners.

## Put Dex behind HTTPS

The machine reads the installer and its token from the address of the web UI, so that address
must be an HTTPS origin without a path. Open the UI at that address and get the install command
from there.

The Caddy setup in the HTTPS guide forwards WebSocket upgrades. For nginx,
configure the upgrade headers on the machine routes separately from the Web UI:

```nginx
location /machine/ {
  proxy_pass http://127.0.0.1:8787;
  proxy_http_version 1.1;
  proxy_set_header Upgrade $http_upgrade;
  proxy_set_header Connection "upgrade";
  proxy_set_header Host $host;
}
```

A machine session carries a token in a header. Do not publish Dex over plain HTTP: anyone who
can read the traffic can read that token.

Update Dex and `dex-agent` together for OAR. `dex-agent` exposes the
embedded `dex-oar` RPC bridge for model discovery, quota checks, setup, and
sessions, and requires Node.js 24 or newer on the Machine. Custom executable
paths still use `spawn-once`. An older agent can still serve other Runner
operations.
A CLI on a Machine can call [Dex tools](dev/sessions.md#oar-cli-providers)
during its turn. The `dex-agent` bridge sends POST requests to `/machine/{id}/mcp`
on the install origin. Keep the `Authorization` header for this route, and do
not log it. The bridge needs direct access to the origin. It does not use HTTP
proxies or follow redirects. Without a bridge, the CLI can run only when the
workdir is on the same Runner.

## Install a machine

1. In Dex, open **Settings → Runners**. Select **Add Runner**, then **Connect a Machine**. Enter a name.
2. Select **Get install command**. Dex issues a one-time code and shows the command that uses
   the address of the page. The code expires after ten minutes and works once.
3. Copy the command and run it in a terminal on the target machine, as the account that will
   use the machine. The default installation needs no `sudo`.

The command does four things:

- It downloads `install-machine.sh` from Dex.
- It downloads the matching archive and SHA-256 checksum from GitHub Releases.
  Development builds serve their own archives. Both support Linux and macOS
  on x64 and arm64.
- It installs the binary and the service of the account, then trades the one-time code for the
  machine token. Dex stores only the SHA-256 digest of that token, and the token goes to
  `device.json` in the state directory with mode `0600`.
- It starts the service. The machine comes online in Dex within a few seconds.

4. In Dex, select **Test**. Then select the Runner and directory in **Change workdir** for one Bot, and send a
   request that runs `uname -sm`.

If the service does not start, run `dex-agent status` as that account, then
`journalctl --user -u dex-agent -n 30` on Linux or read `~/Library/Logs/dex-agent.log` on macOS.
`status` prints the mode of the machine, the account and home that it runs as, the state
directory, the workspace root, and the `PATH` that its tools use.

If the machine reconnects with a different workspace or home, Dex rejects
calls from the old lease before it sends them. In the `runner RPC` log, match
`finished` with `reason=workspace_mismatch` to `connection_wait` by `call_id`.
The event shows the elapsed time and does not include either path.

## The account that runs the work

The machine runs as the account that ran the command, so its tools are the tools of that
account: its `PATH`, the CLIs it installed, its logins for `gh`, `git`, and the cloud, and its
project directories. Nothing needs a second install or a second login for that account.

All work sent to a runner uses the permissions of that account. This includes access to its
files and credentials, such as `~/.ssh` and cloud logins. Separate Bot workspaces do not
restrict access to the home directory.

Use a separate account for shared or less trusted work.

## A dedicated account on Linux

To run tools outside your own account, append `--dedicated` to the install
command. Run as root or from an account with `sudo`. The installer uses the
`dex-agent` system account and the system service manager.

The two modes differ as follows:

|                 | your account (default)            | dedicated account, `--dedicated`   |
| --------------- | --------------------------------- | ---------------------------------- |
| Binary          | `~/.local/bin/dex-agent`          | `/var/lib/dex-agent/bin/dex-agent` |
| State and token | `~/.local/state/dex-agent`        | `/var/lib/dex-agent`               |
| Supervisor      | `dex-agent.service`, user manager | `dex-agent.service`, system        |
| Log             | `journalctl --user -u dex-agent`  | `journalctl -u dex-agent`          |
| Needs root      | no                                | yes                                |

The paths above are defaults. A Linux user install honors `XDG_STATE_HOME` for
state, `XDG_BIN_HOME` for the binary, and `XDG_CONFIG_HOME` for the unit.
Use those same paths when you remove the install.

Linux needs systemd. The user install requires a running user manager, `curl`,
`tar`, `install`, `sed`, and either `sha256sum` or `shasum`. It tries to enable
lingering. If that fails, run `sudo loginctl enable-linger <account>` to keep
the service running after logout. Dedicated mode requires `sha256sum`,
`getent`, `runuser`, and `useradd`.

The installer refuses to install as root without `--dedicated`. The user
service sets `NoNewPrivileges`. The state directory uses mode `0700`.

## macOS

The same install command works on a Mac, which installs a LaunchAgent in the login session of
the account that runs the command:

|                 | value                                     |
| --------------- | ----------------------------------------- |
| Binary          | `~/.local/bin/dex-agent`                  |
| State and token | `~/Library/Application Support/dex-agent` |
| Supervisor      | `com.recally.dex-agent` under launchd     |
| Log             | `~/Library/Logs/dex-agent.log`            |

Run the command without `sudo`. To use a separate account, log in as that account and run
the same command. `--dedicated` is only available on Linux.

```sh
launchctl print gui/$(id -u)/com.recally.dex-agent   # state of the agent
tail -f ~/Library/Logs/dex-agent.log                 # what it does
```

The state directory holds `device.json`, which contains the Dex origin, the
Runner ID (`runnerId`), and the machine token. Each Bot starts in
`workspaces/<bot-id>/workspace` in the state directory. SSH (`ssh`) and Outbound
(`runner`) Machines use the same `<base>/<bot-id>/workspace` layout. The base directory depends on the
backend. All bots on a machine use the same account. Separate workspaces do not
restrict which files a bot can read or change.

To stop the agent without removing the machine:

```sh
launchctl bootout gui/$(id -u)/com.recally.dex-agent
```

## Move a machine between the two modes

A Linux user install refuses to run when the dedicated service exists.

To move a dedicated install to your own account, revoke it in Dex first, then remove the system
service and its state, and run the new command as your own account. Workspaces do not move
between machines, so copy the work you need.

```sh
sudo systemctl disable --now dex-agent.service
sudo rm -rf /var/lib/dex-agent /etc/systemd/system/dex-agent.service
sudo systemctl daemon-reload
```

To move back, revoke the machine, remove the user service and its state, and run the command
with `sudo … --dedicated`:

```sh
systemctl --user disable --now dex-agent.service
rm -f ~/.config/systemd/user/dex-agent.service ~/.local/bin/dex-agent ~/.local/bin/dex-agent.previous
rm -rf ~/.local/state/dex-agent
```

## Replace, revoke, or remove a machine

Select **Revoke machine** in Dex to close the active connection and to refuse the old token.
Then stop the service and remove `device.json` from the state directory for
that install mode. Generate a new install command to enroll the Runner again.
Keep the rest of the state directory to retain the workspace.

To uninstall, first revoke the machine and move the Bot to another Runner. Keep the state
directory until you have copied the work you need: it holds the machine token and the workspace.
The machine token is in `device.json`; remove the whole state directory after the revocation.

```sh
# Linux, a machine of your own account
systemctl --user disable --now dex-agent.service
rm -f ~/.config/systemd/user/dex-agent.service ~/.local/bin/dex-agent ~/.local/bin/dex-agent.previous

# Linux, a dedicated account
sudo systemctl disable --now dex-agent.service
sudo rm -f /var/lib/dex-agent/bin/dex-agent /var/lib/dex-agent/bin/dex-agent.previous /etc/systemd/system/dex-agent.service
sudo systemctl daemon-reload

# macOS
launchctl bootout gui/$(id -u)/com.recally.dex-agent
rm -f ~/Library/LaunchAgents/com.recally.dex-agent.plist ~/.local/bin/dex-agent ~/.local/bin/dex-agent.previous
```

## Automatic version alignment

When Dex upgrades and restarts, connected `dex-agent` runners reconnect and read `X-Dex-Version`
from the server handshake. When the server reports a different release tag and the runner binary
directory is writable, `dex-agent` downloads the matching archive and `checksums.txt` from the Dex
server (`/machine/{id}/release/*`) and verifies the SHA-256 checksum and `version` output.
It retains `dex-agent.previous` before it replaces itself and re-execs in place. If re-exec
fails, it restores the previous binary.

If the update fails and the versions are compatible, the runner connects with its current version.
It retries after 1 minute. Each update failure doubles the delay up to 15 minutes.
If the runner is busy or a call interrupts the update, it checks again after 1 minute.
The runner waits for commands, RPCs, and the DexOAR daemon to finish. If a new call arrives
during the download, the runner cancels the download and serves the call.

If `device.json` lacks `runnerId`, revoke the machine and enroll it again.

Pass `-no-auto-update` to `dex-agent run` to opt out of automatic version alignment.

For foreground use, run `dex-agent run` as the install account, or run
`/var/lib/dex-agent/bin/dex-agent run -state /var/lib/dex-agent` as the dedicated account on Linux. Without `-state`, the agent uses
`$XDG_STATE_HOME/dex-agent`, `~/.local/state/dex-agent` on Linux, or
`~/Library/Application Support/dex-agent` on macOS.

## Remote desktop

In a chat, select **Remote desktop** for the current Bot and session. Dex
supports the local workspace host and outbound Runners. SSH connections
do not provide desktop discovery. Use a different device to view the host:
TailRemote refuses to show a machine its own desktop, so open Dex on a
phone, tablet, or another computer on the same tailnet. In the macOS app,
Dex names this case before opening the Viewer; in a browser on the host
Mac itself, the TailRemote page explains the refusal. For Direct Network,
the viewing device needs a route to the host on its LAN or VPN.

Install [TailRemote](https://github.com/LewisOrton/tailremote) on the host
and check `tailremote status`. The desktop entry offers every address the
host reports: the Tailnet HTTPS address (the viewing device joins the same
tailnet) and any Direct LAN addresses (the viewing device joins the same
Wi-Fi or VPN). Dex remembers your choice per Runner and opens the Viewer
directly. A Direct address carries the host's access token — Dex passes it
only to your viewing device and never displays or logs it; rotate it with
`tailremote direct rotate-token` if it leaks. On Linux, check whether Direct
is enabled in `tailremote status`. To inspect Direct URLs, use
`tailremote direct status` in a private terminal because it prints the
access token.

For a Runner connected through Tailcat, select **Remote desktop** in the
chat as usual. Dex gets the addresses from the Runner. You can open a Direct
Viewer without entering an address or installing Tailscale if the viewing
device can reach the TailRemote Host. Allow both its Direct HTTP port for
the Viewer and signalling, and the UDP path negotiated by WebRTC for video
and input. A reachable LAN or a routed private network can provide both.
If the networks have no route between the devices, the Runner can still
appear online in Dex while the Viewer fails to load or connect.

### Linux desktop and headless hosts

Follow the [official Linux setup guide](https://github.com/LewisOrton/tailremote/tree/v2.5.1/linux#install).
Use a supported Wayland session. The official Host requires Wayland and does
not support X11 sessions. Start `tailremote-host.service` as a user service
under the logged-in desktop account. Run Local Dex or the outbound
`dex-agent` under that account and make the `tailremote` CLI available on
its PATH. Grant screen capture and remote input access when the desktop
portal prompts. For Tailnet, enable Tailscale HTTPS and join the same
tailnet from the viewing device. For Direct, enable Direct Network and
allow the viewing device to reach the Host's Direct port.

A host without a physical monitor can work if the Wayland compositor and
TailRemote support a virtual display. Follow the compositor requirements
in the Linux guide, including an active session and local approval where
required. A server with no Wayland session has no desktop for Dex to open.

See [Remote desktop](dev/remote-desktop.md) for the protocol and limits.

## Limits

If a connection drops after Dex sent a request, Dex cannot tell whether the command ran. Inspect
the machine before you retry. A reconnect neither undoes earlier writes nor replays an
interrupted operation.

A short network failure does not need a reload. When the machine connects again with the same
token, Dex replaces the earlier session at once. A command that starts while the machine is
offline waits up to 10 seconds for it. A revoke or a new enrollment ends the leases on the
machine, and each bot that uses it reloads.

A connection can execute up to 16 operations at a time. These operations share the target filesystem. Wait for a
write or rename to finish before starting work that depends on it. A file transfer is limited to
16 MiB. Use an SSH Machine when you need larger transfers.

## Access a service on a Runner

Dex no longer includes a built-in HTTP preview proxy or `expose` tool.
Built-in Tailcat in `dex-agent` is a control-plane transport only: the Runner
dials Dex, and `dex-agent` rejects combining HTTPS `Origin` and `Tailcat` in
the same `device.json`.

Keep Dex on HTTPS and use an independent, private-by-default tunnel tool to
reach an internal HTTP service on a Runner. Never publish a development
service to the public internet automatically.

### Option 1: Standalone `tailcat` CLI (independent of Dex HTTPS)

Run the upstream [`tailcat`](https://github.com/tailscale/tailcat) CLI on the
Runner while `dex-agent` keeps its HTTPS control connection to Dex. The
viewing device needs the `tailcat` CLI client (a plain browser cannot dial a
`tc...` address directly).

1. On the viewing device, generate the default client identity key once:

   ```sh
   tailcat genkey --client --key=client-default
   ```

   This saves `~/.config/tailcat/keys/client-default.private.json`, which
   `tailcat forward` and `tailcat browse` use automatically (if you choose
   another key name, pass `--key=<name>` on the client commands). Copy the
   printed `nodekey:...` public key.

2. On the Runner, serve only the target loopback port and restrict access to
   that client key:

   ```sh
   tailcat serve --allow=nodekey:<viewer-public-key> 5173
   ```

   The printed `tc...` address contains a WireGuard pre-shared key. Treat it
   as a secret: share it only over a private channel, and never commit, log,
   or publish it publicly (including public chats, issues, or DNS TXT records).

3. On the viewing device, forward the port to loopback and open it locally:

   ```sh
   tailcat forward <tc-address> 0:5173
   # or: tailcat browse <tc-address> (for port 80)
   ```

4. Stop `tailcat serve` (Ctrl-C) on the Runner when done. The forwarded port
   becomes unreachable immediately while Dex stays online over HTTPS.

### Option 2: Tailscale Serve (browser-native private HTTPS)

If both the Runner and the viewing device are on the same tailnet, expose the
loopback port privately with Tailscale Serve. The viewing device needs the
Tailscale client, not `tailcat`, and opens the `https://<machine>.<tailnet>.ts.net:<port>`
URL directly in a browser.

Check existing mappings and choose an unused HTTPS port. The examples below
use `8443`. Use the same port when you turn off the mapping:

```sh
tailscale serve status
tailscale serve --bg --https=8443 http://127.0.0.1:5173
```

Turn off only that port when done (avoid `tailscale serve reset` if other
services share the host):

```sh
tailscale serve --bg --https=8443 off
```

Do not use `tailscale funnel` for development services. Funnel publishes the
service to the public internet.

### Option 3: Cloudflare Tunnel with Cloudflare Access

If the viewing device cannot install Tailscale or `tailcat`, use a named
`cloudflared tunnel` protected by a Cloudflare Access policy. Do not use
unauthenticated Quick Tunnels (`trycloudflare.com`), which are public.

### Decommission a legacy wildcard preview proxy before upgrading

If an earlier Dex deployment routed `*.preview.example.org` to Dex for HTTPS
previews, lock down the edge proxy **before** removing DNS or upgrading Dex.
After this removal, Dex no longer intercepts preview hosts, so an active
wildcard route or catch-all virtual host pointed at Dex would route those
hosts to the normal Dex console handler.

1. On your reverse proxy or edge (Caddy, nginx, or CDN), explicitly allow
   **only** the exact primary console Host (for example, `dex.example.net`),
   remove the `*.preview.example.org` route, and ensure any unmatched or
   wildcard Host is rejected at the edge rather than forwarded to Dex's
   loopback upstream. Reload the proxy.
2. While DNS still resolves (or using `curl --resolve test.preview.example.org:443:<old-ip>`
   to simulate cached DNS pointing to the old IP), verify that
   `https://test.preview.example.org/api/health` and
   `https://test.preview.example.org/` are rejected at the edge and cannot
   reach Dex (no Dex console, no Dex headers, and no Dex 200/401 response).
3. Only after confirming cached DNS to the old IP is rejected at the edge,
   delete the `*.preview.example.org` wildcard DNS record, wait for TTL
   expiry, and revoke or remove the dedicated wildcard TLS certificate (keep
   the console certificate intact).
4. Stop Dex and take a consistent backup of its data directory, including
   `control.sqlite`. Keep that backup for rollback. Set `--require-token`
   explicitly in the Dex startup configuration before upgrading. Keep it
   enabled when you restart Dex. The upgrade discards both saved preview
   settings. These settings no longer require a token or block startup.

**Rollback:**

1. Keep the wildcard proxy route disabled at the edge and leave its DNS and
   certificate withdrawn.
2. Stop Dex and preserve a separate, consistent backup of the upgraded
   data directory, including writes made since the upgrade. Use the
   pre-upgrade backup in a separate data directory for the previous binary.
   Previous builds can query columns that the upgrade drops. A schema
   downgrade recreates empty columns. Recover the old values from the backup
   if needed. Plan how to recover newer writes before putting the restored
   instance into service.
3. Start the previous binary with `--require-token` enabled. Verify that the
   primary console Host still requires a token for protected routes and works
   with a valid token. Test legacy host isolation at the Dex loopback listener
   while the edge stays closed. Use the Dex upstream port in place of `8787`:

   ```sh
   curl -i -H 'Host: unknown.preview.example.org' http://127.0.0.1:8787/api/health
   ```

   Expect the legacy preview `404`. Use the preview domain from the restored
   configuration.
4. Keep the wildcard route disabled by default.

## Upgrade from managed Runners

The database upgrade stops with `retire_managed_runners_before_upgrade` if it
finds managed hosts, instances, temporary Task state, reserved instance IDs,
E2B registrations, or pending sandbox cleanup. Dex cannot infer permission to
run commands on a management host. It cannot move work to a different machine.
The upgrade does not contact a provider or revoke a credential.

1. On the previous release, pause affected Automations and stop new input.
   Settle pending submissions, Task deliveries, reviews, monitors and deletion
   retries. Stop Dex and its agents. Back up the complete data directory and
   external workspaces. Verify the backup on an isolated copy.
2. Inventory `docker_runner_hosts`, `docker_runners`, `task_ephemeral_configs`,
   `task_runner_leases`, `task_runner_sessions` and `task_runner_collaborators`.
   Match host and instance IDs to agent enrollments and container IDs.
   Compare E2B Runner IDs and the instance IDs in Bots and pending Bot deletions
   with the provider inventory. Include paused and orphaned instances.
   Check Bot, Session, provider and Automation references even for deleted
   Runners. Record IDs only. Do not export keys or pairing digests.
3. Obtain owner approval for each change of trust or resource disposal.
   Keep the previous release offline if a binding cannot be retired safely.
   Otherwise use the previous release and provider controls to retire work,
   revoke agent access, invalidate pairing codes and revoke dedicated keys.
   Account for shared keys separately. Do not clear a binding to select Local,
   reuse a retired ID or remove a host marker while the machine is enrolled.
   Check generated IDs too. Dex can derive a new ID from a Runner name.
   Saved bindings use exact IDs. A missing ID blocks execution, but registering
   another machine with that ID would give it the old bindings.
4. With separate approval, archive needed files and remove billable resources.
   Verify the provider inventory and billing. Stopping Dex does not stop charges.
   If records remain, keep the previous release and arrange a reviewed data
   migration. Do not bypass the database check or erase Session history.
5. Test the upgrade on a disconnected copy. Verify ordinary Runner identities,
   pending work and Automation targets before enabling traffic. For rollback,
   stop Dex and restore the previous binary and its matching backup together.
   Keep agents disconnected until the owner verifies access. A backup cannot
   restore deleted external resources or reinstate revoked credentials.
