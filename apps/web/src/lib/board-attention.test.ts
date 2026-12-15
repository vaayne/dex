import { expect, test } from "vite-plus/test";
import type { BoardAttention, HeldEvent } from "../api/generated/types.gen";
import { boardNeedsYouTotal } from "../routes/board";
import { attentionItems, botStatus, sidebarStatus } from "./board-attention";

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

test("An Activity row names its state with text, and a silent running Session is stalled", () => {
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

test("In-progress taskAttention items count toward needsYouCount and botStatus without double-counting on Board", () => {
  const attentionTask = { key: "T-9", title: "Stalled work", assigneeBotId: "a" };

  const board: BoardAttention = {
    ...empty,
    taskReviews: [{ key: "T-1", title: "Review it", assigneeBotId: "a" }],
    taskAttention: [attentionTask, { key: "T-10", title: "Other bot", assigneeBotId: "b" }],
  };

  const all = attentionItems(board);
  expect(all.taskAttention).toHaveLength(2);
  expect(all.needsYouCount).toBe(3);
  expect(all.count).toBe(3);

  const botA = attentionItems(board, undefined, "a");
  expect(botA.taskAttention).toEqual([attentionTask]);
  expect(botA.needsYouCount).toBe(2);
  expect(botStatus("a", board, undefined)).toBe("needs");
  expect(botStatus("b", board, undefined)).toBe("needs");
  expect(botStatus("c", board, undefined)).toBeUndefined();

  // Board renders groups.needsAttention instead of taskAttention directly, so total must not double-count.
  expect(boardNeedsYouTotal(all.needsYouCount, all.taskAttention.length, 1, 2)).toBe(4);
});
