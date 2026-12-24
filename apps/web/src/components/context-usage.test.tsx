import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import type { SessionTotals } from "../api/generated/types.gen";
import { SessionUsageStats } from "./context-usage";

const sessionTotals: SessionTotals = {
  input: 150,
  output: 100,
  cacheRead: 100,
  cacheWrite: 50,
  cacheHitRate: 1 / 3,
  turns: 2,
  compactions: 1,
};

test("the panel displays measured cache rates, last-turn tokens, and session totals", () => {
  const html = renderToStaticMarkup(
    <SessionUsageStats
      context={{
        categories: [],
        tokens: 100,
        contextWindow: 1000,
        estimated: true,
        latestTurn: { input: 50, output: 34, cacheRead: 0, cacheWrite: 12, cacheHitRate: 0 },
        sessionTotals,
      }}
    />,
  );

  expect(html).toContain("0% ");
  expect(html).toContain("33.3% session");
  expect(html).toContain("Cache read</dt><dd>0</dd>");
  expect(html).toContain("Cache write</dt><dd>12</dd>");
  expect(html).toContain("New input</dt><dd>50</dd>");
  expect(html).toContain("Output</dt><dd>34</dd>");
  expect(html).toContain("Turns</dt><dd>2</dd>");
  expect(html).toContain("Total tokens</dt><dd>400</dd>");
  expect(html).toContain("Compactions</dt><dd>1</dd>");
});

test("an empty session shows an unavailable cache rate and no last-turn token rows", () => {
  const html = renderToStaticMarkup(
    <SessionUsageStats
      context={{
        categories: [],
        tokens: 0,
        contextWindow: 1000,
        estimated: true,
        sessionTotals: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, turns: 0, compactions: 0 },
      }}
    />,
  );

  expect(html).toContain("— session");
  expect(html).not.toContain("Last turn tokens");
});
