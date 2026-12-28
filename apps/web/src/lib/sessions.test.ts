import { expect, test } from "vite-plus/test";
import type { Session } from "../api/generated/types.gen";
import {
  formatDuration,
  isStalled,
  parentName,
  refreshRunningSessions,
  sessionBotId,
  sessionKind,
  sortSessions,
  sessionState,
} from "./sessions";

const row = (
  id: number,
  state: NonNullable<Session["activity"]>["state"],
  rest: Partial<Session> = {},
): Session => ({
  id,
  channel: "web",
  main: false,
  runnerEditable: false,
  cwd: "",
  title: "",
  createdAt: 0,
  updatedAt: 0,
  busy: false,
  settings: {},
  activity: { state },
  ...rest,
});

test("Users find Owner waits before other work", () => {
  const now = 10_000_000;

  const wait = row(1, "attention", { botId: "other" });
  const offline = row(2, "offline", { busy: true });
  const stalled = row(3, "running", { activity: { state: "running", stalledAt: now - 1 } });
  const rows = [row(7, "idle"), row(6, "done"), row(5, "queued"), row(4, "running"), offline, stalled, wait];
  expect(
    sortSessions(rows, now)
      .slice(0, 5)
      .map((s) => s.id),
  ).toEqual([1, 3, 2, 4, 5]);
  expect(sessionState({ busy: false }, now)).toBe("idle");
  expect(sessionState({ busy: true, lastActivityAt: now - 6 * 60_000 }, now)).toBe("stalled");
  expect(sessionState(offline, now)).toBe("offline");
});

test("user can filter each session kind, and a child session is a Session", () => {
  const kind = (channel: Session["channel"], main = false) => sessionKind({ channel, main });

  expect(kind("web", true)).toBe("Main");
  expect(kind("web")).toBe("Session");
  expect(kind("automation")).toBe("Automation");

  for (const channel of ["telegram", "wechat", "feishu"] as const) expect(kind(channel)).toBe("Channel");
});

test("a busy session is stalled after a long tool or long silence, and an idle one never is", () => {
  const now = 10_000_000;

  expect(isStalled({ busy: true, lastActivityAt: now - 6 * 60_000 }, now)).toBe(true);
  expect(isStalled({ busy: true, lastActivityAt: now - 4 * 60_000 }, now)).toBe(false);
  expect(isStalled({ busy: true, lastActivityAt: now - 6 * 60_000, toolStartedAt: now - 60_000 }, now)).toBe(
    false,
  );
  expect(isStalled({ busy: true, toolStartedAt: now - 31 * 60_000 }, now)).toBe(true);
  expect(isStalled({ busy: true }, now)).toBe(false);
  expect(isStalled({ busy: false, lastActivityAt: now - 60 * 60_000 }, now)).toBe(false);
});

test("user sees factual durations", () => {
  expect(formatDuration(48_000)).toBe("48 s");
  expect(formatDuration(312_000)).toBe("5 min 12 s");
  expect(formatDuration(3_840_000)).toBe("1 h 4 min");
});

test("a child row names its parent by ID: Main only for the ID of Main, and a parent keeps its title", () => {
  const all = [
    { id: 2, title: "Review" },
    { id: 4, title: "" },
  ];

  expect(parentName({ parentId: undefined }, 1, all)).toBeUndefined();
  expect(parentName({ parentId: 1 }, 1, all)).toBe("Main");
  expect(parentName({ parentId: 2 }, 1, all)).toBe("Review");
  expect(parentName({ parentId: 4 }, 1, all)).toBe("New session");
  // A parent that the list does not hold is not Main.
  expect(parentName({ parentId: 9 }, 1, all)).toBe("a session");
  expect(parentName({ parentId: 2, botName: "Coder" }, 1, all)).toBe("Review · Coder");
  expect(parentName({ parentId: 9, parentBotName: "Dex" }, 1, all)).toBe("Dex");
});

test("a child session in another bot opens in that bot and names it", () => {
  expect(sessionBotId({}, "default")).toBe("default");
  expect(sessionBotId({ botId: "coder" }, "default")).toBe("coder");
});

test("Work refreshes running Sessions even inside pinned or waiting groups", () => {
  const running = row(2, "running");
  const root = { key: "a:1", botId: "a", updatedAt: 0, session: row(1, "idle") };
  const child = { key: "b:2", botId: "b", updatedAt: 0, session: running };

  const page = {
    pinned: [],
    needs: [],
    active: [],
    recent: [{ root, children: [] }],
    remaining: 0,
    attentionCount: 0,
    unread: [],
  };

  expect(refreshRunningSessions({ state: { data: page } })).toBe(false);

  for (const group of ["pinned", "needs", "active"]) {
    const data = { ...page, [group]: [{ root, children: [child] }] };

    expect(refreshRunningSessions({ state: { data } })).toBe(30_000);
  }

  const pinned = [{ root: child, children: [] }];

  expect(refreshRunningSessions({ state: { data: { ...page, pinned } } })).toBe(30_000);
});
