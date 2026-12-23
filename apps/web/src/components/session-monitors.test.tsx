import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import type { BoardAttention, BoardAttentionSession, Monitor } from "../api/generated/types.gen";
import { listSessionMonitorsOptions } from "../api/generated/@tanstack/react-query.gen";
import { boardAttentionOptions } from "../lib/board-attention";
import { BotContext } from "../lib/bot-scope";
import {
  SessionMonitors,
  deriveMonitorStripView,
  formatChildMeta,
  formatCountdown,
  formatElapsed,
  shouldInvalidateMonitors,
} from "./session-monitors";

const NOW = 1_700_000_000_000;

function makeMonitor(overrides: Partial<Monitor>): Monitor {
  return {
    id: "command-01950000-0000-7000-8000-000012345678",
    type: "process",
    state: "running",
    createdAt: NOW - 134_000,
    ...overrides,
  };
}

function makeChild(overrides: Partial<BoardAttentionSession>): BoardAttentionSession {
  return {
    id: 42,
    botId: "worker-bot",
    parentId: 10,
    title: "Investigate flaky test",
    main: false,
    busy: true,
    state: "running",
    since: NOW - 95_000,
    ...overrides,
  };
}

function makeBoard(sessions: BoardAttentionSession[]): BoardAttention {
  return {
    sessions,
    recent: [],
    automations: [],
    results: [],
  };
}

function renderStrip(
  monitors: Monitor[],
  board: BoardAttention | undefined,
  botId = "default",
  sessionId = 10,
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });

  client.setQueryData(listSessionMonitorsOptions({ path: { botId, sessionId } }).queryKey, { monitors });

  if (board) {
    client.setQueryData(boardAttentionOptions().queryKey, board);
  }

  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <BotContext.Provider value={botId}>
        <SessionMonitors sessionId={sessionId} visible ready />
      </BotContext.Provider>
    </QueryClientProvider>,
  );
}

test("visual tiers: live process shows terracotta pulse, explicit label, and live elapsed timer", () => {
  const proc = makeMonitor({ label: "Run unit tests", createdAt: NOW - 134_000 });
  const view = deriveMonitorStripView([proc], undefined, 10, NOW, false);

  expect(view.tier).toBe("live");
  expect(view.totalActive).toBe(1);
  expect(view.summary).toBe("1 active monitor");
  expect(view.preview).toEqual({ title: "Run unit tests", mono: true, meta: "2m 14s" });
  expect(view.needsLiveTick).toBe(true);

  const html = renderStrip([proc], undefined);

  expect(html).toContain('aria-label="Monitors"');
  expect(html).toContain('aria-label="Monitors: 1 active, 1 active monitor, Run unit tests"');
  expect(html).toContain("bg-primary motion-safe:animate-pulse");
  expect(html).toContain("Run unit tests");
});

test("visual tiers: unlabeled process falls back to short ID without leaking command text", () => {
  const proc = makeMonitor({ id: "command-01950000-0000-7000-8000-abcdef123456" });
  const view = deriveMonitorStripView([proc], undefined, 10, NOW, false);

  expect(view.preview?.title).toBe("Process ef123456");
  expect(view.preview?.mono).toBe(true);
});

test("visual tiers: needs-attention child or unknown monitor uses warm orange and takes priority over live process", () => {
  const proc = makeMonitor({ label: "Build server" });

  const stalledChild = makeChild({
    id: 43,
    botId: "other-bot",
    title: "Deploy check",
    state: "attention",
  });

  const board = makeBoard([stalledChild]);
  const view = deriveMonitorStripView([proc], board, 10, NOW, false);

  expect(view.tier).toBe("attention");
  expect(view.totalActive).toBe(2);
  expect(view.summary).toBe("2 active");
  expect(view.preview).toEqual({
    child: stalledChild,
    title: "Deploy check",
    mono: false,
    meta: "Needs you",
  });

  const html = renderStrip([proc], board);

  expect(html).toContain("bg-orange-solid");
  expect(html).toContain("border-orange/40");
  expect(html).toContain(
    'aria-label="Monitors: 2 active, 1 sub-session, 1 active monitor, Deploy check, Needs you"',
  );
  expect(html).toContain("Deploy check");
  expect(html).toContain("Needs you");
});

test("visual tiers: scheduled monitor uses quiet Clock icon with countdown and no pulse", () => {
  const reminder = makeMonitor({
    id: "schedule-0195",
    type: "reminder",
    state: "scheduled",
    prompt: "Check CI pipeline",
    dueAt: NOW + 270_000,
  });

  const view = deriveMonitorStripView([reminder], undefined, 10, NOW, false);

  expect(view.tier).toBe("scheduled");
  expect(view.preview).toEqual({ title: "Check CI pipeline", mono: false, meta: "in 4m 30s" });
  expect(view.needsLiveTick).toBe(true);

  const liveReminder = makeMonitor({
    id: "schedule-0195",
    type: "reminder",
    state: "scheduled",
    prompt: "Check CI pipeline",
    dueAt: Date.now() + 270_000,
  });

  const html = renderStrip([liveReminder], undefined);

  expect(html).not.toContain("animate-pulse");
  expect(html).not.toContain("bg-primary");
  expect(html).toContain("Check CI pipeline");
  expect(html).toContain("in 4m");
});

test("visual tiers: ended monitors and empty state render nothing, while unconfirmed and error stay visible", () => {
  const endedMonitors: Monitor[] = [
    makeMonitor({
      id: "proc-exited",
      state: "exited",
      label: "Migrate DB",
      endedAt: NOW - 5_000,
      exitStatus: 0,
    }),
    makeMonitor({ id: "proc-stopped", state: "stopped", label: "Watch logs", endedAt: NOW - 4_000 }),
    makeMonitor({
      id: "sched-cancelled",
      type: "reminder",
      state: "cancelled",
      prompt: "Cancelled reminder",
    }),
  ];

  const endedView = deriveMonitorStripView(endedMonitors, undefined, 10, NOW, false);

  expect(endedView.tier).toBe("hidden");
  expect(endedView.totalActive).toBe(0);
  expect(endedView.active).toHaveLength(0);
  expect(endedView.unconfirmed).toHaveLength(0);
  expect(renderStrip(endedMonitors, undefined)).toBe("");

  const hiddenView = deriveMonitorStripView([], undefined, 10, NOW, false);

  expect(hiddenView.tier).toBe("hidden");
  expect(renderStrip([], undefined)).toBe("");

  const unknownProc = makeMonitor({ id: "proc-unknown", state: "unknown", label: "Detached server" });
  const unconfirmedView = deriveMonitorStripView([unknownProc, ...endedMonitors], undefined, 10, NOW, false);

  expect(unconfirmedView.tier).toBe("attention");
  expect(unconfirmedView.totalActive).toBe(0);
  expect(unconfirmedView.summary).toBe("1 unconfirmed monitor");
  expect(unconfirmedView.unconfirmed).toEqual([unknownProc]);

  const unconfirmedHtml = renderStrip([unknownProc, ...endedMonitors], undefined);

  expect(unconfirmedHtml).toContain("bg-orange-solid");
  expect(unconfirmedHtml).toContain("border-orange/40");
  expect(unconfirmedHtml).toContain("1 unconfirmed monitor");
  expect(unconfirmedHtml).not.toContain("Migrate DB");

  const errorView = deriveMonitorStripView([], undefined, 10, NOW, true);

  expect(errorView.tier).toBe("error");
  expect(errorView.summary).toBe("Monitors unavailable");
});

test("direct active child sessions preserve cross-bot botId and format monitor-only children without since", () => {
  const crossBotChild = makeChild({
    id: 77,
    botId: "research-bot",
    parentId: 10,
    title: "Cross-bot audit",
    busy: false,
    state: "running",
    since: undefined,
    activeMonitors: 2,
  });

  const unrelatedChild = makeChild({
    id: 88,
    botId: "default",
    parentId: 999,
    title: "Other parent child",
  });

  const doneChild = makeChild({
    id: 89,
    botId: "default",
    parentId: 10,
    title: "Finished child",
    busy: false,
    state: "done",
    activeMonitors: 0,
  });

  const view = deriveMonitorStripView(
    [],
    makeBoard([crossBotChild, unrelatedChild, doneChild]),
    10,
    NOW,
    false,
  );

  expect(view.tier).toBe("live");
  expect(view.activeChildren).toHaveLength(1);
  expect(view.activeChildren[0]?.session.botId).toBe("research-bot");
  expect(view.activeChildren[0]?.session.id).toBe(77);
  expect(view.activeChildren[0]?.meta).toBe("2 monitors");
  expect(formatChildMeta(crossBotChild, "running", NOW)).toBe("2 monitors");
  expect(formatElapsed(134_000)).toBe("2m 14s");
  expect(formatCountdown(NOW + 270_000, NOW)).toBe("in 4m 30s");
  expect(formatCountdown(NOW - 1000, NOW)).toBe("due now");
});

test("boardAttention activeMonitors change triggers monitor list invalidation only after initial load", () => {
  expect(shouldInvalidateMonitors(undefined, 0)).toBe(false);
  expect(shouldInvalidateMonitors(undefined, 2)).toBe(false);
  expect(shouldInvalidateMonitors(1, 1)).toBe(false);
  expect(shouldInvalidateMonitors(0, 1)).toBe(true);
  expect(shouldInvalidateMonitors(2, 1)).toBe(true);
  expect(shouldInvalidateMonitors(1, undefined)).toBe(false);
});

test("the island distinguishes unconfirmed monitors from active work and limits the avatar stack", () => {
  const children = [41, 42, 43].map((id) => makeChild({ id }));
  const html = renderStrip([makeMonitor({ state: "unknown", label: "Detached" })], makeBoard(children));
  expect(html).toContain(
    "Monitors: 3 active, 3 sub-sessions, 1 unconfirmed monitor, Detached, State unknown",
  );
  expect(html.match(/data-avatar-spec=/g)).toHaveLength(2);
  expect(html).not.toContain("Show command");
});
