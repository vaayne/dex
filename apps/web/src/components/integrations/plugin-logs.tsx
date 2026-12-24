import { useQuery } from "@tanstack/react-query";
import { listPluginLogsOptions } from "../../api/generated/@tanstack/react-query.gen";
import type { PluginLogEntry } from "../../api/generated/types.gen";
import { AdaptiveOverlay } from "../dialog";
import { Failure, Loading } from "../feedback";
import { Button } from "../ui/button";
import { StatusBadge } from "../ui/status-badge";

export function PluginLogs({ name, close }: { name: string; close: () => void }) {
  const logs = useQuery({
    ...listPluginLogsOptions({ path: { name } }),
    refetchOnMount: "always",
  });

  const entries = new Map<string, { entry: PluginLogEntry; count: number }>();

  for (const entry of logs.data ?? []) {
    const key = JSON.stringify([entry.timestamp, entry.level, entry.message]);
    const existing = entries.get(key);

    if (existing) existing.count++;
    else entries.set(key, { entry, count: 1 });
  }

  return (
    <AdaptiveOverlay
      title={`${name} logs`}
      onClose={close}
      footer={
        <>
          <Button variant="secondary" disabled={logs.isFetching} onClick={() => void logs.refetch()}>
            Refresh logs
          </Button>
          <Button onClick={close}>Done</Button>
        </>
      }
    >
      {logs.isPending ? <Loading /> : null}
      {logs.isError ? <Failure title="Could not load logs" error={logs.error} /> : null}
      {entries.size ? (
        <ol className="divide-y divide-border">
          {Array.from(entries, ([key, { entry, count }]) => {
            const time = new Date(entry.timestamp);

            const status =
              entry.level === "error" ? "failed" : entry.level === "warn" ? "needs_attention" : "idle";

            return (
              <li key={key} className="space-y-2 py-3">
                <div className="flex flex-wrap items-center gap-2">
                  <StatusBadge status={status} label={entry.level} />
                  <time className="text-xs text-muted-foreground" dateTime={time.toISOString()}>
                    {time.toLocaleString()}
                  </time>
                  {count > 1 ? <span className="text-xs text-muted-foreground">{count} entries</span> : null}
                </div>
                <p className="whitespace-pre-wrap break-words font-mono text-sm">{entry.message}</p>
              </li>
            );
          })}
        </ol>
      ) : logs.isSuccess ? (
        <p className="text-sm text-muted-foreground">No recent logs.</p>
      ) : null}
    </AdaptiveOverlay>
  );
}
