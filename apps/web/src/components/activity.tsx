import { useCallback, useEffect, useRef, useState, type KeyboardEvent } from "react";
import { Link, useRouterState } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Activity as Pulse, Check, ChevronDown, ChevronRight, LoaderCircle, X } from "lucide-react";
import { listTasksOptions, listBotsOptions } from "../api/generated/@tanstack/react-query.gen";
import { markSessionSeen } from "../api/generated/sdk.gen";
import { activity, type LiveSessionRow, type RecentRow } from "../lib/activity";
import { attentionItems, boardAttentionOptions, heldEventsOptions } from "../lib/board-attention";
import { useNow } from "../lib/clock";
import { isEditableTarget } from "../lib/board-keyboard";
import { Popover, PopoverTrigger, PopoverContent } from "./ui/popover";
import { isNativeMobile, useNativeBackOverlay } from "../lib/native-host";
import { sessionKey, updateRecents, useRecentSessions } from "../lib/recent-sessions";
import { sessionStateName } from "../lib/sessions";
import { cn } from "../lib/utils";
import { BotMeta } from "./bot-avatar";
import { Failure, Loading } from "./feedback";
import { Button } from "./ui/button";
import { Drawer, DrawerContent, DrawerTitle } from "./ui/drawer";
import { NeedsYouRows } from "./board-rows";
import { partitionBoardTasks } from "../lib/tasks";
import { queryClient } from "../lib/queries";

type ExpandPrefs = { running: boolean; recent: boolean };

const rowClass = "group/row relative flex items-center rounded-md transition-colors hover:bg-accent";

const activeRowClass = "bg-card text-foreground shadow-[0_0_0_1px_var(--border)]";

function LiveSessionsList({ onNavigate, panel }: { onNavigate: () => void; panel: boolean }) {
  const board = useQuery(boardAttentionOptions());
  const held = useQuery(heldEventsOptions());
  const bots = useQuery(listBotsOptions());
  const now = useNow();
  const visits = useRecentSessions();
  const path = useRouterState({ select: (state) => state.location.pathname });
  const match = /^\/b\/([^/]+)\/s\/(\d+)\/?$/.exec(path);

  const items = attentionItems(board.data, held.data);

  // The attention summary lacks the task state and reason shown on Board.
  const tasks = useQuery({
    ...listTasksOptions({ query: { includeClosed: true } }),
    enabled: panel && items.taskAttention.length > 0,
  });

  const { needs, need, running, unreadDone, recent } = activity(
    board.data,
    now,
    visits,
    (!panel && match && `${match[1]}:${match[2]}`) || undefined,
    items.count,
  );

  // The mobile sheet links to Board for non-Session items.
  const elsewhere = need - needs.length;

  const [needsExpanded, setNeedsExpanded] = useState(true);
  const [prevNeedsCount, setPrevNeedsCount] = useState(need);

  // Auto-expand Needs you whenever new items arrive from zero.
  if (prevNeedsCount !== need) {
    setPrevNeedsCount(need);

    if (need > 0 && prevNeedsCount === 0) setNeedsExpanded(true);
  }

  const [prefs, setPrefs] = useState<ExpandPrefs>({ running: true, recent: true });

  function toggleGroup(group: "running" | "recent") {
    setPrefs((prev) => ({ ...prev, [group]: !prev[group] }));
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

    if (isEditableTarget(event.target)) return;
    const rows = Array.from(event.currentTarget.querySelectorAll<HTMLElement>("[data-activity-row]"));

    if (!rows.length) return;
    event.preventDefault();
    const index = rows.findIndex((row) => row === document.activeElement);
    rows[index < 0 ? 0 : (index + (event.key === "ArrowDown" ? 1 : -1) + rows.length) % rows.length]?.focus();
  }

  function botName(botId: string) {
    return bots.data?.bots.find((item) => item.id === botId)?.name ?? botId;
  }

  const rowLinkClass =
    "flex min-h-11 min-w-0 flex-1 items-center gap-2 rounded-md px-2 py-1.5 text-sm focus-visible:outline-ring";

  const actionClass = "size-11 shrink-0 sm:size-8";

  function botMeta(botId: string, suffix?: string) {
    const bot = bots.data?.bots.find((item) => item.id === botId);

    return <BotMeta bot={bot ?? { id: botId, name: botId }} suffix={suffix} />;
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
          <span className="flex shrink-0 items-center gap-1.5 text-xs tabular-nums">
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
                <span className={row.state === "failed" ? "text-red" : "text-muted-foreground"}>
                  {row.text}
                </span>
                <span
                  className={cn(
                    "size-1.5 shrink-0 rounded-full",
                    row.state === "failed" ? "bg-red-solid" : "bg-green-solid",
                  )}
                  aria-hidden
                />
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
          className={rowLinkClass}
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
      ) : board.isPending ? (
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
      {need > 0 ? (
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
            {!panel && <span className="size-1.5 shrink-0 rounded-full bg-orange-solid" aria-hidden />}
            <span className={cn("text-foreground", panel && "order-first")}>Needs you</span>
            <span className="ml-auto rounded-full bg-orange-tint px-1.5 font-mono text-xs text-orange tabular-nums">
              {need}
            </span>
          </button>
          {needsExpanded && panel ? (
            <ul>
              {tasks.isError && <Failure title="Could not load tasks" error={tasks.error} />}
              <NeedsYouRows
                items={items}
                groups={partitionBoardTasks(items.taskAttention.length ? (tasks.data?.tasks ?? []) : [])}
                botOf={(id) => ({ id, name: botName(id) })}
                onNavigate={onNavigate}
              />
            </ul>
          ) : needsExpanded ? (
            <div className="flex flex-col gap-0.5">
              {needs.map((row) => renderSessionRow(row, { group: "needs", showMarkRead: true }))}
              {elsewhere > 0 ? (
                <Link
                  to="/board"
                  data-activity-row
                  onClick={onNavigate}
                  className={cn(rowClass, rowLinkClass, "text-muted-foreground hover:text-foreground")}
                >
                  <span className="min-w-0 flex-1 truncate">
                    {needs.length > 0 ? `${elsewhere} more on Board` : `${elsewhere} on Board`}
                  </span>
                  <ChevronRight className="size-3.5 shrink-0" aria-hidden />
                </Link>
              ) : null}
            </div>
          ) : null}
        </section>
      ) : null}

      {/* 2. Running: only rendered when > 0 */}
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
            {!panel && (
              <span
                className="size-1.5 shrink-0 rounded-full bg-green-solid motion-safe:animate-pulse"
                aria-hidden
              />
            )}
            <span className={panel ? "order-first" : undefined}>Running</span>
            <span
              className={cn(
                "ml-auto rounded-full px-1.5 font-mono text-xs tabular-nums",
                panel ? "bg-green-tint text-green" : "bg-muted text-muted-foreground",
              )}
            >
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

      {/* 3. Recent: always present */}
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
            <span className={panel ? "order-first" : undefined}>Recent</span>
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
              className={cn("h-6 shrink-0 text-xs", panel ? "border-0 px-2" : "px-1.5")}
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

const panelKey = "dex-activity-open";
const overlayQuery = "(width < 1280px)";

export function useActivityPanel() {
  const [desktop, setDesktop] = useState(() => matchMedia("(min-width: 40rem)").matches);
  const [open, setOpen] = useState(() => localStorage.getItem(panelKey) === "true");
  const enabled = desktop && !isNativeMobile();

  const toggle = useCallback(() => {
    const next = !open;
    localStorage.setItem(panelKey, String(next));
    setOpen(next);

    if (next) {
      requestAnimationFrame(() =>
        document.querySelector<HTMLElement>("#activity [data-activity-row]")?.focus(),
      );
    }
  }, [open]);

  useEffect(() => {
    const query = matchMedia("(min-width: 40rem)");
    const update = () => setDesktop(query.matches);
    query.addEventListener("change", update);

    return () => query.removeEventListener("change", update);
  }, []);

  useEffect(() => {
    if (!enabled) return;

    function keydown(event: globalThis.KeyboardEvent) {
      if (event.defaultPrevented) return;

      if ((event.metaKey || event.ctrlKey) && event.key === ".") {
        event.preventDefault();
        toggle();
      } else if (open && event.key === "Escape" && matchMedia(overlayQuery).matches) {
        toggle();
        document.querySelector<HTMLElement>('[aria-controls="activity"]')?.focus();
      }
    }

    document.addEventListener("keydown", keydown);

    return () => document.removeEventListener("keydown", keydown);
  }, [enabled, open, toggle]);

  return { open: enabled && open, toggle: enabled ? toggle : undefined };
}

export function ActivityPanel({ close }: { close: () => void }) {
  function navigate() {
    if (matchMedia(overlayQuery).matches) close();
  }

  return (
    <>
      <button
        type="button"
        aria-label="Dismiss Activity"
        tabIndex={-1}
        className="fixed inset-0 z-30 min-[1280px]:hidden"
        onClick={close}
      />
      <aside
        id="activity"
        aria-label="Activity"
        className="fixed inset-y-0 right-0 z-40 flex w-[300px] shrink-0 flex-col border-l bg-sidebar shadow-xl min-[1280px]:static min-[1280px]:z-auto min-[1280px]:shadow-none"
      >
        <div className="flex h-12 shrink-0 items-center gap-2 border-b pr-2 pl-4">
          <h2 className="flex-1 text-sm font-semibold">Activity</h2>
          <kbd className="text-xs text-muted-foreground">
            {navigator.platform.includes("Mac") ? "⌘." : "Ctrl+."}
          </kbd>
          <Button variant="ghost" size="icon-sm" aria-label="Close Activity" onClick={close}>
            <X />
          </Button>
        </div>
        <ActivityBody panel close={navigate} />
      </aside>
    </>
  );
}

function ActivityBody({ panel = false, close }: { panel?: boolean; close: () => void }) {
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-2 py-2">
        <LiveSessionsList panel={panel} onNavigate={close} />
      </div>
      <div className={cn("shrink-0 border-t border-border bg-sidebar py-1", panel ? "px-2" : "px-3")}>
        <Link
          to="/sessions"
          search={{}}
          data-activity-row
          onClick={close}
          className="flex min-h-11 items-center justify-between rounded-md px-2 text-sm font-medium hover:bg-accent focus-visible:outline-ring"
        >
          All sessions <ChevronRight className="size-4" aria-hidden />
        </Link>
      </div>
    </div>
  );
}

export function Activity({ open, toggle }: ReturnType<typeof useActivityPanel>) {
  const board = useQuery(boardAttentionOptions());
  const held = useQuery(heldEventsOptions());
  const now = useNow();
  const visits = useRecentSessions();
  const path = useRouterState({ select: (state) => state.location.pathname });
  const match = /^\/b\/([^/]+)\/s\/(\d+)\/?$/.exec(path);

  const { pill, label, running } = activity(
    board.data,
    now,
    visits,
    (match && `${match[1]}:${match[2]}`) || undefined,
    attentionItems(board.data, held.data).count,
  );

  const [overlay, setOverlay] = useState<"popover" | "sheet" | null>(null);
  const popup = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const close = () => setOverlay(null);
  useNativeBackOverlay(overlay !== null, close);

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
              ? "bg-orange-solid"
              : pill.tone === "running"
                ? "bg-green-solid motion-safe:animate-pulse"
                : "bg-green-solid",
          )}
        />
        <span>{pill.count}</span>
        <span className="hidden sm:inline">
          {pill.tone === "needs" ? "Needs you" : pill.tone === "running" ? "Running" : "Unread"}
        </span>
        {toggle && pill.tone === "needs" && running.length > 0 && (
          <span className="flex items-center gap-1 text-foreground">
            <span className="size-2 rounded-full bg-green-solid" />
            {running.length}
          </span>
        )}
      </span>
    );

  const button = (
    <Button
      ref={trigger}
      variant={pill.tone === "idle" ? "ghost" : "secondary"}
      size={pill.tone === "idle" ? "icon-sm" : "sm"}
      aria-label={label}
      title={label}
      className={cn(
        "shrink-0",
        pill.tone === "idle" ? "size-11 text-muted-foreground sm:size-8" : "h-8 rounded-full px-2 sm:h-7",
        pill.tone === "needs" && "bg-orange-tint text-orange hover:bg-orange-tint",
        pill.tone === "unread" && "bg-green-tint text-green hover:bg-green-tint",
      )}

      aria-controls={toggle ? "activity" : undefined}
      aria-pressed={toggle ? open : undefined}
      onClick={toggle}
    >
      {pillContent}
    </Button>
  );

  if (toggle) return <div>{button}</div>;

  return (
    <div>
      <Popover
        open={overlay === "popover"}
        onOpenChange={(next) =>
          setOverlay(next ? (matchMedia("(width < 40rem)").matches ? "sheet" : "popover") : null)
        }
      >
        <PopoverTrigger render={button} />
        <PopoverContent
          ref={popup}
          align="end"
          aria-label="Live sessions"
          initialFocus={() => popup.current?.querySelector<HTMLElement>("[data-activity-row]") ?? true}
          finalFocus={trigger}
          className="flex max-h-[min(30rem,var(--available-height))] w-90 max-w-full flex-col gap-0 overflow-hidden p-0"
        >
          {overlay === "popover" && <ActivityBody close={close} />}
        </PopoverContent>
      </Popover>
      {overlay === "sheet" && (
        <Drawer
          open
          onOpenChange={(next) => {
            if (!next) close();
          }}
        >
          <DrawerContent finalFocus={trigger}>
            <DrawerTitle className="sr-only">Live sessions</DrawerTitle>
            <ActivityBody close={close} />
          </DrawerContent>
        </Drawer>
      )}
    </div>
  );
}
