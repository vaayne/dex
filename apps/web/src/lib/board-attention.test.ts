import { expect, test } from "vite-plus/test";
import type { BoardAttention, HeldEvent } from "../api/generated/types.gen";
import { attentionItems, botStatus, sidebarSessions, sidebarStatus } from "./board-attention";

const empty: BoardAttention = { sessions: [], recent: [], automations: [], results: [], taskReviews: [] };
const main = { botId: "a", id: 1, title: "Main", main: true, busy: true, state: "running" } as const;

const result = {
  runId: "run",
  botId: "a",
  automationId: "auto",
  automationName: "Daily",
  sessionId: 10,
  outcome: "failed",
  summary: "Failed",
  createdAt: 1,
  read: false,
  runnerId: "local",
  cwd: "",
} as const;

const held: HeldEvent = {
  id: "held",
  namespace: "source",
  eventType: "review",
  objects: [],
  reason: "unmatched",
  content: "Review",
  sourceUrl: "",
  authorLogin: "",
  authorAssociation: "",
  occurredAt: 1,
  heldAt: 1,
};

test("Board and the sidebar count each Owner action, with held events only across all Bots", () => {
  const board: BoardAttention = {
    ...empty,
    sessions: [{ ...main, question: { id: "q", text: "Which one?", options: ["A"] } }],
    automations: [
      { id: "auto", botId: "a", name: "Daily", setup: true },
      { id: "ready", botId: "b", name: "Ready", setup: false },
    ],
    results: [result, { ...result, runId: "other", botId: "b", outcome: "changed", read: true }],
    taskReviews: [{ key: "T-1", title: "Review it", assigneeBotId: "b" }],
  };

  const heldPage = { events: [held], total: 2 };
  const items = attentionItems(board, heldPage);
  expect(items.count).toBe(7);
  expect(items.needsYouCount).toBe(5);
  expect(items.questions.map(({ session }) => session.id)).toEqual([1]);
  expect(items.results.map(({ runId }) => runId)).toEqual(["run", "other"]);
  expect(items.setup.map(({ id }) => id)).toEqual(["auto"]);
  expect(attentionItems(board, heldPage, "a").count).toBe(3);
  expect(attentionItems(board, heldPage, "b").count).toBe(2);
  expect(attentionItems(board, heldPage, "c").count).toBe(0);
});

test("An ACP wait counts as an Owner action without adding a Question", () => {
  const waiting = { ...main, botId: "a", id: 12, state: "attention" } as const;
  const board = { ...empty, sessions: [waiting] };
  const items = attentionItems(board, undefined, "a");
  expect(items.needsYouCount).toBe(1);
  expect(items.questions).toEqual([]);
  expect(items.interactions).toEqual([waiting]);
  expect(botStatus("a", board, undefined)).toBe("needs");
});

test("The sidebar expires only idle rows after seven days and keeps the current Session", () => {
  const day = 24 * 60 * 60 * 1000;
  const now = 10 * day;
  const cutoff = now - 7 * day;
  const active = { botId: "a", main: false, busy: true, title: "Working", state: "running" } as const;
  const recent = { botId: "a", title: "Recent", updatedAt: cutoff - 1 };
  const current = { botId: "a", id: 10, title: "Old Session" };

  const board: BoardAttention = {
    ...empty,
    sessions: [
      main,
      { ...active, id: 2, state: "attention" },
      { ...active, id: 6, state: "queued" },
      { ...active, id: 8, state: "offline" },
      { ...active, id: 5, stalledAt: now - 1 },
      { ...active, id: 4 },
      { ...active, id: 9, state: "done", busy: false },
      { ...active, id: 11, state: "attention" },
    ],
    recent: [
      ...[4, 10, 2, 6, 8, 5, 9].map((id) => ({ ...recent, id })),
      { ...recent, id: 3, updatedAt: cutoff },
      { ...recent, id: 7, updatedAt: cutoff + 1 },
      { ...recent, id: 12, updatedAt: now, botId: "b" },
    ],
  };

  const rows = sidebarSessions(board, "a", now, current);

  expect(rows.map((row) => [row.id, sidebarStatus(row, now).state])).toEqual([
    [2, "attention"],
    [9, "done"],
    [8, "offline"],
    [7, "idle"],
    [6, "queued"],
    [5, "stalled"],
    [4, "running"],
    [3, "idle"],
    [10, undefined],
  ]);
  expect(sidebarSessions(board, "a", now + 1).map(({ id }) => id)).toEqual([2, 9, 8, 7, 6, 5, 4]);
  expect(
    sidebarSessions({ ...board, sessions: board.sessions.filter(({ id }) => id !== 9) }, "a", now).some(
      ({ id }) => id === 9,
    ),
  ).toBe(false);
  expect(sidebarSessions(board, "a", now, { ...current, id: 11 }).at(-1)?.state).toBe("attention");
  expect(sidebarSessions(board, "b", now, current).map(({ id }) => id)).toEqual([12]);
  expect(sidebarSessions(undefined, "a", now)).toEqual([]);
});

test("A sidebar row names its state with text, and a silent running Session is stalled", () => {
  const minute = 60_000;
  const now = 60 * minute;
  const row = { botId: "a", id: 2, title: "Build", main: false, busy: true } as const;

  const status = (session: Partial<BoardAttention["sessions"][number]>) =>
    sidebarStatus({ ...row, state: "running", ...session }, now);

  expect(status({ since: now - 3 * minute, lastActivityAt: now - minute })).toEqual({
    state: "running",
    text: "3 min",
    unread: false,
  });
  expect(status({ since: now - 9 * minute, lastActivityAt: now - 8 * minute }).text).toBe("Stalled 8 min");
  expect(status({ state: "offline" }).text).toBe("Offline");
  expect(status({ state: "done", busy: false, since: now - 2 * minute })).toEqual({
    state: "done",
    text: "2 min ago",
    unread: true,
  });
  expect(status({ state: "failed", busy: false, since: now })).toMatchObject({
    text: "Failed",
    unread: true,
  });
});

test("Owner actions take priority over work on the Bot that owns them", () => {
  const working = { ...empty, sessions: [main] };
  const review = { key: "T-1", title: "Review it", assigneeBotId: "a" };

  expect(botStatus("a", empty, undefined)).toBeUndefined();
  expect(botStatus("a", empty, { activeSessions: 1 })).toBe("working");
  expect(botStatus("a", working, undefined)).toBe("working");
  expect(botStatus("a", { ...working, taskReviews: [review] }, undefined)).toBe("needs");
  expect(botStatus("b", { ...working, taskReviews: [review] }, undefined)).toBeUndefined();
});
