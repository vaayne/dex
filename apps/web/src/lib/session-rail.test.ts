import { afterEach, expect, test, vi } from "vite-plus/test";
import {
  nextSessionRailPreference,
  parseSessionRailPreference,
  readSessionRailPreference,
  sessionRailFits,
  sessionRailStorageKey,
  sessionRailVisible,
  workLink,
  workSessionLink,
  workView,
  writeSessionRailPreference,
  type WorkBot,
} from "./session-rail";
import type { Session, TaskStatus, WorkItem } from "../api/generated/types.gen";

function stubStorage(initial: Record<string, string> = {}) {
  const store = new Map(Object.entries(initial));

  vi.stubGlobal("localStorage", {
    getItem: (key: string) => store.get(key) ?? null,
    setItem: (key: string, value: string) => {
      store.set(key, value);
    },
  });

  return store;
}

afterEach(() => vi.unstubAllGlobals());

test("session rail preference defaults open, toggles, and persists only explicit choices", () => {
  const store = stubStorage();

  expect(parseSessionRailPreference(null)).toBe("open");
  expect(parseSessionRailPreference("unexpected")).toBe("open");
  expect(readSessionRailPreference()).toBe("open");

  expect(nextSessionRailPreference("open")).toBe("collapsed");
  writeSessionRailPreference("collapsed");
  expect(store.get(sessionRailStorageKey)).toBe("collapsed");
  expect(readSessionRailPreference()).toBe("collapsed");
  expect(nextSessionRailPreference("collapsed")).toBe("open");
});

test("session rail visibility requires desktop pointer input, a 840px pane, and no other right panel", () => {
  expect(sessionRailFits(839)).toBe(false);
  expect(sessionRailFits(840)).toBe(true);
  expect(sessionRailVisible({ desktop: true, paneWidth: 840, preference: "open" })).toBe(true);
  expect(sessionRailVisible({ desktop: true, paneWidth: 840, preference: "collapsed" })).toBe(false);
  expect(sessionRailVisible({ desktop: false, paneWidth: 1440, preference: "open" })).toBe(false);
  expect(sessionRailVisible({ desktop: true, paneWidth: 839, preference: "open" })).toBe(false);
  expect(
    sessionRailVisible({ desktop: true, paneWidth: 1200, preference: "open", otherPanelOpen: true }),
  ).toBe(false);
});

const botFixture: WorkBot = {
  id: "bot-a",
  name: "Alpha",
  provider: "faux",
  modelId: "echo",
  thinkingLevel: "off",
  fallbackProvider: "",
  fallbackModelId: "",
  instructions: "",
};

function makeSession(extra: Partial<Session> = {}): Session {
  return {
    id: 7,
    channel: "web",
    main: false,
    runnerEditable: false,
    cwd: "",
    title: "Delivery",
    createdAt: 1_000,
    updatedAt: 1_000,
    busy: false,
    settings: {},
    ...extra,
  };
}

function makeWorkItem(overrides: Partial<WorkItem>): WorkItem {
  return {
    botId: "bot-a",
    key: "T-1",
    updatedAt: 1_000,
    ...overrides,
  };
}

function makeRow(item: WorkItem) {
  const view = workView(
    [botFixture],
    {
      pinned: [],
      needs: [],
      active: [{ root: item, children: [] }],
      recent: [],
      remaining: 0,
      unread: [],
      attentionCount: 0,
    },
    2_000,
  );

  return view.groups["In progress"][0]!.root;
}

test("workLink always routes Tasks to /board/$taskKey and standalone sessions to chat", () => {
  const statuses: TaskStatus[] = ["ready", "in_progress", "in_review", "done", "cancelled"];

  for (const status of statuses) {
    const taskWithSession = makeRow(
      makeWorkItem({
        key: `T-${status}`,
        task: { key: "T-42", title: "Ship Board", status, needsAttention: false },
        session: makeSession({
          id: 7,
          title: "Delivery",
          activity: { state: "running" },
        }),
      }),
    );

    expect(workLink(taskWithSession)).toEqual({
      to: "/board/$taskKey",
      params: { taskKey: "T-42" },
    });

    expect(workSessionLink(taskWithSession)).toEqual({
      to: "/b/$botId/s/$sessionId",
      params: { botId: "bot-a", sessionId: "7" },
    });

    const taskWithoutSession = makeRow(
      makeWorkItem({
        key: `T-no-session-${status}`,
        task: { key: "T-43", title: "Plan", status, needsAttention: false },
      }),
    );

    expect(workLink(taskWithoutSession)).toEqual({
      to: "/board/$taskKey",
      params: { taskKey: "T-43" },
    });
    expect(workSessionLink(taskWithoutSession)).toBeUndefined();
  }

  const standaloneSession = makeRow(
    makeWorkItem({
      key: "bot-a:9",
      session: makeSession({
        id: 9,
        title: "Chat",
        activity: { state: "idle" },
      }),
    }),
  );

  expect(workLink(standaloneSession)).toEqual({
    to: "/b/$botId/s/$sessionId",
    params: { botId: "bot-a", sessionId: "9" },
  });
  expect(workSessionLink(standaloneSession)).toBeUndefined();

  const mainSession = makeRow(
    makeWorkItem({
      key: "bot-a:1",
      session: makeSession({
        id: 1,
        title: "Main",
        main: true,
        activity: { state: "attention" },
      }),
    }),
  );

  expect(workLink(mainSession)).toEqual({
    to: "/b/$botId",
    params: { botId: "bot-a" },
  });
});

test("workView maps Task workStates accurately and partitions unread branches out of Recent", () => {
  const view = workView(
    [botFixture],
    {
      pinned: [],
      needs: [
        {
          root: makeWorkItem({
            key: "T-16",
            task: { key: "T-16", title: "Review PR", status: "in_review", needsAttention: false },
          }),
          children: [],
        },
        {
          root: makeWorkItem({
            key: "T-18",
            task: {
              key: "T-18",
              title: "Drawer gesture",
              status: "in_progress",
              workState: "needs_input",
              needsAttention: false,
            },
          }),
          children: [],
        },
        {
          root: makeWorkItem({
            key: "T-19",
            task: {
              key: "T-19",
              title: "Webhook sync",
              status: "in_progress",
              workState: "needs_attention",
              needsAttention: true,
            },
          }),
          children: [],
        },
      ],
      active: [
        {
          root: makeWorkItem({
            key: "T-20",
            task: {
              key: "T-20",
              title: "FTS5 bench",
              status: "in_progress",
              workState: "working",
              needsAttention: false,
            },
          }),
          children: [],
        },
        {
          root: makeWorkItem({
            key: "T-21",
            task: {
              key: "T-21",
              title: "Native dark",
              status: "in_progress",
              workState: "working",
              attentionReason: "stalled",
              needsAttention: false,
            },
          }),
          children: [],
        },
        {
          root: makeWorkItem({
            key: "T-22",
            task: {
              key: "T-22",
              title: "Wait CI",
              status: "in_progress",
              workState: "waiting",
              needsAttention: false,
            },
          }),
          children: [],
        },
      ],
      recent: [
        {
          root: makeWorkItem({
            key: "T-27",
            task: { key: "T-27", title: "Done task", status: "done", needsAttention: false },
          }),
          children: [
            makeWorkItem({
              key: "bot-a:12",
              session: makeSession({ id: 12, title: "Delivery", activity: { state: "done" } }),
            }),
          ],
        },
        {
          root: makeWorkItem({
            key: "T-24",
            task: { key: "T-24", title: "Ready task", status: "ready", needsAttention: false },
          }),
          children: [],
        },
      ],
      remaining: 0,
      unread: [{ botId: "bot-a", id: 12, seenAt: 1_500 }],
      attentionCount: 3,
    },
    2_000,
  );

  expect(view.groups["Needs you"].map((b) => [b.root.key, b.root.label, b.root.badgeTone])).toEqual([
    ["T-16", "In review", "notice"],
    ["T-18", "Awaiting answer", "accent"],
    ["T-19", "Needs attention", "negative"],
  ]);
  expect(view.groups["In progress"].map((b) => [b.root.key, b.root.label, b.root.badgeTone])).toEqual([
    ["T-20", "Running", "positive"],
    ["T-21", "Running · Stalled", "notice"],
    ["T-22", "Waiting", "neutral"],
  ]);
  expect(view.groups.Unread.map((b) => b.root.key)).toEqual(["T-27"]);
  expect(view.groups.Unread[0]!.unreadItems).toEqual([{ botId: "bot-a", id: 12, seenAt: 1_500 }]);
  expect(view.groups.Recent.map((b) => [b.root.key, b.root.label])).toEqual([["T-24", "Ready"]]);
});

test("workView reconstructs multi-level cross-Bot trees and aggregates unread/needs/active recursively", () => {
  const botB: WorkBot = { ...botFixture, id: "bot-b", name: "Beta" };

  const view = workView(
    [botFixture, botB],
    {
      pinned: [],
      needs: [],
      active: [],
      recent: [
        {
          root: makeWorkItem({
            key: "T-300",
            task: {
              key: "T-300",
              title: "Multi-level Task",
              status: "in_progress",
              ownerBotId: "bot-a",
              assigneeBotId: "bot-b",
              needsAttention: false,
            },
            botId: "bot-b",
            session: makeSession({ id: 100, title: "Delivery" }),
          }),
          children: [
            makeWorkItem({
              botId: "bot-b",
              key: "bot-b:101",
              session: makeSession({ id: 101, parentId: 100, title: "Child" }),
            }),
            makeWorkItem({
              botId: "bot-a",
              key: "bot-a:102",
              session: makeSession({
                id: 102,
                parentId: 101,
                title: "Grandchild cross-bot",
                activity: { state: "attention" },
              }),
              results: [
                {
                  runId: "run-grandchild",
                  automationId: "auto-1",
                  automationName: "Check",
                  botId: "bot-a",
                  sessionId: 102,
                  outcome: "changed",
                  read: false,
                  summary: "ok",
                  createdAt: 1_800,
                  runnerId: "local",
                  cwd: "",
                },
              ],
            }),
            makeWorkItem({
              botId: "bot-b",
              key: "bot-b:103",
              session: makeSession({ id: 103, parentId: 999, title: "Orphan fallback" }),
            }),
          ],
        },
        {
          // Cycle guard: colliding IDs pointing at each other attach under root without looping.
          root: makeWorkItem({
            botId: "bot-a",
            key: "bot-a:200",
            session: makeSession({ id: 200, title: "Standalone root" }),
          }),
          children: [
            makeWorkItem({
              botId: "bot-a",
              key: "bot-a:201",
              session: makeSession({ id: 201, parentId: 202, title: "Cycle A" }),
            }),
            makeWorkItem({
              botId: "bot-a",
              key: "bot-a:202",
              session: makeSession({ id: 202, parentId: 201, title: "Cycle B" }),
            }),
          ],
        },
      ],
      remaining: 0,
      unread: [{ botId: "bot-a", id: 102, seenAt: 1_500 }],
      attentionCount: 1,
    },
    2_000,
  );

  expect(view.groups.Unread).toHaveLength(1);
  const taskBranch = view.groups.Unread[0]!;
  expect(taskBranch.descendantCount).toBe(3);
  expect(taskBranch.hasUnread).toBe(true);
  expect(taskBranch.hasNeeds).toBe(true);
  expect(taskBranch.unreadItems).toEqual([{ botId: "bot-a", id: 102, seenAt: 1_500 }]);
  expect(view.unreadResults).toEqual(["run-grandchild"]);
  expect(taskBranch.children.map((node) => node.root.key)).toEqual(["bot-b:101", "bot-b:103"]);
  expect(taskBranch.children[0]!.descendantCount).toBe(1);
  expect(taskBranch.children[0]!.hasNeeds).toBe(true);
  expect(taskBranch.children[0]!.children[0]!.root.key).toBe("bot-a:102");

  const standalone = view.groups.Recent[0]!;
  expect(standalone.descendantCount).toBe(2);
  // 201 attaches under 202; 202's parent 201 would close a cycle, so 202 falls back to root.
  expect(standalone.children.map((node) => node.root.key)).toEqual(["bot-a:202"]);
  expect(standalone.children[0]!.children.map((node) => node.root.key)).toEqual(["bot-a:201"]);
});
