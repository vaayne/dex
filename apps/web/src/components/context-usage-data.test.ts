import { expect, test } from "vite-plus/test";
import type { Item } from "../api/generated/types.gen";
import { allocateContextCells, contextParts, contextTone } from "./context-usage-data";
import { resolveContextUsage } from "./session-settings";

const usage = { used: 7600, size: 10_000, pct: 76, estimated: false };

test("the matrix fills the same share of the window on desktop and phone", () => {
  const parts = contextParts(usage, [
    { kind: "used", name: "System prompt", tokens: 1000 },
    { kind: "used", name: "Messages", tokens: 6600 },
    { kind: "free", name: "Free space", tokens: 1200 },
    { kind: "reserved", name: "Autocompact", tokens: 1200 },
    { kind: "deferred", name: "Deferred tools", tokens: 2000 },
  ]);

  expect(parts.map((part) => [part.name, part.color])).toEqual([
    ["System prompt", "bg-chart-4"],
    ["Messages", "bg-chart-1"],
    ["Free capacity", "bg-muted"],
    ["Reserved", "bg-muted"],
  ]);

  for (const [size, occupied] of [
    [150, 114],
    [100, 76],
  ]) {
    const cells = allocateContextCells(parts, usage, size);
    expect(cells).toHaveLength(size);
    expect(cells.filter((part) => part.id === "free")).toHaveLength(size * 0.12);
    expect(cells.filter((part) => part.id === "reserved")).toHaveLength(size * 0.12);
    expect(cells.findIndex((part) => part.id === "free")).toBe(occupied);
    expect(cells.filter((part) => part.name === "System prompt")).toHaveLength(size === 150 ? 15 : 10);
  }
});

test("more than five used categories group the tail and its items under Other", () => {
  const parts = contextParts(
    { ...usage, used: 600 },
    Array.from({ length: 6 }, (_, index) => ({
      kind: "used",
      name: `Category ${index + 1}`,
      tokens: 100,
      items: [{ name: `Item ${index + 1}`, tokens: 100 }],
    })),
  );

  expect(parts.map((part) => part.name)).toEqual([
    "Category 1",
    "Category 2",
    "Category 3",
    "Category 4",
    "Other",
    "Free capacity",
  ]);
  expect(parts.at(-2)).toMatchObject({
    tokens: 200,
    items: [
      { name: "Item 5", tokens: 100 },
      { name: "Item 6", tokens: 100 },
    ],
  });
});

test("missing and capacity-only breakdowns show used context in one color", () => {
  for (const categories of [undefined, [{ kind: "reserved", name: "Buffer", tokens: 2400 }]]) {
    const parts = contextParts(usage, categories);

    expect(parts.map(({ name, color, tokens }) => [name, color, tokens])).toEqual([
      ["Used context", "bg-orange-solid", 7600],
      ...(categories
        ? [
            ["Free capacity", "bg-muted", 0],
            ["Reserved", "bg-muted", 2400],
          ]
        : [["Free capacity", "bg-muted", 2400]]),
    ]);
  }
});

test("context warning colors start at 75 and 90 percent", () => {
  expect(contextTone(74).cell).toBe("bg-foreground");
  expect(contextTone(75).badge).toBe("bg-orange-tint text-orange");
  expect(contextTone(89).cell).toBe("bg-orange-solid");
  expect(contextTone(90).badge).toBe("bg-red-tint text-red");
});

test("the current context estimate expires only after a successful compaction or reset", () => {
  const turn = { input: 700, output: 60, contextTokens: 7600 };

  const items: Item[] = [
    { kind: "assistant", id: "a1", text: "First", usage: { input: 100, output: 10 } },
    { kind: "assistant", id: "a2", text: "Second", usage: turn },
    { kind: "assistant", id: "a3", text: "Working" },
  ];

  for (const status of ["pending", "queued", "failed", "nothing", undefined] as const) {
    const transcript: Item[] = [...items, { kind: "boundary", id: "b", boundary: "compaction", status }];

    expect(resolveContextUsage(false, transcript, undefined, usage.size)?.used).toBe(
      status ? 7600 : undefined,
    );
  }

  expect(
    resolveContextUsage(
      false,
      [...items, { kind: "boundary", id: "reset", boundary: "reset" }],
      undefined,
      usage.size,
    ),
  ).toBeNull();
});

test("a detailed window gives each context source its own color", () => {
  const sources = [
    "System prompt",
    "Tools",
    "User messages",
    "Assistant & reasoning",
    "Tool calls & results",
  ];

  const parts = contextParts(
    { ...usage, used: 5000 },
    sources.map((name) => ({ kind: "used", name, tokens: 1000 })),
  );

  expect(parts.map((part) => part.name)).toEqual([...sources, "Free capacity"]);
  expect(new Set(parts.slice(0, 5).map((part) => part.color)).size).toBe(5);
});
