# Remote desktop

The desktop uses the Session Runner, then the Project Runner, then Local. Local means
the workspace host. SSH targets have no desktop status operation. The
official Host enforces its own access rules for all other connections.

## Who is where

Same-device is a relation between the _Viewer_ device and the _Host_
device; the Dex server's location does not matter. The agent only discovers
the Viewer address, and the viewing device connects to the Host directly.

| Viewer                                                      | Dex server | Runner agent / Host                                 | Result                                                                                                                           |
| ----------------------------------------------------------- | ---------- | --------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------- |
| macOS local workspace                                       | this Mac   | Local Runner (this Mac)                             | Dex warns before querying; no Viewer                                                                                             |
| macOS native workspace (remote server)                      | elsewhere  | dex-agent on this Mac                               | Dex compares hostnames (below) and warns; no Viewer                                                                              |
| macOS browser on the Host Mac                               | anywhere   | dex-agent on this Mac                               | Dex cannot tell; the official Viewer page explains its refusal                                                                   |
| Phone, tablet, or another computer                          | anywhere   | Mac host via dex-agent                              | Cross-device: the Viewer opens when the viewing device can reach the Host (same tailnet)                                         |
| Any device                                                  | anywhere   | Runner with no TailRemote Host (for example Debian) | No address reported; Dex shows the setup guide — this is not a same-device refusal                                               |
| Phone, tablet, or computer on the host LAN/VPN (no tailnet) | anywhere   | Host with Direct Network enabled                    | Cross-device: the Direct address opens when the viewing device shares the LAN/VPN; a Tailnet-only address would look broken here |

The official Host decides from the Viewer connection itself: in Tailscale
mode it reads the viewer address Tailscale Serve forwards and refuses when
that address belongs to the Host machine; in Direct mode it refuses local
peer addresses. Dex never overrides that decision.

Dex pre-warns in the two cases it can prove locally. In a macOS local
workspace the local Runner is this device. In a native macOS workspace the
shell adds this Mac's hostname to its user agent (`DexDeviceMachine/<name>`)
and the agent reports its own hostname with the desktop status; when the
two match (case-insensitively), the desktop panel shows the same-device
reason and the cross-device path instead of opening a Viewer the Host
would refuse. An old agent that reports no hostname stays unknown on this
signal, so Dex never calls a cross-device Viewer same-device by mistake.

## Discovery

The authenticated request `GET /api/settings/runners/{runnerId}/desktop`
checks the local Host or calls `desktop-status` over the outbound Runner
session. The agent advertises `tailremote`. Upgrade older agents to use it.
The Runner runs `tailremote status`. On macOS, it also checks the standard
application path if the CLI is absent. On Linux, when the local Host reports
`Status: Running` and `Direct: enabled` without a valid Direct address, the
Runner also runs `tailremote direct status`. Both calls share a three-second
deadline.

The status reply is a structured address list, validated on the agent and
again on the server:

| Kind        | Source                        | Shape                                                                                 | Viewer needs                   |
| ----------- | ----------------------------- | ------------------------------------------------------------------------------------- | ------------------------------ |
| `tailscale` | `URL:` in `status`            | Bare HTTPS root, no credentials/query/fragment                                        | Access to the tailnet          |
| `direct`    | Local `Direct: enabled` lists | `http://<LAN-IP>:<port>/t/<token>`, or legacy `http://<LAN-IP>:<port>/?token=<token>` | A route to the Host IP address |

Dex skips peer URLs and Direct output marked as offline. A failed or timed
out supplemental command leaves any address from the first command available.
TailRemote v2.5.1 can print saved Direct settings without an offline marker
if its live query fails. For the supplemental command, Dex uses the
settings directory as the settings path. The CLI uses the same local
authentication key and cannot read saved credentials from a directory.
When no address validates, the UI shows the network requirements and the
official setup guides.

A Direct token is the host's bearer credential: the official host sets it
as an HttpOnly cookie on first visit and never expires it on its own
(`tailremote direct rotate-token` replaces it). Dex passes the URL only to
the authenticated desktop-status response for the viewing device. It is
never logged, shown as UI text (labels show kind and host only), or stored
(the remembered choice is a kind+host key in local storage).

### Tailcat and Viewer traffic

The agent uses its existing outbound session for discovery. With Tailcat,
that session runs over the embedded tunnel. The browser uses its own
network path to the Host for every step after discovery.

| Step                              | Path and requirements                                                                                                                                                                                                   |
| --------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Discover addresses                | The authenticated Dex API asks the paired Runner for status over its session. The viewing device can be on a different network.                                                                                         |
| Load the Viewer and exchange SDP  | The browser connects to the selected Host origin. Direct uses the Host HTTP port and exchanges the share token for a Host cookie. The Viewer reads `/api/status` and posts an SDP offer to `/api/offer` at that origin. |
| Show the desktop and send input   | The browser and the Host need a working WebRTC UDP path. TailRTC transports video over SRTP and input over SCTP data channels. The Host needs an available desktop and capture and input permission.                    |
| Connect across LANs without a VPN | The device needs a route to the Host HTTP origin and its advertised UDP endpoints. Tailcat pairs the Runner with Dex. Its DERP fallback has no Viewer route.                                                            |

TailRemote v2.5.1 Direct uses local IPs as ICE host candidates. Its Viewer
sets an empty ICE server list, and TailRTC has no TURN relay. A reachable
HTTP page alone does not establish a media path. The Tailnet address also
requires the viewing device to join the tailnet.

Dex authentication gates discovery. Runner revocation closes the outbound
session and invalidates the Runner credential. The official Host enforces
the same-device restriction and owns its Direct credential and Viewer
sessions. A previously obtained Viewer address remains subject to Host
authentication after Runner revocation.

## Viewer

Open **More** in the Chat header and select **Remote desktop: <Runner>**.
This menu is shared by the browser and the `DexShell/2` workspace.

Opening the desktop entry goes straight to the official Viewer — there is
no intermediate button. Native apps attach a separate WebView without the
Dex bridge. Browsers open a new tab: the official Viewer sends
`X-Frame-Options: DENY`, so it cannot be iframed, and if a browser blocks
the automatic tab the entry button remains as the fallback. When both
routes exist the UI offers a Tailnet/Direct choice (Tailnet by default),
remembers it per Runner, and switching routes opens the new address
directly.

The panel is the second column beside the chat. Narrow or portrait screens
fold it above the chat. Narrow native screens open the Viewer full-screen
with a chat peek instead; the choice follows viewport size, not platform.
The chat stays mounted as the desktop resizes. Closing the panel or
changing the binding releases the native view. Reconnect requests a fresh
address.

Embedded Direct pages are plain HTTP on the LAN. Apple clients allow
local-network cleartext (`NSAllowsLocalNetworking`). Android gets no
cleartext allowance at all (loopback only in its Network Security Config):
a validated Direct address opens in the system browser instead of an
embedded WebView, so no other WebView request can use HTTP. Dex server
origins are still never cleartext (except the loopback local workspace).

Apple clients use a separate in-memory website data store per workspace
view. It survives closing the Viewer and ends when the workspace view closes.

Android assigns a separate AndroidX WebKit profile to each Dex workspace
before the first Viewer navigation. The profile key uses the workspace origin
including the port, or the local workspace identifier. The same workspace
can reuse Viewer cookies and local storage after closing the panel. If the
provider lacks `MULTI_PROFILE` or cannot select the requested profile, Dex
shows an update message. The Viewer never uses the default Dex profile.

Browser tabs use the current browser profile. TailRemote handles
authentication and decides when a new login is necessary.
