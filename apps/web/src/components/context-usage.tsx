import { useQuery } from "@tanstack/react-query";
import { Check, ChevronLeft, ChevronRight } from "lucide-react";
import { useEffect, useLayoutEffect, useRef, useState, type ComponentProps, type CSSProperties } from "react";
import { getSessionContextOptions } from "../api/generated/@tanstack/react-query.gen";
import type { BoundaryItem, CliContextCategory, SessionContext } from "../api/generated/types.gen";
import { cn } from "../lib/utils";
import { ComposerPopover, findComposerAnchor } from "./composer-popover";
import {
  allocateContextCells,
  clampPct,
  contextParts,
  contextTone,
  type ContextUsage,
} from "./context-usage-data";
import { ProviderLogo, type ProviderKind } from "./provider-logo";
import { ContextInspector } from "./context-inspector";
import { Button } from "./ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "./ui/collapsible";
import { PopoverTitle } from "./ui/popover";

const compactCount = new Intl.NumberFormat("en-US", { notation: "compact", maximumFractionDigits: 1 });
const cacheRate = new Intl.NumberFormat("en-US", { style: "percent", maximumFractionDigits: 1 });
const count = (n: number) => compactCount.format(n).replace(/K$/, "k");

const touchTarget =
  "dex-touch-row max-sm:min-w-11 pointer-coarse:min-w-11 dex-touch:min-h-11 dex-touch:min-w-11";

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

type Attempt = { fromContext: boolean; boundaryId?: string; before: ContextUsage | null };

export function ContextRing({
  usage,
  onCompact,
  botId,
  sessionId,
  compacting = false,
  compactOutcome,
  modelName,
  provider = "unknown",
}: {
  usage: ContextUsage | null;
  onCompact?: () => void | Promise<void>;
  botId: string;
  sessionId: number;
  compacting?: boolean;
  compactOutcome?: BoundaryItem;
  modelName?: string;
  provider?: ProviderKind;
}) {
  const [open, setOpen] = useState(false);
  const [inspecting, setInspecting] = useState(false);
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  const [attempt, setAttempt] = useState<Attempt | null>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const outcomeId = compactOutcome?.id;
  const outcomeStatus = compactOutcome?.status;

  useLayoutEffect(() => {
    if (open) setAnchor(findComposerAnchor(triggerRef.current) ?? triggerRef.current);
  }, [open]);

  const context = useQuery({
    ...getSessionContextOptions({ path: { botId, sessionId } }),
    enabled: open,
    staleTime: 0,
    refetchOnWindowFocus: false,
    retry: false,
  });

  const breakdown = context.data;
  const resources = breakdown?.resources;

  const contextUsage =
    breakdown && breakdown.contextWindow > 0
      ? {
          used: breakdown.tokens,
          size: breakdown.contextWindow,
          pct: clampPct(breakdown.tokens, breakdown.contextWindow),
          estimated: breakdown.estimated,
        }
      : null;

  const settled = attempt && outcomeId && outcomeId !== attempt.boundaryId && !compacting;
  const busy = compacting || Boolean(attempt && !settled);
  const compacted = Boolean(settled && outcomeStatus === undefined);

  if (settled && outcomeStatus) setAttempt(null);
  const reading = contextUsage ?? usage;

  // Compare readings from the same source. The session can still hold an older snapshot.
  const after = attempt?.fromContext ? contextUsage : usage;
  const refreshing = compacted && attempt?.fromContext && context.isFetching;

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
    setAttempt({ fromContext: Boolean(contextUsage), before: reading, boundaryId: outcomeId });

    try {
      await onCompact();
    } catch {
      setAttempt(null);
    }
  }

  // A CLI can report its new window after compaction before the next usage event.
  const ring = usage ?? (outcomeId && !outcomeStatus ? contextUsage : null);
  const pct = ring?.pct ?? 0;
  const triggerLabel = ring ? `Context usage: ${pct}%` : "Context usage";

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
        {ring && <Percent pct={pct} className={pct < 75 ? "hidden @lg/composer:inline" : undefined} />}
      </>
    ),
  } satisfies ComponentProps<typeof Button>;

  return (
    <ComposerPopover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);

        if (!next) setInspecting(false);
      }}
      title="Context window"
      trigger={<Button {...triggerProps} />}
      anchor={anchor}
      finalFocus={triggerRef}
      sheetClassName="motion-reduce:transition-none"
      contentClassName="motion-reduce:animate-none"
    >
      {({ sheet: drawer }) => {
        const Title = drawer ? "span" : PopoverTitle;

        if (inspecting)
          return (
            <div className="min-h-0 overflow-y-auto overscroll-contain p-3.5 text-xs tabular-nums">
              <div className="mb-3 flex items-center gap-2 border-b border-border pb-2">
                <Button
                  variant="ghost"
                  size="icon-sm"
                  className="dex-touch:size-11"
                  aria-label="Back to context usage"
                  onClick={() => setInspecting(false)}
                >
                  <ChevronLeft />
                </Button>
                <Title className="text-sm font-semibold">Context inspector</Title>
              </div>
              <ContextInspector
                key={JSON.stringify([botId, sessionId, provider, modelName])}
                botId={botId}
                sessionId={sessionId}
              />
            </div>
          );

        return (
          <div className="@container/context min-h-0 overflow-y-auto overscroll-contain p-3.5">
            <div>
              <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1">
                <Title className="text-sm font-semibold">Context window</Title>
                <div className="ml-auto flex min-w-0 max-w-full items-center gap-1">
                  {(breakdown?.estimated ?? reading?.estimated) && (
                    <span
                      className="rounded-full border border-dashed border-border px-1.5 text-xs text-muted-foreground"
                      title="Estimated context breakdown"
                    >
                      <span aria-hidden>Est.</span>
                      <span className="sr-only">Estimated context breakdown</span>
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
                />
              ) : breakdown && breakdown.tokens > 0 ? (
                <dl className="pt-3 text-xs tabular-nums">
                  {breakdown.categories.map((part) =>
                    part.tokens > 0 ? (
                      <div key={part.name} className="flex justify-between gap-2 py-1">
                        <dt>{part.name}</dt>
                        <dd>{count(part.tokens)} tokens</dd>
                      </div>
                    ) : null,
                  )}
                </dl>
              ) : (
                <div className="pt-3 text-xs text-muted-foreground">
                  <p>{context.isFetching ? "Loading context…" : "Context usage is unavailable."}</p>
                </div>
              )}
            </div>
            {context.isError && (reading || breakdown) && (
              <p role="status" className="pt-2 text-xs text-muted-foreground">
                Context details could not refresh.
              </p>
            )}
            {breakdown && (
              <Button
                variant="ghost"
                size="sm"
                className="mt-2 w-full justify-between px-1 text-xs dex-touch:min-h-11"
                onClick={() => setInspecting(true)}
              >
                Inspect snapshots
                <ChevronRight />
              </Button>
            )}
            {breakdown && <SessionUsageStats context={breakdown} />}
            {(onCompact || busy || compacted) && (
              <div className="mt-3 flex items-center justify-between gap-2 border-t border-border pt-2.5 text-xs">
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
              <p className="pt-2 font-mono text-dex-micro text-muted-foreground tabular-nums">
                {(resources.rss / (1024 * 1024)).toFixed(1)} MB RSS · {resources.processes}{" "}
                {resources.processes === 1 ? "process" : "processes"}
                {resources.scope === "shared_process" ? " (shared)" : null}
              </p>
            )}
          </div>
        );
      }}
    </ComposerPopover>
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

function formatCacheRate(rate: number | undefined) {
  return rate === undefined ? "—" : cacheRate.format(rate);
}

export function SessionUsageStats({ context }: { context: SessionContext }) {
  const { latestTurn, sessionTotals } = context;

  const totalTokens =
    sessionTotals.input + sessionTotals.output + sessionTotals.cacheRead + sessionTotals.cacheWrite;

  return (
    <div className="mt-2 border-t border-border pt-2 text-xs tabular-nums">
      <div className="flex flex-wrap items-baseline justify-between gap-x-2 gap-y-1">
        <h3 className="font-medium">Cache hit rate</h3>
        <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
          <span className="font-semibold">
            {formatCacheRate(latestTurn?.cacheHitRate)}{" "}
            <span className="font-normal text-muted-foreground">last turn</span>
          </span>
          <span className="text-muted-foreground">{formatCacheRate(sessionTotals.cacheHitRate)} session</span>
        </div>
      </div>
      {latestTurn && (
        <dl
          aria-label="Last turn tokens"
          className="mt-2 grid grid-cols-2 gap-x-3 gap-y-1 @lg/context:grid-cols-4"
        >
          {[
            { label: "Cache read", tokens: latestTurn.cacheRead },
            { label: "Cache write", tokens: latestTurn.cacheWrite },
            { label: "New input", tokens: latestTurn.input },
            { label: "Output", tokens: latestTurn.output },
          ].map(({ label, tokens }) => (
            <div key={label} className="flex items-baseline justify-between gap-1">
              <dt className="text-muted-foreground">{label}</dt>
              <dd>{count(tokens)}</dd>
            </div>
          ))}
        </dl>
      )}
      <dl
        aria-label="Session totals"
        className="mt-2 flex flex-wrap justify-between gap-x-3 gap-y-1 border-t border-border pt-2"
      >
        <div className="flex items-baseline gap-1">
          <dt className="text-muted-foreground">Turns</dt>
          <dd>{sessionTotals.turns}</dd>
        </div>
        <div className="flex items-baseline gap-1">
          <dt className="text-muted-foreground">Total tokens</dt>
          <dd>{count(totalTokens)}</dd>
        </div>
        <div className="flex items-baseline gap-1">
          <dt className="text-muted-foreground">Compactions</dt>
          <dd>{sessionTotals.compactions}</dd>
        </div>
      </dl>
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
}: {
  usage: ContextUsage;
  categories?: CliContextCategory[];
  drawer: boolean;
  busy: boolean;
}) {
  const parts = contextParts(usage, categories);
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
    <div className="grid gap-2 @lg/context:mt-2 @lg/context:grid-cols-[minmax(0,1fr)_minmax(0,1fr)] @lg/context:items-start @lg/context:gap-4">
      <div className="min-w-0">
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
          className={cn("grid gap-0.5 pb-2 @lg/context:pb-0", drawer ? "grid-cols-20" : "grid-cols-30")}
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
      </div>
      <div className="min-w-0 divide-y divide-border border-t border-border @lg/context:border-t-0">
        {parts.map((part) => {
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
    </div>
  );
}
