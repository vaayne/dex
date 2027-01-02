import { useLocation } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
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
export function useProjectRoutes() {
  const { pathname, href } = useLocation();
  const chat = pathname.match(/^\/b\/([^/]+)\/s\/(\d+)\/?$/);
  const settings = pathname.match(/^\/projects\/([^/]+)\/settings\/?$/);
  const sessionId = Number(chat?.[2] ?? 0);

  const client = useQueryClient();
  const options = getSessionOptions({ path: { botId: chat?.[1] ?? "", sessionId } });
  const session = useQuery({ ...options, enabled: false });

  const project =
    settings?.[1] ?? (chat && session.data?.id === sessionId ? session.data.projectId : undefined);

  function resource(to: string, id = project) {
    if (!id || !projectResources.some((item) => item.to === to)) return {};

    return { search: { project: id }, state: { resourceFrom: href } };
  }

  // A shortcut can arrive before Chat has loaded. Only a confirmed Session can be projectless.
  const resolveBoard = async () => {
    if (!chat || session.data?.id === sessionId) return resource("/board");
    const current = await client.ensureQueryData(options);

    if (current.id !== sessionId) throw new Error("Session changed");

    return resource("/board", current.projectId);
  };

  return { resource, resolveBoard, projectLoading: !!chat && session.data?.id !== sessionId };
}

export function useProjectNavigation() {
  return useProjectRoutes().resource;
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
