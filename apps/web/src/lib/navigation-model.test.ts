import { expect, test } from "vite-plus/test";
import { buildNavigationModel } from "./navigation-model";

test("navigation preserves artifact order and source, then clears on a route change", () => {
  const input = {
    bots: [],
    visits: [{ botId: "default", id: 2, title: "Review", at: 1 }],
    now: 10,
    attention: 2,
    errors: 0,
    currentBotId: "default",
    artifacts: [
      { id: "doc", name: "Notes", version: 2, botId: "default", sessionId: 1 },
      { id: "html", name: "Report", version: 3, botId: "default", sessionId: 2 },
    ],
  };

  const { model } = buildNavigationModel({ ...input, sessionId: 1 });
  expect(model.items.map((item) => item.id)).toEqual([
    "bots",
    "board",
    "integrations",
    "settings",
    "sessions",
  ]);
  expect(model.items.find((item) => item.id === "board")?.badge).toBe(2);
  expect(model.sessionGroups[0].sessions[0]).toEqual({
    id: 2,
    title: "Review",
    botId: "default",
    actions: [],
    kind: "Session",
    sourceBotIds: ["default"],
    state: "idle",
    unread: false,
  });
  expect(model.currentSessionId).toBe(1);
  expect(model.artifacts).toEqual([
    { id: "doc", name: "Notes", version: 2, botId: "default", sessionId: 1 },
    { id: "html", name: "Report", version: 3, botId: "default", sessionId: 2 },
  ]);
  expect(buildNavigationModel(input).model.artifacts).toEqual([]);
});

test("owner metadata and all source Bots survive grouping a delegated session", () => {
  const child: import("../api/generated/types.gen").Session = {
    cwd: "",
    createdAt: 1,
    runnerEditable: true,
    settings: {},
    id: 2,
    title: "Work",
    channel: "automation",
    main: false,
    busy: false,
    updatedAt: 10,
  };

  const { model } = buildNavigationModel({
    bots: ["parent", "worker"].map((id) => ({ id, name: id })),
    visits: [{ botId: "worker", id: 2, title: "Work", at: 1 }],
    lists: [[{ ...child, botId: "worker", busy: true }], [child, { ...child, id: 3, main: true }]],
    now: 10,
    attention: 0,
    errors: 0,
  });

  const rows = model.sessionGroups.flatMap((group) => group.sessions);
  expect(rows).toHaveLength(2);
  expect(rows[0]).toMatchObject({
    botId: "worker",
    sourceBotIds: ["parent", "worker"],
    kind: "Automation",
    actions: ["fork", "compact"],
  });
  expect(rows[1]).toMatchObject({ botId: "worker", kind: "Main", actions: ["fork", "compact", "clear"] });
});

test("the Switcher model carries parent, Task, and Bot activity facts without losing deduplication", () => {
  const parent = {
    cwd: "",
    createdAt: 1,
    runnerEditable: true,
    settings: {},
    id: 2,
    title: "Child work",
    channel: "web" as const,
    main: false,
    busy: false,
    updatedAt: 20,
    parentId: 1,
    parentBotId: "parent",
    taskKey: "T-136",
  };

  const { model } = buildNavigationModel({
    bots: [
      {
        id: "parent",
        name: "Parent",
        activity: {
          automationFailed: true,
          activeSessions: 0,
          runningChannels: 0,
          enabledAutomations: 1,
        },
      },
      { id: "worker", name: "Worker" },
    ],
    drafts: { worker: { instructions: "Unsaved" } },
    visits: [],
    lists: [[{ ...parent, botId: "worker" }], [parent]],
    now: 10,
    attention: 0,
    errors: 0,
  });

  const rows = model.sessionGroups.flatMap((group) => group.sessions);
  expect(rows).toHaveLength(1);
  expect(rows[0]).toMatchObject({
    botId: "worker",
    sourceBotIds: ["parent", "worker"],
    parentId: 1,
    parentBotId: "parent",
    taskKey: "T-136",
    updatedAt: 20,
  });
  expect(model.bots.find((bot) => bot.id === "parent")).toMatchObject({
    automationFailed: true,
  });
  expect(model.bots.find((bot) => bot.id === "worker")).toMatchObject({
    draftDirty: true,
  });
});
