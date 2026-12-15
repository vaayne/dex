import { expect, test } from "vite-plus/test";
import type { BoardAttention, BoardAttentionSession } from "../api/generated/types.gen";
import { activity } from "./activity";
import { editRecents, parseRecents, type RecentSession } from "./recent-sessions";

function session(id: number, state: BoardAttentionSession["state"], extra = {}): BoardAttentionSession {
  return { id, botId: "ops", title: `Work ${id}`, main: false, busy: false, state, since: id, ...extra };
}

test("the Owner sees Needs you, Running, and unread Recent buckets with penetrated child sessions", () => {
  // Given a Main wait, a running child session, a stalled session, a queued session, an unread done session, and an unread failure.
  const sessions = [
    session(1, "running", { parentId: 2, parentTitle: "Main", busy: true }),
    session(2, "attention", { main: true }),
    session(3, "failed"),
    session(4, "done"),
    session(5, "running", { stalledAt: 1, parentId: 2, parentTitle: "Main", busy: true }),
    session(6, "queued"),
    session(7, "attention", { botId: "writer" }),
    session(8, "running", { main: true, activeMonitors: 2 }),
  ];

  const board = {
    sessions,
    recent: sessions.slice(2, 6).map((row) => ({ ...row, updatedAt: 1 })),
    automations: [],
    results: [],
    taskReviews: [],
  } satisfies BoardAttention;

  // When the Owner checks live Sessions.
  const view = activity(board, 2, [], undefined);
  // Then Needs you contains attention, stalled, and failed (including penetrated child sessions).
  expect(view.needs.map(({ id }) => id)).toEqual([7, 2, 5, 3]);
  // Running contains active running/queued sessions and Main when it holds active Monitors.
  expect(view.running.map(({ id }) => id)).toEqual([8, 1, 6]);
  expect(view.running[0]?.text).toBe("2 monitors");
  // Unread done goes to Recent.
  expect(view.unreadDone.map(({ id }) => id)).toEqual([4]);
  expect(view.pill).toEqual({ tone: "needs", count: 4, text: "4 needs you" });
  expect(view.label).toBe("Sessions: 4 needs you, 3 running, 1 unread");

  // When Needs you clears, the pill falls back to Running, then Unread, then Idle.
  const runningOnly = activity(
    { ...board, sessions: [session(1, "running", { busy: true }), session(4, "done")] },
    2,
    [],
    undefined,
  );

  expect(runningOnly.pill).toEqual({ tone: "running", count: 1, text: "1 running" });

  const unreadOnly = activity({ ...board, sessions: [session(4, "done")] }, 2, [], undefined);
  expect(unreadOnly.pill).toEqual({ tone: "unread", count: 1, text: "1 unread" });

  const idle = activity({ ...board, sessions: [] }, 2, [], undefined);
  expect(idle.pill).toEqual({ tone: "idle", count: 0, text: "" });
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
