/**
 * Unified 3-tier Back contract shared by header Back, Android system Back,
 * and iOS edge-swipe Back across Desktop and Mobile layouts:
 *   1. Close the topmost open overlay (handled before route navigation).
 *   2. Restore explicit entry source (`state.returnTo` / `WorkContext.drawerReturn`).
 *   3. Fall back to the structural parent route below when no source exists.
 *
 * Root workspace destinations (including every `/settings/*` sibling) return
 * `undefined` so direct visits keep `canGoBack = false` with no redirect loop.
 */
export function parentRoute(pathname: string, search?: string): string | undefined {
  const parts = pathname.replace(/\/+$/, "").split("/").filter(Boolean);
  const [area, id, section, detail] = parts;

  if (!area) return undefined;

  if (area === "board" && id) return "/board";

  if (area === "projects" && id && section === "settings") return "/projects";

  if (area === "integrations" && id === "events" && section) return "/integrations?section=plugins";

  if (area === "channels" && id) return "/integrations";

  if (area === "b" && id) {
    if (section === "event") {
      const subscriptionId = new URLSearchParams(search).get("subscriptionId");

      return subscriptionId
        ? `/integrations/events/${encodeURIComponent(subscriptionId)}`
        : "/integrations?section=plugins";
    }

    if (section === "bot") return `/b/${id}`;

    if (section === "integrations" || section === "skills") return `/b/${id}/bot`;

    if (section === "automations" && detail) return `/automations?bot=${id}`;

    // Project Main (`/b/coordinator/s/$sessionId`) is a workspace root unless opened with `returnTo`.
    if (section === "s" && detail && id !== "coordinator") return `/b/${id}`;

    return undefined;
  }

  if (area === "artifacts" || area === "automations") {
    const params = new URLSearchParams(search);

    if (area === "artifacts" && params.get("artifact")) {
      params.delete("artifact");
      params.delete("version");
      params.delete("session");
      const query = params.toString();

      return query ? `/artifacts?${query}` : "/artifacts";
    }

    const bot = params.get("bot");

    if (bot && /^[\w-]+$/.test(bot)) return `/b/${bot}`;
  }

  return undefined;
}

export function backLabel(href: string): string {
  const pathname = href.split("?")[0] ?? href;

  if (pathname.startsWith("/projects/") && pathname.endsWith("/settings")) return "Back to project settings";

  if (pathname === "/projects") return "Back to Projects";

  if (pathname === "/bots") return "Back to Bots";

  if (pathname === "/board") return "Back to Board";

  if (pathname.startsWith("/settings")) return "Back to Settings";

  if (pathname.startsWith("/integrations/events/")) return "Back to Event";

  if (href === "/integrations?section=plugins") return "Back to Plugins";

  if (pathname === "/integrations") return "Back to Integrations";

  if (pathname === "/automations") return "Back to Automations";

  if (pathname === "/artifacts") return "Back to Artifacts";

  if (/^\/b\/coordinator\/s\/\d+$/.test(pathname)) return "Back to project chat";

  if (/^\/b\/[^/]+$/.test(pathname)) return "Back to chat";

  return "Back";
}

export function formatTabBadge(count: number): string {
  if (count <= 0) return "";

  return count > 99 ? "99+" : String(count);
}
