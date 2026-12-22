import { readings, quotaStatus, dueAt } from "../lib/quota";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import type { ProviderQuota as Quota } from "../api/generated/types.gen";
import { QuotaRow } from "./provider-quota";

function renderQuota(
  quota: Quota,
  provider = { id: "demo", name: "Demo", api: "oar", baseUrl: "", models: [], keySet: false },
  compact = false,
) {
  const now = Date.now();
  const p = provider;

  return renderToStaticMarkup(
    <QuotaRow
      compact={compact}
      now={now}
      mode="used"
      item={{
        p,
        busy: false,
        current: true,
        data: quota,
        windows: readings(quota, false, now),
        status: quotaStatus(p, { checkedAt: now, ...quota }, true, now),
      }}
    />,
  );
}

test("account limits and window usage are independent", () => {
  const limited = renderQuota({
    supported: true,
    plan: "Pro",
    rateLimited: true,
    windows: [{ label: "Daily", usedPercent: 25, resetsAt: "2099-01-01T00:00:00Z" }],
  });

  expect(limited).toContain("Rate limited");
  expect(limited).toContain('aria-label="Pro Daily"');
  expect(limited).toContain("25% used");
  expect(limited).toMatch(/>[0-9]+d(?: [0-9]+h)?<\/span>/);

  const full = renderQuota({
    supported: true,
    rateLimited: false,
    windows: [{ durationMs: 18000000, usedPercent: 100 }],
  });

  expect(full).not.toContain("Rate limited");
  expect(full).toContain("5h");
  expect(full).toContain("100% used");
});

test("provider identity uses a logo and preserves the full name", () => {
  const html = renderQuota(
    { supported: true, rateLimited: false, windows: [] },
    {
      id: "antigravity-prod",
      name: "Antigravity Production Provider",
      api: "oar",
      baseUrl: "",
      models: [],
      keySet: false,
    },
  );

  expect(html).toContain("Antigravity Production Provider");
});

test("an empty account differs from an unsupported runtime", () => {
  expect(renderQuota({ supported: true, rateLimited: false, windows: [] })).toContain("no usage windows");
  expect(renderQuota({ supported: false, rateLimited: false, windows: [] })).toContain(
    "does not report quota",
  );
});

test("quota rows round fractional percentages for display", () => {
  const html = renderQuota({
    supported: true,
    rateLimited: false,
    windows: [
      { label: "5h", usedPercent: 10.19 },
      { label: "Weekly", usedPercent: 92.69 },
    ],
  });

  expect(html).toContain("10%");
  expect(html).toContain("93%");
});

test("remaining preserves the raw warning boundary and keeps reset values available", () => {
  const now = Date.now();

  const quota = {
    supported: true,
    rateLimited: false,
    checkedAt: now,
    windows: [
      { label: "Daily", usedPercent: 117 },
      { durationMs: 604800000, usedPercent: 80 },
      { label: "5h", usedPercent: 79.999, resetsAt: new Date(now + 40000).toISOString() },
      { label: "Extra", usedPercent: -1 },
    ],
  };

  expect(readings(quota, true, now).map((w) => [w.label, w.text, w.low])).toEqual([
    ["5h", "20%", false],
    ["7d", "20%", true],
    ["Daily", "0%", true],
    ["Extra", "100%", false],
  ]);
  expect(dueAt(quota, false)).toBe(now + 40000);
  expect(readings(quota, false, now + 40000).map((w) => w.text)).toEqual(["80%", "80%", "100%", "0%"]);
  expect(dueAt({ ...quota, checkedAt: now + 40000 }, true)).toBe(now + 640000);
});

test("the owner sees the names and severity of separate model pools", () => {
  const quota = {
    supported: true,
    rateLimited: false,
    windows: [
      { label: "Gemini Models · Weekly Limit", durationMs: 604800000, usedPercent: 80 },
      { label: "Claude and GPT models · Five Hour Limit", durationMs: 18000000, usedPercent: 100 },
      { label: "Gemini Models · Weekly Limit", durationMs: 604800000, usedPercent: 4 },
    ],
  };

  const html = renderQuota(quota);
  expect(html).toContain("Claude and GPT models · Five Hour Limit");
  expect(html).toContain("Gemini Models · Weekly Limit");
  expect(html).toContain("bg-red-solid");
  expect(html).toContain("bg-orange-solid");
  const windows = readings(quota, false, Date.now());
  expect(new Set(windows.map((w) => w.key)).size).toBe(3);
  expect(windows.map((w) => [w.period, w.exhausted])).toEqual([
    ["5h", true],
    ["7d", false],
    ["7d", false],
  ]);
});

test("the compact view shows the most constrained window for each period", () => {
  const html = renderQuota(
    {
      rateLimited: false,
      supported: true,
      windows: [
        { label: "Pool A", durationMs: 18000000, usedPercent: 23 },
        { label: "Pool B", durationMs: 18000000, usedPercent: 81 },
        { durationMs: 604800000, usedPercent: 34 },
        { label: "Daily", usedPercent: 42 },
      ],
    },
    undefined,
    true,
  );

  expect(html).toContain("5h");
  expect(html).toContain("7d");
  expect(html).toContain("81% used");
  expect(html).toContain("34% used");
  expect(html).not.toContain("23% used");
  expect(html).not.toContain("Daily");
});
