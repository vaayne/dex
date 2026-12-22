import { useQuery } from "@tanstack/react-query";
import { Check, ChevronRight } from "lucide-react";
import {
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
  type ComponentProps,
  type CSSProperties,
} from "react";
import { getSessionCliRuntimeQueryKey } from "../api/generated/@tanstack/react-query.gen";
import { getSessionCliRuntime } from "../api/generated/sdk.gen";
import type { BoundaryItem, CliContextCategory, Usage } from "../api/generated/types.gen";
import { useNativeBackOverlay } from "../lib/native-host";
import { cn } from "../lib/utils";
import {
  allocateContextCells,
  clampPct,
  contextParts,
  contextTone,
  type ContextUsage,
} from "./context-usage-data";
import { InsetCard, Tray } from "./page";
import { ProviderLogo, type ProviderKind } from "./provider-logo";
import { Button } from "./ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "./ui/collapsible";
import { BottomSheet } from "./dialog";
import { Popover, PopoverContent, PopoverTitle, PopoverTrigger } from "./ui/popover";

const compactCount = new Intl.NumberFormat("en-US", { notation: "compact", maximumFractionDigits: 1 });
const count = (n: number) => compactCount.format(n).replace(/K$/, "k");

const touchTarget =
  "max-sm:min-h-11 max-sm:min-w-11 pointer-coarse:min-h-11 pointer-coarse:min-w-11 dex-touch:min-h-11 dex-touch:min-w-11";

const mobileQuery = "(width < 40rem)";

function subscribeToMobile(update: () => void) {
  const media = window.matchMedia(mobileQuery);
  media.addEventListener("change", update);

  return () => media.removeEventListener("change", update);
}

function isMobile() {
  return window.matchMedia(mobileQuery).matches;
}

export function ContextRingIcon({ pct }: { pct: number }) {
  return (
    <svg
      viewBox="0 0 18 18"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      className={cn("size-4 -rotate-90", contextTone(pct).text)}
      aria-hidden
    >
      <circle cx="9" cy="9" r="6.5" className="opacity-20" />
      {pct > 0 && (
        <circle
          cx="9"
          cy="9"
          r="6.5"
          pathLength={100}
          strokeLinecap="round"
          strokeDasharray={100}
          strokeDashoffset={100 - pct}
        />
      )}
    </svg>
  );
}

type Attempt = { fromRuntime: boolean; boundaryId?: string; before: ContextUsage | null };

export function ContextRing({
  usage,
  onCompact,
  botId,
  sessionId,
  isCli = false,
  compacting = false,
  compactOutcome,
  modelName,
  provider = "unknown",
  lastTurn,
}: {
  usage: ContextUsage | null;
  onCompact?: () => void | Promise<void>;
  botId?: string;
  sessionId?: number;
  isCli?: boolean;
  compacting?: boolean;
  compactOutcome?: BoundaryItem;
  modelName?: string;
  provider?: ProviderKind;
  lastTurn?: Usage;
}) {
  const mobile = useSyncExternalStore(subscribeToMobile, isMobile, () => false);
  const [open, setOpen] = useState<"drawer" | "popover" | null>(null);
  const [attempt, setAttempt] = useState<Attempt | null>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const drawer = open ? open === "drawer" : mobile;
  const outcomeId = compactOutcome?.id;
  const outcomeStatus = compactOutcome?.status;
  const completedId = outcomeStatus === undefined ? outcomeId : undefined;

  useNativeBackOverlay(open === "popover", () => setOpen(null));

  const path = { botId: botId ?? "", sessionId: sessionId ?? 0 };

  const runtime = useQuery({
    // Read a fresh breakdown for the new context after a compaction completes.
    queryKey: [...getSessionCliRuntimeQueryKey({ path }), completedId, usage?.used],
    queryFn: async ({ signal }) => (await getSessionCliRuntime({ path, signal, throwOnError: true })).data,
    enabled: Boolean(isCli && open && botId && sessionId && !compacting),
    staleTime: 0,
    refetchOnWindowFocus: false,
  });

  const breakdown = isCli ? runtime.data?.contextBreakdown : undefined;

  const resources = isCli ? runtime.data?.resources : undefined;

  const runtimeUsage =
    breakdown && breakdown.contextWindow > 0
      ? {
          used: breakdown.tokens,
          size: breakdown.contextWindow,
          pct: clampPct(breakdown.tokens, breakdown.contextWindow),
          estimated: false,
        }
      : null;

  const settled = attempt && outcomeId && outcomeId !== attempt.boundaryId && !compacting;
  const busy = compacting || Boolean(attempt && !settled);
  const compacted = Boolean(settled && outcomeStatus === undefined);

  if (settled && outcomeStatus) setAttempt(null);
  // A CLI can refresh its breakdown before it reports usage for the next turn.
  const reading = runtimeUsage ?? usage;

  // Compare readings from the same source. The session can still hold an older snapshot.
  const after = attempt?.fromRuntime ? runtimeUsage : usage;
  const refreshing = compacted && attempt?.fromRuntime && runtime.isFetching;

  const saved =
    compacted && attempt?.before && after?.size === attempt.before.size
      ? Math.max(0, attempt.before.used - after.used)
      : 0;

  useEffect(() => {
    if (!compacted || refreshing) return;
    const timer = setTimeout(() => setAttempt(null), 3500);

    return () => clearTimeout(timer);
  }, [compacted, refreshing]);

  async function compact() {
    if (!onCompact || busy || compacted) return;
    setAttempt({ fromRuntime: Boolean(runtimeUsage), before: reading, boundaryId: outcomeId });

    try {
      await onCompact();
    } catch {
      setAttempt(null);
    }
  }

  if (!reading && !open) return null;
  const pct = reading?.pct ?? 0;
  const triggerLabel = reading ? `Context usage: ${pct}%` : "Context usage: unavailable";

  const triggerProps = {
    ref: triggerRef,
    type: "button",
    variant: "ghost",
    size: "xs",
    "aria-label": triggerLabel,
    title: triggerLabel,
    className: cn("ml-auto min-w-6 shrink-0 gap-1 rounded-full px-1", touchTarget),
    children: (
      <>
        <span className={cn("inline-flex", busy && "motion-safe:animate-pulse")}>
          <ContextRingIcon pct={pct} />
        </span>
        {reading && <Percent pct={pct} className={pct < 75 ? "hidden @lg/composer:inline" : undefined} />}
      </>
    ),
  } satisfies ComponentProps<typeof Button>;

  const Title = drawer ? "span" : PopoverTitle;

  const content = (
    <Tray className="min-h-0 overflow-y-auto overscroll-contain dex-touch:p-2">
      <InsetCard className="px-3 py-2.5">
        <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1">
          <Title className="text-sm font-semibold">Context window</Title>
          <div className="ml-auto flex min-w-0 max-w-full items-center gap-1">
            {reading?.estimated && (
              <span className="rounded-full border border-dashed border-border px-1.5 text-xs text-muted-foreground">
                Estimated
              </span>
            )}
            {modelName && (
              <span
                className="flex min-w-0 items-center gap-1 rounded-full bg-muted px-1.5 py-0.5 text-xs"
                title={modelName}
              >
                <ProviderLogo kind={provider} className="size-3 shrink-0" />
                <span className="truncate">{modelName}</span>
              </span>
            )}
          </div>
        </div>
        {reading ? (
          <ContextMatrix
            usage={reading}
            categories={breakdown?.categories}
            drawer={drawer}
            busy={busy}
            lastTurn={lastTurn}
          />
        ) : (
          <div className="pt-3 text-xs text-muted-foreground">
            <p>Context usage is unavailable.</p>
            {lastTurn && <LastTurn usage={lastTurn} />}
          </div>
        )}
      </InsetCard>
      {(onCompact || busy || compacted) && (
        <div className="mt-2 flex items-center justify-between gap-2 px-1 text-xs">
          <span role="status" className="tabular-nums text-muted-foreground">
            {compacted && saved > 0 ? `${saved.toLocaleString("en-US")} tokens saved` : null}
          </span>
          <Button
            type="button"
            variant="secondary"
            size="xs"
            aria-disabled={!onCompact || busy || compacted}
            className={cn(
              "ml-auto aria-disabled:cursor-default",
              touchTarget,
              compacted && "bg-green-tint text-green",
            )}
            onClick={() => void compact()}
          >
            {compacted && <Check aria-hidden className="size-4" />}
            <span aria-live="polite">{compacted ? "Compacted" : busy ? "Compacting…" : "Compact"}</span>
          </Button>
        </div>
      )}
      {resources && (
        <p className="px-1 pt-2 font-mono text-dex-context-footnote text-muted-foreground tabular-nums">
          {(resources.rss / (1024 * 1024)).toFixed(1)} MB RSS · {resources.processes}{" "}
          {resources.processes === 1 ? "process" : "processes"}
          {resources.scope === "shared_process" ? " (shared)" : null}
        </p>
      )}
    </Tray>
  );

  if (drawer) {
    return (
      <>
        <Button
          {...triggerProps}
          aria-haspopup="dialog"
          aria-expanded={open === "drawer"}
          onClick={() => setOpen("drawer")}
        />
        <BottomSheet
          title="Context window"
          open={open === "drawer"}
          onOpenChange={(next) => setOpen(next ? "drawer" : null)}
          finalFocus={triggerRef}
          className="motion-reduce:transition-none"
        >
          {content}
        </BottomSheet>
      </>
    );
  }

  return (
    <Popover open={open === "popover"} onOpenChange={(next) => setOpen(next ? "popover" : null)}>
      <PopoverTrigger render={<Button {...triggerProps} />} />
      <PopoverContent
        side="top"
        align="end"
        sideOffset={6}
        finalFocus={triggerRef}
        className="max-h-(--available-height) w-[344px] gap-0 overflow-hidden rounded-2xl p-0 shadow-raised motion-reduce:animate-none"
      >
        {content}
      </PopoverContent>
    </Popover>
  );
}

function Percent({ pct, className }: { pct: number; className?: string }) {
  return (
    <span
      className={cn(
        "whitespace-nowrap rounded-full px-1.5 py-0.5 text-xs font-medium tabular-nums",
        contextTone(pct).badge,
        className,
      )}
    >
      {pct}%
    </span>
  );
}

function LastTurn({ usage }: { usage: Usage }) {
  return (
    <div className="flex justify-between gap-2 border-t border-border pt-2 text-xs text-muted-foreground">
      <span>Last turn</span>
      <span className="font-mono tabular-nums">
        {count(usage.input)} in · {count(usage.output)} out
      </span>
    </div>
  );
}

function cellStyle(column: number): CSSProperties & { "--context-cell-column": number } {
  return { "--context-cell-column": column };
}

function ContextMatrix({
  usage,
  categories,
  drawer,
  busy,
  lastTurn,
}: {
  usage: ContextUsage;
  categories?: CliContextCategory[];
  drawer: boolean;
  busy: boolean;
  lastTurn?: Usage;
}) {
  const { breakdown, parts } = contextParts(usage, categories);
  const columns = drawer ? 20 : 30;
  const cells = allocateContextCells(parts, usage, columns * 5);
  const [hovered, setHovered] = useState<string>();
  const [selected, setSelected] = useState<string>();
  const [expanded, setExpanded] = useState<string>();
  const active = parts.find((part) => part.id === (hovered ?? selected));
  const pct = active ? clampPct(active.tokens, usage.size) : usage.pct;

  function select(id: string) {
    setSelected((previous) => (previous === id ? undefined : id));
  }

  return (
    <>
      <div className="flex min-h-11 items-center gap-2 tabular-nums">
        {active && <span className={cn("size-2 shrink-0 rounded-sm", active.color)} aria-hidden />}
        <span className="text-2xl font-semibold">{count(active?.tokens ?? usage.used)}</span>
        <span className="min-w-0 flex-1 truncate text-sm text-muted-foreground" title={active?.name}>
          {active?.name ?? `/ ${count(usage.size)}`}
        </span>
        <Percent pct={pct} />
      </div>
      <div
        data-slot="context-matrix"
        aria-hidden
        className={cn("grid gap-0.5 pb-2", drawer ? "grid-cols-20" : "grid-cols-30")}
        onPointerLeave={() => setHovered(undefined)}
      >
        {cells.map((part, i) => (
          <span
            // oxlint-disable-next-line react/no-array-index-key -- Each cell represents a fixed grid position.
            key={i}
            className={cn(
              "aspect-square rounded-xs transition duration-200 motion-reduce:transition-none",
              part.color,
              part.color === "bg-muted" && "inset-ring-1 inset-ring-border",
              active && active.id !== part.id && "opacity-30",
              busy && part.compactable && "motion-safe:dex-context-shimmer",
            )}
            style={cellStyle(i % columns)}
            onPointerEnter={(event) => {
              if (event.pointerType === "mouse") setHovered(part.id);
            }}
            onClick={() => select(part.id)}
          />
        ))}
      </div>
      <div className="divide-y divide-border border-t border-border">
        {parts
          .filter((part) => !breakdown || part.id !== "free")
          .map((part) => {
            const hasItems = Boolean(part.items?.length);

            const row = (
              <Button
                type="button"
                size="xs"
                variant="ghost"
                aria-pressed={hasItems ? undefined : selected === part.id}
                onClick={hasItems ? undefined : () => select(part.id)}
                className={cn(
                  "group h-auto min-h-7 w-full justify-start gap-1.5 px-1 text-xs font-normal",
                  touchTarget,
                  active?.id === part.id && "bg-muted",
                )}
              >
                <span aria-hidden className={cn("size-2 shrink-0 rounded-sm", part.color)} />
                <span className="min-w-0 flex-1 truncate text-left" title={part.name}>
                  {part.name}
                </span>
                {hasItems && (
                  <ChevronRight className="size-3 text-muted-foreground transition-transform duration-200 group-aria-expanded:rotate-90 motion-reduce:transition-none" />
                )}
                <span className="shrink-0 tabular-nums">{count(part.tokens)}</span>
                <span className="w-8 shrink-0 text-right text-muted-foreground tabular-nums">
                  {clampPct(part.tokens, usage.size)}%
                </span>
              </Button>
            );

            return (
              <div
                key={part.id}
                onPointerEnter={(event) => {
                  if (event.pointerType === "mouse") setHovered(part.id);
                }}
                onPointerLeave={() => setHovered(undefined)}
              >
                {hasItems ? (
                  <Collapsible
                    open={expanded === part.id}
                    onOpenChange={(next) => {
                      setExpanded(next ? part.id : undefined);
                      setSelected(next ? part.id : undefined);
                    }}
                  >
                    <CollapsibleTrigger render={row} />
                    <CollapsibleContent className="h-(--collapsible-panel-height) overflow-hidden transition-[height] duration-200 data-ending-style:h-0 data-starting-style:h-0 motion-reduce:transition-none">
                      <ul className="space-y-1 py-1.5 pl-4 pr-2 text-xs text-muted-foreground">
                        {part.items?.map((item, i) => (
                          // oxlint-disable-next-line react/no-array-index-key -- Runtime item names can repeat.
                          <li key={`${item.name}-${i}`} className="flex justify-between gap-2">
                            <span className="min-w-0 break-all">{item.name}</span>
                            <span className="tabular-nums">{count(item.tokens)}</span>
                          </li>
                        ))}
                      </ul>
                    </CollapsibleContent>
                  </Collapsible>
                ) : (
                  row
                )}
              </div>
            );
          })}
      </div>
      {!breakdown && lastTurn && <LastTurn usage={lastTurn} />}
    </>
  );
}
