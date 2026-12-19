# Remote desktop

The chat uses the session Runner override or the Bot default. Local means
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
The Runner runs `tailremote status` with a three-second timeout. On macOS,
it also checks the standard application path if the CLI is absent.

The status reply is a structured address list, validated on the agent and
again on the server:

| Kind        | Source in `tailremote status` | Shape                                                                                 | Viewer must share     |
| ----------- | ----------------------------- | ------------------------------------------------------------------------------------- | --------------------- |
| `tailscale` | `URL:` line                   | Bare HTTPS root, no credentials/query/fragment                                        | The tailnet           |
| `direct`    | `Direct: enabled` list items  | `http://<LAN-IP>:<port>/t/<token>`, or legacy `http://<LAN-IP>:<port>/?token=<token>` | The host's LAN or VPN |

Peer URLs elsewhere in the status output are not this host's addresses and
are ignored. Linux (Omarchy) builds print the Direct port but no Direct
URLs, so they yield at most the Tailnet address. When no address validates,
the UI explains both network requirements and links to the official setup
instructions.

A Direct token is the host's bearer credential: the official host sets it
as an HttpOnly cookie on first visit and never expires it on its own
(`tailremote direct rotate-token` replaces it). Dex passes the URL only to
the authenticated desktop-status response for the viewing device. It is
never logged, shown as UI text (labels show kind and host only), or stored
(the remembered choice is a kind+host key in local storage).

The viewing device needs its own network path to the Host. The agent does
not relay video, credentials, or input.

## Viewer

The Remote desktop entry sits in the top-right session actions on every
platform: the Web header, or the native shell header in embedded panes. It
is icon-only everywhere — the Monitor glyph with no visible text; the Runner
name lives in the tooltip and accessible name. The pane reports its
availability and open state with `embeddedDesktop`; the shell sends
`dex-native-desktop-toggle` when its entry is pressed. The composer never
hosts this entry.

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
