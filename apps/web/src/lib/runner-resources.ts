import type { RunnerResources } from "../api/generated/types.gen";

export const sampleInterval = 60_000;
export const maxGap = 2 * sampleInterval;

export type Reading = {
  sample: RunnerResources;
  cpu?: number;
  received?: number;
  sent?: number;
  trend: { at: number; cpu: number }[];
};

function delta(current?: number, previous?: number) {
  if (current == null || previous == null || current < previous) return undefined;

  return current - previous;
}

// Counters use the target clock. Browser time only determines how long the view
// can rely on the last response, even if the two clocks differ.
export function readResources(sample: RunnerResources, previous?: Reading): Reading {
  const last = previous?.sample;
  const next: Reading = { sample, trend: [] };

  if (!last || last.generation !== sample.generation) return next;
  const elapsed = sample.sampledAt - last.sampledAt;

  if (elapsed <= 0 || elapsed > maxGap) return next;

  const busy = delta(sample.busyTicks, last.busyTicks);
  const total = delta(sample.totalTicks, last.totalTicks);

  if (total && busy != null) {
    // A cgroup can spend its quota on either side of the sample boundary.
    next.cpu = Math.min(100, (busy / total) * 100);
    next.trend = [
      ...previous.trend.filter((p) => sample.sampledAt - p.at <= 300_000),
      { at: sample.sampledAt, cpu: next.cpu },
    ].slice(-31);
  }

  const rx = delta(sample.receivedBytes, last.receivedBytes);
  const tx = delta(sample.sentBytes, last.sentBytes);

  if (rx != null) next.received = (rx * 1000) / elapsed;

  if (tx != null) next.sent = (tx * 1000) / elapsed;

  return next;
}

export function resourceIssues(reading: Reading) {
  const { memoryUsed, memoryTotal, diskFree, diskTotal } = reading.sample;
  const issues: string[] = [];

  if (reading.cpu != null && reading.cpu >= 85) issues.push("High CPU");

  if (memoryUsed != null && memoryTotal && memoryUsed / memoryTotal >= 0.85) issues.push("High RAM");

  if (diskFree != null && diskTotal && diskFree / diskTotal < 0.15) issues.push("Low disk");

  return issues;
}
