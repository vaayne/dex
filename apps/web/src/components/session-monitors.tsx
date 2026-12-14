import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { ChevronDown, Clock, Terminal } from "lucide-react";
import type { Monitor } from "../api/generated/types.gen";
import {
  stopSessionMonitorMutation,
  listSessionMonitorsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { getSessionMonitorCommand } from "../api/generated/sdk.gen";
import { useNow } from "../lib/clock";
import { useBotId } from "../lib/bot-scope";
import { errorText } from "../lib/queries";
import { cn } from "../lib/utils";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";

interface SessionScope {
  botId: string;
  sessionId: number;
}

function isActive(m: Monitor) {
  return m.state === "scheduled" || m.state === "starting" || m.state === "running";
}

export function partitionMonitors(monitors: Monitor[]) {
  const active = monitors.filter(isActive);
  const unconfirmed = monitors.filter((m) => m.state === "unknown");
  const ended = monitors.filter((m) => !isActive(m) && m.state !== "unknown").slice(0, 3);

  return { active, unconfirmed, ended };
}

function duration(ms: number): string {
  const seconds = Math.max(0, Math.floor(ms / 1000));

  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);

  if (minutes < 60) return `${minutes}m ${seconds % 60}s`;

  return `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
}

function dateTime(ms: number): string {
  return new Date(ms).toLocaleString([], {
    month: "short",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit",
  });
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

  const query = useQuery({
    ...listSessionMonitorsOptions({ path: scope }),
    enabled: ready,
    refetchInterval: ready ? (open ? 5000 : 30000) : false,
  });

  const monitors = query.data?.monitors ?? [];

  if (!query.error && monitors.length === 0) return null;

  const { active, unconfirmed, ended } = partitionMonitors(monitors);
  const quiet = !query.error && active.length === 0 && unconfirmed.length === 0;
  const label = `Monitors: ${active.length} active`;

  const summary = query.error
    ? "Monitors unavailable"
    : active.length > 0
      ? `${active.length} active monitor${active.length === 1 ? "" : "s"}`
      : unconfirmed.length > 0
        ? `${unconfirmed.length} unconfirmed monitor${unconfirmed.length === 1 ? "" : "s"}`
        : `${ended.length} recently ended monitor${ended.length === 1 ? "" : "s"}`;

  const preview = active[0]?.prompt || unconfirmed[0]?.prompt || ended[0]?.prompt;

  return (
    <section
      aria-label="Monitors"
      className={cn(
        "overflow-hidden rounded-xl border text-xs",
        quiet ? "border-border/70 bg-transparent" : "border-border bg-card",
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
        <span
          aria-hidden
          className={cn(
            "size-1.5 shrink-0 rounded-full",
            query.error
              ? "bg-red"
              : active.length > 0 || unconfirmed.length > 0
                ? "bg-orange"
                : "bg-muted-foreground/60",
          )}
        />
        <span
          className={cn(
            "shrink-0 tabular-nums",
            quiet ? "text-muted-foreground" : "font-medium text-foreground",
          )}
        >
          {summary}
        </span>
        {preview && !query.error ? (
          <span className="min-w-0 flex-1 truncate text-muted-foreground">{preview}</span>
        ) : (
          <span className="flex-1" />
        )}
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
          {(
            [
              ["Active", active],
              ["Unconfirmed", unconfirmed],
              ["Recently ended", ended],
            ] as const
          ).map(
            ([title, items]) =>
              items.length > 0 && (
                <section key={title} className="px-3 py-2">
                  <h3 className="text-xs font-medium text-muted-foreground">{title}</h3>
                  <ul aria-label={title} className="divide-y divide-border">
                    {items.map((m) => (
                      <MonitorItem key={m.id} item={m} scope={scope} writable={writable} />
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

function MonitorItem({ item, scope, writable }: { item: Monitor; scope: SessionScope; writable: boolean }) {
  const [commandOpen, setCommandOpen] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const client = useQueryClient();

  const stop = useMutation({
    ...stopSessionMonitorMutation(),
    onSettled: () =>
      client.invalidateQueries({ queryKey: listSessionMonitorsOptions({ path: scope }).queryKey }),
  });

  const now = useNow();
  const active = isActive(item);
  const process = item.type === "process";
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
        <span title={item.id} className="font-medium">
          {process ? (
            <>
              Process <code>{item.id.slice(-8)}</code>
            </>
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
            {duration((item.endedAt ?? now) - item.createdAt)}
          </span>
        )}
      </div>
      {item.prompt && <p className="whitespace-pre-wrap wrap-anywhere">{item.prompt}</p>}
      {item.type === "check" && (
        <p className="text-muted-foreground tabular-nums">
          {item.runs}/{item.maxRuns} checks
          {item.intervalSeconds ? ` · every ${duration(item.intervalSeconds * 1000)}` : null}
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
            >
              {commandOpen ? "Hide command" : "Show command"}
            </Button>
          )}
          {active &&
            (confirming ? (
              <div role="group" aria-label="Confirm stop" className="flex flex-wrap items-center gap-1">
                <span>Stop this process?</span>
                <Button variant="destructive" size="xs" disabled={stop.isPending} onClick={stopMonitor}>
                  Confirm stop
                </Button>
                <Button
                  variant="ghost"
                  size="xs"
                  disabled={stop.isPending}
                  onClick={() => setConfirming(false)}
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
      {writable && commandOpen && <CommandDetail scope={scope} id={item.id} />}
    </li>
  );
}

function CommandDetail({ scope: { botId, sessionId }, id }: { scope: SessionScope; id: string }) {
  const [state, setState] = useState<{ text: string } | { error: true }>();
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;

    const request = getSessionMonitorCommand({
      path: { botId, sessionId, monitorId: id },
      signal,
      cache: "no-store",
      throwOnError: true,
    });

    void request.then(
      ({ data }) => {
        if (!signal.aborted) setState({ text: data.command });
      },
      () => {
        if (!signal.aborted) setState({ error: true });
      },
    );

    return () => controller.abort();
  }, [botId, sessionId, id]);

  return (
    <div className="space-y-1 rounded-md bg-muted p-2">
      <p className="text-muted-foreground">Command text may contain sensitive parameters.</p>
      {!state ? (
        <p role="status">Loading command…</p>
      ) : "error" in state ? (
        <p role="alert" className="text-destructive">
          Could not load the command. Close it and try again.
        </p>
      ) : (
        <pre className="font-mono text-xs whitespace-pre-wrap wrap-anywhere">{state.text}</pre>
      )}
    </div>
  );
}
