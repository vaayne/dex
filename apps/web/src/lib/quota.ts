import { getProviderQuota } from "../api/generated/sdk.gen";
import type { Provider, ProviderQuota, ProviderQuotaWindow } from "../api/generated/types.gen";
import { errorText } from "./queries";

export type Mode = "cached" | "current" | "other" | "refresh";

export type Snapshot = ProviderQuota & { problem?: string };

export const quotaKey = (p: Provider) => ["cli-quota", p.id, p.generation] as const;
export const minute = 60000;

export async function readQuota(
  p: Provider,
  mode: Mode,
  signal: AbortSignal,
  previous?: Snapshot,
): Promise<Snapshot> {
  const read = (operation: Mode) =>
    getProviderQuota({
      path: { providerId: p.id },
      query: { mode: operation, generation: p.generation },
      signal,
      throwOnError: true,
    }).then((r) => r.data);

  try {
    return await read(mode);
  } catch (error) {
    if (signal.aborted) throw error;
    // A failed probe keeps its HTTP error. Read the Owner's last successful values and retry time separately.
    const cached = mode === "cached" ? undefined : await read("cached").catch(() => undefined);
    const stamp = Date.now();

    return {
      ...(cached ?? previous ?? { windows: [], supported: false, rateLimited: false }),
      problem: errorText(error),
      failedAt: cached?.failedAt ?? stamp,
      retryAt: cached?.retryAt ?? stamp + 10 * minute,
    };
  }
}

export function dueAt(q: Snapshot, current: boolean) {
  if (q.retryAt) return q.retryAt;

  if (!q.checkedAt) return 0;

  if (!q.supported) return Infinity;
  let due = q.checkedAt + (current ? 10 : 30) * minute;

  for (const w of q.windows) {
    const reset = Date.parse(w.resetsAt ?? "");

    if (reset > q.checkedAt) due = Math.min(due, Math.max(reset, q.checkedAt + 30000));
  }

  return due;
}

function labelPeriod(label: string) {
  if (/^(?:5\s*h(?:r|our)?s?|five hours?)(?: limit)?$/i.test(label)) return "5h";

  if (/^(?:weekly|7\s*d(?:ay)?s?)(?: limit)?$/i.test(label)) return "7d";

  return "";
}

function windowPeriod(w: ProviderQuotaWindow, label: string) {
  if (w.durationMs) return untilText(w.durationMs);

  return labelPeriod(label);
}

export function readings(q: Snapshot | undefined, remaining: boolean, now: number) {
  const result = (q?.windows ?? []).map((w, index) => {
    const reset = Date.parse(w.resetsAt ?? "");
    const used = Math.min(100, Math.max(0, w.usedPercent));
    const value = remaining ? 100 - used : used;
    const source = w.label?.trim() ?? "";
    const period = windowPeriod(w, source);
    const label = source && !labelPeriod(source) && source !== period ? source : period || "Usage";

    return {
      key: JSON.stringify([label, period, index]),
      label,
      period,
      reset,
      expired: reset <= now,
      used,
      value,
      text: Math.round(value) + "%",
      low: used >= 80,
      exhausted: used >= 100,
      rank: period === "5h" ? 0 : period === "7d" ? 1 : 2,
    };
  });

  const first = [result.find((w) => w.rank === 0), result.find((w) => w.rank === 1)].filter(
    (w) => w !== undefined,
  );

  return [...first, ...result.filter((w) => !first.includes(w))];
}

export function untilText(ms: number) {
  const minutes = Math.max(1, Math.round(ms / minute));

  if (minutes < 60) return minutes + "m";
  const hours = Math.floor(minutes / 60);

  if (hours < 24) return hours + "h" + (minutes % 60 ? " " + (minutes % 60) + "m" : "");

  return Math.floor(hours / 24) + "d" + (hours % 24 ? " " + (hours % 24) + "h" : "");
}

export function quotaStatus(p: Provider, data: Snapshot | undefined, current: boolean, now: number) {
  if (p.error) return "Unavailable";

  if (data?.failedAt) return "Check failed";

  if (!data?.checkedAt) return "";

  if (!data.supported) return "Unsupported";

  if (data.rateLimited) return "Rate limited";

  if (!data.windows.length) return "No windows";

  if (now >= dueAt(data, current) || data.windows.some((w) => Date.parse(w.resetsAt ?? "") <= now))
    return "Expired";

  return "";
}
