import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { Clock, Layers, Terminal } from "lucide-react";
import type { Monitor } from "../api/generated/types.gen";
import {
  stopSessionMonitorMutation,
  listSessionMonitorsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { getSessionMonitorCommand } from "../api/generated/sdk.gen";
import { useNow } from "../lib/clock";
import { useBotId } from "../lib/bot-scope";
import { useNativeBackOverlay } from "../lib/native-host";
import { errorText } from "../lib/queries";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";

interface SessionScope {
  botId: string;
  sessionId: number;
}

function isActive(m: Monitor) {
  return m.state === "scheduled" || m.state === "starting" || m.state === "running";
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
    <MonitorPopover
      key={`${botId}:${sessionId}:${writable}`}
      scope={{ botId, sessionId }}
      writable={writable}
      ready={ready}
    />
  ) : null;
}

function MonitorPopover({
  scope,
  writable,
  ready,
}: {
  scope: SessionScope;
  writable: boolean;
  ready: boolean;
}) {
  const [open, setOpen] = useState(false);
  useNativeBackOverlay(open, () => setOpen(false));

  const query = useQuery({
    ...listSessionMonitorsOptions({ path: scope }),
    enabled: ready,
    refetchInterval: ready ? (open ? 5000 : 30000) : false,
  });

  const monitors = query.data?.monitors ?? [];
  const active = monitors.filter(isActive);
  const label = `Monitors: ${active.length} active`;

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);

        if (next && ready) void query.refetch();
      }}
    >
      <PopoverTrigger
        render={
          <Button
            variant="ghost"
            size="icon-sm"
            className="relative rounded-md text-muted-foreground max-sm:size-11 pointer-coarse:size-11"
            aria-label={label}
            title={label}
          >
            <Layers className="size-4" aria-hidden />
            {active.length > 0 && (
              <span aria-hidden className="absolute top-1 right-1 size-1.5 rounded-full bg-orange" />
            )}
          </Button>
        }
      />
      <PopoverContent
        aria-label="Monitors"
        side="top"
        align="end"
        className="max-h-[min(28rem,65dvh,var(--available-height))] w-96 max-w-[calc(100vw-2rem)] gap-0 overflow-hidden rounded-xl p-0"
      >
        {open && (
          <>
            <div className="flex shrink-0 items-center justify-between gap-2 border-b border-border px-3 py-2">
              <h2 className="text-sm font-medium">Monitors</h2>
              <span className="text-xs text-muted-foreground tabular-nums">{active.length} active</span>
            </div>
            <div className="min-h-0 divide-y divide-border overflow-y-auto overscroll-contain">
              {query.error ? (
                <p role="alert" className="p-3 text-xs text-destructive">
                  Could not load monitors: {errorText(query.error)}
                </p>
              ) : query.isPending ? (
                <p role="status" className="p-3 text-xs text-muted-foreground">
                  Loading monitors…
                </p>
              ) : monitors.length === 0 ? (
                <p className="p-3 text-xs text-muted-foreground">No monitors in this session.</p>
              ) : null}
              {(
                [
                  ["Active", active],
                  ["Unconfirmed", monitors.filter((m) => m.state === "unknown")],
                  ["Recently ended", monitors.filter((m) => !isActive(m) && m.state !== "unknown")],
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
          </>
        )}
      </PopoverContent>
    </Popover>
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
