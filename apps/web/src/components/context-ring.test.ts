import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import type { Item } from "../api/generated/types.gen";
import { ContextRing, formatContextCost, resolveContextUsage } from "./context-ring";

test("resolveContextUsage returns null for ACP when size is missing or non-positive", () => {
  expect(resolveContextUsage({ isAcp: true, items: [], contextWindow: 100_000 })).toBeNull();
  expect(
    resolveContextUsage({
      isAcp: true,
      acpUsage: { used: 500, size: 0 },
      items: [],
      contextWindow: 100_000,
    }),
  ).toBeNull();
});

test("resolveContextUsage clamps ACP percentages to 0-100", () => {
  expect(
    resolveContextUsage({
      isAcp: true,
      acpUsage: { used: 150_000, size: 100_000, cost: { amount: 0.42, currency: "USD" } },
      items: [],
    }),
  ).toEqual({
    used: 150_000,
    size: 100_000,
    pct: 100,
    cost: { amount: 0.42, currency: "USD" },
    estimated: false,
  });
});

test("resolveContextUsage estimates native API usage after reset or compaction and ignores runner boundaries", () => {
  const items: Item[] = [
    { kind: "assistant", id: "a1", text: "old", usage: { input: 90_000, output: 5_000 } },
    { kind: "boundary", id: "b1", boundary: "reset" },
    { kind: "assistant", id: "a2", text: "after reset", usage: { input: 20_000, output: 5_000 } },
    { kind: "boundary", id: "b2", boundary: "runner" },
    { kind: "user", id: "u1", text: "hi" },
  ];

  // Runner boundary does not clear the context estimate.
  expect(resolveContextUsage({ isAcp: false, items, contextWindow: 100_000 })).toEqual({
    used: 25_000,
    size: 100_000,
    pct: 25,
    estimated: true,
  });

  // A compaction boundary clears older usage until a newer assistant turn reports usage.
  expect(
    resolveContextUsage({
      isAcp: false,
      items: [...items, { kind: "boundary", id: "b3", boundary: "compaction" }],
      contextWindow: 100_000,
    }),
  ).toBeNull();

  // Without a positive context window, nothing is returned.
  expect(resolveContextUsage({ isAcp: false, items, contextWindow: 0 })).toBeNull();
});

test("formatContextCost validates currency codes", () => {
  expect(formatContextCost({ amount: 1.25, currency: "USD" })).toBe("$1.25");
  expect(formatContextCost({ amount: 1.25, currency: "INVALID" })).toBeNull();
  expect(formatContextCost(undefined)).toBeNull();
});

test.each([
  [42, "text-muted-foreground"],
  [75, "text-orange"],
  [90, "text-red"],
] as const)("ContextRing applies the %s%% threshold color", (pct, tone) => {
  const html = renderToStaticMarkup(
    createElement(ContextRing, {
      usage: { used: pct * 1000, size: 100_000, pct, estimated: true },
      canCompact: true,
      onCompact: () => {},
    }),
  );

  expect(html).toContain(`aria-label="Context usage: ${pct}%"`);
  expect(html).toContain(tone);
});
