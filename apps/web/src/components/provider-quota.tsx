import { useQuery } from "@tanstack/react-query";
import type { ProviderQuotaMeter, ProviderQuotaPool } from "../api/generated/types.gen";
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
      ) : !quota.data ? (
        <p className="mt-1.5 text-xs text-muted-foreground">Starting the CLI to read the quota…</p>
      ) : !quota.data.supported ? (
        <p className="mt-1.5 text-xs text-muted-foreground">
          This CLI does not report quota. Update the CLI or its ACP adapter to a version with ACP quota
          support.
        </p>
      ) : quota.data.pools.length === 0 ? (
        <p className="mt-1.5 text-xs text-muted-foreground">The CLI reported no quota for this account.</p>
      ) : (
        <div className="mt-2 flex flex-col gap-3">
          {quota.data.pools.map((pool) => (
            <Pool key={pool.poolId} pool={pool} now={now} />
          ))}
        </div>
      )}
    </section>
  );
}

function Pool({ pool, now }: { pool: ProviderQuotaPool; now: number }) {
  const label = pool.label || pool.poolId;

  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex items-center gap-2">
        <span className="text-xs font-medium text-foreground">{label}</span>
        {pool.state === "exhausted" ? (
          <Badge variant="destructive" className="h-5 px-2 text-xs">
            Used up
          </Badge>
        ) : pool.state === "unavailable" ? (
          <Badge variant="secondary" className="h-5 px-2 text-xs">
            Not available
          </Badge>
        ) : null}
      </div>
      {pool.description ? <p className="text-xs text-muted-foreground">{pool.description}</p> : null}
      {pool.meters.map((meter) => (
        <Meter key={meter.meterId} meter={meter} pool={label} now={now} />
      ))}
    </div>
  );
}

function Meter({ meter, pool, now }: { meter: ProviderQuotaMeter; pool: string; now: number }) {
  const label = meter.label || windowLabel(meter.window) || meter.meterId;
  const percent = meter.usedPercent;

  const tone =
    meter.status === "exceeded" || (percent ?? 0) >= 95
      ? "bg-red"
      : meter.status === "warning" || (percent ?? 0) >= 80
        ? "bg-orange"
        : "bg-primary";

  const amount = amountText(meter);
  const reset = meter.resetsAt ? Date.parse(meter.resetsAt) : NaN;

  return (
    <div className="grid grid-cols-[minmax(0,8rem)_1fr] items-center gap-x-3 gap-y-0.5 text-xs sm:grid-cols-[minmax(0,10rem)_1fr]">
      <span className="truncate text-muted-foreground" title={label}>
        {label}
      </span>
      <div className="flex min-w-0 items-center gap-2">
        {percent !== undefined ? (
          <>
            <div
              role="meter"
              aria-label={`${pool} ${label}`}
              aria-valuemin={0}
              aria-valuemax={100}
              aria-valuenow={Math.min(100, Math.max(0, percent))}
              className="h-1.5 min-w-12 flex-1 overflow-hidden rounded-full bg-muted"
            >
              <div
                className={cn("h-full rounded-full", tone)}
                style={{ width: `${Math.min(100, Math.max(0, percent))}%` }}
              />
            </div>
            <span className="shrink-0 font-mono tabular-nums text-foreground">
              {numberFormat.format(percent)}% used
            </span>
          </>
        ) : amount ? (
          <span className="font-mono tabular-nums text-foreground">{amount}</span>
        ) : (
          <span className="text-muted-foreground">No measurement</span>
        )}
      </div>
      {percent !== undefined && amount ? (
        <span className="col-start-2 font-mono tabular-nums text-muted-foreground">{amount}</span>
      ) : null}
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

// ACP windows are ISO 8601 durations. Show the common ones as words.
function windowLabel(window?: string) {
  if (!window) return "";

  const hours = /^PT(\d+)H$/.exec(window);

  if (hours) return `${hours[1]}-hour limit`;

  switch (window) {
    case "P1D":
      return "Daily limit";
    case "P7D":
    case "P1W":
      return "Weekly limit";
    case "P1M":
      return "Monthly limit";
    default:
      return window;
  }
}

function amountText({ used, limit, remaining, unit }: ProviderQuotaMeter) {
  const suffix = unit ? ` ${unit}` : "";

  if (used !== undefined && limit !== undefined)
    return `${numberFormat.format(used)} / ${numberFormat.format(limit)}${suffix}`;

  if (remaining !== undefined) return `${numberFormat.format(remaining)}${suffix} left`;

  if (used !== undefined) return `${numberFormat.format(used)}${suffix} used`;

  if (limit !== undefined) return `Limit ${numberFormat.format(limit)}${suffix}`;

  return "";
}

// A short wait, for example "45 min", "3 h 12 min", or "2 d 4 h".
function untilText(ms: number) {
  const minutes = Math.max(1, Math.round(ms / 60_000));

  if (minutes < 60) return `${minutes} min`;
  const hours = Math.floor(minutes / 60);

  if (hours < 24) return `${hours} h ${minutes % 60} min`;

  return `${Math.floor(hours / 24)} d ${hours % 24} h`;
}
