import { Bot, Folder, Settings } from "lucide-react";
import { defaultFilter } from "cmdk";
import { workspaceNavItems } from "./sidebar";

const workspacePages = [
  ...workspaceNavItems.map(({ to, label, icon }) => ({ to, label, Icon: icon })),
  { to: "/projects", label: "Projects", Icon: Folder },
  { to: "/bots", label: "Bots", Icon: Bot },
  { to: "/settings/general", label: "Settings", Icon: Settings },
] as const;

export function workspaceMatches(query: string) {
  return workspacePages.filter(({ label }) => !query || defaultFilter(label, query) > 0);
}
