# Remote desktop

The chat uses the session Runner override or the Bot default. Local means
the workspace host. SSH targets have no desktop status operation. The
official Host enforces its own access rules for all other connections.

## Who is where

Same-device is a relation between the _Viewer_ device and the _Host_
device; the Dex server's location does not matter. The agent only discovers
the Viewer address, and the viewing device connects to the Host directly.

| Viewer                                 | Dex server | Runner agent / Host                                 | Result                                                                                   |
| -------------------------------------- | ---------- | --------------------------------------------------- | ---------------------------------------------------------------------------------------- |
| macOS local workspace                  | this Mac   | Local Runner (this Mac)                             | Dex warns before querying; no Viewer                                                     |
| macOS native workspace (remote server) | elsewhere  | dex-agent on this Mac                               | Dex compares hostnames (below) and warns; no Viewer                                      |
| macOS browser on the Host Mac          | anywhere   | dex-agent on this Mac                               | Dex cannot tell; the official Viewer page explains its refusal                           |
| Phone, tablet, or another computer     | anywhere   | Mac host via dex-agent                              | Cross-device: the Viewer opens when the viewing device can reach the Host (same tailnet) |
| Any device                             | anywhere   | Runner with no TailRemote Host (for example Debian) | No address reported; Dex shows the setup guide — this is not a same-device refusal       |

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
The Runner runs `tailremote status` with a three-second timeout. On macOS,
it also checks the standard application path if the CLI is absent.

Dex accepts only an HTTPS root URL without user information, a query, or a
fragment. Direct links can contain bearer tokens and stay on the Runner.
If the address is missing, the UI links to the official setup instructions.
The viewing device needs its own network path to the Host. The agent does
not relay video, credentials, or input.

## Viewer

The browser opens the official Viewer in a new tab. Native apps attach a
separate WebView without the Dex bridge. The chat stays mounted as the
desktop resizes. Closing the panel or changing the binding releases the
native view. Reconnect requests a fresh address.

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
