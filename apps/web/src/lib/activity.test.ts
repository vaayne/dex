import { expect, test } from "vite-plus/test";
import type { BoardAttention, BoardAttentionSession } from "../api/generated/types.gen";
import { activity } from "./activity";
import { editRecents, parseRecents, type RecentSession } from "./recent-sessions";

function session(id: number, state: BoardAttentionSession["state"], extra = {}): BoardAttentionSession {
  return { id, botId: "ops", title: `Work ${id}`, main: false, busy: false, state, since: id, ...extra };
}

test("the Owner sees questions and failures in Needs you, stalled work in Running, and unread results in Unread", () => {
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
  } satisfies BoardAttention;

  // When the Owner checks live Sessions.
  const view = activity(board, 2, [], undefined);
  // Then Needs you contains open questions (including penetrated child sessions) and failures.
  expect(view.needs.map(({ id }) => id)).toEqual([7, 2, 3]);
  // Running contains stalled, running and queued sessions, and Main when it holds active Monitors.
  expect(view.running.map(({ id }) => id)).toEqual([5, 8, 1, 6]);
  expect(view.running[1]?.text).toBe("2 monitors");
  // Unread done results go to Unread.
  expect(view.unreadDone.map(({ id }) => id)).toEqual([4]);
  expect(view.pill).toEqual({ tone: "needs", count: 3, text: "3 needs you" });
  expect(view.label).toBe("Sessions: 3 needs you, 4 running, 1 unread");

  // The pill shows the shared Needs you count, which also has Tasks and setup.
  expect(activity(board, 2, [], undefined, 5).pill).toEqual({ tone: "needs", count: 5, text: "5 needs you" });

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

test("a done Session holding active Monitors stays only in Running, not in unread Recent", () => {
  const done = session(4, "done", { activeMonitors: 1, since: 100 });

  const board = {
    sessions: [done],
    recent: [{ ...done, updatedAt: 1 }],
    automations: [],
    results: [],
  } satisfies BoardAttention;

  const view = activity(board, 200_000, [], undefined);

  expect(view.running.map(({ id }) => id)).toEqual([4]);
  expect(view.running[0]?.text).toBe("1 monitor");
  expect(view.unreadDone).toEqual([]);
});

test("an in-review Task joins Needs you beside open questions", () => {
  const board = {
    sessions: [session(1, "attention"), session(2, "running", { busy: true })],
    recent: [],
    automations: [],
    results: [],
    taskAttention: [{ key: "T-9", title: "Review the fix", assigneeBotId: "ops" }],
  } satisfies BoardAttention;

  const view = activity(board, 10, [], undefined);

  expect(view.needs.map(({ id }) => id)).toEqual([1]);
  expect(view.taskNeeds).toEqual([{ key: "T-9", title: "Review the fix", assigneeBotId: "ops" }]);
});

test("Unread is its own group and Recent visits are capped at five on their own", () => {
  const unread = Array.from({ length: 3 }, (_, index) => session(index + 1, "done"));

  const visits = Array.from({ length: 8 }, (_, index) => ({
    id: 20 + index,
    botId: "ops",
    title: `Visit ${index}`,
    at: index,
  })).reduce<RecentSession[]>((rows, visit) => editRecents(rows, { visit }), []);

  const board = {
    sessions: unread,
    recent: unread.map((row) => ({ ...row, updatedAt: 1 })),
    automations: [],
    results: [],
  } satisfies BoardAttention;

  const view = activity(board, 10, visits, undefined);

  expect(view.unreadDone).toHaveLength(3);
  expect(view.recent.map(({ id }) => id)).toEqual([27, 26, 25, 24, 23]);

  const moreUnread = Array.from({ length: 6 }, (_, index) => session(index + 1, "done"));

  const fullBoard = {
    ...board,
    sessions: moreUnread,
    recent: moreUnread.map((row) => ({ ...row, updatedAt: 1 })),
  } satisfies BoardAttention;

  expect(activity(fullBoard, 10, visits, undefined).recent.map(({ id }) => id)).toEqual([27, 26, 25, 24, 23]);
});

test("same-title Sessions on one Bot get #id only where Recent shows duplicates", () => {
  const same = (id: number, extra: Partial<BoardAttentionSession> = {}) =>
    session(id, "done", { title: "Same", ...extra });

  const sessions = [same(4), same(5), same(6, { title: "" }), same(7, { botId: "writer" })];

  const board = {
    sessions,
    recent: sessions.map((row) => ({ ...row, updatedAt: 1 })),
    automations: [],
    results: [],
  } satisfies BoardAttention;

  const view = activity(board, 10, [], undefined);

  expect(new Map(view.unreadDone.map((row) => [row.id, row.disambiguator]))).toEqual(
    new Map<number, string | undefined>([
      [4, "#4"],
      [5, "#5"],
      [6, undefined],
      [7, undefined],
    ]),
  );

  const visits: RecentSession[] = [
    { id: 30, botId: "ops", title: "Same", at: 5 },
    { id: 31, botId: "ops", title: "Same", at: 4 },
    { id: 32, botId: "writer", title: "Same", at: 3 },
    { id: 33, botId: "ops", title: "", at: 2 },
  ];

  const recent = activity(undefined, 10, visits, undefined).recent;

  expect(new Map(recent.map((row) => [row.id, row.disambiguator]))).toEqual(
    new Map<number, string | undefined>([
      [30, "#30"],
      [31, "#31"],
      [32, undefined],
      [33, undefined],
    ]),
  );

  const mixedBoard = {
    sessions: [same(4)],
    recent: [{ ...same(4), updatedAt: 1 }],
    automations: [],
    results: [],
  } satisfies BoardAttention;

  const mixed = activity(mixedBoard, 10, [{ id: 30, botId: "ops", title: "Same", at: 1 }], undefined);

  expect(mixed.unreadDone[0]?.disambiguator).toBe("#4");
  expect(mixed.recent[0]?.disambiguator).toBe("#30");

  // The same #id applies when the duplicate spans Needs you and Running, not just Unread/Recent.
  const crossBoard = {
    sessions: [
      session(8, "attention", { title: "Same" }),
      session(9, "running", { title: "Same", busy: true }),
      same(4),
    ],
    recent: [{ ...same(4), updatedAt: 1 }],
    automations: [],
    results: [],
  } satisfies BoardAttention;

  const cross = activity(crossBoard, 10, [], undefined);

  expect(cross.needs[0]?.disambiguator).toBe("#8");
  expect(cross.running[0]?.disambiguator).toBe("#9");
  expect(cross.unreadDone[0]?.disambiguator).toBe("#4");
});
