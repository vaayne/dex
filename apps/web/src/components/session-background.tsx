import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { Clock, Layers, Terminal } from "lucide-react";
import type { Monitor, SessionProcess } from "../api/generated/types.gen";
import {
  cancelSessionMonitorMutation,
  listSessionMonitorsOptions,
  listSessionProcessesOptions,
  stopSessionProcessMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { getSessionMonitorCommand, getSessionProcessCommand } from "../api/generated/sdk.gen";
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

type Entry = { kind: "process"; item: SessionProcess } | { kind: "monitor"; item: Monitor };

type Action = { kind: Entry["kind"]; id: string };

function isActive(entry: Entry): boolean {
  return entry.kind === "process"
    ? entry.item.state === "starting" || entry.item.state === "running"
    : entry.item.state === "scheduled";
}

function completionTime(entry: Entry): number {
  return entry.kind === "process" ? (entry.item.endedAt ?? entry.item.startedAt) : entry.item.updatedAt;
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

const processStatus: Record<SessionProcess["state"], string> = {
  starting: "Starting",
  running: "Running",
  exited: "Exited",
  stopped: "Stopped",
  timed_out: "Timed out",
  unknown: "State unknown",
};

const monitorStatus: Record<Monitor["state"], string> = {
  scheduled: "Scheduled",
  fired: "Fired",
  cancelled: "Cancelled",
  expired: "Expired",
};

export function SessionBackground({
  sessionId,
  writable,
  visible,
  ready,
}: Omit<SessionScope, "botId"> & {
  writable: boolean;
  visible: boolean;
  ready: boolean;
}) {
  const botId = useBotId();

  return (
    <BackgroundControl
      key={`${botId}:${sessionId}:${visible}:${writable}`}
      scope={{ botId, sessionId }}
      writable={writable}
      visible={visible}
      enabled={visible && ready}
    />
  );
}

function BackgroundControl({
  scope,
  writable,
  visible,
  enabled,
}: {
  scope: SessionScope;
  writable: boolean;
  visible: boolean;
  enabled: boolean;
}) {
  const [open, setOpen] = useState(false);
  const polling = enabled ? (open ? 5000 : 30000) : false;

  const monitors = useQuery({
    ...listSessionMonitorsOptions({ path: scope }),
    enabled,
    refetchInterval: polling,
  });

  const processes = useQuery({
    ...listSessionProcessesOptions({ path: scope }),
    enabled,
    refetchInterval: polling,
  });

  useNativeBackOverlay(open, () => setOpen(false));

  const entries: Entry[] = [
    ...(processes.data?.processes ?? []).map((item): Entry => ({ kind: "process", item })),
    ...(monitors.data?.monitors ?? []).map((item): Entry => ({ kind: "monitor", item })),
  ];

  const active = entries.filter(isActive);
  const activeProcesses = active.filter(({ kind }) => kind === "process").length;
  const activeMonitors = active.length - activeProcesses;

  const label = `Session background: ${active.length} active (${activeProcesses} ${activeProcesses === 1 ? "process" : "processes"}, ${activeMonitors} ${activeMonitors === 1 ? "monitor" : "monitors"})`;
  const error = processes.error || monitors.error;

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        if (!visible) return;
        setOpen(next);

        if (next && enabled) {
          void monitors.refetch();
          void processes.refetch();
        }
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
        aria-label="Session background"
        side="top"
        align="end"
        className="max-h-[min(28rem,65dvh,var(--available-height))] w-96 max-w-[calc(100vw-2rem)] gap-0 overflow-hidden rounded-xl p-0"
      >
        {open && (
          <BackgroundPanel
            scope={scope}
            writable={writable}
            entries={entries}
            active={active}
            error={error}
            loading={processes.isPending || monitors.isPending}
          />
        )}
      </PopoverContent>
    </Popover>
  );
}

function BackgroundPanel({
  scope,
  writable,
  entries,
  active,
  error,
  loading,
}: {
  scope: SessionScope;
  writable: boolean;
  entries: Entry[];
  active: Entry[];
  error: unknown;
  loading: boolean;
}) {
  const queryClient = useQueryClient();
  const [command, setCommand] = useState<string>();
  const [confirmStop, setConfirmStop] = useState<string>();
  const monitorKey = listSessionMonitorsOptions({ path: scope }).queryKey;
  const processKey = listSessionProcessesOptions({ path: scope }).queryKey;

  const refresh = () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: monitorKey }),
      queryClient.invalidateQueries({ queryKey: processKey }),
    ]);

  const cancel = useMutation({ ...cancelSessionMonitorMutation(), onSettled: refresh });

  const stop = useMutation({
    ...stopSessionProcessMutation(),
    onSuccess: () => setConfirmStop(undefined),
    onSettled: refresh,
  });

  const pending = cancel.isPending || stop.isPending;

  const actionError = cancel.isError
    ? `Could not cancel monitor: ${errorText(cancel.error)}`
    : stop.isError
      ? `Could not stop process: ${errorText(stop.error)}`
      : undefined;

  const unknown = entries.filter(({ kind, item }) => kind === "process" && item.state === "unknown");

  const completed = entries
    .filter((entry) => !isActive(entry) && entry.item.state !== "unknown")
    .toSorted((a, b) => completionTime(b) - completionTime(a))
    .slice(0, 3);

  function control(action: Action) {
    cancel.reset();
    stop.reset();

    if (action.kind === "monitor") cancel.mutate({ path: { ...scope, monitorId: action.id } });
    else stop.mutate({ path: { ...scope, processId: action.id } });
  }

  return (
    <>
      <div className="flex shrink-0 items-center justify-between gap-2 border-b border-border px-3 py-2">
        <h2 className="text-sm font-medium">Background</h2>
        <span className="text-xs text-muted-foreground tabular-nums">{active.length} active</span>
      </div>
      <div className="min-h-0 divide-y divide-border overflow-y-auto overscroll-contain">
        {error ? (
          <p role="alert" className="p-3 text-xs text-destructive">
            Could not load background work: {errorText(error)}
          </p>
        ) : loading ? (
          <p role="status" className="p-3 text-xs text-muted-foreground">
            Loading background work…
          </p>
        ) : entries.length === 0 ? (
          <p className="p-3 text-xs text-muted-foreground">No background work in this session.</p>
        ) : null}
        {actionError && (
          <p role="alert" className="p-3 text-xs text-destructive">
            {actionError}
          </p>
        )}
        {(
          [
            ["Active background work", "Active", active],
            ["Unconfirmed processes", "Unconfirmed", unknown],
            ["Recent completions", "Recently ended", completed],
          ] as const
        ).map(
          ([label, title, rows]) =>
            rows.length > 0 && (
              <section key={label} className="px-3 py-2">
                <h3 className="text-xs font-medium text-muted-foreground">{title}</h3>
                <ul aria-label={label} className="divide-y divide-border">
                  {rows.map((entry) => {
                    const { id } = entry.item;
                    const key = `${entry.kind}:${id}`;

                    return (
                      <BackgroundRow
                        key={key}
                        entry={entry}
                        scope={scope}
                        writable={writable}
                        pending={pending}
                        commandOpen={command === key}
                        onCommand={() => setCommand(command === key ? undefined : key)}
                        confirming={confirmStop === id}
                        onConfirmChange={(next) => setConfirmStop(next ? id : undefined)}
                        onAction={() => control({ kind: entry.kind, id })}
                      />
                    );
                  })}
                </ul>
              </section>
            ),
        )}
      </div>
    </>
  );
}

function BackgroundRow({
  entry,
  scope,
  writable,
  pending,
  commandOpen,
  onCommand,
  confirming,
  onConfirmChange,
  onAction,
}: {
  entry: Entry;
  scope: SessionScope;
  writable: boolean;
  pending: boolean;
  commandOpen: boolean;
  onCommand: () => void;
  confirming: boolean;
  onConfirmChange: (next: boolean) => void;
  onAction: () => void;
}) {
  const now = useNow();
  const process = entry.kind === "process" ? entry.item : undefined;
  const monitor = entry.kind === "monitor" ? entry.item : undefined;
  const active = isActive(entry);
  const shortId = process?.id.split("-").at(-1)?.slice(-8);
  const status = entry.kind === "process" ? processStatus[entry.item.state] : monitorStatus[entry.item.state];

  return (
    <li className="min-w-0 space-y-1.5 py-2 text-xs">
      <div className="flex flex-wrap items-center gap-1.5">
        {process ? (
          <Terminal className="size-3.5 text-muted-foreground" aria-hidden />
        ) : (
          <Clock className="size-3.5 text-muted-foreground" aria-hidden />
        )}
        {process ? (
          <span title={process.id} aria-label={process.id} className="font-medium">
            Process <code>{shortId}</code>
          </span>
        ) : (
          <span className="font-medium">Monitor</span>
        )}
        <Badge variant={active ? "secondary" : "outline"} className="h-5 px-1.5">
          {status}
        </Badge>
        {process?.exitStatus != null && process.state !== "unknown" && (
          <span className="text-muted-foreground tabular-nums">Exit {process.exitStatus}</span>
        )}
        {process && process.state !== "unknown" && (active || process.endedAt != null) && (
          <span className="text-muted-foreground tabular-nums">
            {duration((process.endedAt ?? now) - process.startedAt)}
          </span>
        )}
      </div>
      {monitor && (
        <>
          <p className="whitespace-pre-wrap wrap-anywhere">{monitor.prompt}</p>
          <p className="text-muted-foreground tabular-nums">
            {monitor.mode} · {monitor.runs}/{monitor.maxRuns} checks
            {monitor.intervalSeconds > 0 && ` · every ${duration(monitor.intervalSeconds * 1000)}`}
          </p>
          {active && (
            <p className="text-muted-foreground">
              {monitor.mode === "script" ? "Next check" : "Scheduled for"}: {dateTime(monitor.dueAt)}
              {monitor.expiresAt > 0 && ` · Expires ${dateTime(monitor.expiresAt)}`}
            </p>
          )}
          {monitor.outcome && monitor.outcome !== monitor.state && (
            <p className="text-muted-foreground wrap-anywhere">{monitor.outcome}</p>
          )}
        </>
      )}
      {writable && (process || monitor?.mode === "script" || active) && (
        <div className="flex flex-wrap items-center gap-1">
          {(process || monitor?.mode === "script") && (
            <Button variant="ghost" size="xs" aria-expanded={commandOpen} onClick={onCommand}>
              {commandOpen ? "Hide command" : "Show command"}
            </Button>
          )}
          {active && monitor && (
            <Button
              variant="ghost"
              size="xs"
              aria-label={`Cancel monitor ${monitor.id}`}
              disabled={pending}
              onClick={onAction}
            >
              Cancel monitor
            </Button>
          )}
          {active && process && !confirming && (
            <Button variant="ghost" size="xs" disabled={pending} onClick={() => onConfirmChange(true)}>
              Stop process
            </Button>
          )}
          {active && process && confirming && (
            <div role="group" aria-label="Confirm stop process" className="flex flex-wrap items-center gap-1">
              <span>Stop this process?</span>
              <Button variant="destructive" size="xs" disabled={pending} onClick={onAction}>
                Confirm stop
              </Button>
              <Button variant="ghost" size="xs" disabled={pending} onClick={() => onConfirmChange(false)}>
                Keep running
              </Button>
            </div>
          )}
        </div>
      )}
      {writable && commandOpen && <CommandDetail scope={scope} kind={entry.kind} id={entry.item.id} />}
    </li>
  );
}

function CommandDetail({ scope: { botId, sessionId }, kind, id }: Action & { scope: SessionScope }) {
  const [state, setState] = useState<{ text: string } | { error: true }>();
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const path = { botId, sessionId };
    const options = { signal, cache: "no-store", throwOnError: true } as const;

    const request =
      kind === "process"
        ? getSessionProcessCommand({ ...options, path: { ...path, processId: id } })
        : getSessionMonitorCommand({ ...options, path: { ...path, monitorId: id } });

    void request.then(
      ({ data }) => {
        if (!signal.aborted) setState({ text: data.command });
      },
      () => {
        if (!signal.aborted) setState({ error: true });
      },
    );

    return () => controller.abort();
  }, [botId, sessionId, kind, id]);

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
