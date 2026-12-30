import {
  createContext,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useQuery } from "@tanstack/react-query";
import { listWorkSessionsOptions } from "../api/generated/@tanstack/react-query.gen";
import { refreshRunningSessions } from "../lib/sessions";
import { initialWork } from "../lib/session-rail";

// Keep navigation choices across Bot and Board routes within this signed-in shell.
function useWorkState() {
  const [filter, setFilter] = useState(initialWork);
  const phoneScroll = useRef(new Map<string, number>());
  const [boardCompleted, setBoardCompleted] = useState<Record<string, boolean>>({});
  const scroll = useRef(0);
  const [drawerReturn, setDrawerReturn] = useState<string | null>(null);
  const [fullBoardReturn, setFullBoardReturn] = useState<{ href: string; drawer: boolean } | null>(null);
  const [drawer, setDrawer] = useState(false);
  const [searchExpanded, setSearchExpanded] = useState(false);
  const [searchRequest, setSearchRequest] = useState(0);
  const consumedSearchRef = useRef(0);

  function saveScroll(top: number) {
    scroll.current = top;
  }

  return {
    filter,
    setFilter,
    phoneScroll,
    boardCompleted,
    setBoardCompleted,
    scroll,
    saveScroll,
    drawer,
    setDrawer,
    drawerReturn,
    setDrawerReturn,
    fullBoardReturn,
    setFullBoardReturn,
    searchExpanded,
    setSearchExpanded,
    searchRequest,
    consumedSearchRef,
    setSearchRequest,
  };
}

export const WorkContext = createContext<ReturnType<typeof useWorkState> | null>(null);

export function WorkProvider({ children }: { children: ReactNode }) {
  const value = useWorkState();

  return <WorkContext.Provider value={value}>{children}</WorkContext.Provider>;
}

// The native tab bar can shrink the viewport after the list mounts. The browser
// clamps the saved offset until the bottom inset and the rows are both present.
export function usePhoneListScroll(key?: string) {
  const positions = useContext(WorkContext)?.phoneScroll;
  const content = useRef<HTMLDivElement>(null);

  useLayoutEffect(() => {
    const list = content.current;
    const pane = list?.parentElement;

    if (!key || !positions || !pane || !list) return;

    const saved = positions.current;
    const top = saved.get(key) ?? 0;
    pane.scrollTop = top;

    let applied = pane.scrollTop;

    // While restoration is pending we are at the bottom. Layout can clamp the
    // offset or move it down again. Yield when the user scrolls up from it.
    const moved = () => pane.scrollTop < Math.min(applied, pane.scrollHeight - pane.clientHeight) - 1;

    const onScroll = () => {
      if (moved()) stop();
    };

    const observer = new ResizeObserver(() => {
      if (moved()) return stop();
      pane.scrollTop = top;
      applied = pane.scrollTop;

      if (applied >= top - 1) stop();
    });

    const stop = () => {
      observer.disconnect();
      pane.removeEventListener("scroll", onScroll);
    };

    if (applied < top - 1) {
      pane.addEventListener("scroll", onScroll);
      observer.observe(pane);
      observer.observe(list);
    }

    return () => {
      stop();

      if (pane.scrollTop) saved.set(key, pane.scrollTop);
      else saved.delete(key);
    };
  }, [key, positions]);

  return content;
}

export function useWorkQuery(enabled: boolean, desktop: boolean) {
  const { filter } = useContext(WorkContext)!;
  const chatBot = desktop ? undefined : filter.bot;
  const { query, pins, limit, unreadOnly } = filter;
  const [search, setSearch] = useState(query.trim());

  useEffect(() => {
    const timer = setTimeout(() => setSearch(query.trim()), query.trim() ? 150 : 0);

    return () => clearTimeout(timer);
  }, [query]);

  const options = listWorkSessionsOptions({
    query: {
      botId: chatBot || undefined,
      q: search || undefined,
      pins: pins.join(",") || undefined,
      limit: search ? undefined : limit,
      unreadOnly: unreadOnly || undefined,
    },
  });

  const ready = search === query.trim();
  const result = useQuery({ ...options, refetchInterval: refreshRunningSessions, enabled: enabled && ready });

  return {
    options,
    chatBot,
    page: ready ? result.data : undefined,
    loading: !ready || result.isPending,
    error: result.error,
    refetch: result.refetch,
  };
}
