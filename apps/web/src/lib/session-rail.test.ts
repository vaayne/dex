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
  workdir: { runnerId: "local", path: "" },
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
