import { Bot, ClipboardList, Clock, Folder, Plug, Settings } from "lucide-react";
import { defaultFilter } from "cmdk";

const workspacePages = [
  { to: "/board", label: "Board", Icon: ClipboardList },
  { to: "/projects", label: "Projects", Icon: Folder },
  { to: "/bots", label: "Bots", Icon: Bot },
  { to: "/automations", label: "Automations", Icon: Clock },
  { to: "/integrations", label: "Integrations", Icon: Plug },
  { to: "/settings/general", label: "Settings", Icon: Settings },
] as const;

export function workspaceMatches(query: string) {
  return workspacePages.filter(({ label }) => !query || defaultFilter(label, query) > 0);
}
