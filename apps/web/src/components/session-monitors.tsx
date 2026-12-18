import { playHaptic, useNativeBackOverlay } from "../lib/native-host";
import { BotAvatar } from "./bot-avatar";
import { Drawer, DrawerContent, DrawerTitle } from "./ui/drawer";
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

export type ActivityTier = "error" | "attention" | "live" | "scheduled" | "hidden";

export interface ActiveChildEntry {
  session: BoardAttentionSession;
  state: SessionState;
  meta: string;
}

export interface ActivityPreview {
  title: string;
  mono: boolean;
  child?: BoardAttentionSession;
  meta: string;
}

export interface MonitorStripView {
  tier: ActivityTier;
  totalActive: number;
  summary: string;
  preview: ActivityPreview | null;
  active: Monitor[];
  unconfirmed: Monitor[];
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

  for (const m of monitors) {
    if (isActive(m)) {
      active.push(m);
    } else if (m.state === "unknown") {
      unconfirmed.push(m);
    }
  }

  const activeChildren = directActiveChildren(board, sessionId, now);
  const totalActive = active.length + activeChildren.length;

  if (!hasError && totalActive === 0 && unconfirmed.length === 0) {
    return {
      tier: "hidden",
      totalActive: 0,
      summary: "",
      preview: null,
      active,
      unconfirmed,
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
  } else {
    tier = "scheduled";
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
  } else {
    summary = count(unconfirmed.length, "unconfirmed");
  }

  let preview: ActivityPreview | null = null;

  if (!hasError) {
    if (attentionChild) {
      preview = {
        child: attentionChild.session,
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
        child: runningChild.session,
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
        child: queuedChild.session,
        title: queuedChild.session.title || "Sub-session",
        mono: false,
        meta: sessionStateName.queued,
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
  visible,
  ready,
}: {
  sessionId: number;
  visible: boolean;
  ready: boolean;
}) {
  const botId = useBotId();

  return visible ? (
    <MonitorStrip key={`${botId}:${sessionId}`} scope={{ botId, sessionId }} ready={ready} />
  ) : null;
}

function MonitorStrip({ scope, ready }: { scope: SessionScope; ready: boolean }) {
  const [open, setOpen] = useState<{ sheet: boolean; command?: string } | null>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const close = () => setOpen(null);
  useNativeBackOverlay(Boolean(open?.sheet), close);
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

  if (view.tier === "hidden") {
    if (open) setOpen(null);

    return null;
  }

  const { active, activeChildren, unconfirmed, preview, tier } = view;
  const count = active.length + unconfirmed.length;
  const multiple = count + activeChildren.length > 1;
  const inline = open && !open.sheet;

  const label = [
    "Monitors: " + view.totalActive + " active",
    tier === "error" && view.summary,
    activeChildren.length &&
      activeChildren.length + (activeChildren.length === 1 ? " sub-session" : " sub-sessions"),
    active.length && active.length + (active.length === 1 ? " active monitor" : " active monitors"),
    unconfirmed.length &&
      unconfirmed.length + (unconfirmed.length === 1 ? " unconfirmed monitor" : " unconfirmed monitors"),
    preview?.title,
    tier === "attention" && preview?.meta,
  ]
    .filter(Boolean)
    .join(", ");

  const MonitorIcon = active.some(isRunningProcess) || unconfirmed.length ? Terminal : Clock;
  const quickProcess = active[0]?.type === "process" && active[0].state === "running" ? active[0] : null;

  function expand(command?: string) {
    const sheet = matchMedia("(width < 640px), (height < 500px)").matches;

    if (sheet && document.activeElement instanceof HTMLElement) document.activeElement.blur();
    playHaptic("selection");
    setOpen({ sheet, command });

    if (ready) void query.refetch();
  }

  const details = open && (
    <div className="min-h-0 divide-y divide-border overflow-y-auto overscroll-contain border-t border-border">
      {query.error ? (
        <p role="alert" className="p-3 text-xs text-destructive">
          Could not load monitors: {errorText(query.error)}{" "}
          <Button variant="ghost" className="min-h-11" onClick={() => void query.refetch()}>
            Retry
          </Button>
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
        ] as const
      ).map(
        ([title, items]) =>
          items.length > 0 && (
            <section key={title} className="px-3 py-2">
              <h3 className="text-xs font-medium text-muted-foreground">
                {title} monitors · {items.length}
              </h3>
              <ul aria-label={title} className="divide-y divide-border">
                {items.map((m) => (
                  <MonitorItem
                    key={m.id}
                    item={m}
                    scope={scope}
                    now={now}
                    showCommand={open.command === m.id}
                  />
                ))}
              </ul>
            </section>
          ),
      )}
    </div>
  );

  return (
    <>
      <section
        aria-label="Monitors"
        onKeyDown={(event) => {
          if (!inline || event.key !== "Escape" || event.defaultPrevented) return;

          event.stopPropagation();
          close();
          trigger.current?.focus();
        }}
        className={cn(
          "activity-island relative mx-auto flex flex-col border bg-card text-xs dex-touch:text-dex-detail tabular-nums",
          inline
            ? "min-h-24 w-full max-w-[760px] overflow-hidden rounded-xl dex-touch:rounded-dex-group shadow-raised"
            : "w-fit max-w-[min(100%,490px)] rounded-full shadow-card",
          tier === "attention" && "border-orange/40",
          tier === "error" && "border-destructive/50",
        )}
      >
        <div className={cn("flex shrink-0 items-center rounded-[inherit]", inline && "bg-sidebar")}>
          <button
            ref={trigger}
            type="button"
            aria-expanded={Boolean(open)}
            aria-label={label}
            onClick={() => (open ? close() : expand())}
            className="flex min-h-9 min-w-0 flex-auto rounded-[inherit] items-center gap-2 px-3 text-left hover:bg-accent/50 focus-visible:inset-ring-2 focus-visible:inset-ring-ring max-sm:min-h-11 pointer-coarse:min-h-11"
          >
            {tier !== "scheduled" && <TierIndicator tier={tier} />}
            {preview?.child ? (
              <ChildAvatar session={preview.child} />
            ) : (
              preview &&
              (preview.mono ? (
                <Terminal aria-hidden className="size-4 shrink-0" />
              ) : (
                <Clock aria-hidden className="size-4 shrink-0" />
              ))
            )}
            <span
              className={cn(
                "min-w-0 flex-auto truncate font-medium",
                preview?.mono && "font-mono",
                tier === "error" && "text-destructive",
              )}
            >
              {preview?.title ?? view.summary}
            </span>
            {preview?.meta && (
              <span
                className={cn(
                  "shrink-0 whitespace-nowrap text-muted-foreground",
                  tier === "attention" && "font-medium text-orange",
                )}
              >
                {preview.meta}
              </span>
            )}
            {multiple && (
              <span aria-hidden className="activity-counts flex shrink-0 gap-1">
                {activeChildren.length > 0 && (
                  <span
                    className={cn(
                      "flex items-center gap-1 rounded-full bg-muted px-1.5 py-0.5",
                      activeChildren.some((c) => isAttentionChildState(c.state)) &&
                        "bg-orange-tint text-orange",
                    )}
                  >
                    <span className="flex -space-x-1">
                      {activeChildren.slice(0, 2).map(({ session }) => (
                        <ChildAvatar key={session.id} session={session} />
                      ))}
                    </span>
                    {activeChildren.length}
                  </span>
                )}
                {count > 0 && (
                  <span
                    className={cn(
                      "flex items-center gap-1 rounded-full bg-muted px-1.5 py-0.5",
                      MonitorIcon === Clock && "text-muted-foreground",
                      unconfirmed.length > 0 && "bg-orange-tint text-orange",
                    )}
                  >
                    <MonitorIcon className="size-3.5" />
                    {count}
                  </span>
                )}
              </span>
            )}
            <ChevronDown
              aria-hidden
              className={cn(
                "size-3.5 shrink-0 text-muted-foreground transition-transform",
                !inline && "rotate-180",
              )}
            />
          </button>
          {!open && !multiple && preview && (preview.child || quickProcess) && (
            <div className="activity-shortcut absolute left-full hidden pl-2 whitespace-nowrap">
              {preview.child ? (
                <Link
                  className="block rounded-full border bg-card px-2 py-1 hover:bg-accent"
                  to="/b/$botId/s/$sessionId"
                  params={{ botId: preview.child.botId, sessionId: String(preview.child.id) }}
                >
                  Open
                </Link>
              ) : (
                <Button
                  size="xs"
                  variant="outline"
                  onClick={() => {
                    trigger.current?.focus();
                    expand(quickProcess?.id);
                  }}
                >
                  Show command
                </Button>
              )}
            </div>
          )}
        </div>
        {inline && (
          <div className="activity-details max-h-[min(38dvh,22rem)] overflow-y-auto overscroll-contain">
            {details}
          </div>
        )}
      </section>
      {open?.sheet && (
        <Drawer
          open
          onOpenChange={(next) => {
            if (!next) close();
          }}
        >
          <DrawerContent finalFocus={trigger}>
            <section
              aria-label="Monitors"
              className="flex min-h-0 flex-col pb-[env(safe-area-inset-bottom)] text-xs dex-touch:text-dex-detail tabular-nums"
            >
              <div className="flex shrink-0 items-center justify-between px-3">
                <DrawerTitle className="text-sm font-semibold">Background activity</DrawerTitle>
                <Button className="min-h-11 min-w-11" variant="ghost" onClick={close}>
                  Close
                </Button>
              </div>
              {details}
            </section>
          </DrawerContent>
        </Drawer>
      )}
    </>
  );
}

function ChildAvatar({ session }: { session: BoardAttentionSession }) {
  return (
    <BotAvatar
      bot={{ id: session.botId, name: session.title }}
      className="size-4 rounded-full ring-1 ring-card"
    />
  );
}

function TierIndicator({ tier }: { tier: ActivityTier }) {
  return (
    <span
      aria-hidden
      className={cn(
        "size-1.5 shrink-0 rounded-full",
        tier === "error"
          ? "bg-red-solid"
          : tier === "attention"
            ? "bg-orange-solid"
            : "bg-primary motion-safe:animate-pulse",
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
  now,
  showCommand,
}: {
  showCommand: boolean;
  item: Monitor;
  scope: SessionScope;
  now: number;
}) {
  const [commandOpen, setCommandOpen] = useState(showCommand);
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
        {process && active && (
          <span className="text-muted-foreground tabular-nums">{formatElapsed(now - item.createdAt)}</span>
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
      {(canInspect || active) && (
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
                {process ? "Stop" : "Cancel"}
              </Button>
            ))}
        </div>
      )}
      {stop.error && (
        <p role="alert" className="text-destructive">
          Could not stop monitor: {errorText(stop.error)}
        </p>
      )}
      {commandOpen && <CommandDetail scope={scope} id={item.id} live={liveProcess} />}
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
