import { useQuery } from "@tanstack/react-query";
import type { ProviderQuotaWindow } from "../api/generated/types.gen";
import { getProviderQuotaOptions } from "../api/generated/@tanstack/react-query.gen";
import { errorText } from "../lib/queries";
import { ago } from "../lib/automations";
import { useNow } from "../lib/clock";
import { cn } from "../lib/utils";
import { Spinner } from "./feedback";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";

const numberFormat = new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 });

// Each read starts the CLI on its Runner, so the page reads once and the Owner refreshes on demand.
export function ProviderQuota({ providerId, name }: { providerId: string; name: string }) {
  const quota = useQuery({
    ...getProviderQuotaOptions({ path: { providerId } }),
    staleTime: 60_000,
    retry: false,
    refetchOnWindowFocus: false,
  });

  const account = quota.data;
  const now = useNow();
  const age = quota.dataUpdatedAt ? ago(quota.dataUpdatedAt, now) : "";

  return (
    <section aria-label={`${name} quota`} className="border-t border-border px-4 py-3">
      <div className="flex items-center gap-2">
        <h4 className="text-xs font-medium text-muted-foreground">Quota</h4>
        {age && !quota.isFetching ? (
          <span className="text-xs text-muted-foreground tabular-nums">
            · checked {age === "now" ? "just now" : `${age} ago`}
          </span>
        ) : null}
        <Button
          size="xs"
          variant="ghost"
          className="ml-auto"
          disabled={quota.isFetching}
          aria-label={`Refresh ${name} quota`}
          onClick={() => void quota.refetch()}
        >
          {quota.isFetching ? <Spinner /> : null}
          {quota.isFetching ? "Checking…" : "Refresh"}
        </Button>
      </div>
      {quota.isError ? (
        <p role="alert" className="mt-1.5 text-xs text-red [overflow-wrap:anywhere]">
          {errorText(quota.error)}
        </p>
      ) : !account ? (
        <p className="mt-1.5 text-xs text-muted-foreground">Starting the CLI to read the quota…</p>
      ) : !account.supported ? (
        <p className="mt-1.5 text-xs text-muted-foreground">This OAR runtime does not report quota.</p>
      ) : (
        <div className="mt-2 flex flex-col gap-1.5">
          <div className="flex items-center gap-2">
            {account.plan ? <span className="truncate text-xs font-medium">{account.plan}</span> : null}
            {account.rateLimited ? (
              <Badge variant="destructive" className="h-5 px-2 text-xs">
                Rate limited
              </Badge>
            ) : null}
          </div>
          {account.windows.length === 0 ? (
            <p className="text-xs text-muted-foreground">
              The CLI reported no usage windows for this account.
            </p>
          ) : (
            account.windows.map((window) => (
              <UsageWindow
                key={`${window.label}-${window.durationMs}`}
                usage={window}
                account={account.plan || name}
                now={now}
              />
            ))
          )}
        </div>
      )}
    </section>
  );
}

function UsageWindow({ usage, account, now }: { usage: ProviderQuotaWindow; account: string; now: number }) {
  const { usedPercent, durationMs, resetsAt } = usage;
  const label = usage.label || (durationMs ? untilText(durationMs) : "Usage");
  const percent = Math.min(100, Math.max(0, usedPercent));
  const tone = percent >= 95 ? "bg-red" : percent >= 80 ? "bg-orange" : "bg-primary";
  const reset = resetsAt ? Date.parse(resetsAt) : NaN;

  return (
    <div className="grid grid-cols-[minmax(0,8rem)_1fr] items-center gap-x-3 gap-y-0.5 text-xs sm:grid-cols-[minmax(0,10rem)_1fr]">
      <span className="truncate text-muted-foreground" title={label}>
        {label}
      </span>
      <div className="flex min-w-0 items-center gap-2">
        <div
          role="meter"
          aria-label={`${account} ${label}`}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={percent}
          className="h-1.5 min-w-12 flex-1 overflow-hidden rounded-full bg-muted"
        >
          <div className={cn("h-full rounded-full", tone)} style={{ width: `${percent}%` }} />
        </div>
        <span className="shrink-0 font-mono tabular-nums text-foreground">
          {numberFormat.format(usedPercent)}% used
        </span>
      </div>
      {reset > now ? (
        <span
          className="col-start-2 text-muted-foreground tabular-nums"
          title={new Date(reset).toLocaleString()}
        >
          Resets in {untilText(reset - now)} ·{" "}
          {new Date(reset).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })}
        </span>
      ) : null}
    </div>
  );
}

// A short wait, for example "45 min", "3 h 12 min", or "2 d 4 h".
function untilText(ms: number) {
  const minutes = Math.max(1, Math.round(ms / 60_000));

  if (minutes < 60) return `${minutes} min`;
  const hours = Math.floor(minutes / 60);

  if (hours < 24) return `${hours} h ${minutes % 60} min`;

  return `${Math.floor(hours / 24)} d ${hours % 24} h`;
}
