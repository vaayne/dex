export function isMobileTabRoot(pathname: string): boolean {
  return /^\/(bots|board|integrations|settings)\/?$/.test(pathname);
}

export function mobileParentRoute(pathname: string, search?: string): string {
  const [, area, id, section, detail] = pathname.replace(/\/$/, "").split("/");

  if (area === "b" && id) {
    if (section === "bot") return `/b/${id}`;

    if (section === "integrations" || section === "skills" || section === "channels") return `/b/${id}/bot`;

    if (section === "automations" && detail) return `/automations?bot=${id}`;
  }

  if (area === "board" && id) return "/board";

  if (area === "settings" && id) return "/settings";

  if (area === "artifacts" || area === "automations" || area === "sessions") {
    const bot = new URLSearchParams(search).get("bot");

    if (bot && /^[\w-]+$/.test(bot)) return `/b/${bot}`;
  }

  return "/bots";
}

export function mobileBackLabel(pathname: string, search?: string): string {
  const parent = mobileParentRoute(pathname, search);

  if (parent === "/bots") return "Back to Bots";

  if (parent === "/board") return "Back to Board";

  if (parent === "/settings") return "Back to Settings";

  if (parent.startsWith("/automations?")) return "Back to Automations";

  return "Back";
}

export function formatTabBadge(count: number): string {
  if (count <= 0) return "";

  return count > 99 ? "99+" : String(count);
}
