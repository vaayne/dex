import { useContext, useLayoutEffect, useRef, useState, type MouseEvent } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  Check,
  CheckCheck,
  ChevronRight,
  GitBranch,
  MessageSquare,
  Plus,
  Pin,
  PinOff,
  Search,
  Maximize2,
  ArrowLeft,
  X,
} from "lucide-react";
import { playHaptic } from "../lib/native-host";
import { cancelHoverPrefetch, prefetchSession, scheduleHoverPrefetch } from "../lib/prefetch";
import {
  readSessionRailWidth,
  sessionRailMinWidth,
  sessionRailWidth,
  writeSessionRailWidth,
  workLink,
  workSessionLink,
  type WorkBot,
  type WorkRow,
  type workView,
} from "../lib/session-rail";
import { markWorkSeen } from "../api/generated/sdk.gen";
import { refreshBoardAttention, queryClient } from "../lib/queries";
import { useShortcutHints } from "../lib/shortcut-hints";
import { switcherTime } from "../lib/session-switcher";
import { cn } from "../lib/utils";
import { QuickAddTask } from "./quick-add-task";
import { BotAvatar } from "./bot-avatar";
import { useNewSession } from "./bot-navigation";
import { InsetCard } from "./page";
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
    searchRequest,
    consumedSearchRef,
  } = useContext(WorkContext)!;

  const searchInput = useRef<HTMLInputElement>(null);
  useLayoutEffect(() => {
    if (open && searchRequest !== consumedSearchRef.current && searchInput.current) {
      consumedSearchRef.current = searchRequest;
      searchInput.current.focus();
    }
  }, [open, searchRequest, consumedSearchRef]);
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
    mutationFn: async (selected: typeof unreadRows) => {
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

  function renderRow(row: WorkRow, compact: boolean, children: WorkRow[] = [], expanded = false) {
    const { key, title, session, task, bot, label, unread, results } = row;
    const version = unreadRows.find((item) => item.botId === bot.id && item.id === session?.id);
    const resultIds = results.filter((result) => !result.read).map((result) => result.runId);

    const current =
      bot.id === botId &&
      !!session &&
      (session.main ? currentSessionId === undefined : session.id === currentSessionId);

    const pinned = filter.pins.includes(key);
    const shortcut = showHints ? shortcuts.indexOf(row) + 1 : 0;
    const hoverKey = "rail-session:" + key;
    const signal = unread || (!expanded && children.some((child) => child.unread));
    const taskKey = task?.key ?? session?.taskKey;
    const sessionLink = workSessionLink(row);

    const description = [title, bot.name, taskKey, label, signal ? "Unread" : undefined]
      .filter(Boolean)
      .join(", ");

    const pinLabel = (pinned ? "Unpin " : "Pin ") + title;

    const handledLabel =
      results.length > 1
        ? `Mark ${results.length} results for ${title} as handled`
        : `Mark result for ${title} as handled`;

    return (
      <div
        key={key}
        className={cn(
          "group/row relative flex min-w-0 items-center pr-1 hover:bg-accent/60",
          current && "bg-sidebar-accent text-sidebar-accent-foreground",
        )}
      >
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
          onPointerEnter={() =>
            session && scheduleHoverPrefetch(hoverKey, () => prefetchSession(bot.id, session.id))
          }
          onPointerLeave={() => cancelHoverPrefetch(hoverKey)}
          onPointerDown={() => session && prefetchSession(bot.id, session.id)}
          className={cn(
            "dex-nav-row flex min-w-0 flex-1 items-center gap-2.5 rounded-none pl-2.5 pr-1 text-sm dex-touch:text-dex-body outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring",
            compact ? "dex-touch-row min-h-10" : "min-h-15",
          )}
        >
          <span className="relative shrink-0">
            <BotAvatar bot={bot} size={compact ? 20 : 24} className={compact ? "size-5" : "size-6"} />
            {signal ? (
              <span className="absolute -bottom-0.5 -right-0.5 size-2 rounded-full bg-blue-solid ring-2 ring-sidebar" />
            ) : row.status?.beacon === "running" ? (
              <span className="absolute -bottom-0.5 -right-0.5 dex-beacon" data-tone="running" />
            ) : null}
          </span>
          <span className="flex min-w-0 flex-1 flex-col gap-0.5">
            <span className="flex min-w-0 items-center gap-1.5">
              {taskKey ? (
                <span className="shrink-0 rounded-dex-row bg-muted px-1.5 py-0.5 font-mono text-dex-micro font-medium text-muted-foreground">
                  {taskKey}
                </span>
              ) : null}
              <span className={cn("min-w-0 truncate", (!compact || signal) && "font-semibold")}>{title}</span>
            </span>
            {!compact || label ? (
              <span className="flex min-w-0 items-center gap-1 text-xs text-muted-foreground">
                <span className="truncate">
                  {bot.name}
                  {results.length > 1 ? ` · ${results.length} results` : ""}
                </span>
                {label ? (
                  <StatusBadge
                    size="sm"
                    dot={false}
                    status={
                      label === "Failed"
                        ? "failed"
                        : row.needs
                          ? "needs_attention"
                          : (row.status?.badgeStatus ?? "in_progress")
                    }
                    label={label}
                    className="shrink-0"
                  />
                ) : null}
              </span>
            ) : null}
          </span>
          {shortcut ? (
            <ShortcutBadge keys={`⌘⌥${shortcut}`} />
          ) : !children.length ? (
            <span className="shrink-0 text-xs tabular-nums text-muted-foreground">
              {switcherTime(row.updatedAt, now)}
            </span>
          ) : null}
        </Link>
        {children.length ? (
          <Button
            variant="ghost"
            size="sm"
            aria-label={`${title}, ${children.length} child sessions`}
            aria-expanded={expanded}
            onClick={() => setFilter({ ...filter, expanded: { ...filter.expanded, [key]: !expanded } })}
            className="gap-0.5 px-1 text-xs text-muted-foreground"
          >
            <GitBranch />
            {children.length}
            <ChevronRight className={cn(expanded && "rotate-90")} />
          </Button>
        ) : null}
        {version || resultIds.length > 0 ? (
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={`Mark ${title} as read`}
            title="Mark as read"
            disabled={seen.isPending}
            onClick={() => {
              if (version) seen.mutate([version]);

              if (resultIds.length) readResults.mutate(resultIds);
            }}
          >
            <Check />
          </Button>
        ) : null}
        {results.length ? (
          <Button
            variant="ghost"
            size="icon-sm"
            title="Mark result as handled"
            aria-label={handledLabel}
            disabled={dismissResults.isPending}
            onClick={() => dismissResults.mutate(results.map((result) => result.runId))}
          >
            <CheckCheck />
          </Button>
        ) : null}
        {sessionLink ? (
          <Link
            {...sessionLink}
            aria-label={`Open live session for ${title}`}
            title="Open live session"
            onClick={followLink}
            className="inline-flex size-7 shrink-0 items-center justify-center rounded-dex-row text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:opacity-100 focus-visible:ring-2 focus-visible:ring-ring pointer-fine:opacity-0 group-hover/row:opacity-100"
          >
            <MessageSquare className="size-3.5" aria-hidden />
          </Link>
        ) : null}
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={pinLabel}
          title={pinLabel}
          className={cn(
            "text-muted-foreground",
            !pinned && "pointer-fine:opacity-0 group-hover/row:opacity-100 focus-visible:opacity-100",
          )}
          onClick={() =>
            setFilter({
              ...filter,
              pins: pinned ? filter.pins.filter((id) => id !== key) : [...filter.pins, key],
            })
          }
        >
          {pinned ? <PinOff /> : <Pin />}
        </Button>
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
      <div className="dex-session-rail-header flex h-14 shrink-0 items-center gap-1 px-3">
        {full && fullBoardReturn ? (
          <Button
            variant="ghost"
            size="icon"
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
            <ArrowLeft />
          </Button>
        ) : null}
        {full ? (
          <h1
            id="page-title"
            tabIndex={-1}
            className="mr-auto font-display text-2xl font-semibold max-sm:sr-only"
          >
            Board
          </h1>
        ) : (
          <h2 className="mr-auto font-display text-2xl font-semibold">Board</h2>
        )}
        <div className="ml-auto flex items-center gap-1">
          {unreadCount ? (
            <Button
              variant="ghost"
              size="sm"
              className="gap-1 px-1 text-xs text-muted-foreground"
              aria-label={readLabel}
              title={readLabel}
              disabled={seen.isPending || readResults.isPending}
              onClick={() => {
                seen.mutate(unreadRows);

                if (unreadResults.length) readResults.mutate(unreadResults);
              }}
            >
              <CheckCheck />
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
            <PopoverTrigger render={<Button variant="ghost" size="icon" aria-label="New task or session" />}>
              <Plus />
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
              className="inline-flex size-9 items-center justify-center rounded-dex-field hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring"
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
            <Button variant="ghost" size="icon" aria-label="Close Board" onClick={onNavigate}>
              <X />
            </Button>
          ) : null}
        </div>
      </div>
      <div className="mx-3 mb-2 flex gap-2">
        <select
          aria-label="Filter Board by Bot"
          className={cn(fieldClass, "h-9 min-w-0 flex-1 px-2 text-sm max-sm:h-11 pointer-coarse:h-11")}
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
        <Button
          variant="outline"
          aria-pressed={!!filter.unreadOnly}
          className="px-3 max-sm:min-h-11 pointer-coarse:min-h-11"
          onClick={() => setFilter({ ...filter, unreadOnly: !filter.unreadOnly, limit: 5 })}
        >
          <span className="size-2 rounded-full bg-blue-solid" />
          Unread
        </Button>
      </div>
      <div className="relative mx-3 mb-2">
        <Search
          aria-hidden
          className="absolute left-2.5 top-1/2 -translate-y-1/2 size-4 text-muted-foreground"
        />
        <Input
          ref={searchInput}
          data-board-search=""
          type="search"
          aria-label="Search tasks and sessions"
          placeholder="Search tasks and sessions"
          className="pl-8 max-sm:min-h-11 pointer-coarse:min-h-11"
          value={filter.query}
          onChange={(event) => setFilter({ ...filter, query: event.target.value })}
        />
      </div>
      <div className="dex-scroll-fade-host relative flex min-h-0 flex-1 flex-col">
        <div
          ref={scroller}
          role="region"
          aria-label="Session list"
          className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-3 pt-1 pb-3"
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
              className="mb-3 flex min-h-11 items-center gap-2 rounded-dex-field border border-border bg-card px-3 text-sm hover:bg-accent"
            >
              <BotAvatar bot={target} size={20} />
              <span className="flex-1">
                {target.id === botId ? "Back to" : "Open"} {target.name} Main
              </span>
              <ChevronRight className="size-4" />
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
            <Loading label="Loading Board" bare rows={4} className="p-1" />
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
                <section key={name} aria-label={name}>
                  <h2
                    title={
                      name === "Needs you" && attentionCount !== undefined
                        ? `${attentionCount} need attention across all Bots`
                        : undefined
                    }
                    className={cn(
                      "px-0.5 py-1.5 font-display text-lg font-semibold",
                      name === "Needs you" ? "text-foreground" : "text-muted-foreground",
                    )}
                  >
                    {name === "Needs you" ? (
                      <span className="mr-2 inline-block size-2 rounded-full bg-orange-solid" aria-hidden />
                    ) : null}
                    {name}
                    {name !== "Recent" && ` · ${group.length + (name === "Needs you" ? extraNeeds : 0)}`}
                  </h2>
                  <InsetCard className="divide-y divide-border/60">
                    {group.map(({ root, children }) => {
                      const expanded = filter.expanded[root.key] ?? children.some((child) => child.needs);

                      return (
                        <div key={root.key}>
                          {renderRow(root, name === "Recent", children, expanded)}
                          {expanded && children.length ? (
                            <div className="ml-5 border-l border-border pl-1">
                              {children.map((child) => renderRow(child, true))}
                            </div>
                          ) : null}
                        </div>
                      );
                    })}
                    {name === "Needs you" && extraNeeds ? (
                      <ul>
                        <BoardAttentionControls
                          setup={setup}
                          heldEvents={heldEvents}
                          botOf={(id) => bots.find((item) => item.id === id) ?? { id, name: id }}
                          onNavigate={onNavigate}
                        />
                      </ul>
                    ) : null}
                  </InsetCard>
                  {name === "Recent" && !filter.query.trim() && (extra > 0 || filter.limit > 5) ? (
                    <div className="flex items-center justify-center">
                      {extra > 0 ? (
                        <Button
                          variant="ghost"
                          size="sm"
                          className="text-muted-foreground"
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
                          className="text-muted-foreground"
                          onClick={() => setFilter({ ...filter, limit: 5 })}
                        >
                          Show less
                        </Button>
                      ) : null}
                    </div>
                  ) : null}
                </section>
              ) : null,
            )}
          </nav>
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
