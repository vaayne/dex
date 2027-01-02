import { useLocation } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { getSessionOptions } from "../api/generated/@tanstack/react-query.gen";

declare module "@tanstack/history" {
  interface HistoryState {
    /** Full in-app href (`pathname + searchStr`) to return to on Back. */
    returnTo?: string;
  }
}

export const projectResources = [
  { to: "/board", label: "Board" },
  { to: "/automations", label: "Automations" },
  { to: "/artifacts", label: "Artifacts" },
] as const;

/** Attach `returnTo` only when entering global Settings from outside `/settings`. */
export function settingsReturnState(pathname: string, href: string): { returnTo?: string } {
  return pathname.startsWith("/settings") ? {} : { returnTo: href };
}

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
    if (!projectResources.some((item) => item.to === to)) return {};

    // Always preserve returnTo when leaving Chat, Project Settings, or global Settings, even without a Project.
    const state = chat || settings || pathname.startsWith("/settings") ? { returnTo: href } : undefined;

    if (!id) return state ? { state } : {};

    return state ? { search: { project: id }, state } : { search: { project: id } };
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
