import { expect, test } from "vite-plus/test";
import { resolveContextUsage } from "./session-settings";
import type { Item } from "../api/generated/types.gen";

test("resolveContextUsage clamps CLI usage and estimates native usage across boundaries", () => {
  expect(resolveContextUsage(true, [], undefined, 100_000)).toBeNull();
  expect(resolveContextUsage(true, [], { used: 500, size: 0 }, 100_000)).toBeNull();
  expect(resolveContextUsage(true, [], { used: 150_000, size: 100_000 })).toEqual({
    used: 150_000,
    size: 100_000,
    pct: 100,
    estimated: false,
  });

  const items: Item[] = [
    { kind: "assistant", id: "a1", text: "old", usage: { input: 90_000, output: 5_000 } },
    { kind: "boundary", id: "b1", boundary: "reset" },
    {
      kind: "assistant",
      id: "a2",
      text: "after reset",
      usage: { input: 500, output: 500, contextTokens: 75_000 },
    },
    { kind: "boundary", id: "b2", boundary: "runner" },
    { kind: "user", id: "u1", text: "hi" },
  ];

  expect(resolveContextUsage(false, items, undefined, 100_000)).toEqual({
    used: 75_000,
    size: 100_000,
    pct: 75,
    estimated: true,
  });
  expect(
    resolveContextUsage(
      false,
      [...items, { kind: "boundary", id: "b3", boundary: "compaction" }],
      undefined,
      100_000,
    ),
  ).toBeNull();
  expect(resolveContextUsage(false, items, undefined, 0)).toBeNull();
});
