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
import { Gauge, TriangleAlert, RefreshCw, X } from "lucide-react";
import { getSettingsOptions } from "../api/generated/@tanstack/react-query.gen";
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
import {
  type QuotaSummary as Summary,
  isEmbeddedNativeWeb,
  postNativeHost,
  useNativeBackOverlay,
} from "../lib/native-host";
import { cn } from "../lib/utils";
import { Dialog, DialogContent, DialogTitle } from "./ui/dialog";
import { Drawer, DrawerContent, DrawerTitle } from "./ui/drawer";
import { Button } from "./ui/button";

type Item = {
  p: Provider;
  current: boolean;
  data?: Snapshot;
  windows: ReturnType<typeof readings>;
  status: string;
  warning: boolean;
  busy: boolean;
  refresh?: () => void;
};

// Observer updates replace query options. The query itself survives until its registration changes.
const manualReads = new WeakSet<Query>();

export const PhoneQuota = createContext(false);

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

type ProviderKind = "codex" | "claude" | "antigravity" | "unknown";

function providerKind(provider?: Pick<Provider, "id" | "name" | "args">): ProviderKind {
  const value = [provider?.id, provider?.name, provider?.args].filter(Boolean).join(" ").toLowerCase();

  if (value.includes("codex") || value.includes("openai")) return "codex";

  if (value.includes("claude") || value.includes("anthropic")) return "claude";

  if (value.includes("antigravity") || value.includes("gemini")) return "antigravity";

  return "unknown";
}

function summaryFor(items: Item[], mode: string): Summary {
  const current = items.find((i) => i.current);
  const others = items.filter((i) => !i.current && i.warning).length;
  const name = current?.p.name || current?.p.id || "CLI quota";
  const hidden = current?.windows.slice(2) ?? [];
  const extra = hidden.length ? "+" + hidden.length + (hidden.some((w) => w.low) ? "!" : "") : "";
  const status = current?.status ?? items.length + " CLI";

  const windows = (current?.windows ?? []).map(({ label, value, low, expired }) => ({
    label,
    text: expired ? "Expired" : `${Math.round(value)}%`,
    value: expired ? 0 : value,
    low,
  }));

  const label = [
    "CLI quota",
    current ? name : "",
    mode,
    status,
    ...windows.map((w) => w.label + " " + w.text + (w.low ? " low" : "")),
    others + " other CLI need attention",
  ]
    .filter(Boolean)
    .join(", ");

  return {
    current: !!current,
    name,
    mode,
    extra,
    status,
    label,
    others,
    warning: !!current?.warning,
    windows: windows.slice(0, 2),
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

export function QuotaScope({ children, canvas = true }: { children: ReactNode; canvas?: boolean }) {
  const settings = useQuery(getSettingsOptions());
  const location = useRouterState({ select: (s) => s.location });
  const [id, setId] = useState<string>();
  const [remaining, setRemaining] = useState(false);
  const [open, setOpen] = useState(false);
  const [phone, setPhone] = useState(false);
  const [hostVisible, setHostVisible] = useState(false);
  const [visible, setVisible] = useState<Set<HTMLElement>>(() => new Set());
  const trigger = useRef<HTMLElement | null>(null);
  const [lastTick, setNow] = useState(Date.now);
  const now = Math.max(lastTick, useNow());
  const client = useQueryClient();
  const foreground = useForeground() && canvas;
  const entry = hostVisible || visible.size > 0;
  const all = open || location.pathname === "/settings/providers";
  const providers = settings.data?.providers.filter((p) => p.api === "oar") ?? [];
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
      warning: !!status || windows.some((w) => w.low),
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
  const embedded = isEmbeddedNativeWeb();
  useEffect(() => {
    if (!embedded) return;

    const show = (event: Event) => {
      const state = event instanceof CustomEvent ? event.detail : false;
      setHostVisible(state === true);
      setPhone(state === "phone");
    };

    const expand = () => {
      trigger.current = null;
      setOpen(true);
    };

    window.addEventListener("dex-native-quota-visible", show);
    window.addEventListener("dex-native-quota-open", expand);

    return () => {
      window.removeEventListener("dex-native-quota-visible", show);
      window.removeEventListener("dex-native-quota-open", expand);
    };
  }, [embedded]);

  const reported = useRef("");
  useEffect(() => {
    if (!embedded || !canvas || !settings.data) {
      reported.current = "";

      return;
    }

    const message = {
      op: "embeddedQuota",
      route: location.href,
      quota: providers.length ? summary : null,
    } as const;

    const signature = JSON.stringify(message);

    if (reported.current === signature) return;

    // Report after the shell confirms the route.
    const frame = requestAnimationFrame(() => {
      postNativeHost(message);
      reported.current = signature;
    });

    return () => cancelAnimationFrame(frame);
  }, [embedded, canvas, settings.data, location.href, providers.length, summary]);

  if (open && settings.data && !providers.length) setOpen(false);

  function close() {
    setOpen(false);

    if (embedded && !trigger.current) postNativeHost({ op: "quotaClosed" });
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
        <PhoneQuota.Provider value={phone}>{children}</PhoneQuota.Provider>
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

const refreshStyle = "rounded-lg bg-transparent px-2 text-xs max-sm:min-h-11 dex-touch:min-h-11";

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
      <div className="flex h-14 shrink-0 items-center gap-1.5 pl-4 pr-2.5">
        <Title className="flex-1 text-sm font-bold">CLI quota</Title>
        <Button
          variant="outline"
          className={refreshStyle}
          size="sm"
          disabled={!items.some((i) => i.refresh)}
          onClick={() => items.forEach((i) => i.refresh?.())}
        >
          Refresh all
        </Button>
        <Button
          variant="ghost"
          size="icon-sm"
          className="max-sm:size-11 dex-touch:size-11"
          aria-label="Close"
          onClick={close}
        >
          <X />
        </Button>
      </div>
      <div
        role="group"
        aria-label="Quota display"
        className="mx-3.5 mb-3 flex shrink-0 rounded-xl bg-foreground/5 p-0.75"
      >
        {["Used", "Remaining"].map((m) => (
          <Button
            key={m}
            variant="ghost"
            size="sm"
            aria-pressed={mode === m}
            onClick={() => setRemaining(m === "Remaining")}
            className="h-7.5 flex-1 rounded-lg text-muted-foreground aria-pressed:bg-card aria-pressed:font-semibold aria-pressed:text-foreground aria-pressed:shadow-sm max-sm:min-h-11 dex-touch:min-h-11"
          >
            {m}
          </Button>
        ))}
      </div>
      <div className="min-h-0 overflow-y-auto overscroll-contain">
        {items
          .toSorted((a, b) => Number(b.current) - Number(a.current))
          .map((i) => (
            <QuotaRow key={i.p.id} item={i} mode={mode.toLowerCase()} now={now} />
          ))}
      </div>
      <div className="flex shrink-0 items-center gap-2 border-t border-border bg-foreground/5 px-4 pt-2.5 pb-2.75 text-xs text-muted-foreground">
        <span aria-live="polite" className="flex-1">
          {busy
            ? "Checking " + busy + " of " + items.length
            : items.length + " CLI · " + mode + " · ≈ older value"}
        </span>
        <Link to="/settings/providers" className="hover:underline" onClick={close}>
          Providers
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
        <DrawerContent finalFocus={trigger} style={{ maxWidth: 390, maxHeight: "calc(100dvh - 80px)" }}>
          {content}
        </DrawerContent>
      </Drawer>
    );

  return (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent
        showCloseButton={false}
        finalFocus={trigger}
        overlayClassName="bg-foreground/3 supports-backdrop-filter:backdrop-blur-none"
        style={{ left: anchor.left, bottom: Math.min(88, anchor.bottom) }}
        className="top-auto flex max-h-[calc(100dvh-96px)] w-[374px] origin-bottom-left translate-x-0 translate-y-0 flex-col gap-0 overflow-hidden rounded-2xl border border-border bg-card p-0 shadow-raised ring-0 motion-reduce:animate-none"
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

function ProviderLogo({ kind, className }: { kind: ProviderKind; className?: string }) {
  if (kind === "unknown") return <Gauge className={className} aria-hidden="true" />;

  return (
    <svg
      viewBox="0 0 24 24"
      className={cn("size-4 shrink-0", className)}
      aria-hidden="true"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      {kind === "codex" ? (
        <>
          <path d="M12 3.5 19.4 7.8v8.4L12 20.5 4.6 16.2V7.8z" />
          <path d="m8.2 9.8 3.8 2.2 3.8-2.2M12 12v5" />
        </>
      ) : null}
      {kind === "claude" ? (
        <>
          <path d="m12 2.8 1.9 6.1 6.1 1.9-6.1 1.9-1.9 6.1-1.9-6.1L4 10.8l6.1-1.9z" />
          <path d="m12 5.5.8 4.5 4.5.8-4.5.8-.8 4.5-.8-4.5-4.5-.8 4.5-.8z" />
        </>
      ) : null}
      {kind === "antigravity" ? (
        <>
          <path d="m12 3 1.7 7.3L21 12l-7.3 1.7L12 21l-1.7-7.3L3 12l7.3-1.7z" />
        </>
      ) : null}
    </svg>
  );
}

function DualArc({ windows, warning, status }: Pick<Summary, "windows" | "warning" | "status">) {
  const error = status === "Check failed" || status === "Expired";

  const arc = (value: number, start: number, length: number) => {
    const r = 9;
    const circumference = 2 * Math.PI * r;

    return {
      strokeDasharray: `${(Math.max(0, Math.min(100, value)) / 100) * (length / 360) * circumference} ${circumference}`,
      strokeDashoffset: (-start / 360) * circumference,
    };
  };

  const colors = (low: boolean) =>
    error ? "text-red-solid" : low ? "text-orange-solid" : "text-foreground/75";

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
            r="9"
            className="text-foreground/20"
            transform="rotate(-145 12 12)"
            strokeDasharray={arc(100, 0, 110).strokeDasharray}
            strokeLinecap="round"
          />
          <circle
            cx="12"
            cy="12"
            r="9"
            className="text-foreground/20"
            transform="rotate(-5 12 12)"
            strokeDasharray={arc(100, 0, 190).strokeDasharray}
            strokeLinecap="round"
          />
          <circle
            cx="12"
            cy="12"
            r="9"
            className={colors(windows[0].low)}
            transform="rotate(-145 12 12)"
            strokeDasharray={arc(windows[0].value, 0, 110).strokeDasharray}
            strokeLinecap="round"
          />
          <circle
            cx="12"
            cy="12"
            r="9"
            className={colors(windows[1].low)}
            transform="rotate(-5 12 12)"
            strokeDasharray={arc(windows[1].value, 0, 190).strokeDasharray}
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
          className={colors(windows[0].low)}
          strokeDasharray={arc(windows[0].value, 0, 360).strokeDasharray}
          strokeLinecap="round"
        />
      ) : null}
      <rect
        x="9.5"
        y="9.5"
        width="5"
        height="5"
        rx="1.2"
        transform="rotate(45 12 12)"
        className={error ? "fill-red-solid" : warning ? "fill-orange-solid" : "fill-foreground/25"}
        stroke="none"
      />
    </svg>
  );
}

export function QuotaButton({ compact = false }: { compact?: boolean }) {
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

  const flag = s.others ? (
    <span className="flex items-center gap-0.5 font-semibold text-orange">
      <TriangleAlert size={13} />
      {s.others}
    </span>
  ) : null;

  const stale = s.status === "Check failed" || s.status === "Expired";

  return (
    <button
      type="button"
      ref={ref}
      title={s.label}
      aria-label={s.label}
      aria-haspopup="dialog"
      className={cn(
        "relative flex shrink-0 items-center gap-2 rounded-lg bg-foreground/5 text-left text-xs hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring dex-touch:bg-card dex-touch:text-dex-body",
        compact ? "size-9 justify-center" : "@container h-14 w-full",
      )}
      onClick={(e) => ctx.open(e.currentTarget)}
    >
      {compact ? (
        <>
          <DualArc windows={s.windows} warning={s.warning} status={s.status} />
          {s.others ? (
            <span className="absolute right-1.5 top-1.5 size-1.5 rounded-full bg-orange-solid" />
          ) : null}
        </>
      ) : !s.current ? (
        <span className="flex w-full items-center gap-2 px-2 text-sm">
          <Gauge size={16} />
          <b className="flex-1">CLI quota</b>
          {s.status}
          {flag}
        </span>
      ) : (
        <span className="flex w-full items-center gap-1 px-1 tabular-nums @min-[210px]:gap-2 @min-[210px]:px-2.25">
          <span
            className={cn(
              "grid min-w-0 flex-1 grid-cols-1 gap-0.75",
              s.others > 0 && s.mode === "Remaining" && "@min-[210px]:min-w-[90px]",
            )}
          >
            <span className="flex min-w-0 items-center gap-1 font-bold @min-[210px]:text-sm">
              <ProviderLogo kind={s.kind} className="size-5" />
              <span className="hidden min-w-0 truncate @min-[230px]:block" title={s.name}>
                {s.name}
              </span>
              {s.extra ? <span className={s.extra.endsWith("!") ? "text-orange" : ""}>{s.extra}</span> : null}
              {s.status && s.windows.length ? (
                <span className="text-xs text-orange" title={s.status}>
                  !
                </span>
              ) : null}
            </span>
            <span className="flex items-center gap-0.5 tracking-tight text-muted-foreground">
              <span className="truncate">{s.mode}</span>
              {flag}
            </span>
          </span>
          {s.windows.length ? (
            <span className="grid min-w-0 gap-0.75 @min-[210px]:flex-[1.75]">
              {s.windows.map((w) => (
                <span
                  key={w.label}
                  className="grid grid-cols-[44px_minmax(38px,auto)] items-center gap-px @min-[210px]:grid-cols-[46px_1fr_minmax(38px,auto)] @min-[210px]:gap-1.25"
                >
                  <span className="truncate text-muted-foreground">{w.label}</span>
                  <span className="hidden h-1 overflow-hidden rounded-full bg-foreground/10 @min-[210px]:block">
                    <span
                      className={cn(
                        "block h-full rounded-full",
                        w.low ? "bg-orange-solid" : stale ? "bg-muted-foreground" : "bg-foreground/70",
                      )}
                      style={{ width: w.value + "%" }}
                    />
                  </span>
                  <b className={cn("text-right", w.low && "text-orange")}>
                    {stale && w.text !== "Expired" ? "≈" : ""}
                    {w.text}
                  </b>
                </span>
              ))}
            </span>
          ) : (
            <b className={cn(s.warning && "text-orange")}>{s.status}</b>
          )}
        </span>
      )}
    </button>
  );
}

export function ProviderQuota({ providerId }: { providerId: string }) {
  const ctx = useContext(Quotas);
  const item = ctx?.items.find((i) => i.p.id === providerId);

  if (!ctx || !item) return null;

  return <QuotaRow inline item={item} mode={ctx.summary.mode.toLowerCase()} now={ctx.now} />;
}

export function QuotaRow({
  item,
  mode,
  now,
  inline = false,
}: {
  item: Item;
  mode: string;
  now: number;
  inline?: boolean;
}) {
  const { p, data, windows, status, busy, current, refresh } = item;
  const name = p.name || p.id;
  const stale = status === "Check failed" || status === "Expired";
  const age = data?.checkedAt ? Math.max(0, now - data.checkedAt) : 0;

  return (
    <section
      aria-label={name + " quota"}
      className="border-t border-border px-4 py-3.5 text-xs [overflow-wrap:anywhere]"
    >
      <div className="flex items-center gap-2">
        <h4 className="text-sm font-bold">{inline ? "Quota" : name}</h4>
        <span className="flex-1 text-muted-foreground" title={p.id}>
          {!inline && current ? "Current · " : ""}
          {p.runnerId || "Local"}
          {data?.plan ? " · " + data.plan : ""}
        </span>
        <Button
          className={refreshStyle}
          size="sm"
          variant="outline"
          aria-label={"Refresh " + name + " quota"}
          disabled={!refresh}
          onClick={refresh}
        >
          <RefreshCw className={busy ? "motion-safe:animate-spin" : ""} />
          {busy ? "Checking…" : "Refresh"}
        </Button>
      </div>
      <div role="status" className={status && item.warning ? "text-orange" : "text-muted-foreground"}>
        <span>
          {status === "Unsupported"
            ? "This CLI does not report quota."
            : status === "No windows"
              ? "The CLI reported no usage windows."
              : status}
        </span>
        {data?.rateLimited && status !== "Rate limited" ? " · Rate limited" : ""}
        {data?.checkedAt ? (
          <time
            dateTime={new Date(data.checkedAt).toISOString()}
            title={new Date(data.checkedAt).toLocaleString()}
          >
            {status ? " · " : ""}
            {data.failedAt ? "Last success" : "Updated"} {age < 60000 ? "just now" : untilText(age) + " ago"}
          </time>
        ) : null}
      </div>
      {p.error || data?.problem ? (
        <p role="alert" className="text-red">
          {p.error || data?.problem}
        </p>
      ) : null}
      {windows.map((w) => (
        <div key={w.label} className="mt-3 tabular-nums">
          <div className="flex items-center gap-1.5 text-sm leading-4.5">
            <span>{w.label}</span>
            <span
              className="flex-1 text-right text-xs text-muted-foreground"
              title={Number.isFinite(w.reset) ? new Date(w.reset).toLocaleString() : undefined}
            >
              {Number.isFinite(w.reset)
                ? w.expired
                  ? "Reset"
                  : "Resets in " + untilText(w.reset - now)
                : "Reset unknown"}
            </span>
            {!w.expired ? <span className="text-xs capitalize text-muted-foreground">{mode}</span> : null}
            <b className={cn("min-w-12 text-right", w.low && "text-orange")}>
              {stale && !w.expired ? "≈" : ""}
              {w.text}
            </b>
          </div>
          {!w.expired ? (
            <div
              role="meter"
              aria-label={(data?.plan || name) + " " + w.label}
              aria-valuemin={0}
              aria-valuemax={100}
              aria-valuenow={w.value}
              aria-valuetext={w.text + " " + mode}
              className="mt-1.5 h-1.25 overflow-hidden rounded-full bg-foreground/10"
            >
              <div
                className={cn(
                  "h-full rounded-full",
                  w.low ? "bg-orange-solid" : stale ? "bg-muted-foreground" : "bg-foreground/70",
                )}
                style={{ width: w.value + "%" }}
              />
            </div>
          ) : null}
        </div>
      ))}
    </section>
  );
}
