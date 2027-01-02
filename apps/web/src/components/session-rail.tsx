import { projectBot } from "../lib/bot-scope";
import { listProjectsOptions } from "../api/generated/@tanstack/react-query.gen";
import { useContext, useLayoutEffect, useRef, useState, type MouseEvent } from "react";
import { Link, useLocation } from "@tanstack/react-router";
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
  type WorkBranchView,
  type workView,
} from "../lib/session-rail";
import { markWorkSeen } from "../api/generated/sdk.gen";
import type { WorkUnread } from "../api/generated/types.gen";
import { refreshBoardAttention, queryClient } from "../lib/queries";
import { useShortcutHints } from "../lib/shortcut-hints";
import { switcherTime } from "../lib/session-switcher";
import { cn } from "../lib/utils";
import { BotAvatar } from "./bot-avatar";
import { Failure, Loading } from "./feedback";
import { ScrollFadeOverlay, useScrollFade } from "./scroll-fade";
import { SidebarResizer } from "./sidebar-resizer";
import { ShortcutBadge } from "./shortcut-badge";
import { Button } from "./ui/button";
import { Input, fieldClass } from "./ui/input";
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
  chatBot: string | undefined;
  projectId?: string;
  full?: boolean;
  footer?: React.ReactNode;
  bots: WorkBot[];
  projectLoading?: boolean;
  currentSessionId?: number;
  view: ReturnType<typeof workView>;
  now: number;
  loading: boolean;
  error?: unknown;
  onRetry: () => void;
  onOpenCreate?: () => void;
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
  chatBot,
  projectId,
  bots,
  projectLoading,
  currentSessionId,
  view,
  now,
  loading,
  error,
  onRetry,
  onOpenCreate,
}: SessionRailProps) {
  const href = useLocation({ select: (location) => location.href });

  const {
    filter,
    setFilter,
    scroll,
    saveScroll,
    setDrawerReturn,
    searchExpanded,
    setSearchExpanded,
    searchRequest,
    consumedSearchRef,
  } = useContext(WorkContext)!;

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
  const projectFilter = chatBot?.startsWith("project:") ? chatBot.slice("project:".length) : undefined;

  const items = projectFilter
    ? { setup: [], held: undefined, questions: [], results: [] }
    : attentionItems(summary.data, held.data, chatBot);

  const controlsError = summary.error ?? held.error;
  const term = filter.query.trim().toLowerCase();

  const [searchExpandState, setSearchExpandState] = useState<{
    term: string;
    keys: Record<string, boolean>;
  }>({ term: "", keys: {} });

  const toggleBranch = (key: string, currentExpanded: boolean) => {
    if (term) {
      setSearchExpandState((prev) => {
        const keys = prev.term === term ? { ...prev.keys } : {};
        keys[key] = !currentExpanded;

        return { term, keys };
      });

      return;
    }

    setFilter({ ...filter, expanded: { ...filter.expanded, [key]: !currentExpanded } });
  };

  const setup = filter.unreadOnly ? [] : items.setup.filter((item) => item.name.toLowerCase().includes(term));
  const heldEvents = filter.unreadOnly || term ? undefined : items.held;
  const extraNeeds = setup.length + (heldEvents?.total ?? 0);
  const readResults = useReadResults();
  const dismissResults = useDismissResults();
  const { groups, shortcuts, extra, unreadRows, unreadResults, attentionCount } = view;
  const showHints = useShortcutHints();
  const scroller = useRef<HTMLDivElement>(null);
  const fade = useScrollFade(scroller, "bottom", open);
  const [preferredWidth, setPreferredWidth] = useState(readSessionRailWidth);
  const width = resize ? Math.min(preferredWidth, resize.max) : undefined;
  const projects = useQuery({ ...listProjectsOptions(), enabled: open });
  const target = bots.find((b) => b.id === botId);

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

    if (
      drawer &&
      (event.currentTarget.pathname === "/board" || event.currentTarget.pathname.startsWith("/board/"))
    ) {
      setDrawerReturn(window.location.pathname + window.location.search);

      return;
    }

    onNavigate?.();
  }

  function collectBranchResultIds(branch: WorkBranchView): string[] {
    const own = branch.root.results.filter((result) => !result.read).map((result) => result.runId);

    for (const child of branch.children) {
      own.push(...collectBranchResultIds(child));
    }

    return own;
  }

  function renderRow({
    branch,
    compact,
    depth = 0,
    rootOwnerBotId,
    expanded = false,
  }: {
    branch: WorkBranchView;
    compact: boolean;
    depth?: number;
    rootOwnerBotId: string;
    expanded?: boolean;
  }) {
    const isChild = depth > 0;
    const row = branch.root;
    const children = branch.children;
    const branchUnread = branch.unreadItems;

    const {
      key,
      title,
      session,
      task,
      bot: owner,
      label,
      badgeStatus,
      badgeTone,
      beacon,
      unread,
      results,
    } = row;

    const bot = projectBot(owner, projects.data?.projects, task?.projectId ?? session?.projectId);

    const ownerRecord =
      (task?.ownerBotId ? bots.find((candidate) => candidate.id === task.ownerBotId) : undefined) ?? owner;

    const ownerBot = projectBot(ownerRecord, projects.data?.projects, task?.projectId ?? session?.projectId);
    const isTaskRoot = Boolean(task);

    const executorDiffers = isChild
      ? owner.id !== rootOwnerBotId
      : Boolean(task?.ownerBotId && task.ownerBotId !== owner.id);

    const childMeta = isChild && executorDiffers ? bot.name : undefined;

    const rowUnreadItems = branchUnread.length
      ? branchUnread
      : unreadRows.filter((item) => item.botId === bot.id && item.id === session?.id);

    const resultIds = collectBranchResultIds(branch);

    const current =
      bot.id === botId &&
      !!session &&
      (session.main ? currentSessionId === undefined : session.id === currentSessionId);

    const pinned = filter.pins.includes(key);
    const shortcut = showHints && !isChild ? shortcuts.indexOf(row) + 1 : 0;
    const hoverKey = "rail-session:" + key;
    const signal = unread || (!expanded && branch.hasUnread);
    const collapsedNeeds = !expanded && children.length > 0 && branch.hasNeeds;
    const collapsedActive = !expanded && children.length > 0 && branch.hasActive;
    const taskKey = isChild ? undefined : (task?.key ?? session?.taskKey);

    const showSubtitle =
      bot.settingsReadOnly || Boolean(label) || Boolean(childMeta) || (!isChild && !compact);

    const canMarkRead = rowUnreadItems.length > 0 || resultIds.length > 0;
    const hasHoverActions = true;
    const descendantCount = branch.descendantCount;

    const description = [
      title,
      isTaskRoot ? ownerBot.name : bot.name,
      taskKey,
      label,
      signal ? "Unread" : undefined,
      collapsedNeeds ? "Descendants need attention" : undefined,
      !isChild && descendantCount > 0 && !expanded ? `${descendantCount} child sessions` : undefined,
    ]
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
        {depth >= 4 ? (
          <span aria-hidden className="shrink-0 text-xs text-muted-foreground/70">
            ↳
          </span>
        ) : null}
        <span className="relative shrink-0">
          <BotAvatar
            bot={bot}
            size={isChild ? 16 : showSubtitle ? 22 : 18}
            className={isChild ? "size-4" : showSubtitle ? "size-5.5" : "size-4.5"}
          />
          {signal ? (
            <span className="absolute -bottom-0.5 -right-0.5 size-2 rounded-full bg-blue-solid ring-2 ring-sidebar" />
          ) : collapsedNeeds ? (
            <span className="absolute -bottom-0.5 -right-0.5 size-2 rounded-full bg-orange-solid ring-2 ring-sidebar" />
          ) : beacon === "running" || collapsedActive ? (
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
                {childMeta ?? (isTaskRoot ? ownerBot.name : bot.name)}
                {isTaskRoot && taskKey ? ` · ${taskKey}` : ""}
                {!isChild && task?.ownerBotId && task.ownerBotId !== owner.id ? ` · run by ${bot.name}` : ""}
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
            {descendantCount}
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
            onClick={() => toggleBranch(key, expanded)}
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
            aria-label={`${title}, ${descendantCount} child sessions`}
            aria-expanded={expanded}
            onClick={() => toggleBranch(key, expanded)}
            className="mr-1 h-6 shrink-0 gap-0.5 rounded-dex-row px-1.5 text-xs tabular-nums text-muted-foreground hover:text-foreground"
          >
            <GitBranch className="size-3.5" />
            {descendantCount}
            <ChevronRight className={cn("size-3.5 transition-transform", expanded && "rotate-90")} />
          </Button>
        ) : null}
        <div
          className={cn(
            "z-10 flex shrink-0 items-center gap-0.5 pr-1 pointer-fine:absolute pointer-fine:top-1/2 pointer-fine:-translate-y-1/2 pointer-fine:rounded-dex-row pointer-fine:bg-sidebar/95 pointer-fine:px-0.5 pointer-fine:opacity-0 pointer-fine:backdrop-blur-xs pointer-fine:transition-opacity pointer-fine:group-hover/row:opacity-100 pointer-fine:group-focus-within/row:opacity-100",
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

  function renderBranch(branch: WorkBranchView, depth: number, compact: boolean, rootOwnerBotId: string) {
    // New search terms auto-expand matching branches even if previously collapsed,
    // while manual collapse within the same search term still works.
    const expanded = term
      ? searchExpandState.term === term && searchExpandState.keys[branch.root.key] !== undefined
        ? searchExpandState.keys[branch.root.key]
        : true
      : (filter.expanded[branch.root.key] ?? branch.children.some((child) => child.hasNeeds));

    const nextDepth = depth + 1;

    return (
      <div key={branch.root.key} data-rail-depth={depth}>
        {renderRow({ branch, compact: depth > 0 || compact, depth, rootOwnerBotId, expanded })}
        {expanded && branch.children.length ? (
          <div
            className={cn(
              "mt-0.5 space-y-0.5",
              nextDepth <= 3 ? "ml-3 border-l-2 border-border/70 pl-2" : "ml-0 pl-0",
            )}
          >
            {branch.children.map((child) => renderBranch(child, nextDepth, true, rootOwnerBotId))}
          </div>
        ) : null}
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
        {full ? (
          <h1
            id="page-title"
            tabIndex={-1}
            className="shrink-0 font-display text-xl font-semibold max-lg:sr-only"
          >
            Board
          </h1>
        ) : (
          <h2 className="shrink-0 font-display text-xl font-semibold">Board</h2>
        )}
        <div className="ml-auto flex min-w-0 items-center gap-0.5">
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
              "size-7 shrink-0 text-muted-foreground hover:text-foreground max-lg:size-11 pointer-coarse:size-11",
              searchOpen && "bg-accent text-foreground",
            )}
          >
            <Search className="size-4" aria-hidden />
          </Button>
          {unreadCount ? (
            <Button
              variant="ghost"
              size="sm"
              className="h-7 shrink-0 gap-0.5 px-1 text-xs text-muted-foreground max-lg:h-11 max-lg:px-2 pointer-coarse:h-11 pointer-coarse:px-2"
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
          <Button
            variant="ghost"
            size="icon-sm"
            disabled={projectLoading || !target || !onOpenCreate}
            onClick={() => onOpenCreate?.()}
            className="size-7 shrink-0 max-lg:size-11 pointer-coarse:size-11"
            aria-label="New task or session"
          >
            <Plus className="size-4" />
          </Button>
          {!full ? (
            <Link
              to="/board"
              search={{
                project: projectFilter ?? projectId,
                bot: projectFilter ? undefined : filter.bot || undefined,
                q: filter.query || undefined,
              }}
              state={{ returnTo: href }}
              aria-label="Expand Board to full page"
              disabled={projectLoading}
              title="Expand Board to full page"
              className="inline-flex size-7 shrink-0 items-center justify-center rounded-dex-field aria-disabled:cursor-not-allowed aria-disabled:opacity-50 hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring max-lg:size-11 pointer-coarse:size-11"
              onClick={projectLoading ? undefined : followLink}
            >
              <Maximize2 className="size-4" />
            </Link>
          ) : null}
          {drawer ? (
            <Button
              variant="ghost"
              size="icon-sm"
              className="size-7 shrink-0 max-lg:size-11 pointer-coarse:size-11"
              aria-label="Close Board"
              onClick={onNavigate}
            >
              <X className="size-4" />
            </Button>
          ) : null}
        </div>
      </div>
      <div className="shrink-0 px-2.5 pb-1.5">
        <select
          aria-label="Filter Board by Bot"
          className={cn(
            fieldClass,
            "h-7 w-full min-w-0 rounded-dex-field px-2 text-xs max-lg:h-11 pointer-coarse:h-11",
          )}
          value={chatBot ?? ""}
          onChange={(event) => setFilter({ ...filter, bot: event.target.value, limit: 5 })}
        >
          <option value="">All bots</option>
          {bots.map((bot) => (
            <option key={bot.id} value={bot.id}>
              {projectBot(bot).name}
            </option>
          ))}
          {projects.data?.projects.length ? (
            <optgroup label="Projects">
              {projects.data.projects.map((proj) => (
                <option key={proj.id} value={`project:${proj.id}`}>
                  {proj.name}
                </option>
              ))}
            </optgroup>
          ) : null}
        </select>
      </div>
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
            className="h-8 border-transparent bg-muted/55 pr-8 pl-8 text-xs focus-visible:border-ring focus-visible:bg-card max-lg:min-h-10 pointer-coarse:min-h-10"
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
            className="absolute right-0.5 top-1/2 -translate-y-1/2 size-7 text-muted-foreground hover:text-foreground max-lg:size-9 pointer-coarse:size-9"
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
          {target &&
          !target.settingsReadOnly &&
          ((botId && currentSessionId !== undefined) || (chatBot && chatBot !== botId)) ? (
            <Link
              to="/b/$botId"
              params={{ botId: target.id }}
              activeOptions={{ exact: true }}
              onClick={followLink}
              className="mb-1 flex min-h-8 items-center gap-1.5 rounded-dex-field px-2 py-1 text-xs font-medium text-muted-foreground outline-none transition-colors hover:bg-accent/65 hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring max-lg:min-h-10 pointer-coarse:min-h-10"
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
              {term || chatBot || filter.unreadOnly ? "No matching items." : "All caught up."}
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
                    {group.map((branch) =>
                      renderBranch(
                        branch,
                        0,
                        name === "Recent",
                        branch.root.task?.ownerBotId ?? branch.root.bot.id,
                      ),
                    )}
                    {name === "Needs you" && extraNeeds ? (
                      <ul className="px-1">
                        <BoardAttentionControls
                          setup={setup}
                          heldEvents={heldEvents}
                          botOf={(id) => {
                            const bot = bots.find((item) => item.id === id);

                            return bot ? projectBot(bot) : { id, name: "Bot" };
                          }}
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
