import { createContext, useRef, useState, type ReactNode } from "react";
import { initialWork } from "../lib/session-rail";

// Keep navigation choices across Bot and Board routes within this signed-in shell.
function useWorkState() {
  const [filter, setFilter] = useState(initialWork);
  const scroll = useRef(0);

  function saveScroll(top: number) {
    scroll.current = top;
  }

  return { filter, setFilter, scroll, saveScroll };
}

export const WorkContext = createContext<ReturnType<typeof useWorkState> | null>(null);

export function WorkProvider({ children }: { children: ReactNode }) {
  const value = useWorkState();

  return <WorkContext.Provider value={value}>{children}</WorkContext.Provider>;
}
