import { QueryClient } from "@tanstack/react-query";
import { afterEach, describe, expect, test, vi } from "vite-plus/test";
import { listSessionsOptions, listTasksOptions } from "../api/generated/@tanstack/react-query.gen";
import type { Session, TaskSummary } from "../api/generated/types.gen";
import {
  cancelHoverPrefetch,
  scheduleHoverPrefetch,
  scheduleWorkspaceWarmup,
  sessionDetailOptions,
  taskDetailOptions,
} from "./prefetch";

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

const makeTask = (key: string, title: string): TaskSummary => ({
  id: `id-${key}`,
  key,
  number: 1,
  title,
  status: "ready",
  assigneeBotId: "default",
  revision: 1,
  blocked: false,
  blockerCount: 0,
  createdAt: 1,
  updatedAt: 2,
});

describe("taskDetailOptions placeholderData", () => {
  test("returns placeholder TaskDetail from cached listTasks queries", () => {
    const client = new QueryClient();
    const target = makeTask("T-42", "Warm task");

    client.setQueryData(listTasksOptions({ query: { botId: "default", includeClosed: true } }).queryKey, {
      tasks: [target],
    });

    const opts = taskDetailOptions("T-42", client);

    expect(opts.placeholderData()?.task).toEqual(target);
    expect(opts.placeholderData()?.entries).toEqual([]);
  });

  test("returns undefined when the task is not cached", () => {
    const client = new QueryClient();

    client.setQueryData(listTasksOptions({ query: { includeClosed: true } }).queryKey, {
      tasks: [makeTask("T-1", "Other")],
    });

    expect(taskDetailOptions("T-99", client).placeholderData()).toBeUndefined();
  });
});

describe("scheduleWorkspaceWarmup", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  test("runs once per QueryClient and skips when cleaned up before firing", () => {
    vi.useFakeTimers();
    vi.stubGlobal("requestIdleCallback", undefined);
    const client = new QueryClient();
    const preloadRoutes = vi.fn();

    const cancelEarly = scheduleWorkspaceWarmup(client, { preloadRoutes });
    cancelEarly();
    vi.advanceTimersByTime(2000);
    expect(preloadRoutes).not.toHaveBeenCalled();

    scheduleWorkspaceWarmup(client, { preloadRoutes });
    vi.advanceTimersByTime(1500);
    vi.advanceTimersByTime(300);
    expect(preloadRoutes).toHaveBeenCalledTimes(1);

    scheduleWorkspaceWarmup(client, { preloadRoutes });
    vi.advanceTimersByTime(2500);
    expect(preloadRoutes).toHaveBeenCalledTimes(1);
  });

  test("skips warmup when Data Saver is enabled", () => {
    vi.useFakeTimers();
    vi.stubGlobal("requestIdleCallback", undefined);
    vi.stubGlobal("navigator", { connection: { saveData: true } });
    const client = new QueryClient();
    const preloadRoutes = vi.fn();

    scheduleWorkspaceWarmup(client, { preloadRoutes });
    vi.advanceTimersByTime(2000);
    expect(preloadRoutes).not.toHaveBeenCalled();
  });
});
