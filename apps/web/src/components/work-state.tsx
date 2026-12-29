import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { listWorkSessionsOptions } from "../api/generated/@tanstack/react-query.gen";
import { refreshRunningSessions } from "../lib/sessions";
import { initialWork } from "../lib/session-rail";

// Keep navigation choices across Bot and Board routes within this signed-in shell.
function useWorkState() {
  const [filter, setFilter] = useState(initialWork);
  const scroll = useRef(0);
  const boardScroll = useRef({ key: "", top: 0 });
  const [drawerReturn, setDrawerReturn] = useState<string | null>(null);
  const [fullBoardReturn, setFullBoardReturn] = useState<{ href: string; drawer: boolean } | null>(null);
  const [drawer, setDrawer] = useState(false);
  const [searchExpanded, setSearchExpanded] = useState(false);
  const [searchRequest, setSearchRequest] = useState(0);
  const consumedSearchRef = useRef(0);

  function saveScroll(top: number) {
    scroll.current = top;
  }

  const saveBoardScroll = useCallback((key: string, top: number) => {
    boardScroll.current = { key, top };
  }, []);

  return {
    filter,
    setFilter,
    scroll,
    saveScroll,
    boardScroll,
    saveBoardScroll,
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

export function useWorkQuery(enabled: boolean) {
  const { filter } = useContext(WorkContext)!;
  const { bot, query, pins, limit, unreadOnly } = filter;
  const [search, setSearch] = useState(query.trim());

  useEffect(() => {
    const timer = setTimeout(() => setSearch(query.trim()), query.trim() ? 150 : 0);

    return () => clearTimeout(timer);
  }, [query]);

  const options = listWorkSessionsOptions({
    query: {
      botId: bot || undefined,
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
    page: ready ? result.data : undefined,
    loading: !ready || result.isPending,
    error: result.error,
    refetch: result.refetch,
  };
}
