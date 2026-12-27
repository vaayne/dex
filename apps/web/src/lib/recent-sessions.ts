import { z } from "zod";
import { useSyncExternalStore } from "react";

export type RecentSession = { botId: string; id: number; title: string; at: number };

type Edit = "clear" | { visit: RecentSession } | { remove: string } | { key: string; title: string };

export const sessionKey = ({ botId, id }: { botId: string; id: number }) => `${botId}:${id}`;

export function editRecents(rows: RecentSession[], edit: Edit): RecentSession[] {
  if (edit === "clear") return [];

  if ("visit" in edit)
    return [edit.visit, ...rows.filter((row) => sessionKey(row) !== sessionKey(edit.visit))].slice(0, 20);

  if ("remove" in edit) return rows.filter((row) => sessionKey(row) !== edit.remove);

  return rows.map((row) => (sessionKey(row) === edit.key ? { ...row, title: edit.title } : row));
}

const visitSchema = z.object({
  botId: z.string(),
  id: z.int().positive(),
  title: z.string(),
  at: z.number(),
});

const visitsSchema = z.array(visitSchema).catch([]);

export function parseRecents(raw: string | null): RecentSession[] {
  try {
    return visitsSchema.parse(JSON.parse(raw ?? "[]")).slice(0, 20);
  } catch {
    return [];
  }
}

const key = "dex-recent-sessions";
const changed = "dex-recent-sessions-changed";
let stored: string | null = null;
let snapshot: RecentSession[] = [];

function readRecents() {
  const raw = localStorage.getItem(key);

  if (raw !== stored) {
    stored = raw;
    snapshot = parseRecents(raw);
  }

  return snapshot;
}

function subscribe(listener: () => void) {
  window.addEventListener(changed, listener);
  window.addEventListener("storage", listener);

  return () => {
    window.removeEventListener(changed, listener);
    window.removeEventListener("storage", listener);
  };
}

const emptyRecents: RecentSession[] = [];

export function useRecentSessions() {
  return useSyncExternalStore(subscribe, readRecents, () => emptyRecents);
}

export function updateRecents(edit: Edit) {
  localStorage.setItem(key, JSON.stringify(editRecents(readRecents(), edit)));
  window.dispatchEvent(new Event(changed));
}

export function clearRecents() {
  try {
    localStorage.removeItem(key);
  } catch {
    // Storage can be blocked.
  }

  stored = null;
  snapshot = emptyRecents;
  window.dispatchEvent(new Event(changed));
}
