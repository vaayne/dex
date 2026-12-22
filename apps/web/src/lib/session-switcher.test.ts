import { expect, test } from "vite-plus/test";
import type { Session } from "../api/generated/types.gen";
import {
  flattenSwitcherTree,
  switcherSessions,
  switcherTaskKey,
  switcherTime,
  switcherTree,
  switcherView,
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

test("groups and filters complete subtrees, then searches across all categories", () => {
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
  ]);

  const options = { now, query: "", recent: new Set(["default:6"]), filter: "all" as const };
  const full = switcherView("default", rows, options);

  expect(full.groups.active.map(({ root }) => root.session.id)).toEqual([6, 1]);
  expect(full.groups.today.map(({ root }) => root.session.id)).toEqual([3]);
  expect(full.groups.earlier.map(({ root }) => root.session.id)).toEqual([5]);
  expect(full.groups.active.every(({ expanded }) => expanded)).toBe(true);
  expect(full.groups.today[0].expanded).toBe(false);
  expect(full.groups.earlier[0].expanded).toBe(false);
  expect(full.groups.today[0].descendants.map(switcherTaskKey)).toEqual([undefined]);
  expect(switcherView("default", rows, { ...options, current: "worker:7" }).groups.earlier[0].expanded).toBe(
    true,
  );
  expect(switcherView("default", rows, { ...options, current: "default:7" }).groups.earlier[0].expanded).toBe(
    false,
  );

  const chats = switcherView("default", rows, { ...options, filter: "chats" });
  expect(chats.groups.active.map(({ root }) => root.session.id)).toContain(1);
  expect(chats.groups.today).toEqual([]);
  const tasks = switcherView("default", rows, { ...options, filter: "tasks" });
  expect(tasks.groups.active.map(({ root }) => root.session.id)).toEqual([1]);
  expect(tasks.groups.today.map(({ root }) => root.session.id)).toEqual([3]);
  expect(tasks.groups.earlier).toEqual([]);

  const results = switcherView("default", rows, { ...options, filter: "chats", query: "t-147" });
  expect(results.matches.map(switcherTaskKey)).toEqual(["T-147"]);
  expect(
    switcherView("default", rows, { ...options, filter: "tasks", query: "Session 5" }).matches.map(
      (row) => row.session.id,
    ),
  ).toEqual([5]);
});

test("formats short relative times and local calendar dates", () => {
  const now = new Date(2026, 11, 22, 12).getTime();

  expect(switcherTime(now - 59_000, now)).toBe("Now");
  expect(switcherTime(now - 60_000, now)).toBe("1m");
  expect(switcherTime(now - 60 * 60_000, now)).toBe("1h");
  expect(switcherTime(new Date(2026, 11, 21, 8).getTime(), now)).toBe("Yesterday");
  expect(switcherTime(new Date(2026, 11, 20, 12).getTime(), now)).toBe("Dec 20");
});
