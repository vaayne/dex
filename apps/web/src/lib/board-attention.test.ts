import { expect, test } from "vite-plus/test";
import type { BoardAttention, HeldEvent } from "../api/generated/types.gen";
import { attentionItems, botStatus, compactAgo, sidebarStatus } from "./board-attention";

const empty: BoardAttention = { sessions: [], recent: [], automations: [], results: [] };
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
  };

  const heldPage = { events: [held], total: 2 };
  const items = attentionItems(board, heldPage);
  // Unread results are Board Updates, not Owner actions.
  expect(items.count).toBe(4);
  expect(items.questions.map(({ session }) => session.id)).toEqual([1]);
  expect(items.results.map(({ runId }) => runId)).toEqual(["run", "other"]);
  expect(items.setup.map(({ id }) => id)).toEqual(["auto"]);
  expect(attentionItems(board, heldPage, "a").count).toBe(2);
  expect(attentionItems(board, heldPage, "b").count).toBe(0);
  expect(attentionItems(board, heldPage, "c").count).toBe(0);
});

test("An Activity row names its state with text, and a silent running Session is stalled", () => {
  const minute = 60_000;
  const now = 60 * minute;
  const row = { botId: "a", id: 2, title: "Build", main: false, busy: true } as const;

  const status = (session: Partial<BoardAttention["sessions"][number]>) =>
    sidebarStatus({ ...row, state: "running", ...session }, now);

  expect(status({ since: now - 3 * minute, lastActivityAt: now - minute })).toEqual({
    state: "running",
    text: "3m",
    unread: false,
  });
  expect(status({ since: now }).text).toBe("");
  expect(status({ state: "running", busy: false, activeMonitors: 2, since: now - 2 * minute }).text).toBe(
    "2 monitors",
  );
  expect(status({ since: now - 9 * minute, lastActivityAt: now - 8 * minute }).text).toBe("Stalled 8m");
  expect(status({ state: "offline" }).text).toBe("Offline");
  expect(status({ state: "done", busy: false, since: now - 2 * minute })).toEqual({
    state: "done",
    text: "2m",
    unread: true,
  });
  expect(status({ state: "done", busy: false, activeMonitors: 1, since: now - 2 * minute }).text).toBe(
    "1 monitor",
  );
  expect(status({ state: "failed", busy: false, since: now })).toMatchObject({
    text: "Failed",
    unread: true,
  });
});

test("Activity elapsed text stays compact across minutes, hours, and days", () => {
  const minute = 60_000;
  const hour = 60 * minute;
  const day = 24 * hour;
  const now = 10 * day;

  expect(compactAgo(now, now)).toBe("now");
  expect(compactAgo(now - 20_000, now)).toBe("now");
  expect(compactAgo(now - 3 * minute, now)).toBe("3m");
  expect(compactAgo(now - 3 * hour, now)).toBe("3h");
  expect(compactAgo(now - 2 * day, now)).toBe("2d");
});

test("Bot status dot reflects only the Bot's Main session", () => {
  const now = 60 * 60_000;
  const child = { botId: "a", id: 2, title: "Child", main: false, busy: true, state: "running" } as const;

  const idleMain: BoardAttention = {
    ...empty,
    sessions: [child],
    taskAttention: [{ key: "T-1", title: "Stalled work", assigneeBotId: "a" }],
    automations: [{ id: "auto", botId: "a", name: "Daily", setup: true }],
    results: [result],
  };

  expect(botStatus("a", empty, now)).toBeUndefined();
  expect(botStatus("a", idleMain, now)).toBeUndefined();
  expect(botStatus("a", { ...empty, sessions: [main] }, now)).toBe("working");
  expect(
    botStatus("a", { ...empty, sessions: [{ ...main, id: 2, state: "queued", busy: false }] }, now),
  ).toBe("working");
  expect(
    botStatus(
      "a",
      {
        ...empty,
        sessions: [
          {
            ...main,
            state: "attention",
            busy: false,
            question: { id: "q", text: "Which one?", options: ["A"] },
          },
        ],
      },
      now,
    ),
  ).toBe("needs");
  expect(botStatus("a", { ...empty, sessions: [{ ...main, stalledAt: now - 1 }] }, now)).toBe("needs");
  expect(botStatus("a", { ...empty, sessions: [{ ...main, state: "offline" }] }, now)).toBeUndefined();
  expect(botStatus("b", { ...empty, sessions: [main] }, now)).toBeUndefined();
});

test("Tasks that wait for the Owner count once, and unread results do not count", () => {
  const attentionTask = { key: "T-9", title: "Stalled work", assigneeBotId: "a" };

  const board: BoardAttention = {
    ...empty,
    taskAttention: [attentionTask, { key: "T-10", title: "Other bot", assigneeBotId: "b" }],
  };

  const all = attentionItems(board);
  expect(all.taskAttention).toHaveLength(2);
  expect(all.count).toBe(2);

  const botA = attentionItems(board, undefined, "a");
  expect(botA.taskAttention).toEqual([attentionTask]);
  expect(botA.count).toBe(1);
  // Tasks wait for the Owner on Board and in the badge, but never light a Bot status dot.
  expect(botStatus("a", board, 0)).toBeUndefined();
  expect(botStatus("b", board, 0)).toBeUndefined();
  expect(botStatus("c", board, 0)).toBeUndefined();
});
