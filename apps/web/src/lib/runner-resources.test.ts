import { describe, expect, it } from "vite-plus/test";
import { readResources, resourceIssues } from "./runner-resources";

const sample = {
  generation: "a",
  sampledAt: 1000,
  os: "linux",
  arch: "amd64",
  cores: 8,
  busyTicks: 50,
  totalTicks: 100,
  receivedBytes: 100,
  sentBytes: 200,
};

const next = { ...sample, sampledAt: 6000, busyTicks: 67, totalTicks: 120, receivedBytes: 110 };
const first = readResources(sample);

describe("Runner resource comparisons", () => {
  it("uses actual elapsed time and preserves zero traffic", () => {
    expect(first.cpu).toBeUndefined();
    expect(first.received).toBeUndefined();
    const second = readResources(next, first);
    expect(second).toMatchObject({ cpu: 85, received: 2, sent: 0 });
    expect(resourceIssues(second)).toEqual(["High CPU"]);
  });
  it("compares counters one minute apart", () => {
    const reading = readResources({ ...next, sampledAt: 61000, receivedBytes: 220 }, first);
    expect(reading).toMatchObject({ cpu: 85, received: 2, sent: 0 });
  });
  it("clamps CPU usage when quota periods cross the sample boundary", () => {
    expect(readResources({ ...next, busyTicks: 71 }, first).cpu).toBe(100);
  });
  it("discards old counters after a replacement, gap or reset", () => {
    for (const change of [
      { generation: "b" },
      { sampledAt: 121001 },
      { busyTicks: 1, receivedBytes: 1 },
      { busyTicks: undefined, receivedBytes: undefined },
    ]) {
      const result = readResources({ ...next, ...change }, first);
      expect(result.cpu).toBeUndefined();
      expect(result.received).toBeUndefined();
      expect(result.trend).toEqual([]);
    }
  });
  it("distinguishes missing metrics from full disks at the warning thresholds", () => {
    expect(resourceIssues(first)).toEqual([]);
    const usage = { ...sample, memoryTotal: 100, memoryUsed: 85, diskTotal: 100, diskFree: 15 };
    expect(resourceIssues(readResources(usage))).toEqual(["High RAM"]);
    expect(resourceIssues(readResources({ ...usage, memoryUsed: 0, diskFree: 0 }))).toEqual(["Low disk"]);
  });
  it("retains at most five minutes of samples", () => {
    let reading = first;

    for (let i = 1; i <= 100; i++)
      reading = readResources({ ...sample, sampledAt: 1000 + i * 10000, totalTicks: 100 + i }, reading);
    expect(reading.trend).toHaveLength(31);
    expect(reading.trend[0]).toEqual({ at: 701000, cpu: 0 });
  });
});
