import { ClipboardList, Clock, Plug, Settings, Bot } from "lucide-react";
import { isNativeWorkspace } from "../lib/native-host";
import { defaultFilter } from "cmdk";

const workspacePages = [
  { to: "/board", label: "Board", Icon: ClipboardList },
  ...(!isNativeWorkspace() ? [{ to: "/bots", label: "Bots", Icon: Bot }] : []),
  { to: "/automations", label: "Automations", Icon: Clock },
  { to: "/integrations", label: "Integrations", Icon: Plug },
  { to: "/settings/general", label: "Settings", Icon: Settings },
] as const;

export function workspaceMatches(query: string) {
  return workspacePages.filter(({ label }) => !query || defaultFilter(label, query) > 0);
}
