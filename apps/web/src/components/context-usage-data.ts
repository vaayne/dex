import type { CliContextCategory, CliUsage, Item } from "../api/generated/types.gen";

export const clampPct = (used: number, size: number) =>
  Math.min(100, Math.max(0, Math.round((100 * used) / size)));

export function resolveContextUsage(
  isCli: boolean,
  items: Item[],
  cliUsage?: CliUsage,
  contextWindow?: number,
) {
  if (isCli) {
    if (!cliUsage || cliUsage.size <= 0) return null;
    const { used, size } = cliUsage;

    return { used, size, pct: clampPct(used, size), estimated: false };
  }

  if (!contextWindow || contextWindow <= 0) return null;

  for (let i = items.length - 1; i >= 0; i -= 1) {
    const item = items[i];

    if (
      item.kind === "boundary" &&
      (item.boundary === "reset" || (item.boundary === "compaction" && !item.status))
    )
      break;

    if (item.kind === "assistant" && item.usage) {
      const used = item.usage.contextTokens ?? item.usage.input + item.usage.output;

      return used > 0
        ? { used, size: contextWindow, pct: clampPct(used, contextWindow), estimated: true }
        : null;
    }
  }

  return null;
}

export type ContextUsage = NonNullable<ReturnType<typeof resolveContextUsage>>;

export function latestTurnUsage(items: Item[]) {
  for (let i = items.length - 1; i >= 0; i -= 1) {
    const item = items[i];

    if (item.kind === "boundary" && item.boundary === "reset") break;

    if (item.kind === "assistant" && item.usage) return item.usage;
  }
}

export function contextTone(pct: number) {
  if (pct >= 90) return { text: "text-red", badge: "bg-red-tint text-red", cell: "bg-red-solid" };

  if (pct >= 75) return { text: "text-orange", badge: "bg-orange-tint text-orange", cell: "bg-orange-solid" };

  return { text: "text-muted-foreground", badge: "bg-muted text-muted-foreground", cell: "bg-foreground" };
}

type ContextPart = {
  id: string;
  name: string;
  tokens: number;
  color: string;
  compactable?: boolean;
  items?: CliContextCategory["items"];
};

function categoryStyle(name: string) {
  if (/system/i.test(name)) return { color: "bg-chart-4" };

  if (/tool|mcp|agent|skill/i.test(name)) return { color: "bg-chart-3" };

  if (/file|memor/i.test(name)) return { color: "bg-chart-2" };

  if (/message|conversation/i.test(name)) return { color: "bg-chart-1", compactable: true };

  return { color: "bg-chart-5" };
}

type ContextParts = { breakdown: boolean; parts: ContextPart[] };

export function contextParts(usage: ContextUsage, categories?: CliContextCategory[]): ContextParts {
  const reported = (categories ?? []).filter(({ kind, tokens }) => kind === "used" && tokens > 0);
  const used = Math.max(0, usage.used);

  const free = {
    id: "free",
    name: "Free capacity",
    tokens: Math.max(0, usage.size - used),
    color: "bg-muted",
  };

  if (!reported.length) {
    return {
      breakdown: false,
      parts: [
        {
          id: "used",
          name: "Used context",
          tokens: used,
          color: contextTone(usage.pct).cell,
          compactable: true,
        },
        free,
      ],
    };
  }

  const unclassified = Math.max(0, used - reported.reduce((sum, category) => sum + category.tokens, 0));
  const split = reported.length + Number(unclassified > 0) > 5 ? 4 : reported.length;

  const parts: ContextPart[] = reported.slice(0, split).map((category, i) => ({
    ...category,
    ...categoryStyle(category.name),
    id: String(i),
  }));

  const tail = reported.slice(split);

  if (tail.length || unclassified > 0) {
    parts.push({
      id: "other",
      name: "Other",
      tokens: unclassified + tail.reduce((sum, category) => sum + category.tokens, 0),
      color: "bg-chart-5",
      compactable: tail.some(({ name }) => categoryStyle(name).compactable),
      items: tail.flatMap(({ items }) => items ?? []),
    });
  }

  return { breakdown: true, parts: [...parts, free] };
}

export function allocateContextCells(parts: ContextPart[], usage: ContextUsage, count: number) {
  const occupied = Math.round(Math.min(1, Math.max(0, usage.used / usage.size)) * count);
  const free = parts.at(-1);

  if (!free) return [];
  const used = parts.slice(0, -1);
  const total = used.reduce((sum, part) => sum + part.tokens, 0);
  let cumulative = 0;
  let previous = 0;

  // Round cumulative shares so the cells always add up to the measured occupancy.
  return [
    ...used.flatMap((part) => {
      cumulative += part.tokens;
      const end = total > 0 ? Math.round((cumulative / total) * occupied) : 0;
      const cells = Array.from({ length: end - previous }, () => part);
      previous = end;

      return cells;
    }),
    ...Array.from({ length: count - previous }, () => free),
  ];
}
