import { QueryClient } from "@tanstack/react-query";
import { afterEach, describe, expect, test, vi } from "vite-plus/test";
import { listSessionsOptions } from "../api/generated/@tanstack/react-query.gen";
import type { Session } from "../api/generated/types.gen";
import { cancelHoverPrefetch, scheduleHoverPrefetch, sessionDetailOptions } from "./prefetch";

const makeSession = (id: number, botId: string, title: string): Session => ({
  id,
  botId,
  title,
  channel: "web",
  main: false,
  busy: false,
  cwd: "",
  runnerEditable: false,
  settings: {},
  createdAt: 1,
  updatedAt: 1,
});

describe("sessionDetailOptions placeholderData", () => {
  test("returns the matching session from the listSessions cache for the same bot", () => {
    const client = new QueryClient();
    const target = makeSession(7, "alpha", "Alpha chat");
    const crossBotChild = makeSession(7, "beta", "Beta child");

    client.setQueryData(listSessionsOptions({ path: { botId: "alpha" } }).queryKey, {
      sessions: [crossBotChild, target],
    });

    const opts = sessionDetailOptions("alpha", 7, client);

    expect(opts.placeholderData()).toEqual(target);
  });

  test("ignores cross-bot sessions that share a numeric id", () => {
    const client = new QueryClient();
    const crossBotChild = makeSession(9, "beta", "Beta child");

    client.setQueryData(listSessionsOptions({ path: { botId: "alpha" } }).queryKey, {
      sessions: [crossBotChild],
    });

    const opts = sessionDetailOptions("alpha", 9, client);

    expect(opts.placeholderData()).toBeUndefined();
  });
});

describe("hover prefetch debounce", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  test("runs after the hover delay and skips when cancelled before firing", () => {
    vi.useFakeTimers();
    let calls = 0;

    scheduleHoverPrefetch("row:1", () => {
      calls += 1;
    });

    vi.advanceTimersByTime(50);
    cancelHoverPrefetch("row:1");
    vi.advanceTimersByTime(100);
    expect(calls).toBe(0);

    scheduleHoverPrefetch("row:1", () => {
      calls += 1;
    });

    vi.advanceTimersByTime(100);
    expect(calls).toBe(1);
  });
});
