import { expect, test } from "vite-plus/test";
import type { Session } from "../api/generated/types.gen";
import { flattenSwitcherTree, switcherSessions, switcherTree } from "./session-switcher";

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
