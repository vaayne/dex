import { useContext, useLayoutEffect, useRef, useState, type MouseEvent } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  ArrowLeft,
  ArrowUpRight,
  Check,
  CheckCheck,
  ChevronRight,
  GitBranch,
  Maximize2,
  Pin,
  PinOff,
  Plus,
  Search,
  X,
} from "lucide-react";
import { playHaptic } from "../lib/native-host";
import { cancelHoverPrefetch, prefetchSession, prefetchTask, scheduleHoverPrefetch } from "../lib/prefetch";
import {
  readSessionRailWidth,
  sessionRailMinWidth,
  sessionRailWidth,
  writeSessionRailWidth,
  workLink,
  type WorkBot,
  type WorkRow,
  type workView,
} from "../lib/session-rail";
import { markWorkSeen } from "../api/generated/sdk.gen";
import type { WorkUnread } from "../api/generated/types.gen";
import { refreshBoardAttention, queryClient } from "../lib/queries";
import { useShortcutHints } from "../lib/shortcut-hints";
import { switcherTime } from "../lib/session-switcher";
import { cn } from "../lib/utils";
import { QuickAddTask } from "./quick-add-task";
import { BotAvatar } from "./bot-avatar";
import { useNewSession } from "./bot-navigation";
import { Failure, Loading } from "./feedback";
import { ScrollFadeOverlay, useScrollFade } from "./scroll-fade";
import { SidebarResizer } from "./sidebar-resizer";
import { ShortcutBadge } from "./shortcut-badge";
import { Button } from "./ui/button";
import { Input, fieldClass } from "./ui/input";
import { Popover, PopoverTrigger, PopoverContent } from "./ui/popover";
import { StatusBadge } from "./ui/status-badge";
import { BoardAttentionControls } from "./board-rows";
import { attentionItems, boardAttentionOptions, heldEventsOptions } from "../lib/board-attention";
import { useDismissResults, useReadResults } from "../lib/automation-results";
import { ShellContext } from "./page";
import { WorkContext } from "./work-state";

type SessionRailProps = {
  open: boolean;
  drawer?: boolean;
  resize?: { max: number; onCollapse: () => void };
  onNavigate?: () => void;
  botId: string;
  full?: boolean;
  footer?: React.ReactNode;
  bots: WorkBot[];
  currentSessionId?: number;
  view: ReturnType<typeof workView>;
  now: number;
  loading: boolean;
  error?: unknown;
  onRetry: () => void;
};

function sectionDotClass(name: string) {
  switch (name) {
    case "Needs you":
      return "bg-orange-solid";
    case "In progress":
      return "bg-green-solid";
    case "Unread":
      return "bg-blue-solid";
    default:
      return undefined;
  }
}

export function SessionRail({
  open,
  drawer,
  full,
  footer,
  resize,
  onNavigate,
  botId,
  bots,
  currentSessionId,
  view,
  now,
  loading,
  error,
  onRetry,
}: SessionRailProps) {
  const {
    filter,
    setFilter,
    scroll,
    saveScroll,
    setDrawerReturn,
    setDrawer,
    fullBoardReturn,
    setFullBoardReturn,
    searchExpanded,
    setSearchExpanded,
    searchRequest,
    consumedSearchRef,
  } = useContext(WorkContext)!;

  const { phone } = useContext(ShellContext);
  const mobileDrawer = Boolean(drawer && phone);
  const searchInput = useRef<HTMLInputElement>(null);
  const searchButton = useRef<HTMLButtonElement>(null);
  const focusSearchOnOpen = useRef(false);
  const searchOpen = searchExpanded || Boolean(filter.query);

  useLayoutEffect(() => {
    if (open && searchRequest !== consumedSearchRef.current && searchInput.current) {
      consumedSearchRef.current = searchRequest;
      focusSearchOnOpen.current = false;
      searchInput.current.focus();

      return;
    }

    if (open && searchOpen && focusSearchOnOpen.current && searchInput.current) {
      focusSearchOnOpen.current = false;
      searchInput.current.focus();
    }
  }, [open, searchOpen, searchRequest, consumedSearchRef]);
  const summary = useQuery({ ...boardAttentionOptions(), enabled: open });
  const held = useQuery({ ...heldEventsOptions(), enabled: open });
  const items = attentionItems(summary.data, held.data, filter.bot);
  const controlsError = summary.error ?? held.error;
  const term = filter.query.trim().toLowerCase();
  const setup = filter.unreadOnly ? [] : items.setup.filter((item) => item.name.toLowerCase().includes(term));
  const heldEvents = filter.unreadOnly || term ? undefined : items.held;
  const extraNeeds = setup.length + (heldEvents?.total ?? 0);
  const readResults = useReadResults();
  const dismissResults = useDismissResults();
  const { groups, shortcuts, extra, unreadRows, unreadResults, attentionCount } = view;
  const navigate = useNavigate();
  const showHints = useShortcutHints();
  const scroller = useRef<HTMLDivElement>(null);
  const fade = useScrollFade(scroller, "bottom", open);
  const [preferredWidth, setPreferredWidth] = useState(readSessionRailWidth);
  const width = resize ? Math.min(preferredWidth, resize.max) : undefined;
  const [add, setAdd] = useState(false);
  const [taskForm, setTaskForm] = useState(false);
  const target = bots.find((b) => b.id === (filter.bot || botId)) ?? bots[0];

  const newSession = useNewSession((targetBotId, id) => {
    setAdd(false);
    onNavigate?.();
    void navigate({ to: "/b/$botId/s/$sessionId", params: { botId: targetBotId, sessionId: String(id) } });
  });

  const unreadCount = unreadRows.length + unreadResults.length;
  const readLabel = `Mark this page as read (${unreadCount})`;

  const seen = useMutation({
    mutationFn: async (selected: WorkUnread[]) => {
      if (selected.length) await markWorkSeen({ body: selected, throwOnError: true });
    },
    onSuccess: () =>
      Promise.all([
        refreshBoardAttention(),
        queryClient.invalidateQueries({ queryKey: [{ _id: "listWorkSessions" }] }),
      ]),
  });

  useLayoutEffect(() => {
    if (open && !loading && scroller.current) scroller.current.scrollTop = scroll.current;
  }, [open, loading, scroll]);

  function followLink(event: MouseEvent<HTMLAnchorElement>) {
    if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;

    if (event.currentTarget.pathname === window.location.pathname) event.preventDefault();

    playHaptic("selection");

    if (drawer && event.currentTarget.pathname.startsWith("/board/")) {
      setDrawerReturn(window.location.pathname + window.location.search);

      return;
    }

    onNavigate?.();
  }

  function renderRow({
    row,
    compact,
    isChild = false,
    children = [],
    expanded = false,
    branchUnread = [],
  }: {
    row: WorkRow;
    compact: boolean;
    isChild?: boolean;
    children?: WorkRow[];
    expanded?: boolean;
    branchUnread?: WorkUnread[];
  }) {
    const { key, title, session, task, bot, label, badgeStatus, badgeTone, beacon, unread, results } = row;
    const isTaskRoot = Boolean(task);

    const rowUnreadItems = isChild
      ? unreadRows.filter((item) => item.botId === bot.id && item.id === session?.id)
      : branchUnread.length
        ? branchUnread
        : unreadRows.filter((item) => item.botId === bot.id && item.id === session?.id);

    const resultIds = [
      ...results.filter((result) => !result.read).map((result) => result.runId),
      ...(!isChild
        ? children.flatMap((child) =>
            child.results.filter((result) => !result.read).map((result) => result.runId),
          )
        : []),
    ];

    const current =
      bot.id === botId &&
      !!session &&
      (session.main ? currentSessionId === undefined : session.id === currentSessionId);

    const pinned = filter.pins.includes(key);
    const shortcut = showHints && !isChild ? shortcuts.indexOf(row) + 1 : 0;
    const hoverKey = "rail-session:" + key;
    const signal = unread || (!isChild && !expanded && children.some((child) => child.unread));
    const taskKey = isChild ? undefined : (task?.key ?? session?.taskKey);
    const showSubtitle = !isChild ? !compact || Boolean(label) : Boolean(label);
    const canMarkRead = rowUnreadItems.length > 0 || resultIds.length > 0;
    const hasHoverActions = true;

    const description = [title, bot.name, taskKey, label, signal ? "Unread" : undefined]
      .filter(Boolean)
      .join(", ");

    const pinLabel = (pinned ? "Unpin " : "Pin ") + title;
    const toggleTaskChildren = isTaskRoot && children.length > 0;

    const handledLabel =
      results.length > 1
        ? `Mark ${results.length} results for ${title} as handled`
        : `Mark result for ${title} as handled`;

    const rowClassName = cn(
      "dex-nav-row flex min-w-0 flex-1 items-center gap-2 rounded-dex-field px-2 text-left text-sm dex-touch:text-dex-body outline-none focus-visible:ring-2 focus-visible:ring-ring",
      isChild ? "py-1.5 min-h-8" : showSubtitle ? "py-2 min-h-13" : "py-1.5 min-h-9",
      !children.length && "pr-2",
    );

    const rowBody = (
      <>
        <span className="relative shrink-0">
          <BotAvatar
            bot={bot}
            size={isChild ? 16 : showSubtitle ? 22 : 18}
            className={isChild ? "size-4" : showSubtitle ? "size-5.5" : "size-4.5"}
          />
          {signal ? (
            <span className="absolute -bottom-0.5 -right-0.5 size-2 rounded-full bg-blue-solid ring-2 ring-sidebar" />
          ) : beacon === "running" ? (
            <span className="absolute -bottom-0.5 -right-0.5 dex-beacon" data-tone="running" />
          ) : null}
        </span>
        <span className="flex min-w-0 flex-1 flex-col gap-0.5">
          <span
            className={cn(
              "min-w-0 truncate leading-snug",
              isChild
                ? "text-xs font-medium text-foreground/90"
                : showSubtitle || signal
                  ? "font-medium text-foreground"
                  : "font-normal text-foreground/85",
            )}
          >
            {title}
          </span>
          {showSubtitle ? (
            <span className="flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground">
              <span className="min-w-0 truncate">
                {bot.name}
                {isTaskRoot && taskKey ? ` · ${taskKey}` : ""}
                {results.length > 1 ? ` · ${results.length} results` : ""}
              </span>
              {label && badgeStatus ? (
                <StatusBadge
                  size="sm"
                  dot={false}
                  status={badgeStatus}
                  tone={badgeTone}
                  label={label}
                  className="h-4.5 shrink-0 px-1.5 text-dex-micro font-medium"
                />
              ) : null}
            </span>
          ) : null}
        </span>
        {shortcut ? (
          <ShortcutBadge keys={`⌘⌥${shortcut}`} />
        ) : toggleTaskChildren ? (
          <span className="inline-flex shrink-0 items-center gap-0.5 text-xs tabular-nums text-muted-foreground">
            <GitBranch className="size-3.5" />
            {children.length}
            <ChevronRight className={cn("size-3.5 transition-transform", expanded && "rotate-90")} />
          </span>
        ) : !children.length ? (
          <span
            className={cn(
              "shrink-0 text-xs tabular-nums text-muted-foreground transition-opacity",
              hasHoverActions &&
                "pointer-fine:group-hover/row:opacity-0 pointer-fine:group-focus-within/row:opacity-0",
            )}
          >
            {!showSubtitle && taskKey ? `${taskKey} · ` : ""}
            {switcherTime(row.updatedAt, now)}
          </span>
        ) : null}
      </>
    );

    return (
      <div
        key={key}
        className={cn(
          "group/row relative flex min-w-0 items-center rounded-dex-field transition-colors hover:bg-accent/65",
          current && "bg-sidebar-accent text-sidebar-accent-foreground",
        )}
      >
        {toggleTaskChildren ? (
          <button
            type="button"
            data-rail-row=""
            data-rail-key={key}
            aria-expanded={expanded}
            aria-label={description}
            title={description}
            onClick={() => setFilter({ ...filter, expanded: { ...filter.expanded, [key]: !expanded } })}
            className={rowClassName}
          >
            {rowBody}
          </button>
        ) : (
          <Link
            {...workLink(row)}
            data-rail-row=""
            data-rail-key={key}
            aria-current={current ? "page" : undefined}
            aria-label={description}
            title={description}
            onClick={(event) => {
              followLink(event);

              if (!event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey && resultIds.length)
                readResults.mutate(resultIds);
            }}
            onPointerEnter={() => {
              if (session) scheduleHoverPrefetch(hoverKey, () => prefetchSession(bot.id, session.id));
              else if (task) scheduleHoverPrefetch(hoverKey, () => prefetchTask(task.key));
            }}
            onPointerLeave={() => cancelHoverPrefetch(hoverKey)}
            onPointerDown={() => {
              if (session) prefetchSession(bot.id, session.id);
              else if (task) prefetchTask(task.key);
            }}
            className={rowClassName}
          >
            {rowBody}
          </Link>
        )}
        {toggleTaskChildren && task ? (
          <Link
            {...workLink(row)}
            aria-label={`Open task ${task.key}: ${title}`}
            title={`Open task ${task.key}`}
            onClick={(event) => {
              followLink(event);

              if (!event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey && resultIds.length)
                readResults.mutate(resultIds);
            }}
            onPointerEnter={() => scheduleHoverPrefetch(hoverKey, () => prefetchTask(task.key))}
            onPointerLeave={() => cancelHoverPrefetch(hoverKey)}
            onPointerDown={() => prefetchTask(task.key)}
            className="mr-1 inline-flex size-6 shrink-0 items-center justify-center rounded-dex-row text-muted-foreground/80 transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring pointer-coarse:size-9"
          >
            <ArrowUpRight className="size-3.5" aria-hidden />
          </Link>
        ) : children.length ? (
          <Button
            variant="ghost"
            size="sm"
            aria-label={`${title}, ${children.length} child sessions`}
            aria-expanded={expanded}
            onClick={() => setFilter({ ...filter, expanded: { ...filter.expanded, [key]: !expanded } })}
            className="mr-1 h-6 shrink-0 gap-0.5 rounded-dex-row px-1.5 text-xs tabular-nums text-muted-foreground hover:text-foreground"
          >
            <GitBranch className="size-3.5" />
            {children.length}
            <ChevronRight className={cn("size-3.5 transition-transform", expanded && "rotate-90")} />
          </Button>
        ) : null}
        <div
          className={cn(
            "z-10 flex shrink-0 items-center gap-0.5 pr-1 pointer-fine:absolute pointer-fine:top-1/2 pointer-fine:-translate-y-1/2 pointer-fine:rounded-dex-row pointer-fine:bg-sidebar/95 pointer-fine:px-0.5 pointer-fine:opacity-0 pointer-fine:backdrop-blur-xs pointer-fine:transition-opacity group-hover/row:opacity-100 group-focus-within/row:opacity-100",
            toggleTaskChildren
              ? "pointer-fine:right-16"
              : children.length
                ? "pointer-fine:right-12"
                : "pointer-fine:right-1.5",
          )}
        >
          {canMarkRead ? (
            <Button
              variant="ghost"
              size="icon-sm"
              className="size-6 rounded-dex-row text-muted-foreground hover:text-foreground"
              aria-label={`Mark ${title} as read`}
              title="Mark as read"
              disabled={seen.isPending}
              onClick={() => {
                if (rowUnreadItems.length) seen.mutate(rowUnreadItems);

                if (resultIds.length) readResults.mutate(resultIds);
              }}
            >
              <Check className="size-3.5" />
            </Button>
          ) : null}
          {results.length ? (
            <Button
              variant="ghost"
              size="icon-sm"
              className="size-6 rounded-dex-row text-muted-foreground hover:text-foreground"
              title="Mark result as handled"
              aria-label={handledLabel}
              disabled={dismissResults.isPending}
              onClick={() => dismissResults.mutate(results.map((result) => result.runId))}
            >
              <CheckCheck className="size-3.5" />
            </Button>
          ) : null}
          {!isChild ? (
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={pinLabel}
              title={pinLabel}
              className={cn(
                "size-6 rounded-dex-row text-muted-foreground hover:text-foreground",
                pinned && "pointer-fine:opacity-100 text-foreground",
              )}
              onClick={() =>
                setFilter({
                  ...filter,
                  pins: pinned ? filter.pins.filter((id) => id !== key) : [...filter.pins, key],
                })
              }
            >
              {pinned ? <PinOff className="size-3.5" /> : <Pin className="size-3.5" />}
            </Button>
          ) : null}
        </div>
      </div>
    );
  }

  return (
    <aside
      id="chat-session-rail"
      data-testid="session-rail"
      aria-label="Board"
      hidden={!drawer && !open}
      style={resize ? { width, maxWidth: resize.max } : undefined}
      className={cn(
        "dex-session-rail relative flex min-h-0 shrink-0 flex-col bg-sidebar",
        drawer || full ? "w-full flex-1 overflow-hidden" : "border-l border-border",
        !drawer && !open && "hidden",
      )}
    >
      <div className="dex-session-rail-header flex h-14 shrink-0 items-center gap-1 px-2.5">
        {full && fullBoardReturn ? (
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label="Back to previous page"
            onClick={() => {
              const source = fullBoardReturn;
              setFullBoardReturn(null);

              if (source?.drawer) {
                setDrawerReturn(source.href);
                setDrawer(true);
              }

              if (source) void navigate({ href: source.href });
            }}
          >
            <ArrowLeft className="size-4" />
          </Button>
        ) : null}
        {full ? (
          <h1
            id="page-title"
            tabIndex={-1}
            className="shrink-0 font-display text-xl font-semibold max-sm:sr-only"
          >
            Board
          </h1>
        ) : (
          <h2 className="shrink-0 font-display text-xl font-semibold">Board</h2>
        )}
        <div className="ml-auto flex min-w-0 items-center gap-0.5">
          {!mobileDrawer ? (
            <select
              aria-label="Filter Board by Bot"
              className={cn(
                fieldClass,
                "h-7 min-w-16 max-w-24 shrink rounded-dex-field px-1.5 text-xs max-sm:h-11 pointer-coarse:h-11",
              )}
              value={filter.bot}
              onChange={(event) => setFilter({ ...filter, bot: event.target.value, limit: 5 })}
            >
              <option value="">All bots</option>
              {bots.map((bot) => (
                <option key={bot.id} value={bot.id}>
                  {bot.name}
                </option>
              ))}
            </select>
          ) : null}
          <Button
            ref={searchButton}
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={searchOpen ? "Close Board search" : "Search Board"}
            aria-expanded={searchOpen}
            aria-controls="board-rail-search"
            title={searchOpen ? "Close Board search" : "Search Board (⌘J)"}
            onClick={() => {
              if (searchOpen) {
                if (filter.query) setFilter({ ...filter, query: "" });
                setSearchExpanded(false);
              } else {
                focusSearchOnOpen.current = true;
                setSearchExpanded(true);
              }
            }}
            className={cn(
              "size-7 shrink-0 text-muted-foreground hover:text-foreground max-sm:size-11 pointer-coarse:size-11",
              searchOpen && "bg-accent text-foreground",
            )}
          >
            <Search className="size-4" aria-hidden />
          </Button>
          {unreadCount ? (
            <Button
              variant="ghost"
              size="sm"
              className="h-7 shrink-0 gap-0.5 px-1 text-xs text-muted-foreground max-sm:h-11 max-sm:px-2 pointer-coarse:h-11 pointer-coarse:px-2"
              aria-label={readLabel}
              title={readLabel}
              disabled={seen.isPending || readResults.isPending}
              onClick={() => {
                seen.mutate(unreadRows);

                if (unreadResults.length) readResults.mutate(unreadResults);
              }}
            >
              <CheckCheck className="size-3.5" />
              {unreadCount}
            </Button>
          ) : null}
          <Popover
            open={add}
            onOpenChange={(value) => {
              setAdd(value);
              setTaskForm(false);
            }}
          >
            <PopoverTrigger
              render={
                <Button
                  variant="ghost"
                  size="icon-sm"
                  className="size-7 shrink-0 max-sm:size-11 pointer-coarse:size-11"
                  aria-label="New task or session"
                />
              }
            >
              <Plus className="size-4" />
            </PopoverTrigger>
            {add ? (
              <PopoverContent align="end" className="w-84 max-w-[94vw] p-2">
                {taskForm ? (
                  <QuickAddTask
                    bot={target?.id}
                    bots={bots}
                    selectionActive
                    onCreated={() => setAdd(false)}
                  />
                ) : (
                  <>
                    <Button
                      variant="ghost"
                      className="w-full justify-start"
                      onClick={() => setTaskForm(true)}
                    >
                      New task
                    </Button>
                    <Button
                      variant="ghost"
                      className="w-full justify-start"
                      disabled={!target || newSession.isPending}
                      onClick={() => target && newSession.mutate(target.id)}
                    >
                      New session · {target?.name}
                    </Button>
                  </>
                )}
                {newSession.error ? (
                  <Failure title="Could not create session" error={newSession.error} />
                ) : null}
              </PopoverContent>
            ) : null}
          </Popover>
          {!full ? (
            <Link
              to="/board"
              aria-label="Expand Board to full page"
              title="Expand Board to full page"
              className="inline-flex size-7 shrink-0 items-center justify-center rounded-dex-field hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring max-sm:size-11 pointer-coarse:size-11"
              onClick={(event) => {
                const href = window.location.pathname + window.location.search;

                setFullBoardReturn({ href, drawer: !!drawer });
                followLink(event);
              }}
            >
              <Maximize2 className="size-4" />
            </Link>
          ) : null}
          {drawer ? (
            <Button
              variant="ghost"
              size="icon-sm"
              className="size-7 shrink-0 max-sm:size-11 pointer-coarse:size-11"
              aria-label="Close Board"
              onClick={onNavigate}
            >
              <X className="size-4" />
            </Button>
          ) : null}
        </div>
      </div>
      {mobileDrawer ? (
        <div data-session-rail-mobile-filter="" className="mx-3 mb-2">
          <select
            aria-label="Filter Board by Bot"
            className={cn(fieldClass, "h-11 w-full rounded-dex-field px-2.5 text-sm")}
            value={filter.bot}
            onChange={(event) => setFilter({ ...filter, bot: event.target.value, limit: 5 })}
          >
            <option value="">All bots</option>
            {bots.map((bot) => (
              <option key={bot.id} value={bot.id}>
                {bot.name}
              </option>
            ))}
          </select>
        </div>
      ) : null}
      {searchOpen ? (
        <div id="board-rail-search" className="relative mx-3 mb-2">
          <Search
            aria-hidden
            className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 size-3.5 text-muted-foreground"
          />
          <Input
            ref={searchInput}
            data-board-search=""
            type="search"
            aria-label="Search tasks and sessions"
            placeholder="Search tasks and sessions"
            className="h-8 border-transparent bg-muted/55 pr-8 pl-8 text-xs focus-visible:border-ring focus-visible:bg-card max-sm:min-h-10 pointer-coarse:min-h-10"
            value={filter.query}
            onChange={(event) => {
              if (!searchExpanded) setSearchExpanded(true);
              setFilter({ ...filter, query: event.target.value });
            }}
            onKeyDown={(event) => {
              if (event.key !== "Escape") return;
              event.preventDefault();
              event.stopPropagation();

              if (filter.query) {
                if (!searchExpanded) setSearchExpanded(true);
                setFilter({ ...filter, query: "" });
              } else {
                setSearchExpanded(false);
                searchButton.current?.focus();
              }
            }}
          />
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={filter.query ? "Clear search" : "Close search"}
            title={filter.query ? "Clear search (Esc)" : "Close search (Esc)"}
            onClick={() => {
              if (filter.query) {
                if (!searchExpanded) setSearchExpanded(true);
                setFilter({ ...filter, query: "" });
                searchInput.current?.focus();
              } else {
                setSearchExpanded(false);
                searchButton.current?.focus();
              }
            }}
            className="absolute right-0.5 top-1/2 -translate-y-1/2 size-7 text-muted-foreground hover:text-foreground max-sm:size-9 pointer-coarse:size-9"
          >
            <X className="size-3.5" aria-hidden />
          </Button>
        </div>
      ) : null}
      <div className="dex-scroll-fade-host relative flex min-h-0 flex-1 flex-col">
        <div
          ref={scroller}
          role="region"
          aria-label="Session list"
          className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-2 pt-1 pb-3"
          onScroll={(event) => {
            if (open) saveScroll(event.currentTarget.scrollTop);
          }}
        >
          {target && ((botId && currentSessionId !== undefined) || (filter.bot && filter.bot !== botId)) ? (
            <Link
              to="/b/$botId"
              params={{ botId: target.id }}
              activeOptions={{ exact: true }}
              onClick={followLink}
              className="mb-1 flex min-h-8 items-center gap-1.5 rounded-dex-field px-2 py-1 text-xs font-medium text-muted-foreground outline-none transition-colors hover:bg-accent/65 hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring max-sm:min-h-10 pointer-coarse:min-h-10"
            >
              {target.id === botId ? (
                <ArrowLeft className="size-3.5 shrink-0" aria-hidden />
              ) : (
                <ArrowUpRight className="size-3.5 shrink-0" aria-hidden />
              )}
              <BotAvatar bot={target} size={16} className="size-4 shrink-0" />
              <span className="min-w-0 flex-1 truncate">
                {target.id === botId ? "Back to" : "Open"} {target.name} Main
              </span>
            </Link>
          ) : null}
          {error ? <Failure title="Could not load Board" error={error} retry={onRetry} /> : null}
          {controlsError && !error ? (
            <Failure
              title="Could not load setup and held events"
              error={controlsError}
              retry={() => {
                void summary.refetch();
                void held.refetch();
              }}
            />
          ) : null}
          {readResults.error ? (
            <Failure title="Could not mark result as read" error={readResults.error} />
          ) : null}
          {dismissResults.error ? (
            <Failure title="Could not handle result" error={dismissResults.error} />
          ) : null}
          {seen.error ? <Failure title="Could not mark as read" error={seen.error} /> : null}
          {!shortcuts.length && loading ? (
            <Loading label="Loading Board" bare rows={4} className="p-2" />
          ) : null}
          {!shortcuts.length &&
          !extraNeeds &&
          !loading &&
          !error &&
          !controlsError &&
          !summary.isPending &&
          !held.isPending ? (
            <p className="p-4 text-center text-sm text-muted-foreground">
              {term || filter.bot || filter.unreadOnly ? "No matching items." : "All caught up."}
            </p>
          ) : null}
          <nav aria-label="Board" className="flex flex-col gap-4">
            {Object.entries(groups).map(([name, group]) =>
              group.length || (name === "Needs you" && extraNeeds) ? (
                <section key={name} aria-label={name} className="space-y-0.5">
                  <h2
                    title={
                      name === "Needs you" && attentionCount !== undefined
                        ? `${attentionCount} need attention across all Bots`
                        : undefined
                    }
                    className={cn(
                      "flex items-center gap-1.5 px-2 pt-1 pb-1 text-xs font-semibold tracking-wide",
                      name === "Unread"
                        ? "text-blue"
                        : name === "Recent"
                          ? "font-medium text-muted-foreground"
                          : "text-foreground",
                    )}
                  >
                    {sectionDotClass(name) ? (
                      <span
                        className={cn("inline-block size-1.5 shrink-0 rounded-full", sectionDotClass(name))}
                        aria-hidden
                      />
                    ) : null}
                    <span>{name}</span>
                    {name !== "Recent" ? (
                      <span className="font-mono text-dex-micro font-normal tabular-nums text-muted-foreground">
                        {group.length + (name === "Needs you" ? extraNeeds : 0)}
                      </span>
                    ) : null}
                  </h2>
                  <div className="space-y-0.5">
                    {group.map(({ root, children, unreadItems }) => {
                      const expanded =
                        filter.expanded[root.key] ?? (Boolean(term) || children.some((child) => child.needs));

                      const isCompact = name === "Recent";

                      return (
                        <div key={root.key}>
                          {renderRow({
                            row: root,
                            compact: isCompact,
                            children,
                            expanded,
                            branchUnread: unreadItems,
                          })}
                          {expanded && children.length ? (
                            <div className="mt-0.5 ml-4 space-y-0.5 border-l-2 border-border/70 pl-2">
                              {children.map((child) =>
                                renderRow({
                                  row: child,
                                  compact: true,
                                  isChild: true,
                                }),
                              )}
                            </div>
                          ) : null}
                        </div>
                      );
                    })}
                    {name === "Needs you" && extraNeeds ? (
                      <ul className="px-1">
                        <BoardAttentionControls
                          setup={setup}
                          heldEvents={heldEvents}
                          botOf={(id) => bots.find((item) => item.id === id) ?? { id, name: id }}
                          onNavigate={onNavigate}
                        />
                      </ul>
                    ) : null}
                  </div>
                </section>
              ) : null,
            )}
          </nav>
          {!filter.query.trim() && (extra > 0 || filter.limit > 5) ? (
            <div className="mt-2 flex items-center justify-center gap-1">
              {extra > 0 ? (
                <Button
                  variant="ghost"
                  size="sm"
                  className="text-xs text-muted-foreground"
                  disabled={loading}
                  onClick={() => setFilter({ ...filter, limit: Math.max(30, filter.limit * 2) })}
                >
                  Show more · {extra}
                </Button>
              ) : null}
              {filter.limit > 5 ? (
                <Button
                  variant="ghost"
                  size="sm"
                  className="text-xs text-muted-foreground"
                  onClick={() => setFilter({ ...filter, limit: 5 })}
                >
                  Show less
                </Button>
              ) : null}
            </div>
          ) : null}
          {footer}
        </div>
        <ScrollFadeOverlay visible={fade} surface="sidebar" edge="bottom" />
      </div>
      {open && resize && width !== undefined ? (
        <SidebarResizer
          side="right"
          label="Resize Board"
          controls="chat-session-rail"
          min={sessionRailMinWidth}
          max={resize.max}
          defaultWidth={sessionRailWidth}
          width={width}
          onCommit={(next) => {
            setPreferredWidth(next);
            writeSessionRailWidth(next);
          }}
          onCollapse={resize.onCollapse}
        />
      ) : null}
    </aside>
  );
}
