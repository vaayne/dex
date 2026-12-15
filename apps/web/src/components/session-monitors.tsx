import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import { ChevronDown, Clock, Terminal } from "lucide-react";
import type { BoardAttention, BoardAttentionSession, Monitor } from "../api/generated/types.gen";
import {
  listSessionMonitorsOptions,
  stopSessionMonitorMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { getSessionMonitorCommand } from "../api/generated/sdk.gen";
import { boardAttentionOptions } from "../lib/board-attention";
import { useNow } from "../lib/clock";
import { useBotId } from "../lib/bot-scope";
import { errorText } from "../lib/queries";
import { sessionState, sessionStateName, sortSessions, type SessionState } from "../lib/sessions";
import { cn } from "../lib/utils";
import { SessionStatusIcon } from "./session-status";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";

export interface SessionScope {
  botId: string;
  sessionId: number;
}

export type ActivityTier = "error" | "attention" | "live" | "scheduled" | "quiet" | "hidden";

export interface ActiveChildEntry {
  session: BoardAttentionSession;
  state: SessionState;
  meta: string;
}

export interface ActivityPreview {
  title: string;
  mono: boolean;
  meta: string;
}

export interface MonitorStripView {
  tier: ActivityTier;
  totalActive: number;
  summary: string;
  preview: ActivityPreview | null;
  active: Monitor[];
  unconfirmed: Monitor[];
  ended: Monitor[];
  activeChildren: ActiveChildEntry[];
  needsLiveTick: boolean;
}

function isActive(m: Monitor) {
  return m.state === "scheduled" || m.state === "starting" || m.state === "running";
}

function isRunningProcess(m: Monitor) {
  return m.type === "process" && (m.state === "starting" || m.state === "running");
}

function isAttentionChildState(state: SessionState) {
  return state === "attention" || state === "stalled" || state === "offline";
}

export function formatElapsed(ms: number): string {
  const seconds = Math.max(0, Math.floor(ms / 1000));

  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);

  if (minutes < 60) return `${minutes}m ${seconds % 60}s`;

  return `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
}

export function formatCountdown(dueAt: number, now: number): string {
  const remaining = dueAt - now;

  if (remaining <= 0) return "due now";

  return `in ${formatElapsed(remaining)}`;
}

function dateTime(ms: number): string {
  return new Date(ms).toLocaleString([], {
    month: "short",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit",
  });
}

function processDisplayName(m: Monitor): string {
  return m.label || `Process ${m.id.slice(-8)}`;
}

export function formatChildMeta(child: BoardAttentionSession, state: SessionState, now: number): string {
  if (isAttentionChildState(state)) return sessionStateName[state];

  if (state === "queued") return sessionStateName.queued;

  const monitors = child.activeMonitors ?? 0;

  if (!child.busy && monitors > 0 && child.since == null) {
    return `${monitors} ${monitors === 1 ? "monitor" : "monitors"}`;
  }

  if (child.since != null) return formatElapsed(now - child.since);

  if (monitors > 0) return `${monitors} ${monitors === 1 ? "monitor" : "monitors"}`;

  return sessionStateName[state];
}

export function directActiveChildren(
  board: BoardAttention | undefined,
  sessionId: number,
  now: number,
): ActiveChildEntry[] {
  const matched: BoardAttentionSession[] = [];

  for (const child of board?.sessions ?? []) {
    if (
      child.parentId === sessionId &&
      (["running", "queued", "attention", "offline"].includes(child.state) || (child.activeMonitors ?? 0) > 0)
    ) {
      matched.push(child);
    }
  }

  const sorted = sortSessions(matched, now);

  return sorted.map((session) => {
    const state = sessionState(session, now);

    return { session, state, meta: formatChildMeta(session, state, now) };
  });
}

export function shouldInvalidateMonitors(
  prevCount: number | undefined,
  nextCount: number | undefined,
): boolean {
  return prevCount !== undefined && nextCount !== undefined && prevCount !== nextCount;
}

export function deriveMonitorStripView(
  monitors: Monitor[],
  board: BoardAttention | undefined,
  sessionId: number,
  now: number,
  hasError: boolean,
): MonitorStripView {
  const active: Monitor[] = [];
  const unconfirmed: Monitor[] = [];
  const ended: Monitor[] = [];

  for (const m of monitors) {
    if (isActive(m)) {
      active.push(m);
    } else if (m.state === "unknown") {
      unconfirmed.push(m);
    } else if (ended.length < 3) {
      ended.push(m);
    }
  }

  const activeChildren = directActiveChildren(board, sessionId, now);
  const totalActive = active.length + activeChildren.length;

  if (!hasError && totalActive === 0 && unconfirmed.length === 0 && ended.length === 0) {
    return {
      tier: "hidden",
      totalActive: 0,
      summary: "",
      preview: null,
      active,
      unconfirmed,
      ended,
      activeChildren,
      needsLiveTick: false,
    };
  }

  const attentionChild = activeChildren.find((c) => isAttentionChildState(c.state));
  const runningProcess = active.find(isRunningProcess);

  const runningChild = activeChildren.find(
    (c) => c.state === "running" || (c.session.activeMonitors ?? 0) > 0,
  );

  const scheduledMonitor = active.find((m) => m.state === "scheduled");
  const queuedChild = activeChildren.find((c) => c.state === "queued");

  let tier: ActivityTier;

  if (hasError) {
    tier = "error";
  } else if (attentionChild || unconfirmed.length > 0) {
    tier = "attention";
  } else if (runningProcess || runningChild) {
    tier = "live";
  } else if (scheduledMonitor || queuedChild) {
    tier = "scheduled";
  } else {
    tier = "quiet";
  }

  const count = (n: number, kind: string) => `${n} ${kind} monitor${n === 1 ? "" : "s"}`;

  let summary: string;

  if (hasError) {
    summary = "Monitors unavailable";
  } else if (totalActive > 0) {
    if (active.length > 0 && activeChildren.length > 0) {
      summary = `${totalActive} active`;
    } else if (active.length > 0) {
      summary = count(active.length, "active");
    } else {
      summary = `${activeChildren.length} active sub-session${activeChildren.length === 1 ? "" : "s"}`;
    }
  } else if (unconfirmed.length > 0) {
    summary = count(unconfirmed.length, "unconfirmed");
  } else {
    summary = count(ended.length, "recently ended");
  }

  let preview: ActivityPreview | null = null;

  if (!hasError) {
    if (attentionChild) {
      preview = {
        title: attentionChild.session.title || "Sub-session",
        mono: false,
        meta: attentionChild.meta,
      };
    } else if (unconfirmed[0]) {
      const m = unconfirmed[0];

      preview = {
        title: m.type === "process" ? processDisplayName(m) : m.prompt || "Monitor",
        mono: m.type === "process",
        meta: monitorStatus.unknown,
      };
    } else if (runningProcess) {
      preview = {
        title: processDisplayName(runningProcess),
        mono: true,
        meta: formatElapsed(now - runningProcess.createdAt),
      };
    } else if (runningChild) {
      preview = {
        title: runningChild.session.title || "Sub-session",
        mono: false,
        meta: runningChild.meta,
      };
    } else if (scheduledMonitor) {
      const fallbackTitle =
        scheduledMonitor.type === "check"
          ? "Check"
          : scheduledMonitor.type === "event"
            ? "Source event"
            : "Reminder";

      preview = {
        title: scheduledMonitor.prompt || fallbackTitle,
        mono: false,
        meta: scheduledMonitor.dueAt != null ? formatCountdown(scheduledMonitor.dueAt, now) : "",
      };
    } else if (queuedChild) {
      preview = {
        title: queuedChild.session.title || "Sub-session",
        mono: false,
        meta: sessionStateName.queued,
      };
    } else if (ended[0]) {
      const m = ended[0];

      preview = {
        title: m.type === "process" ? processDisplayName(m) : m.prompt || "Monitor",
        mono: m.type === "process",
        meta: "",
      };
    }
  }

  const needsLiveTick = Boolean(
    runningProcess || runningChild || active.some((m) => m.state === "scheduled" && m.dueAt != null),
  );

  return {
    tier,
    totalActive,
    summary,
    preview,
    active,
    unconfirmed,
    ended,
    activeChildren,
    needsLiveTick,
  };
}

const monitorStatus: Record<Monitor["state"], string> = {
  starting: "Starting",
  running: "Running",
  exited: "Exited",
  stopped: "Stopped",
  timed_out: "Timed out",
  unknown: "State unknown",

  scheduled: "Scheduled",
  fired: "Fired",
  cancelled: "Cancelled",
  expired: "Expired",
};

function useLiveNow(active: boolean): number {
  const coarseNow = useNow();
  const [tickNow, setTickNow] = useState(() => Date.now());

  useEffect(() => {
    if (!active) return;

    const id = setInterval(() => setTickNow(Date.now()), 1000);

    return () => clearInterval(id);
  }, [active]);

  return active ? Math.max(tickNow, coarseNow) : coarseNow;
}

export function SessionMonitors({
  sessionId,
  writable,
  visible,
  ready,
}: {
  sessionId: number;
  writable: boolean;
  visible: boolean;
  ready: boolean;
}) {
  const botId = useBotId();

  return visible ? (
    <MonitorStrip
      key={`${botId}:${sessionId}:${writable}`}
      scope={{ botId, sessionId }}
      writable={writable}
      ready={ready}
    />
  ) : null;
}

function MonitorStrip({
  scope,
  writable,
  ready,
}: {
  scope: SessionScope;
  writable: boolean;
  ready: boolean;
}) {
  const [open, setOpen] = useState(false);
  const queryClient = useQueryClient();

  const query = useQuery({
    ...listSessionMonitorsOptions({ path: scope }),
    enabled: ready,
    refetchInterval: ready ? (open ? 5000 : 30000) : false,
  });

  const board = useQuery({
    ...boardAttentionOptions(),
    enabled: ready,
  });

  const prevActiveMonitors = useRef<number | undefined>(undefined);

  const currentSession = board.data?.sessions.find(
    (s) => s.id === scope.sessionId && s.botId === scope.botId,
  );

  const boardActiveMonitors = board.data ? (currentSession?.activeMonitors ?? 0) : undefined;

  useEffect(() => {
    if (boardActiveMonitors === undefined) return;

    if (shouldInvalidateMonitors(prevActiveMonitors.current, boardActiveMonitors)) {
      void queryClient.invalidateQueries({
        queryKey: listSessionMonitorsOptions({ path: scope }).queryKey,
      });
    }

    prevActiveMonitors.current = boardActiveMonitors;
  }, [boardActiveMonitors, queryClient, scope]);

  const monitors = query.data?.monitors ?? [];

  const needsTickEstimate =
    ready &&
    (monitors.some((m) => isRunningProcess(m) || (m.state === "scheduled" && m.dueAt != null)) ||
      (board.data?.sessions ?? []).some(
        (child) =>
          child.parentId === scope.sessionId &&
          (child.state === "running" || (child.activeMonitors ?? 0) > 0),
      ));

  const now = useLiveNow(needsTickEstimate);

  const view = deriveMonitorStripView(monitors, board.data, scope.sessionId, now, Boolean(query.error));

  if (view.tier === "hidden") return null;

  const quiet = view.tier === "quiet";
  const label = `Monitors: ${view.totalActive} active`;

  return (
    <section
      aria-label="Monitors"
      className={cn(
        "overflow-hidden rounded-xl border text-xs",
        quiet
          ? "border-border/70 bg-transparent text-muted-foreground"
          : view.tier === "attention"
            ? "border-orange/40 bg-card"
            : "border-border bg-card",
      )}
    >
      <button
        type="button"
        aria-expanded={open}
        aria-label={label}
        onClick={() => {
          const next = !open;
          setOpen(next);

          if (next && ready) void query.refetch();
        }}
        className="flex min-h-8 w-full items-center gap-2 px-3 text-left transition-colors hover:bg-accent/50 max-sm:min-h-11 pointer-coarse:min-h-11"
      >
        <TierIndicator tier={view.tier} />
        <span
          className={cn(
            "shrink-0 tabular-nums",
            quiet ? "text-muted-foreground" : "font-medium text-foreground",
          )}
        >
          {view.summary}
        </span>
        <span
          className={cn("min-w-0 flex-1 truncate text-muted-foreground", view.preview?.mono && "font-mono")}
        >
          {view.preview?.title ?? null}
        </span>
        {view.preview?.meta ? (
          <span
            className={cn(
              "shrink-0 tabular-nums",
              view.tier === "attention" ? "font-medium text-orange" : "text-muted-foreground",
            )}
          >
            {view.preview.meta}
          </span>
        ) : null}
        <ChevronDown
          aria-hidden
          className={cn("size-3.5 shrink-0 text-muted-foreground transition-transform", open && "rotate-180")}
        />
      </button>
      {open ? (
        <div className="max-h-72 divide-y divide-border overflow-y-auto overscroll-contain border-t border-border">
          {query.error ? (
            <p role="alert" className="p-3 text-xs text-destructive">
              Could not load monitors: {errorText(query.error)}
            </p>
          ) : null}
          {view.activeChildren.length > 0 ? (
            <section className="px-3 py-2">
              <h3 className="text-xs font-medium text-muted-foreground">Active sub-sessions</h3>
              <ul aria-label="Active sub-sessions" className="divide-y divide-border">
                {view.activeChildren.map((entry) => (
                  <ChildSessionItem key={`${entry.session.botId}:${entry.session.id}`} entry={entry} />
                ))}
              </ul>
            </section>
          ) : null}
          {(
            [
              ["Active", view.active],
              ["Unconfirmed", view.unconfirmed],
              ["Recently ended", view.ended],
            ] as const
          ).map(
            ([title, items]) =>
              items.length > 0 && (
                <section key={title} className="px-3 py-2">
                  <h3 className="text-xs font-medium text-muted-foreground">{title}</h3>
                  <ul aria-label={title} className="divide-y divide-border">
                    {items.map((m) => (
                      <MonitorItem key={m.id} item={m} scope={scope} writable={writable} now={now} />
                    ))}
                  </ul>
                </section>
              ),
          )}
        </div>
      ) : null}
    </section>
  );
}

function TierIndicator({ tier }: { tier: ActivityTier }) {
  if (tier === "scheduled") {
    return <Clock aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />;
  }

  return (
    <span
      aria-hidden
      className={cn(
        "size-1.5 shrink-0 rounded-full",
        tier === "error"
          ? "bg-red"
          : tier === "attention"
            ? "bg-orange"
            : tier === "live"
              ? "bg-primary motion-safe:animate-pulse"
              : "bg-muted-foreground/60",
      )}
    />
  );
}

function ChildSessionItem({ entry }: { entry: ActiveChildEntry }) {
  const { session, state, meta } = entry;

  return (
    <li className="min-w-0 py-1.5 text-xs">
      <Link
        to="/b/$botId/s/$sessionId"
        params={{ botId: session.botId, sessionId: String(session.id) }}
        className="flex min-h-7 items-center gap-2 rounded-md px-1 text-foreground transition-colors hover:bg-accent/50 max-sm:min-h-11 pointer-coarse:min-h-11"
      >
        <SessionStatusIcon state={state} />
        <span className="min-w-0 flex-1 truncate font-medium">{session.title || "New session"}</span>
        <Badge variant={isAttentionChildState(state) ? "outline" : "secondary"} className="h-5 px-1.5">
          {sessionStateName[state]}
        </Badge>
        {meta && meta !== sessionStateName[state] ? (
          <span className="shrink-0 text-muted-foreground tabular-nums">{meta}</span>
        ) : null}
      </Link>
    </li>
  );
}

function MonitorItem({
  item,
  scope,
  writable,
  now,
}: {
  item: Monitor;
  scope: SessionScope;
  writable: boolean;
  now: number;
}) {
  const [commandOpen, setCommandOpen] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const client = useQueryClient();

  const stop = useMutation({
    ...stopSessionMonitorMutation(),
    onSettled: () =>
      client.invalidateQueries({ queryKey: listSessionMonitorsOptions({ path: scope }).queryKey }),
  });

  const active = isActive(item);
  const process = item.type === "process";
  const liveProcess = isRunningProcess(item);
  const canInspect = process || item.type === "check";

  function stopMonitor() {
    stop.mutate({ path: { ...scope, monitorId: item.id } });
  }

  return (
    <li className="min-w-0 space-y-1.5 py-2 text-xs">
      <div className="flex flex-wrap items-center gap-1.5">
        {process ? (
          <Terminal className="size-3.5 text-muted-foreground" aria-hidden />
        ) : (
          <Clock className="size-3.5 text-muted-foreground" aria-hidden />
        )}
        <span title={item.id} className="min-w-0 font-medium">
          {process ? (
            item.label ? (
              <span className="font-mono break-all">{item.label}</span>
            ) : (
              <>
                Process <code>{item.id.slice(-8)}</code>
              </>
            )
          ) : item.type === "check" ? (
            "Check"
          ) : item.type === "event" ? (
            "Source event"
          ) : (
            "Reminder"
          )}
        </span>
        <Badge variant={active ? "secondary" : "outline"} className="h-5 px-1.5">
          {monitorStatus[item.state]}
        </Badge>
        {item.exitStatus != null && item.state !== "unknown" && (
          <span className="text-muted-foreground tabular-nums">Exit {item.exitStatus}</span>
        )}
        {process && item.state !== "unknown" && (active || item.endedAt != null) && (
          <span className="text-muted-foreground tabular-nums">
            {formatElapsed((item.endedAt ?? now) - item.createdAt)}
          </span>
        )}
        {active && item.dueAt != null && (
          <span className="text-muted-foreground tabular-nums">{formatCountdown(item.dueAt, now)}</span>
        )}
      </div>
      {item.prompt && <p className="whitespace-pre-wrap wrap-anywhere">{item.prompt}</p>}
      {item.type === "check" && (
        <p className="text-muted-foreground tabular-nums">
          {item.runs}/{item.maxRuns} checks
          {item.intervalSeconds ? ` · every ${formatElapsed(item.intervalSeconds * 1000)}` : null}
        </p>
      )}
      {active && item.dueAt != null && (
        <p className="text-muted-foreground">
          {item.type === "check" ? "Next check" : item.type === "event" ? "Deadline" : "Scheduled for"}:{" "}
          {dateTime(item.dueAt)}
          {item.type !== "event" && item.expiresAt ? ` · Expires ${dateTime(item.expiresAt)}` : null}
        </p>
      )}
      {item.outcome && item.outcome !== item.state && (
        <p className="text-muted-foreground wrap-anywhere">{item.outcome}</p>
      )}
      {writable && (canInspect || active) && (
        <div className="flex flex-wrap items-center gap-1">
          {canInspect && (
            <Button
              variant="ghost"
              size="xs"
              aria-expanded={commandOpen}
              onClick={() => setCommandOpen(!commandOpen)}
              className="max-sm:min-h-11 pointer-coarse:min-h-11"
            >
              {commandOpen ? "Hide command" : "Show command"}
            </Button>
          )}
          {active &&
            (confirming ? (
              <div role="group" aria-label="Confirm stop" className="flex flex-wrap items-center gap-1">
                <span>Stop this process?</span>
                <Button
                  variant="destructive"
                  size="xs"
                  disabled={stop.isPending}
                  onClick={stopMonitor}
                  className="max-sm:min-h-11 pointer-coarse:min-h-11"
                >
                  Confirm stop
                </Button>
                <Button
                  variant="ghost"
                  size="xs"
                  disabled={stop.isPending}
                  onClick={() => setConfirming(false)}
                  className="max-sm:min-h-11 pointer-coarse:min-h-11"
                >
                  Keep running
                </Button>
              </div>
            ) : (
              <Button
                variant="ghost"
                size="xs"
                disabled={stop.isPending}
                onClick={() => (process ? setConfirming(true) : stopMonitor())}
                className="max-sm:min-h-11 pointer-coarse:min-h-11"
              >
                Stop
              </Button>
            ))}
        </div>
      )}
      {stop.error && (
        <p role="alert" className="text-destructive">
          Could not stop monitor: {errorText(stop.error)}
        </p>
      )}
      {writable && commandOpen && <CommandDetail scope={scope} id={item.id} live={liveProcess} />}
    </li>
  );
}

const LIVE_DETAIL_POLL_MS = 2500;

function CommandDetail({
  scope: { botId, sessionId },
  id,
  live,
}: {
  scope: SessionScope;
  id: string;
  live: boolean;
}) {
  const [state, setState] = useState<{ text: string; output?: string } | { error: true }>();

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let timer: ReturnType<typeof setTimeout> | undefined;

    function load() {
      const request = getSessionMonitorCommand({
        path: { botId, sessionId, monitorId: id },
        signal,
        cache: "no-store",
        throwOnError: true,
      });

      void request.then(
        ({ data }) => {
          if (signal.aborted) return;

          setState({ text: data.command, output: data.output });

          if (live) {
            timer = setTimeout(load, LIVE_DETAIL_POLL_MS);
          }
        },
        () => {
          if (signal.aborted) return;

          setState((prev) => (prev && "text" in prev ? prev : { error: true }));

          if (live) {
            timer = setTimeout(load, LIVE_DETAIL_POLL_MS);
          }
        },
      );
    }

    load();

    return () => {
      if (timer !== undefined) clearTimeout(timer);
      controller.abort();
    };
  }, [botId, sessionId, id, live]);

  return (
    <div className="space-y-1.5 rounded-md bg-muted p-2">
      <p className="text-muted-foreground">Command text may contain sensitive parameters.</p>
      {!state ? (
        <p role="status">Loading command…</p>
      ) : "error" in state ? (
        <p role="alert" className="text-destructive">
          Could not load the command. Close it and try again.
        </p>
      ) : (
        <>
          <pre className="font-mono text-xs whitespace-pre-wrap wrap-anywhere">{state.text}</pre>
          {state.output ? (
            <div className="space-y-1 border-t border-border/70 pt-1.5">
              <p className="text-muted-foreground">{live ? "Live output" : "Recent output"}</p>
              <pre className="max-h-48 overflow-y-auto rounded bg-background/60 p-2 font-mono text-xs whitespace-pre-wrap wrap-anywhere">
                {state.output}
              </pre>
            </div>
          ) : null}
        </>
      )}
    </div>
  );
}
