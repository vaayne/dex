import { useNow } from "../lib/clock";
import {
  useMemo,
  createContext,
  useContext,
  useEffectEvent,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { type Query, useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useRouterState } from "@tanstack/react-router";
import { Gauge, RefreshCw, X } from "lucide-react";
import { getSettingsOptions, listRunnersOptions } from "../api/generated/@tanstack/react-query.gen";
import type { Provider } from "../api/generated/types.gen";
import {
  quotaStatus,
  dueAt,
  quotaKey,
  readings,
  readQuota,
  untilText,
  type Mode,
  type Snapshot,
} from "../lib/quota";
import { useNativeBackOverlay } from "../lib/native-host";
import { cn } from "../lib/utils";
import { Dialog, DialogContent, DialogTitle } from "./ui/dialog";
import { Drawer, DrawerContent, DrawerTitle } from "./ui/drawer";
import { Button } from "./ui/button";
import { StatusBadge } from "./ui/status-badge";
import { InsetCard } from "./page";
import { ProviderLogo, providerKind, type ProviderKind } from "./provider-logo";

type Summary = {
  current: boolean;
  name: string;
  mode: string;
  label: string;
  warning: boolean;
  extra: string;
  others: number;
  status: string;
  severity?: "warning" | "critical";
  windows: { label: string; text: string; value: number; low: boolean; exhausted?: boolean }[];
  primaryWindow?: { label: string; text: string; value: number; low: boolean; exhausted?: boolean };
  kind: ProviderKind;
};

type Item = {
  p: Provider;
  current: boolean;
  data?: Snapshot;
  windows: ReturnType<typeof readings>;
  status: string;
  runnerName?: string;
  severity?: "warning" | "critical";
  busy: boolean;
  refresh?: () => void;
};

// Observer updates replace query options. The query itself survives until its registration changes.
const manualReads = new WeakSet<Query>();

const Quotas = createContext<{
  items: Item[];
  summary: Summary;
  open: (el: HTMLElement) => void;
  now: number;
  setVisible: (el: HTMLElement, shown: boolean) => void;
} | null>(null);

const Current = createContext<(id?: string) => void>(() => {});

export function useCurrentCLI(visible: boolean, id?: string) {
  const set = useContext(Current);
  useLayoutEffect(() => {
    if (!visible) return;
    set(id);

    return () => set(undefined);
  }, [visible, id, set]);
}

function hasOlderValues(item: Item) {
  return (
    item.windows.length > 0 &&
    (item.status === "Check failed" || item.status === "Expired" || item.windows.some((w) => w.expired))
  );
}

function summaryFor(items: Item[], mode: string): Summary {
  const current = items.find((i) => i.current);
  const others = items.filter((i) => !i.current && i.severity).length;
  const name = current?.p.name || current?.p.id || "Quota";
  const status = current?.status ?? (items.length === 1 ? "1 provider" : `${items.length} providers`);

  const severity =
    items.find((i) => i.severity === "critical")?.severity ??
    items.find((i) => i.severity === "warning")?.severity;

  const older = current && hasOlderValues(current);

  const windows = (current?.windows ?? []).map((w) => ({
    label: w.period,
    text: (older ? "≈" : "") + w.text,
    used: w.used,
    rank: w.rank,
    value: w.value,
    low: w.low,
    exhausted: w.exhausted,
  }));

  const tightest = windows.toSorted((a, b) => b.used - a.used || a.rank - b.rank)[0];

  const label = [
    "Quota",
    current ? name : "",
    mode,
    status,
    ...(current?.windows ?? []).map((w) =>
      [w.label, w.label !== w.period && w.period, w.text, w.exhausted ? "exhausted" : w.low && "near limit"]
        .filter(Boolean)
        .join(" "),
    ),
    others && `${others} other ${others === 1 ? "provider needs" : "providers need"} attention`,
  ]
    .filter(Boolean)
    .join(", ");

  return {
    current: !!current,
    name,
    mode,
    extra: "",
    status,
    label,
    others,
    warning: !!current?.severity,
    severity,
    windows: windows.slice(0, 2),
    primaryWindow: tightest
      ? {
          label: tightest.label,
          text: tightest.text,
          value: tightest.value,
          low: tightest.low,
          exhausted: tightest.exhausted,
        }
      : undefined,
    kind: providerKind(current?.p),
  };
}

function useForeground() {
  const [active, set] = useState(false);
  useEffect(() => {
    let focused = document.documentElement.dataset.windowFocused !== "false";

    const update = (event?: Event) => {
      if (event instanceof CustomEvent && event.type === "dex-native-window-focus") {
        focused = event.detail !== false;
      }

      set(navigator.onLine && !document.hidden && focused);
    };

    update();
    const events = ["online", "offline", "visibilitychange", "dex-native-window-focus"];
    events.forEach((e) => window.addEventListener(e, update));

    return () => events.forEach((e) => window.removeEventListener(e, update));
  }, []);

  return active;
}

export function QuotaScope({ children }: { children: ReactNode }) {
  const settings = useQuery(getSettingsOptions());
  const path = useRouterState({ select: (s) => s.location.pathname });
  const [id, setId] = useState<string>();
  const [remaining, setRemaining] = useState(false);
  const [open, setOpen] = useState(false);
  const [visible, setVisible] = useState<Set<HTMLElement>>(() => new Set());
  const trigger = useRef<HTMLElement | null>(null);
  const [lastTick, setNow] = useState(Date.now);
  const now = Math.max(lastTick, useNow());
  const client = useQueryClient();
  const foreground = useForeground();
  const entry = visible.size > 0;
  const all = open || path === "/settings/providers";
  const providers = settings.data?.providers.filter((p) => p.api === "oar") ?? [];
  const runners = useQuery({ ...listRunnersOptions(), enabled: all && providers.some((p) => p.runnerId) });
  const current = providers.filter((p) => p.id === id).length === 1 ? id : undefined;

  const results = useQueries({
    queries: providers.map((p) => ({
      queryKey: quotaKey(p),
      enabled: false,
      queryFn: ({ signal }: { signal: AbortSignal }) => readQuota(p, "cached", signal),
    })),
  });

  const mode = remaining ? "Remaining" : "Used";

  const items: Item[] = providers.map((p, index) => {
    const { data, isFetching } = results[index];
    const windows = readings(data, remaining, now);
    const active = current === p.id;

    const status = quotaStatus(p, data, active, now);

    const blocked = p.error || (data?.checkedAt && !data.supported);
    const refresh = blocked || !foreground ? undefined : () => request(p, "refresh");

    return {
      p,
      current: active,
      data,
      windows,
      busy: isFetching,
      status: status || (!data?.checkedAt ? (isFetching ? "Checking…" : "Pending") : ""),
      runnerName: runners.data?.runners.find((runner) => runner.id === p.runnerId)?.name,
      severity:
        p.error || data?.failedAt || data?.rateLimited || windows.some((w) => w.exhausted)
          ? "critical"
          : windows.some((w) => w.low)
            ? "warning"
            : undefined,
      refresh,
    };
  });

  async function request(p: Provider, operation: Mode) {
    const queryKey = quotaKey(p);
    const cache = client.getQueryCache();
    const query = cache.find({ queryKey });

    if (!query || manualReads.has(query)) return;
    const busy = query.state.fetchStatus === "fetching";

    if (busy && operation !== "refresh") return;
    const previous = client.getQueryData<Snapshot>(queryKey);

    if (operation === "refresh") manualReads.add(query);

    try {
      if (busy) {
        // Promote the queued read without starting a second CLI process.
        const data = await readQuota(p, operation, new AbortController().signal, previous);

        if (cache.find({ queryKey }) === query) client.setQueryData(queryKey, data);

        return;
      }

      await client
        .fetchQuery({
          queryKey,
          staleTime: 0,
          retry: false,
          queryFn: ({ signal }) => readQuota(p, operation, signal, previous),
        })
        .catch(() => undefined);
    } finally {
      if (operation === "refresh") manualReads.delete(query);
    }
  }

  const summary = summaryFor(items, mode);

  if (open && settings.data && !providers.length) setOpen(false);

  function close() {
    setOpen(false);
  }

  const context: NonNullable<React.ContextType<typeof Quotas>> = useMemo(
    () => ({
      items,
      summary,
      now,
      open: (el) => {
        trigger.current = el;
        setOpen(true);
      },
      setVisible: (el, shown) =>
        setVisible((prev) => {
          const next = new Set(prev);

          if (shown) next.add(el);
          else next.delete(el);

          return next;
        }),
    }),
    [items, summary, now],
  );

  return (
    <Current.Provider value={setId}>
      <Quotas.Provider value={context}>
        {children}
        {items.map((item) => (
          <QuotaDemand
            key={item.p.generation ?? item.p.id}
            item={item}
            demand={
              !foreground || item.p.error
                ? undefined
                : item.current && (all || entry)
                  ? "current"
                  : all
                    ? "other"
                    : entry
                      ? "cached"
                      : undefined
            }
            request={request}
            tick={setNow}
          />
        ))}
        {open && items.length > 0 ? (
          <QuotaPanel
            trigger={trigger}
            close={close}
            mode={mode}
            setRemaining={setRemaining}
            items={items}
            now={now}
          />
        ) : null}
      </Quotas.Provider>
    </Current.Provider>
  );
}

const quotaActionSize = "max-sm:size-11 pointer-coarse:size-11 dex-touch:size-11";

function RefreshQuota({ label, busy, onClick }: { label: string; busy: boolean; onClick?: () => void }) {
  return (
    <Button
      variant="ghost"
      size="icon-sm"
      className={quotaActionSize}
      aria-label={label}
      title={label}
      disabled={!onClick}
      onClick={onClick}
    >
      <RefreshCw className={busy ? "motion-safe:animate-spin" : ""} />
    </Button>
  );
}

function QuotaPanel({
  trigger,
  close,
  mode,
  setRemaining,
  items,
  now,
}: {
  trigger: React.RefObject<HTMLElement | null>;
  close: () => void;
  mode: string;
  setRemaining: (remaining: boolean) => void;
  items: Item[];
  now: number;
}) {
  useNativeBackOverlay(true, close);
  const [sheet] = useState(() => window.matchMedia("(width < 40rem)").matches);
  const [anchor, setAnchor] = useState({ left: 8, bottom: 8 });
  useLayoutEffect(() => {
    if (sheet) return;

    function place() {
      const rect = trigger.current?.getBoundingClientRect();
      setAnchor({
        left: Math.max(8, Math.min(innerWidth - 382, (rect?.right ?? 0) + 18)),
        bottom: rect ? innerHeight - rect.bottom : 8,
      });
    }

    place();
    window.addEventListener("resize", place);

    return () => window.removeEventListener("resize", place);
  }, [sheet, trigger]);
  const Title = sheet ? DrawerTitle : DialogTitle;
  const busy = items.filter((i) => i.busy).length;

  const content = (
    <>
      <div className="flex min-h-14 shrink-0 items-center gap-1 border-b border-border pl-3 pr-2">
        <Title className="flex-1 font-display text-xl leading-none">Quota</Title>
        <div role="group" aria-label="Quota display" className="flex rounded-full bg-muted p-0.5">
          {["Used", "Remaining"].map((m) => (
            <Button
              key={m}
              variant="ghost"
              size="xs"
              aria-label={m}
              aria-pressed={mode === m}
              onClick={() => setRemaining(m === "Remaining")}
              className="px-2 text-muted-foreground aria-pressed:bg-card aria-pressed:font-semibold aria-pressed:text-foreground"
            >
              {m === "Used" ? m : "Left"}
            </Button>
          ))}
        </div>
        <RefreshQuota
          label="Refresh all"
          busy={busy > 0}
          onClick={items.some((i) => i.refresh) ? () => items.forEach((i) => i.refresh?.()) : undefined}
        />
        <Button
          variant="ghost"
          size="icon-sm"
          className={quotaActionSize}
          aria-label="Close"
          title="Close"
          onClick={close}
        >
          <X />
        </Button>
      </div>
      <div className="grid min-h-0 gap-2 overflow-y-auto overscroll-contain p-2.5">
        {items
          .toSorted((a, b) => Number(b.current) - Number(a.current))
          .map((i) => (
            <QuotaRow key={i.p.id} item={i} mode={mode.toLowerCase()} now={now} />
          ))}
      </div>
      <div className="flex shrink-0 items-center gap-2 border-t border-border bg-foreground/5 px-4 py-2.5 text-xs text-muted-foreground">
        <span aria-live="polite" className="flex-1">
          {busy
            ? `Checking ${busy} of ${items.length}`
            : items.length === 1
              ? "1 provider"
              : `${items.length} providers`}
          {items.some(hasOlderValues) ? " · ≈ older value" : ""}
        </span>
        <Link
          to="/settings/providers"
          className="inline-flex items-center text-sidebar-accent-foreground hover:underline dex-touch-row dex-touch:min-h-11"
          onClick={close}
        >
          Providers →
        </Link>
      </div>
    </>
  );

  const onOpenChange = (open: boolean) => {
    if (!open) close();
  };

  if (sheet)
    return (
      <Drawer open onOpenChange={onOpenChange}>
        <DrawerContent
          finalFocus={trigger}
          className="max-w-none"
          style={{ maxHeight: "calc(100dvh - 80px)" }}
        >
          {content}
        </DrawerContent>
      </Drawer>
    );

  return (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent
        showCloseButton={false}
        finalFocus={trigger}
        overlayClassName="bg-overlay-soft supports-backdrop-filter:backdrop-blur-none"
        style={{ left: anchor.left, bottom: Math.min(88, anchor.bottom) }}
        className="top-auto flex max-h-[calc(100dvh-96px)] w-[376px] origin-bottom-left translate-x-0 translate-y-0 flex-col gap-0 overflow-hidden rounded-2xl border border-border bg-popover p-0 shadow-pane ring-0 motion-reduce:animate-none"
      >
        {content}
      </DialogContent>
    </Dialog>
  );
}

function QuotaDemand({
  item,
  demand,
  request,
  tick,
}: {
  item: Item;
  demand?: Mode;
  request: (p: Provider, m: Mode) => void;
  tick: (now: number) => void;
}) {
  const { p, data, busy } = item;
  const client = useQueryClient();
  const [jitter] = useState(() => Math.random() * 30000);
  const key = p.generation;
  const run = useEffectEvent(request);
  useEffect(() => {
    const queryKey = ["cli-quota", p.id, key];

    return () => {
      client.removeQueries({ queryKey });
    };
  }, [client, key, p.id]);
  useEffect(() => {
    if (!demand) return;
    const queryKey = ["cli-quota", p.id, key];

    return () => {
      void client.cancelQueries({ queryKey, predicate: (q) => !manualReads.has(q) });
    };
  }, [client, demand, key, p.id]);
  useEffect(() => {
    if (!demand || busy) return;
    const now = Date.now();
    const due = data ? dueAt(data, demand === "current") : 0;

    if (!data || (demand !== "cached" && due <= now)) {
      run(p, demand);

      return;
    }

    if (demand === "cached" || !Number.isFinite(due)) return;
    const reset = data.windows.some((w) => Date.parse(w.resetsAt ?? "") === due);
    const timer = setTimeout(() => run(p, demand), due - now + (reset ? 0 : jitter));

    return () => clearTimeout(timer);
  }, [demand, busy, data, p, jitter]);
  useEffect(() => {
    if (!demand || !data) return;
    const now = Date.now();

    const timers = data.windows
      .map((w) => Date.parse(w.resetsAt ?? "") - now)
      .filter((ms) => ms > 0 && ms < 2147483647)
      .map((ms) => setTimeout(() => tick(Date.now()), ms));

    return () => timers.forEach(clearTimeout);
  }, [demand, data, tick]);

  return null;
}

function DualArc({ windows }: Pick<Summary, "windows">) {
  const arc = (value: number, start: number, length: number, r = 9) => {
    const circumference = 2 * Math.PI * r;

    return {
      strokeDasharray: `${(Math.max(0, Math.min(100, value)) / 100) * (length / 360) * circumference} ${circumference}`,
      strokeDashoffset: (-start / 360) * circumference,
    };
  };

  const colors = (w: Summary["windows"][number]) =>
    w.exhausted ? "text-red-solid" : w.low ? "text-orange-solid" : "text-foreground/75";

  return (
    <svg
      viewBox="0 0 24 24"
      className="size-6"
      role="img"
      aria-label="Quota usage ring"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
    >
      {windows.length > 1 ? (
        <>
          <circle
            cx="12"
            cy="12"
            r="9.5"
            className="text-foreground/20"
            transform="rotate(-90 12 12)"
            strokeDasharray={arc(100, 0, 360, 9.5).strokeDasharray}
            strokeLinecap="round"
          />
          <circle
            cx="12"
            cy="12"
            r="5"
            className="text-foreground/20"
            transform="rotate(-90 12 12)"
            strokeDasharray={arc(100, 0, 360, 5).strokeDasharray}
            strokeLinecap="round"
          />
          <circle
            cx="12"
            cy="12"
            r="9.5"
            className={colors(windows[0])}
            transform="rotate(-90 12 12)"
            strokeDasharray={arc(windows[0].value, 0, 360, 9.5).strokeDasharray}
            strokeLinecap="round"
          />
          <circle
            cx="12"
            cy="12"
            r="5"
            className={colors(windows[1])}
            transform="rotate(-90 12 12)"
            strokeDasharray={arc(windows[1].value, 0, 360, 5).strokeDasharray}
            strokeLinecap="round"
          />
        </>
      ) : windows.length ? (
        <circle
          cx="12"
          cy="12"
          r="9"
          className="text-foreground/20"
          strokeDasharray={arc(100, 0, 360).strokeDasharray}
          strokeLinecap="round"
        />
      ) : null}
      {windows.length === 1 ? (
        <circle
          cx="12"
          cy="12"
          r="9"
          className={colors(windows[0])}
          strokeDasharray={arc(windows[0].value, 0, 360).strokeDasharray}
          strokeLinecap="round"
        />
      ) : null}
      {windows.length <= 1 ? (
        <rect
          x="9.5"
          y="9.5"
          width="5"
          height="5"
          rx="1.2"
          transform="rotate(45 12 12)"
          className="fill-foreground/25"
          stroke="none"
        />
      ) : null}
    </svg>
  );
}

export function QuotaButton({
  compact = false,
  standalone = false,
}: {
  compact?: boolean;
  standalone?: boolean;
}) {
  const ctx = useContext(Quotas);
  const ref = useRef<HTMLButtonElement>(null);
  const present = !!ctx?.items.length;
  const observe = useRef(ctx?.setVisible);
  useLayoutEffect(() => {
    const el = ref.current;

    if (!present || !el) return;
    const report = observe.current;
    const resize = new ResizeObserver(() => report?.(el, el.offsetWidth > 0));
    resize.observe(el);

    return () => {
      resize.disconnect();
      report?.(el, false);
    };
  }, [present]);

  if (!ctx || !present) return null;
  const s = ctx.summary;

  const dot = s.severity ? (
    <span
      aria-hidden
      className={cn(
        "size-2 shrink-0 rounded-full",
        s.severity === "critical" ? "bg-red-solid" : "bg-orange-solid",
        compact && "absolute top-1.5 right-1.5",
      )}
    />
  ) : null;

  return (
    <Button
      type="button"
      variant="ghost"
      size="sm"
      ref={ref}
      title={s.label}
      aria-label={s.label}
      aria-haspopup="dialog"
      className={cn(
        "relative min-w-0 font-medium transition-colors",
        compact
          ? "size-9 justify-center rounded-lg border-0 p-0 text-muted-foreground hover:bg-accent/60 hover:text-foreground"
          : standalone
            ? "h-11 w-full justify-start gap-2.5 rounded-xl border border-border bg-popover px-3 text-sm text-foreground shadow-inset-card hover:bg-accent/60"
            : "h-9 w-full justify-start gap-2.5 rounded-lg border-0 px-2 text-sm text-muted-foreground hover:bg-accent/60 hover:text-foreground",
      )}
      onClick={(e) => ctx.open(e.currentTarget)}
    >
      {compact ? (
        <DualArc windows={s.windows} />
      ) : (
        <>
          <span className="flex w-7 shrink-0 items-center justify-center">
            {s.current ? (
              <ProviderLogo kind={s.kind} className="size-5 shrink-0" />
            ) : (
              <Gauge size={16} aria-hidden />
            )}
          </span>
          <span
            className={cn("min-w-0 flex-1 truncate text-left", s.current && !standalone && "text-foreground")}
          >
            {s.current ? s.name : "Quota"}
          </span>
          {s.current && (s.primaryWindow || dot) ? (
            <span className="flex shrink-0 items-center gap-1.5 whitespace-nowrap text-xs font-normal text-muted-foreground tabular-nums">
              {s.primaryWindow ? (
                <span className="dex-quota-summary">
                  {s.primaryWindow.label ? (
                    <span className="dex-quota-period">{s.primaryWindow.label} </span>
                  ) : null}
                  <span>{s.primaryWindow.text}</span>
                </span>
              ) : null}
              {dot}
            </span>
          ) : (
            dot
          )}
        </>
      )}
      {compact ? dot : null}
    </Button>
  );
}

export function ProviderQuota({ providerId, compact }: { providerId: string; compact?: boolean }) {
  const ctx = useContext(Quotas);
  const item = ctx?.items.find((i) => i.p.id === providerId);

  if (!ctx || !item) return null;

  return (
    <QuotaRow inline compact={compact} item={item} mode={ctx.summary.mode.toLowerCase()} now={ctx.now} />
  );
}

export function QuotaRow({
  item,
  mode,
  now,
  inline = false,
  compact = false,
}: {
  item: Item;
  mode: string;
  now: number;
  inline?: boolean;
  compact?: boolean;
}) {
  const { p, data, windows, status, busy, current, refresh, runnerName } = item;
  const name = p.name || p.id;
  const stale = hasOlderValues(item);
  const age = data?.checkedAt ? Math.max(0, now - data.checkedAt) : 0;
  const limited = data?.rateLimited;

  if (compact) {
    const ordered = windows.toSorted((a, b) => b.used - a.used || a.rank - b.rank);
    const primary = ["5h", "7d"].flatMap((period) => ordered.find((w) => w.period === period) ?? []);
    const visible = [...primary, ...ordered.filter((w) => !primary.includes(w))].slice(0, 2);
    const unavailable = status === "Unsupported" || status === "No windows";
    const problem = limited ? "Rate limited" : unavailable ? "Quota unavailable" : status;

    return (
      <span className="grid gap-1 text-xs font-normal whitespace-normal text-muted-foreground tabular-nums">
        {problem && <span className={cn(item.severity && "font-medium text-red")}>{problem}</span>}
        {visible.map((w) => (
          <span key={w.key} className="grid min-w-0 gap-0.5">
            <span className="flex flex-wrap items-baseline gap-x-2">
              <span className="min-w-0 flex-1 truncate" title={w.label}>
                {w.period && w.period !== w.label ? `${w.period} · ${w.label}` : w.label}
              </span>
              <strong
                className={cn(
                  "font-medium text-foreground",
                  w.low && "text-orange",
                  w.exhausted && "text-red",
                )}
              >
                {stale ? "≈" : ""}
                {w.text} {mode}
              </strong>
              {Number.isFinite(w.reset) && (
                <time title={new Date(w.reset).toLocaleString()} dateTime={new Date(w.reset).toISOString()}>
                  {w.expired ? "Reset passed" : `Resets in ${untilText(w.reset - now)}`}
                </time>
              )}
            </span>
            <QuotaMeter window={w} name={name} mode={mode} older={stale} compact />
          </span>
        ))}
        {windows.length > visible.length && <span>+{windows.length - visible.length} more limits</span>}
      </span>
    );
  }

  const message =
    status === "Unsupported"
      ? "This CLI does not report quota."
      : status === "No windows"
        ? "The CLI reported no usage windows."
        : status === "Rate limited"
          ? ""
          : status;

  return (
    <section aria-label={name + " quota"} className="min-w-0 text-xs [overflow-wrap:anywhere]">
      <InsetCard>
        <div className="px-3 py-2.5">
          <div className="flex min-h-8 flex-wrap items-center gap-x-1.5">
            <ProviderLogo kind={providerKind(p)} className="size-5 shrink-0" />
            <h4 className="min-w-0 flex-1 text-sm font-bold">
              {inline ? (windows.length ? `Quota ${mode}` : "Quota") : name}
            </h4>
            {current && !inline && <StatusBadge status="in_progress" label="Active" dot={false} size="sm" />}
            {limited && (
              <StatusBadge status="failed" label="Limited" title="Rate limited" dot={false} size="sm" />
            )}
            <RefreshQuota label={"Refresh " + name + " quota"} busy={busy} onClick={refresh} />
          </div>
          <div className="text-muted-foreground tabular-nums">
            <span title={p.runnerId || undefined}>
              {runnerName || (p.runnerId && p.runnerId !== "local" ? p.runnerId.slice(0, 8) : "Local")}
            </span>
            {data?.plan ? " · " + data.plan : ""}
            {data?.checkedAt ? (
              <time
                dateTime={new Date(data.checkedAt).toISOString()}
                title={new Date(data.checkedAt).toLocaleString()}
              >
                {" · Updated " + (age < 60000 ? "just now" : untilText(age) + " ago")}
              </time>
            ) : null}
          </div>
          {(message || p.error || data?.problem) && (
            <div
              className={cn("pt-1.5", item.severity === "critical" ? "text-red" : "text-muted-foreground")}
            >
              {message && <p role="status">{message}</p>}
              {(p.error || data?.problem) && <p role="alert">{p.error || data?.problem}</p>}
            </div>
          )}
        </div>
        {windows.length > 0 && (
          <div className="divide-y divide-border border-t border-border">
            {windows.map((w) => {
              const older = w.expired || stale;

              return (
                <div key={w.key} className="px-3 py-2 tabular-nums">
                  <div className="flex items-start gap-1.5 text-sm leading-tight">
                    <span className="min-w-0 flex-1 font-medium">{w.label}</span>
                    {w.period && w.period !== w.label && (
                      <span className="shrink-0 whitespace-nowrap rounded-sm bg-muted px-1 font-mono text-xs leading-5 text-muted-foreground">
                        {w.period}
                      </span>
                    )}
                    <span
                      className="shrink-0 whitespace-nowrap text-xs leading-5 text-muted-foreground"
                      title={Number.isFinite(w.reset) ? new Date(w.reset).toLocaleString() : undefined}
                    >
                      {Number.isFinite(w.reset)
                        ? w.expired
                          ? "Reset"
                          : inline
                            ? `Resets in ${untilText(w.reset - now)}`
                            : untilText(w.reset - now)
                        : "No reset"}
                    </span>
                    <b
                      className={cn(
                        "min-w-11 shrink-0 text-right",
                        w.exhausted ? "text-red" : w.low && "text-orange",
                      )}
                    >
                      {older ? "≈" : ""}
                      {w.text}
                    </b>
                  </div>
                  <QuotaMeter window={w} name={data?.plan || name} mode={mode} older={older} />
                </div>
              );
            })}
          </div>
        )}
      </InsetCard>
    </section>
  );
}

function QuotaMeter({
  window: w,
  name,
  mode,
  older,
  compact = false,
}: {
  window: Item["windows"][number];
  name: string;
  mode: string;
  older: boolean;
  compact?: boolean;
}) {
  return (
    <span
      role="meter"
      aria-hidden={compact || undefined}
      aria-label={name + " " + w.label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={w.value}
      aria-valuetext={w.text + " " + mode + (older ? ", older value" : "")}
      className={cn(
        "block overflow-hidden rounded-full bg-foreground/10",
        compact ? "mt-1 h-1" : "mt-1.5 h-1.5",
      )}
    >
      <span
        className={cn(
          "block h-full rounded-full",
          w.value > 0 && "min-w-1.5",
          w.exhausted
            ? "bg-red-solid"
            : w.low
              ? "bg-orange-solid"
              : older
                ? "bg-muted-foreground"
                : "bg-primary",
        )}
        style={{ width: w.value + "%" }}
      />
    </span>
  );
}
