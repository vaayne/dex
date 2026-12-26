import type { MouseEventHandler } from "react";
import { Link } from "@tanstack/react-router";
import { ClipboardList, Clock, Plug, Settings } from "lucide-react";
import { defaultFilter } from "cmdk";

const workspacePages = [
  { to: "/board", label: "Board", Icon: ClipboardList },
  { to: "/automations", label: "Automations", Icon: Clock },
  { to: "/integrations", label: "Integrations", Icon: Plug },
  { to: "/settings/general", label: "Settings", Icon: Settings },
  { to: "/settings/prompts", label: "Prompts", Icon: Settings },
] as const;

export function workspaceMatches(query: string) {
  return workspacePages.filter(({ label }) => !query || defaultFilter(label, query) > 0);
}

export function WorkspaceResults({
  pages,
  linkClass,
  activeHref,
  close,
}: {
  pages: ReturnType<typeof workspaceMatches>;
  linkClass: string;
  activeHref: string | null;
  close: MouseEventHandler<HTMLAnchorElement>;
}) {
  if (!pages.length) return null;

  return (
    <nav aria-label="Workspace pages" className="flex flex-col gap-0.5">
      <h3 className="px-2 py-1 text-xs font-medium text-muted-foreground">Workspace</h3>
      {pages.map(({ to, label, Icon }) => (
        <Link
          key={to}
          to={to}
          data-palette-result=""
          data-palette-active={activeHref === to || undefined}
          className={linkClass}
          onClick={close}
        >
          <Icon className="size-4 shrink-0" aria-hidden />
          {label}
        </Link>
      ))}
    </nav>
  );
}
