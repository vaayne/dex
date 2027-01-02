import { expect, test } from "vite-plus/test";
import { buildNavigationModel } from "./navigation-model";

test("navigation reports Bot status and unread counts and partitions Session activity", () => {
  const { model, groups, visibleBots } = buildNavigationModel({
    bots: [{ id: "reviewer" }, { id: "internal", settingsReadOnly: true }, { id: "worker" }, { id: "idle" }],
    board: {
      sessions: [
        { id: 1, botId: "reviewer", title: "Main", main: true, busy: false, state: "attention" },
        { id: 2, botId: "reviewer", title: "Result", main: false, busy: false, state: "done" },
        { id: 3, botId: "worker", title: "Main", main: true, busy: true, state: "running" },
        { id: 4, botId: "worker", title: "Work", main: false, busy: true, state: "running" },
      ],
      recent: [{ id: 2, botId: "reviewer", title: "Result", updatedAt: 8 }],
      automations: [],
      results: [],
    },
    visits: [
      { id: 2, botId: "reviewer", title: "Result", at: 9 },
      { id: 5, botId: "idle", title: "Read", at: 7 },
    ],
    now: 10,
  });

  expect(visibleBots.map((bot) => bot.id)).toEqual(["reviewer", "worker", "idle"]);
  expect(model.bots).toEqual([
    { id: "reviewer", status: "needs", unread: 2 },
    { id: "worker", status: "working", unread: 0 },
    { id: "idle", status: undefined, unread: 0 },
  ]);
  expect(groups.needs.map((row) => row.id)).toEqual([1]);
  expect(groups.running.map((row) => row.id)).toEqual([4]);
  expect(groups.unreadDone.map((row) => row.id)).toEqual([2]);
  expect(groups.recent.map((row) => row.id)).toEqual([5]);
});
