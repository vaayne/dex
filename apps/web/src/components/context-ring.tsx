import { useState } from "react";
import type { AcpUsage, Item } from "../api/generated/types.gen";
import { useNativeBackOverlay } from "../lib/native-host";
import { cn } from "../lib/utils";
import { Button } from "./ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";

const compactCount = new Intl.NumberFormat("en-US", { notation: "compact", maximumFractionDigits: 1 });

export type ContextUsageInfo = {
  used: number;
  size: number;
  pct: number;
  cost?: AcpUsage["cost"];
  estimated: boolean;
};

export function resolveContextUsage({
  isAcp,
  acpUsage,
  items,
  contextWindow,
}: {
  isAcp: boolean;
  acpUsage?: AcpUsage;
  items: Item[];
  contextWindow?: number;
}): ContextUsageInfo | null {
  if (isAcp) {
    if (!acpUsage || acpUsage.size <= 0) return null;

    const pct = Math.min(100, Math.max(0, Math.round((100 * acpUsage.used) / acpUsage.size)));

    return {
      used: acpUsage.used,
      size: acpUsage.size,
      pct,
      cost: acpUsage.cost,
      estimated: false,
    };
  }

  if (!contextWindow || contextWindow <= 0) return null;

  for (let i = items.length - 1; i >= 0; i -= 1) {
    const item = items[i];

    if (item.kind === "boundary" && (item.boundary === "reset" || item.boundary === "compaction")) break;

    if (item.kind === "assistant" && item.usage) {
      const used = item.usage.input + item.usage.output;

      if (used <= 0) return null;

      const pct = Math.min(100, Math.max(0, Math.round((100 * used) / contextWindow)));

      return { used, size: contextWindow, pct, estimated: true };
    }
  }

  return null;
}

export function formatContextCost(cost?: AcpUsage["cost"]): string | null {
  if (!cost || !/^[A-Z]{3}$/i.test(cost.currency)) return null;

  try {
    return new Intl.NumberFormat("en-US", {
      style: "currency",
      currency: cost.currency.toUpperCase(),
    }).format(cost.amount);
  } catch {
    return null;
  }
}

function formatTokenCount(n: number): string {
  return compactCount.format(n).replace(/K$/, "k");
}

const RING_RADIUS = 6.5;
const RING_CIRCUMFERENCE = 2 * Math.PI * RING_RADIUS;

export function ContextRing({
  usage,
  canCompact,
  onCompact,
}: {
  usage: ContextUsageInfo;
  canCompact: boolean;
  onCompact?: () => void;
}) {
  const [open, setOpen] = useState(false);

  useNativeBackOverlay(open, () => setOpen(false));

  const tone = usage.pct >= 90 ? "text-red" : usage.pct >= 75 ? "text-orange" : "text-muted-foreground";

  const barTone = usage.pct >= 90 ? "bg-red" : usage.pct >= 75 ? "bg-orange" : "bg-foreground";
  const price = formatContextCost(usage.cost);
  const label = `Context usage: ${usage.pct}%`;
  const summary = `${formatTokenCount(usage.used)} / ${formatTokenCount(usage.size)} tokens`;

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={label}
            title={`${summary} (${usage.pct}%)`}
            className={cn(
              "size-6 shrink-0 rounded-full hover:bg-accent max-sm:size-11 pointer-coarse:size-11",
              tone,
            )}
          >
            <svg viewBox="0 0 18 18" className="size-4 -rotate-90" aria-hidden="true">
              <circle
                cx="9"
                cy="9"
                r={RING_RADIUS}
                fill="none"
                stroke="currentColor"
                strokeWidth="2"
                className="opacity-20"
              />
              <circle
                cx="9"
                cy="9"
                r={RING_RADIUS}
                fill="none"
                stroke="currentColor"
                strokeWidth="2"
                strokeLinecap="round"
                strokeDasharray={RING_CIRCUMFERENCE}
                strokeDashoffset={RING_CIRCUMFERENCE * (1 - usage.pct / 100)}
              />
            </svg>
          </Button>
        }
      />
      <PopoverContent
        side="top"
        align="end"
        sideOffset={6}
        aria-label="Context usage"
        className="w-60 rounded-xl bg-popover p-3 shadow-raised"
      >
        <div className="space-y-2">
          <div className="flex items-baseline justify-between gap-2">
            <span className="text-xs font-medium text-foreground">Context</span>
            <span className={cn("text-xs font-medium tabular-nums", tone)}>{usage.pct}%</span>
          </div>
          <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
            <div
              className={cn("h-full rounded-full transition-all", barTone)}
              style={{ width: `${usage.pct}%` }}
            />
          </div>
          <p className="text-xs text-muted-foreground tabular-nums">
            {summary}
            {usage.estimated ? " · Estimated" : null}
          </p>
          {price ? <p className="text-xs text-muted-foreground tabular-nums">Cost {price}</p> : null}
          {canCompact && onCompact ? (
            <div className="border-t border-border pt-2">
              <Button
                type="button"
                variant="secondary"
                size="xs"
                className="w-full max-sm:min-h-11 pointer-coarse:min-h-11"
                onClick={() => {
                  setOpen(false);
                  onCompact();
                }}
              >
                Compact context
              </Button>
            </div>
          ) : null}
        </div>
      </PopoverContent>
    </Popover>
  );
}
