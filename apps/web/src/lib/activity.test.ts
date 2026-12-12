import { expect, test } from "vite-plus/test";
import type { BoardAttention, BoardAttentionSession } from "../api/generated/types.gen";
import { activity } from "./activity";
import { editRecents, parseRecents, type RecentSession } from "./recent-sessions";

function session(id: number, state: BoardAttentionSession["state"], extra = {}): BoardAttentionSession {
  return { id, botId: "ops", title: `Work ${id}`, main: false, busy: false, state, since: id, ...extra };
}

test("the Owner sees cross-Bot waits first without background-only runs", () => {
  // Given a Main wait, an unlisted child, and eligible unread and active work.
  const sessions = [
    session(1, "running"),
    session(2, "attention", { main: true }),
    session(3, "failed"),
    session(4, "done"),
    session(5, "running", { stalledAt: 1 }),
    session(6, "queued"),
    session(7, "attention", { botId: "writer" }),
  ];

  const board = {
    sessions,
    recent: sessions.slice(2, 6).map((row) => ({ ...row, updatedAt: 1 })),
    automations: [],
    results: [],
    taskReviews: [],
  } satisfies BoardAttention;

  // When the Owner checks Activity.
  const view = activity(board, 2, [], undefined);
  // Then the waits come first, and the background run does not count.
  expect(view.status.map(({ id }) => id)).toEqual([7, 2, 5, 6, 4, 3]);
  expect(view.label).toBe("Activity: 2 needs you, 2 waiting, 2 unread");
  expect(view.need).toBe(2);

  const noWaits = activity(
    { ...board, sessions: sessions.filter((row) => row.state !== "attention") },
    2,
    [],
    undefined,
  );

  expect(noWaits.dot).toBe("failed");
});

test("the Owner can reopen, rename, remove, and clear local visits without changing visit order", () => {
  // Given more than twenty visits.
  const visits = Array.from({ length: 22 }, (_, id) => ({ id: id + 1, botId: "ops", title: "", at: id }));
  const stored = visits.reduce<RecentSession[]>((rows, visit) => editRecents(rows, { visit }), []);
  // When a prior visit is reopened and another title changes.
  const reopened = editRecents(stored, { visit: { ...visits[5]!, at: 23 } });
  const renamed = editRecents(reopened, { title: "Renamed", key: "ops:21" });
  // Then the current visit is excluded and the next five stay ordered by open time.
  expect(renamed).toHaveLength(20);
  expect(activity(undefined, 23, renamed, "ops:6").recent.map(({ id }) => id)).toEqual([22, 21, 20, 19, 18]);
  expect(renamed[2]?.title).toBe("Renamed");
  expect(editRecents(renamed, { remove: "ops:21" }).some(({ id }) => id === 21)).toBe(false);
  expect(editRecents(renamed, "clear")).toEqual([]);
  expect(parseRecents("broken")).toEqual([]);
});
