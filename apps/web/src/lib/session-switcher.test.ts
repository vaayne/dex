import { expect, test } from "vite-plus/test";
import type { Session } from "../api/generated/types.gen";
import {
  flattenSwitcherTree,
  mergeSwitcherSessions,
  scoreGlobalSession,
  stepSessionCycle,
  switcherCycleTargets,
  switcherRowStatus,
  switcherSessions,
  switcherTaskAttentionMap,
  switcherTaskKey,
  switcherTime,
  switcherTree,
  switcherView,
  type SwitcherCycleSnapshot,
} from "./session-switcher";

function session(id: number, extra: Partial<Session> = {}): Session {
  return {
    id,
    channel: "web",
    main: false,
    runnerEditable: false,
    cwd: "",
    title: `Session ${id}`,
    createdAt: 0,
    updatedAt: id * 100,
    busy: false,
    settings: {},
    ...extra,
  };
}

test("Event Sessions stay out of Switcher search and keyboard cycling", () => {
  // SAFETY: Model the raw channel value if an Event Session reaches the ordinary list.
  const events = session(2, { channel: "event" as Session["channel"], title: "Build events" });
  const rows = [session(1), events];

  expect(switcherTree("default", rows, "Build events")).toEqual([]);
  expect(
    switcherCycleTargets("default", "main", [{ botId: "default", id: 2, title: events.title, at: 1 }], rows, {
      now: 0,
    }),
  ).toEqual(["main", 1]);
});

test("the Switcher nests parent/child Sessions and starts orphans as roots", () => {
  const sessions = [
    session(1, { title: "Parent", updatedAt: 300 }),
    session(2, { title: "Child", parentId: 1, updatedAt: 200 }),
    session(3, { title: "Grandchild", parentId: 2, updatedAt: 100 }),
    session(4, { title: "Orphan", parentId: 99, updatedAt: 400 }),
  ];

  const rows = flattenSwitcherTree(switcherTree("default", sessions));

  expect(rows.map((row) => [row.session.id, row.depth])).toEqual([
    [4, 0],
    [1, 0],
    [2, 1],
    [3, 2],
  ]);
});

test("search by title or Task key shows a flat list and never depends on a hidden parent", () => {
  const sessions = [
    session(1, { title: "Parent", updatedAt: 300 }),
    session(2, { title: "Child", parentId: 1, taskKey: "T-136", updatedAt: 200 }),
    session(3, { title: "T-136 notes", updatedAt: 100 }),
  ];

  const byTask = flattenSwitcherTree(switcherTree("default", sessions, "t-136"));
  const byTitle = flattenSwitcherTree(switcherTree("default", sessions, "child"));

  expect(byTask.map((row) => [row.session.id, row.depth])).toEqual([
    [2, 0],
    [3, 0],
  ]);
  expect(byTitle.map((row) => [row.session.id, row.depth])).toEqual([[2, 0]]);
});

test("a cross-Bot child appears once and keeps its execution Bot for navigation", () => {
  const rows = switcherSessions("parent", [
    session(7, { title: "Delegated", botId: "worker", botName: "Worker" }),
    session(7, { title: "Delegated", botId: "worker", botName: "Worker" }),
  ]);

  expect(rows).toHaveLength(1);
  expect(rows[0]).toMatchObject({ id: 7, botId: "worker" });
});

test("a running Session stays listed after it finishes so its row updates in place", () => {
  const running = session(5, {
    title: "Build",
    activity: { state: "running" },
    updatedAt: 100,
  });

  const before = flattenSwitcherTree(switcherTree("default", [running]));

  const done = flattenSwitcherTree(switcherTree("default", [{ ...running, activity: { state: "done" } }]));

  expect(before.map((row) => row.session.id)).toEqual([5]);
  expect(done.map((row) => row.session.id)).toEqual([5]);
  expect(done[0]?.session.activity?.state).toBe("done");
});

test("groups and filters complete subtrees, prioritizes active work, and searches across all categories", () => {
  const now = new Date(2026, 11, 22, 12).getTime();
  const earlier = new Date(2026, 11, 20, 12).getTime();

  const rows = switcherSessions("default", [
    session(1, { updatedAt: earlier }),
    session(2, { parentId: 1, taskKey: "T-146", updatedAt: earlier, activity: { state: "running" } }),
    session(3, { updatedAt: earlier }),
    session(4, { parentId: 3, taskKey: "T-147", updatedAt: now }),
    session(5, { updatedAt: earlier }),
    session(6, { updatedAt: earlier, activity: { state: "done" } }),
    session(7, { parentId: 5, updatedAt: earlier, botId: "worker" }),
    session(8, { updatedAt: earlier, taskKey: "T-170" }),
    session(9, { updatedAt: earlier, activity: { state: "attention" } }),
    session(10, { updatedAt: earlier, taskKey: "T-171" }),
  ]);

  const attentionTasks = switcherTaskAttentionMap(
    [
      { key: "T-170", status: "in_review", workState: "review" },
      { key: "T-171", status: "in_progress", workState: "needs_attention" },
    ],
    [{ key: "T-170" }, { key: "T-171" }, { key: "T-172" }],
  );

  const options = {
    now,
    query: "",
    recent: new Set(["default:6"]),
    attentionTasks,
    filter: "all" as const,
  };

  const full = switcherView(rows, options);

  // Attention / needs_attention first, then running / in_review, then unread done.
  expect(full.groups.active.map(({ root }) => root.session.id)).toEqual([10, 9, 8, 1, 6]);
  expect(full.groups.recent.map(({ root }) => root.session.id)).toEqual([3, 5]);
  expect(full.groups.active.every(({ expanded }) => expanded)).toBe(true);
  expect(full.groups.recent[0].expanded).toBe(false);
  expect(full.groups.recent[1].expanded).toBe(false);
  expect(full.groups.recent[0].descendants.map(switcherTaskKey)).toEqual([undefined]);
  expect(switcherView(rows, { ...options, current: "worker:7" }).groups.recent[1].expanded).toBe(true);
  expect(switcherView(rows, { ...options, current: "default:7" }).groups.recent[1].expanded).toBe(false);

  const reviewRow = rows.find((row) => row.id === 8)!;
  expect(switcherRowStatus(reviewRow, "idle", false, attentionTasks)).toMatchObject({
    label: "In review",
    badgeStatus: "in_review",
  });

  const needsRow = rows.find((row) => row.id === 10)!;
  expect(switcherRowStatus(needsRow, "idle", false, attentionTasks)).toMatchObject({
    label: "Needs you",
    badgeStatus: "needs_attention",
    priority: 0,
  });
  expect(switcherRowStatus(needsRow, "failed", false, attentionTasks)).toMatchObject({
    label: "Needs you",
    badgeStatus: "needs_attention",
    priority: 0,
  });

  // Fallback entries from boardAttention without Task details never mislabel as In review.
  expect(
    switcherRowStatus(
      { ...session(11, { taskKey: "T-172" }), botId: "default" },
      "idle",
      false,
      attentionTasks,
    ),
  ).toMatchObject({
    label: "Needs you",
    badgeStatus: "needs_attention",
  });

  const chats = switcherView(rows, { ...options, filter: "chats" });
  expect(chats.groups.active.map(({ root }) => root.session.id)).toContain(1);
  expect(chats.groups.recent.map(({ root }) => root.session.id)).toEqual([5]);
  const tasks = switcherView(rows, { ...options, filter: "tasks" });
  expect(tasks.groups.active.map(({ root }) => root.session.id)).toEqual([10, 8, 1]);
  expect(tasks.groups.recent.map(({ root }) => root.session.id)).toEqual([3]);

  const results = switcherView(rows, { ...options, filter: "chats", query: "t-147" });
  expect(results.matches.map(switcherTaskKey)).toEqual(["T-147"]);
  expect(
    switcherView(rows, { ...options, filter: "tasks", query: "Session 5" }).matches.map(
      (row) => row.session.id,
    ),
  ).toEqual([5]);
});

test("cycles across three same-Bot sessions without ping-ponging or crossing Bots", () => {
  const now = new Date(2026, 11, 22, 12).getTime();

  const botSessions = [
    session(10, { title: "Session A", updatedAt: 100 }),
    session(20, { title: "Session B", updatedAt: 200 }),
    session(30, { title: "Session C", updatedAt: 300 }),
    session(40, { title: "Cross-bot child", botId: "other", updatedAt: 400 }),
  ];

  // Recents include another Bot's visit mixed in between.
  let recents = [
    { botId: "alpha", id: 30, title: "Session C", at: 400 },
    { botId: "other", id: 99, title: "Other Bot", at: 350 },
    { botId: "alpha", id: 20, title: "Session B", at: 300 },
    { botId: "alpha", id: 10, title: "Session A", at: 200 },
  ];

  const buildOrder = (current: "main" | number) =>
    switcherCycleTargets("alpha", current, recents, botSessions, { now });

  expect(buildOrder(30)).toEqual([30, 20, 10, "main"]);

  let snapshot: SwitcherCycleSnapshot | null = null;

  // Step 1 from C -> B; simulate visit reordering recents so B moves to front.
  const first = stepSessionCycle(snapshot, "alpha", 30, 1, () => buildOrder(30));
  expect(first?.target).toBe(20);
  snapshot = first!.next;
  recents = [{ botId: "alpha", id: 20, title: "Session B", at: 500 }, ...recents.filter((r) => r.id !== 20)];

  // Step 2 from B -> reaches A (third session) instead of bouncing back to C.
  const second = stepSessionCycle(snapshot, "alpha", 20, 1, () => buildOrder(20));
  expect(second?.target).toBe(10);
  snapshot = second!.next;
  recents = [{ botId: "alpha", id: 10, title: "Session A", at: 600 }, ...recents.filter((r) => r.id !== 10)];

  // Reverse step from A -> returns to B.
  const back = stepSessionCycle(snapshot, "alpha", 10, -1, () => buildOrder(10));
  expect(back?.target).toBe(20);

  // Manual navigation to Main breaks the old cycle snapshot and starts fresh.
  const afterManual = stepSessionCycle(back!.next, "alpha", "main", 1, () => buildOrder("main"));
  expect(afterManual?.target).toBe(10);
});

test("formats short relative times and local calendar dates", () => {
  const now = new Date(2026, 11, 22, 12).getTime();

  expect(switcherTime(now - 59_000, now)).toBe("Now");
  expect(switcherTime(now - 60_000, now)).toBe("1m");
  expect(switcherTime(now - 60 * 60_000, now)).toBe("1h");
  expect(switcherTime(new Date(2026, 11, 21, 8).getTime(), now)).toBe("Yesterday");
  expect(switcherTime(new Date(2026, 11, 20, 12).getTime(), now)).toBe("Dec 20");
});

test("All bots groups a cross-Bot child under its parent once, using the execution Bot's current state", () => {
  const parent = session(1, { title: "Parent" });
  const unrelated = session(1, { title: "Other Bot's root" });
  const child = session(2, { title: "Latest title", parentId: 1, parentBotId: "parent" });

  const rows = mergeSwitcherSessions([
    { botId: "worker", sessions: [unrelated, child] },
    {
      botId: "parent",
      sessions: [parent, { ...child, title: "Old title", botId: "worker" }],
    },
  ]);

  const view = switcherView(rows, {
    query: "",
    filter: "all",
    now: 0,
    recent: new Set(),
  });

  const branch = view.groups.recent.find(({ root }) => root.session.botId === "parent");
  expect(branch?.descendants.map(({ session: row }) => [row.botId, row.title])).toEqual([
    ["worker", "Latest title"],
  ]);
  expect(view.groups.recent).toHaveLength(2);
});

test("All bots ranks full titles first, then relevance, then recency without dropping matches", () => {
  const rows = switcherSessions("audit", [
    session(1, { title: "Quarterly audit", updatedAt: 10 }),
    session(2, { title: "Draft Quarterly audit checklist", updatedAt: 50 }),
    session(3, { title: "Quarterly audit", updatedAt: 20 }),
    session(4, { title: "Quarterly audit follow-up", updatedAt: 30 }),
    session(5, { title: "Preflight", taskKey: "Quarterly audit", updatedAt: 100 }),
    session(6, { title: "Review findings", updatedAt: 60 }),
  ]);

  const result = switcherView(rows, {
    query: "Quarterly audit",
    filter: "all",
    now: 0,
    recent: new Set(),
    score: (row, term) => scoreGlobalSession(row, term, row.id === 6 ? "Quarterly audit Bot" : "Dex"),
  });

  const ids = result.matches.map(({ session: row }) => row.id);

  expect(ids.slice(0, 3)).toEqual([3, 1, 4]);
  expect(ids.slice(3).sort((a, b) => a - b)).toEqual([2, 5, 6]);
});
