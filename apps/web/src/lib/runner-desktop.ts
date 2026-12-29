export type DesktopAddressChoice = {
  kind: "tailscale" | "direct";
  url: string;
};

const ipv4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/;
const directToken = /^[A-Za-z0-9_-]{4,128}$/;

function isUsableDirectHost(host: string): boolean {
  const match = ipv4.exec(host);

  if (!match) return false;
  const octets = match.slice(1).map(Number);

  if (octets.some((octet) => octet > 255)) return false;
  const [a, b] = octets;

  // Loopback, unspecified, link-local (169.254/16), and multicast addresses
  // can never be the LAN address a viewing device should pick.
  return !(a === 127 || a === 0 || (a === 169 && b === 254) || a >= 224);
}

/**
 * Mirrors the agent-side validation: the Tailnet address is a bare HTTPS
 * origin, while a Direct address is the official host's token link
 * (`/t/<token>` or a single `?token=`) on an IP-literal LAN/VPN host.
 */
export function isValidDesktopAddress(address: DesktopAddressChoice): boolean {
  let url: URL;

  try {
    url = new URL(address.url);
  } catch {
    return false;
  }

  if (url.username || url.password || url.hash) return false;

  if (address.kind === "tailscale") {
    return url.protocol === "https:" && url.pathname === "/" && !url.search;
  }

  if (address.kind !== "direct" || url.protocol !== "http:" || !isUsableDirectHost(url.hostname)) {
    return false;
  }

  const short = /^\/(?:t|T)\/([^/]+)$/.exec(url.pathname);

  if (short) return !url.search && directToken.test(short[1]);

  if (url.pathname !== "/" || url.searchParams.size !== 1) return false;
  const token = url.searchParams.get("token");

  return token !== null && directToken.test(token);
}

/**
 * The remembered choice is only the route kind and host — never the Direct
 * token, which must not be persisted in text storage or shown in the UI.
 */
export function desktopAddressKey(address: DesktopAddressChoice): string {
  try {
    return `${address.kind}|${new URL(address.url).host}`;
  } catch {
    return address.kind;
  }
}

export function selectDesktopAddress(
  addresses: readonly DesktopAddressChoice[],
  savedKey?: string,
): DesktopAddressChoice | undefined {
  const valid = addresses.filter(isValidDesktopAddress);
  const remembered = savedKey ? valid.find((address) => desktopAddressKey(address) === savedKey) : undefined;

  return remembered ?? valid.find((address) => address.kind === "tailscale") ?? valid[0];
}

export function desktopAddressLabel(address: DesktopAddressChoice): string {
  let host = "";

  try {
    host = new URL(address.url).host;
  } catch {
    host = "";
  }

  return address.kind === "tailscale"
    ? `Tailnet · ${host} (same tailnet)`
    : `Direct · ${host} (same Wi-Fi or VPN)`;
}

export function desktopAddressSummary(address: DesktopAddressChoice): string {
  let host = "";

  try {
    host = new URL(address.url).host;
  } catch {
    host = "";
  }

  return address.kind === "tailscale" ? `Tailnet · ${host}` : `Direct · ${host}`;
}

export function desktopAddressRequirement(address: DesktopAddressChoice): string {
  return address.kind === "tailscale"
    ? "Install Tailscale on this device and join the same tailnet as the Runner, then reconnect."
    : "Join the same Wi-Fi or VPN as the Runner, then reconnect. The LAN address only works on that network.";
}

export function desktopStorageKey(runnerId: string): string {
  return `dex-runner-desktop-address:${runnerId}`;
}
