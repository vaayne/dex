export function isMobileTabRoot(pathname: string, phoneChats = false): boolean {
  if (phoneChats) return /^\/(bots|projects|board)\/?$/.test(pathname);

  return /^\/bots\/?$/.test(pathname);
}

export function mobileParentRoute(pathname: string, search?: string, root?: string, source?: string): string {
  const [, area, id, section, detail] = pathname.replace(/\/$/, "").split("/");

  if (area === "projects" && section === "settings") return source ?? "/projects";

  if (!id && ["board", "automations", "artifacts"].includes(area) && source) return source;

  if (root) {
    if (area === "settings" && !id) return root;

    if (root === "/projects" && id === "coordinator" && area === "b" && section === "s") return root;

    if (
      ["integrations", "artifacts", "automations"].includes(area) &&
      !id &&
      !new URLSearchParams(search).has("bot")
    )
      return "/settings";
  }

  if (area === "b" && id) {
    const subscriptionId = section === "event" ? new URLSearchParams(search).get("subscriptionId") : null;

    if (subscriptionId) return `/integrations/events/${encodeURIComponent(subscriptionId)}`;

    if (section === "bot") return `/b/${id}`;

    if (section === "integrations" || section === "skills") return `/b/${id}/bot`;

    if (section === "automations" && detail) return `/automations?bot=${id}`;
  }

  if (area === "integrations" && id === "events" && section) return "/integrations?section=plugins";

  if (area === "board" && id) return root?.startsWith("/board?") ? root : "/board";

  if (area === "settings" && id) return "/settings";

  if (area === "artifacts" || area === "automations" || area === "sessions") {
    const bot = new URLSearchParams(search).get("bot");

    if (bot && /^[\w-]+$/.test(bot)) return `/b/${bot}`;
  }

  return "/bots";
}

export function mobileBackLabel(pathname: string, search?: string, root?: string, source?: string): string {
  const parent = mobileParentRoute(pathname, search, root, source);

  if (parent.startsWith("/projects/")) return "Back to project settings";

  if (parent === "/projects") return "Back to Projects";

  if (parent === "/bots") return "Back to Bots";

  if (parent.split("?")[0] === "/board") return "Back to Board";

  if (parent === "/settings") return "Back to Settings";

  if (parent.startsWith("/integrations/events/")) return "Back to Event";

  if (parent === "/integrations?section=plugins") return "Back to Plugins";

  if (parent.startsWith("/automations?")) return "Back to Automations";

  return "Back";
}

export function formatTabBadge(count: number): string {
  if (count <= 0) return "";

  return count > 99 ? "99+" : String(count);
}
