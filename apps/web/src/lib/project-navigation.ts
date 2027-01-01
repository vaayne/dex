import { useLocation } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { getSessionOptions } from "../api/generated/@tanstack/react-query.gen";

declare module "@tanstack/history" {
  interface HistoryState {
    resourceFrom?: string;
    settingsFrom?: string;
    phoneProjectSession?: number;
  }
}

export const projectResources = [
  { to: "/board", label: "Board" },
  { to: "/automations", label: "Automations" },
  { to: "/artifacts", label: "Artifacts" },
] as const;

// Only the active chat query owns the project. Sidebar selection can lag navigation.
export function useProjectNavigation() {
  const { pathname, href } = useLocation();
  const chat = pathname.match(/^\/b\/([^/]+)\/s\/(\d+)\/?$/);
  const settings = pathname.match(/^\/projects\/([^/]+)\/settings\/?$/);
  const sessionId = Number(chat?.[2] ?? 0);

  const session = useQuery({
    ...getSessionOptions({ path: { botId: chat?.[1] ?? "", sessionId } }),
    enabled: false,
  });

  const project =
    settings?.[1] ?? (chat && session.data?.id === sessionId ? session.data.projectId : undefined);

  return (to: string) => {
    if (!project || !projectResources.some((item) => item.to === to)) return {};

    return { search: { project }, state: { resourceFrom: href } };
  };
}

export function useArtifactNavigation() {
  const resource = useProjectNavigation();
  const to = "/artifacts" as const;
  const { search, state } = resource(to);

  return (artifact: string, version: number, session?: number) => ({
    to,
    search: { ...search, artifact, version, session },
    state,
  });
}
