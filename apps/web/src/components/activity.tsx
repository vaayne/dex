import { z } from "zod";
import { useRef, useState, type KeyboardEvent } from "react";
import { Link, useRouterState } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Activity as Pulse, Check, ChevronDown, ChevronRight, LoaderCircle, X } from "lucide-react";
import { listBotsOptions } from "../api/generated/@tanstack/react-query.gen";
import { markSessionSeen } from "../api/generated/sdk.gen";
import { activity, type LiveSessionRow, type RecentRow } from "../lib/activity";
import { boardAttentionOptions } from "../lib/board-attention";
import { useNow } from "../lib/clock";
import { useNativeBackOverlay } from "../lib/native-host";
import { sessionKey, updateRecents, useRecentSessions } from "../lib/recent-sessions";
import { sessionStateName } from "../lib/sessions";
import { cn } from "../lib/utils";
import { BotAvatar } from "./bot-avatar";
import { Failure, Loading } from "./feedback";
import { Button } from "./ui/button";
import { Drawer, DrawerContent, DrawerTitle } from "./ui/drawer";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";
import { queryClient } from "../lib/queries";

const expandStorageKey = "dex-sidebar-sessions-expand";

type ExpandPrefs = { running: boolean; recent: boolean };

const expandPrefsSchema = z.object({
  running: z.boolean().catch(false),
  recent: z.boolean().catch(false),
});

function readExpandPrefs(): ExpandPrefs {
  try {
    const raw = localStorage.getItem(expandStorageKey);

    if (!raw) return { running: false, recent: false };
    const parsed = expandPrefsSchema.safeParse(JSON.parse(raw));

    if (parsed.success) return parsed.data;
  } catch {
    // Ignore corrupt localStorage entries.
  }

  return { running: false, recent: false };
}

function writeExpandPrefs(prefs: ExpandPrefs) {
  try {
    localStorage.setItem(expandStorageKey, JSON.stringify(prefs));
  } catch {
    // Ignore storage quota errors.
  }
}

const rowClass = "group/row relative flex items-center rounded-md transition-colors hover:bg-accent";

const activeRowClass = "bg-card text-foreground shadow-[0_0_0_1px_var(--border)]";

const desktopActionClass =
  "absolute right-1 size-7 shrink-0 opacity-0 transition-opacity group-hover/row:opacity-100 group-focus-within/row:opacity-100 focus-visible:opacity-100";

export function LiveSessionsList({
  variant,
  mobileDrawer = false,
  onNavigate,
}: {
  variant: "sidebar" | "overlay";
  mobileDrawer?: boolean;
  onNavigate?: () => void;
}) {
  const board = useQuery(boardAttentionOptions());
  const bots = useQuery(listBotsOptions());
  const now = useNow();
  const visits = useRecentSessions();
  const path = useRouterState({ select: (state) => state.location.pathname });
  const match = /^\/b\/([^/]+)\/s\/(\d+)\/?$/.exec(path);

  const { needs, running, unreadDone, recent } = activity(
    board.data,
    now,
    visits,
    (match && `${match[1]}:${match[2]}`) || undefined,
  );

  const [needsExpanded, setNeedsExpanded] = useState(true);
  const [prevNeedsCount, setPrevNeedsCount] = useState(needs.length);

  // Auto-expand Needs you whenever new items arrive from zero.
  if (prevNeedsCount !== needs.length) {
    setPrevNeedsCount(needs.length);

    if (needs.length > 0 && prevNeedsCount === 0) setNeedsExpanded(true);
  }

  const [sidebarPrefs, setSidebarPrefs] = useState<ExpandPrefs>(() =>
    variant === "sidebar" ? readExpandPrefs() : { running: true, recent: true },
  );

  const [overlayPrefs, setOverlayPrefs] = useState<ExpandPrefs>({ running: true, recent: true });
  const prefs = variant === "sidebar" ? sidebarPrefs : overlayPrefs;

  function toggleGroup(group: "running" | "recent") {
    if (variant === "sidebar") {
      setSidebarPrefs((prev) => {
        const next = { ...prev, [group]: !prev[group] };
        writeExpandPrefs(next);

        return next;
      });
    } else {
      setOverlayPrefs((prev) => ({ ...prev, [group]: !prev[group] }));
    }
  }

  const seen = useMutation({
    mutationFn: async (rows: { botId: string; id: number }[]) => {
      const results = await Promise.allSettled(
        rows.map(({ botId, id }) => markSessionSeen({ path: { botId, sessionId: id }, throwOnError: true })),
      );

      const failed = results.find((result) => result.status === "rejected");

      if (failed) throw failed.reason;
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: boardAttentionOptions().queryKey }),
  });

  function moveFocus(event: KeyboardEvent<HTMLDivElement>) {
    if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
    const rows = Array.from(event.currentTarget.querySelectorAll<HTMLElement>("[data-activity-row]"));

    if (!rows.length) return;
    event.preventDefault();
    const index = rows.findIndex((row) => row === document.activeElement);
    rows[index < 0 ? 0 : (index + (event.key === "ArrowDown" ? 1 : -1) + rows.length) % rows.length]?.focus();
  }

  function botName(botId: string) {
    return bots.data?.bots.find((item) => item.id === botId)?.name ?? botId;
  }

  const touchLayout = variant === "overlay" || mobileDrawer;

  const rowLinkClass = cn(
    "flex min-w-0 flex-1 items-center gap-2 rounded-md px-2 focus-visible:outline-ring",
    touchLayout ? "min-h-11 py-1.5 text-sm" : "min-h-8 py-1 text-xs",
  );

  const actionClass = touchLayout
    ? mobileDrawer
      ? "size-11 shrink-0"
      : "size-11 shrink-0 sm:size-8"
    : desktopActionClass;

  function botMeta(botId: string, suffix?: string) {
    const bot = bots.data?.bots.find((item) => item.id === botId);

    return (
      <span className="flex min-w-0 items-center gap-1 text-xs text-muted-foreground">
        <BotAvatar bot={bot ?? { id: botId, name: botId }} className="size-3.5 shrink-0 rounded-sm text-xs" />
        <span className={cn("truncate", suffix ? "max-w-1/2 shrink-0" : "min-w-0")}>
          {bot?.name ?? botId}
        </span>
        {suffix ? (
          <>
            <span className="shrink-0" aria-hidden>
              ·
            </span>
            <span className="min-w-0 flex-1 truncate">{suffix}</span>
          </>
        ) : null}
      </span>
    );
  }

  function renderSessionRow(
    row: LiveSessionRow,
    options: { group: "needs" | "running" | "recent"; showMarkRead: boolean; disambiguator?: string },
  ) {
    const { group, showMarkRead, disambiguator } = options;
    const title = row.main ? "Main" : row.title.trim() || `Session #${row.id}`;
    const params = { botId: row.botId, sessionId: String(row.id) };

    const rowHref = row.main
      ? ({ to: "/b/$botId", params: { botId: row.botId } } as const)
      : ({ to: "/b/$botId/s/$sessionId", params } as const);

    const active = row.main ? path === `/b/${row.botId}` : path === `/b/${row.botId}/s/${row.id}`;
    const emphasize = group === "needs" || (showMarkRead && row.unread);
    const hasOverlayAction = !touchLayout && showMarkRead && row.unread;

    return (
      <div key={sessionKey(row)} className={cn(rowClass, active && activeRowClass)}>
        <Link
          {...rowHref}
          data-activity-row
          aria-current={active ? "page" : undefined}
          aria-label={`${title}, ${sessionStateName[row.state]} · ${botName(row.botId)}`}
          onClick={onNavigate}
          className={rowLinkClass}
        >
          <span className="flex min-w-0 flex-1 flex-col">
            <span className={cn("truncate text-foreground", emphasize && "font-semibold")}>{title}</span>
            {botMeta(row.botId, group === "recent" ? disambiguator : row.parentTitle)}
          </span>
          <span
            className={cn(
              "flex shrink-0 items-center gap-1.5 text-xs tabular-nums",
              hasOverlayAction &&
                "transition-opacity group-hover/row:opacity-0 group-focus-within/row:opacity-0",
            )}
          >
            {group === "needs" ? (
              <span
                className={cn(
                  row.state === "failed"
                    ? "text-red"
                    : row.state === "offline"
                      ? "text-muted-foreground"
                      : "text-orange",
                )}
              >
                {row.text}
              </span>
            ) : group === "running" ? (
              row.text ? (
                <span className="text-muted-foreground">{row.text}</span>
              ) : (
                <LoaderCircle className="size-3 shrink-0 text-primary motion-safe:animate-spin" aria-hidden />
              )
            ) : (
              <>
                <span className="text-muted-foreground">{row.text}</span>
                <span className="size-1.5 shrink-0 rounded-full bg-green" aria-hidden />
              </>
            )}
          </span>
        </Link>
        {showMarkRead && row.unread ? (
          <Button
            variant="ghost"
            size="icon-sm"
            className={actionClass}
            aria-label={`Mark ${title} as read`}
            title="Mark as read"
            disabled={seen.isPending}
            onClick={() => seen.mutate([row])}
          >
            <Check className="size-3.5" aria-hidden />
          </Button>
        ) : null}
      </div>
    );
  }

  function renderRecentRow(row: RecentRow) {
    const active = path === `/b/${row.botId}/s/${row.id}`;

    return (
      <div key={sessionKey(row)} className={cn(rowClass, active && activeRowClass)}>
        <Link
          to="/b/$botId/s/$sessionId"
          params={{ botId: row.botId, sessionId: String(row.id) }}
          data-activity-row
          aria-current={active ? "page" : undefined}
          onClick={onNavigate}
          className={cn(rowLinkClass, !touchLayout && "group-hover/row:pr-9 group-focus-within/row:pr-9")}
        >
          <span className="flex min-w-0 flex-1 flex-col">
            <span className="truncate text-foreground">{row.title}</span>
            {botMeta(row.botId, row.disambiguator)}
          </span>
        </Link>
        <Button
          variant="ghost"
          size="icon-sm"
          className={actionClass}
          aria-label={`Remove ${row.title} from Recent`}
          title="Remove"
          onClick={() => updateRecents({ remove: sessionKey(row) })}
        >
          <X className="size-3.5" aria-hidden />
        </Button>
      </div>
    );
  }

  const groupBtnClass =
    "flex w-full items-center gap-1.5 rounded-md px-2 py-1 text-xs font-medium text-muted-foreground hover:bg-accent hover:text-foreground";

  const hasRecentContent = unreadDone.length > 0 || recent.length > 0;

  return (
    <div onKeyDown={moveFocus} className="flex flex-col gap-1">
      {board.isError ? (
        <div className="px-2 py-1">
          <Failure title="Could not load sessions" error={board.error} retry={() => void board.refetch()} />
        </div>
      ) : board.isPending && variant === "overlay" ? (
        <div className="px-2 py-2">
          <Loading label="Loading sessions" />
        </div>
      ) : null}
      {seen.isError ? (
        <div className="px-2 py-1">
          <Failure title="Could not mark sessions as read" error={seen.error} />
        </div>
      ) : null}

      {/* 1. Needs you: only rendered when > 0, auto-expanded */}
      {needs.length > 0 ? (
        <section aria-label="Needs you" className="flex flex-col gap-0.5">
          <button
            type="button"
            aria-expanded={needsExpanded}
            onClick={() => setNeedsExpanded((prev) => !prev)}
            className={groupBtnClass}
          >
            {needsExpanded ? (
              <ChevronDown className="size-3.5 shrink-0" aria-hidden />
            ) : (
              <ChevronRight className="size-3.5 shrink-0" aria-hidden />
            )}
            <span className="size-1.5 shrink-0 rounded-full bg-orange" aria-hidden />
            <span className="text-foreground">Needs you</span>
            <span className="ml-auto rounded-full bg-orange-tint px-1.5 font-mono text-xs text-orange tabular-nums">
              {needs.length}
            </span>
          </button>
          {needsExpanded ? (
            <div className="flex flex-col gap-0.5">
              {needs.map((row) => renderSessionRow(row, { group: "needs", showMarkRead: true }))}
            </div>
          ) : null}
        </section>
      ) : null}

      {/* 2. Running: only rendered when > 0, collapsed by default in sidebar */}
      {running.length > 0 ? (
        <section aria-label="Running" className="flex flex-col gap-0.5">
          <button
            type="button"
            aria-expanded={prefs.running}
            onClick={() => toggleGroup("running")}
            className={groupBtnClass}
          >
            {prefs.running ? (
              <ChevronDown className="size-3.5 shrink-0" aria-hidden />
            ) : (
              <ChevronRight className="size-3.5 shrink-0" aria-hidden />
            )}
            <span
              className="size-1.5 shrink-0 rounded-full bg-primary motion-safe:animate-pulse"
              aria-hidden
            />
            <span>Running</span>
            <span className="ml-auto rounded-full bg-muted px-1.5 font-mono text-xs text-muted-foreground tabular-nums">
              {running.length}
            </span>
          </button>
          {prefs.running ? (
            <div className="flex flex-col gap-0.5">
              {running.map((row) => renderSessionRow(row, { group: "running", showMarkRead: false }))}
            </div>
          ) : null}
        </section>
      ) : null}

      {/* 3. Recent: always present, collapsed by default in sidebar */}
      <section aria-label="Recent" className="flex flex-col gap-0.5">
        <div className="flex items-center gap-1">
          <button
            type="button"
            aria-expanded={prefs.recent}
            onClick={() => toggleGroup("recent")}
            className={cn(groupBtnClass, "flex-1")}
          >
            {prefs.recent ? (
              <ChevronDown className="size-3.5 shrink-0" aria-hidden />
            ) : (
              <ChevronRight className="size-3.5 shrink-0" aria-hidden />
            )}
            <span>Recent</span>
            {unreadDone.length > 0 ? (
              <span className="rounded-full bg-green-tint px-1.5 font-mono text-xs text-green tabular-nums">
                {unreadDone.length}
              </span>
            ) : null}
          </button>
          {prefs.recent && unreadDone.length > 0 ? (
            <Button
              size="xs"
              variant="ghost"
              disabled={seen.isPending}
              onClick={() => seen.mutate(unreadDone)}
              className="h-6 shrink-0 px-1.5 text-xs"
              title="Mark all unread done sessions as read"
            >
              Mark read
            </Button>
          ) : null}
        </div>
        {prefs.recent ? (
          <div className="flex flex-col gap-0.5">
            {unreadDone.map((row) =>
              renderSessionRow(row, {
                group: "recent",
                showMarkRead: true,
                disambiguator: row.disambiguator,
              }),
            )}
            {recent.map(renderRecentRow)}
            {!hasRecentContent ? (
              <p className="px-2 py-1.5 text-xs text-muted-foreground">No recent sessions yet.</p>
            ) : null}
          </div>
        ) : null}
      </section>
    </div>
  );
}

/**
 * Single compact status pill shown in the top bar when the desktop sidebar is collapsed/rail or on
 * narrow/mobile viewports. Opens the same Live Sessions list in a popover (sm+) or bottom sheet (< sm).
 */
export function Activity({ className }: { className?: string }) {
  const board = useQuery(boardAttentionOptions());
  const now = useNow();
  const visits = useRecentSessions();
  const path = useRouterState({ select: (state) => state.location.pathname });
  const match = /^\/b\/([^/]+)\/s\/(\d+)\/?$/.exec(path);

  const { pill, label } = activity(
    board.data,
    now,
    visits,
    (match && `${match[1]}:${match[2]}`) || undefined,
  );

  const [overlay, setOverlay] = useState<"popover" | "sheet" | null>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const firstRow = () => content.current?.querySelector<HTMLElement>("[data-activity-row]") ?? true;

  const close = () => setOverlay(null);

  useNativeBackOverlay(overlay !== null, close);

  const body = (
    <div ref={content} className="flex min-h-0 flex-col">
      <div className="min-h-0 overflow-y-auto overscroll-contain px-2 py-2">
        <LiveSessionsList variant="overlay" onNavigate={close} />
      </div>
      <div className="shrink-0 border-t border-border bg-sidebar px-3 py-1">
        <Link
          to="/sessions"
          search={{}}
          data-activity-row
          onClick={close}
          className="flex min-h-11 items-center justify-between rounded-md px-2 text-sm font-medium hover:bg-accent focus-visible:outline-ring"
        >
          View all sessions <ChevronRight className="size-4" aria-hidden />
        </Link>
      </div>
    </div>
  );

  const pillContent =
    pill.tone === "idle" ? (
      <Pulse className="size-4" aria-hidden />
    ) : (
      <span className="flex items-center gap-1.5 px-1.5 text-xs font-medium tabular-nums">
        <span
          aria-hidden
          className={cn(
            "size-2 shrink-0 rounded-full",
            pill.tone === "needs"
              ? "bg-orange"
              : pill.tone === "running"
                ? "bg-primary motion-safe:animate-pulse"
                : "bg-green",
          )}
        />
        <span>{pill.count}</span>
        <span className="hidden sm:inline">
          {pill.tone === "needs" ? "Needs you" : pill.tone === "running" ? "Running" : "Unread"}
        </span>
      </span>
    );

  return (
    <div className={className}>
      <Popover
        open={overlay === "popover"}
        onOpenChange={(open) => {
          if (open) setOverlay(matchMedia("(width < 40rem)").matches ? "sheet" : "popover");
          else close();
        }}
      >
        <PopoverTrigger
          render={
            <Button
              ref={trigger}
              variant={pill.tone === "idle" ? "ghost" : "secondary"}
              size={pill.tone === "idle" ? "icon-sm" : "sm"}
              aria-label={label}
              title={label}
              className={cn(
                "shrink-0",
                pill.tone === "idle"
                  ? "size-11 text-muted-foreground sm:size-8"
                  : "h-8 rounded-full px-2 sm:h-7",
                pill.tone === "needs" && "bg-orange-tint text-orange hover:bg-orange-tint",
                pill.tone === "unread" && "bg-green-tint text-green hover:bg-green-tint",
              )}
            />
          }
        >
          {pillContent}
        </PopoverTrigger>
        <PopoverContent
          align="end"
          aria-label="Live sessions"
          initialFocus={firstRow}
          finalFocus={trigger}
          className="flex max-h-[min(30rem,var(--available-height))] w-88 max-w-full flex-col gap-0 overflow-hidden p-0"
        >
          {overlay === "popover" ? body : null}
        </PopoverContent>
      </Popover>
      {overlay === "sheet" ? (
        <Drawer
          open
          onOpenChange={(open) => {
            if (!open) close();
          }}
        >
          <DrawerContent finalFocus={trigger}>
            <DrawerTitle className="sr-only">Live sessions</DrawerTitle>
            {body}
          </DrawerContent>
        </Drawer>
      ) : null}
    </div>
  );
}
