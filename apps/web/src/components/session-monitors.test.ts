import { expect, test } from "vite-plus/test";
import type { Monitor } from "../api/generated/types.gen";
import { partitionMonitors } from "./session-monitors";

function monitor(id: string, state: Monitor["state"]): Monitor {
  return {
    id,
    type: "process",
    state,
    createdAt: 1_700_000_000_000,
    runs: 0,
    maxRuns: 0,
  };
}

test("partitionMonitors keeps all active and unconfirmed items and caps ended items at three", () => {
  const result = partitionMonitors([
    monitor("active-1", "running"),
    monitor("unknown-1", "unknown"),
    monitor("ended-1", "exited"),
    monitor("ended-2", "stopped"),
    monitor("ended-3", "timed_out"),
    monitor("ended-4", "cancelled"),
    monitor("ended-5", "expired"),
  ]);

  expect(result.active.map((m) => m.id)).toEqual(["active-1"]);
  expect(result.unconfirmed.map((m) => m.id)).toEqual(["unknown-1"]);
  expect(result.ended.map((m) => m.id)).toEqual(["ended-1", "ended-2", "ended-3"]);
});
