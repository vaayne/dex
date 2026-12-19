# Remote desktop

The chat uses the session Runner override or the Bot default. Local means
the workspace host. SSH targets have no desktop status operation. On macOS,
the local native workspace shows a same-device warning. The official Host
enforces its own access rules for all other connections.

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
