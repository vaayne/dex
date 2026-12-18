# Remote desktop

A bot can run tools on a desktop machine. The owner may need to take control of
that desktop. Examples are a CAPTCHA, a two-factor prompt, or a permission
dialog. Dex shows the desktop in the Runner settings. The owner controls it
from the browser. The native clients load the same Web UI. They get the same
panel.

## Data path

The desktop bytes do not use a new public port. They do not use Tailscale.

1. A VNC server listens on the Runner loopback address, port 5900 by default.
2. `dex-agent` dials that loopback port. It sends the bytes over the existing
   outbound session. The session already carries commands and files.
3. Dex bridges the bytes to one authenticated browser WebSocket.
4. The Web UI renders the bytes with noVNC (MPL-2.0).

The built-in local Runner is the workspace host itself, so it needs no
agent and no tunnel. The Dex server probes and dials its own loopback port
5900. In the native local workspace (the `dex-local://workspace` origin),
the page cannot upgrade a WebSocket. The app bridge dials the same fixed
loopback port and pumps the bytes as bridge messages (`desktopOpen`,
`desktopSend`, `desktopClose`); the page-side shim presents them as a
WebSocket-shaped socket to noVNC. The bridge target is fixed — no host or
port comes from the page — and the usual caps apply (four streams,
256 KiB chunks). A remote Runner inside a local workspace has no bridge
path: the UI says so instead of building a `ws://workspace` URL. Browser
workspaces connected to a server always use the WebSocket route, for local
and remote Runners alike.

The MPL-2.0 text and attribution ship at `/assets/third-party/notices.txt`.

Dex does not inspect the desktop bytes. Dex does not log them. The VNC
password, if any, stays between the browser and the VNC server.

## Protocol

The outbound protocol (`dex-agent.v2`) adds stream messages beside the normal
calls. A stream-open call dials the VNC port and returns at once. After that,
stream-data and stream-close notifications carry the bytes in both directions.
The stream ID is independent of the call tag.

A live stream does not use the 16 operation slots. The open call and a status
call use a slot briefly, like any other call. A normal command still runs
while a desktop stream is open. One session allows at most four streams.
Each direction buffers at most 64 chunks of 16 KiB. Overflow closes only
that stream. An oversized chunk also closes only that stream.

The agent accepts only loopback ports 5900 to 5999. There is no arbitrary
port forwarding. There is no public listen socket on the Runner.

## Status

The local Runner has no agent snapshot. Its status endpoint probes the
host's loopback port directly and reports the same shape, or an unsupported
hint on platforms without a desktop.

At connect time, the agent reports a desktop snapshot in its `ready` message.
The snapshot says whether the platform supports a desktop. It says whether a
VNC banner answers on port 5900. The settings page can ask for live status
with the `desktop-status` call.

Supported platforms are macOS, Windows, and Linux. Other platforms report
unsupported. When no VNC server runs, the status carries a hint for the
platform. The UI shows the hint. It does not start a VNC server itself.

Enable a server before the first use:

- macOS: enable Screen Sharing in System Settings > General > Sharing.
- Windows: install a VNC server, such as TightVNC, on port 5900.
- Linux: run a VNC server on the loopback port, such as Xvfb with
  `x11vnc -localhost`, or run `wayvnc`.

## TailRemote

A machine may have the external `tailremote` tool installed. Dex never bundles
it and never copies its code. Its license is AGPL-3.0. Dex only runs
`tailremote status` on the Runner. It reads the address the tool reports. The
UI offers that address as an optional external link. The link opens in a new
tab. Dex does not embed it and does not proxy its media stream.

## Access control

The bridge route is `GET /api/settings/runners/{runnerId}/desktop/ws`. It sits
behind the normal access token. The browser WebSocket uses the session cookie.
A cross-origin browser cannot open it. Only an outbound Runner has a desktop.
The Local Runner, SSH Runners, and sandboxes report none.

## Human takeover

The bot chat header shows the effective Runner with a monitor icon. Click it
to open the desktop beside the chat. On a narrow screen, the desktop fills
the pane and a Chat button returns. The view starts read-only. Take control
enables input; Stop controlling returns to read-only; Disconnect ends the
stream. The panel binds to the session's effective Runner. A bot or binding
change closes it and disconnects; it never follows to a new machine. The
composer shows the same toggle for embedded native panes, where the header
is hidden.

A bot that needs the owner can also link to
`/settings/runners?desktop={runnerId}`. The page opens that Runner and starts
the desktop view. The owner completes the prompt. The owner closes the view.
The bot then continues the task.

## Limits

Dex-agent does not start or stop the VNC server. The owner or a local service
manages it. The desktop stream ends when the browser closes, the Runner
disconnects, or the session ends. Closing a view cleans up its stream on both
sides.
