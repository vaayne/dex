import { useContext, useLayoutEffect, useRef, useState, type MouseEvent } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { useMutation } from "@tanstack/react-query";
import {
  Check,
  CheckCheck,
  ChevronRight,
  GitBranch,
  Plus,
  Pin,
  PinOff,
  Search,
  Columns3,
  ArrowUpRight,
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
import { Failure, Loading } from "./feedback";
import { ScrollFadeOverlay, useScrollFade } from "./scroll-fade";
import { SidebarResizer } from "./sidebar-resizer";
import { ShortcutBadge } from "./shortcut-badge";
import { Button } from "./ui/button";
import { Input, fieldClass } from "./ui/input";
import { Popover, PopoverTrigger, PopoverContent } from "./ui/popover";
import { StatusBadge } from "./ui/status-badge";
import { WorkContext } from "./work-state";

type SessionRailProps = {
  open: boolean;
  drawer?: boolean;
  resize?: { max: number; onCollapse: () => void };
  onNavigate?: () => void;
  botId: string;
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
  const { filter, setFilter, scroll, saveScroll } = useContext(WorkContext)!;
  const { groups, shortcuts, extra, unreadRows } = view;
  const navigate = useNavigate();
  const showHints = useShortcutHints();
  const scroller = useRef<HTMLDivElement>(null);
  const fade = useScrollFade(scroller, "bottom", open);
  const [preferredWidth, setPreferredWidth] = useState(readSessionRailWidth);
  const width = resize ? Math.min(preferredWidth, resize.max) : undefined;
  const [add, setAdd] = useState(false);
  const [taskForm, setTaskForm] = useState(false);
  const target = bots.find((b) => b.id === (filter.bot || botId));

  const newSession = useNewSession((targetBotId, id) => {
    setAdd(false);
    onNavigate?.();
    void navigate({ to: "/b/$botId/s/$sessionId", params: { botId: targetBotId, sessionId: String(id) } });
  });

  const readLabel = `Mark all read (${unreadRows.length}) · ${filter.query.trim() ? "Matches" : filter.bot ? target?.name : "All bots"}`;

  const seen = useMutation({
    mutationFn: (selected: typeof unreadRows) => markWorkSeen({ body: selected, throwOnError: true }),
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
    onNavigate?.();
  }

  function renderRow(row: WorkRow, compact: boolean, children: WorkRow[] = [], expanded = false) {
    const { key, title, session, task, bot, label, unread } = row;
    const current = bot.id === botId && !!session && session.id === currentSessionId;
    const pinned = filter.pins.includes(key);
    const shortcut = showHints ? shortcuts.indexOf(row) + 1 : 0;
    const hoverKey = "rail-session:" + key;
    const signal = unread || (!expanded && children.some((child) => child.unread));
    const taskKey = task?.key ?? session?.taskKey;

    const description = [title, bot.name, taskKey, label, signal ? "Unread" : undefined]
      .filter(Boolean)
      .join(", ");

    const pinLabel = (pinned ? "Unpin " : "Pin ") + title;

    return (
      <div
        key={key}
        className={cn(
          "group/row relative flex min-w-0 items-center rounded-xl pr-1 hover:bg-accent/60",
          current &&
            "bg-sidebar-accent text-sidebar-accent-foreground ring-1 ring-primary/15 before:absolute before:left-0 before:inset-y-2 before:w-1 before:rounded-full before:bg-primary",
        )}
      >
        <Link
          {...workLink(row)}
          data-rail-row=""
          data-rail-key={key}
          aria-current={current ? "page" : undefined}
          aria-label={description}
          title={description}
          onClick={followLink}
          onPointerEnter={() =>
            session && scheduleHoverPrefetch(hoverKey, () => prefetchSession(bot.id, session.id))
          }
          onPointerLeave={() => cancelHoverPrefetch(hoverKey)}
          onPointerDown={() => session && prefetchSession(bot.id, session.id)}
          className={cn(
            "dex-nav-row flex min-w-0 flex-1 items-center gap-2.5 rounded-lg pl-2.5 pr-1 text-sm dex-touch:text-dex-body outline-none focus-visible:ring-2 focus-visible:ring-ring",
            compact ? "dex-touch-row min-h-10" : "min-h-15",
          )}
        >
          <span className="relative shrink-0">
            <BotAvatar bot={bot} size={compact ? 20 : 24} className={compact ? "size-5" : "size-6"} />
            {signal ? (
              <span className="absolute -bottom-0.5 -right-0.5 size-2 rounded-full bg-primary ring-2 ring-sidebar" />
            ) : row.status?.beacon === "running" ? (
              <span className="absolute -bottom-0.5 -right-0.5 dex-beacon" data-tone="running" />
            ) : null}
          </span>
          <span className="flex min-w-0 flex-1 flex-col gap-0.5">
            <span className={cn("truncate", (!compact || signal) && "font-semibold")}>{title}</span>
            {!compact || label ? (
              <span className="flex min-w-0 items-center gap-1 text-xs text-muted-foreground">
                <span className="truncate">
                  {bot.name}
                  {taskKey ? ` · ${taskKey}` : ""}
                </span>
                {label ? (
                  <StatusBadge
                    size="sm"
                    dot={false}
                    status={row.needs ? "needs_attention" : (row.status?.badgeStatus ?? "in_progress")}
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
              {compact && taskKey ? `${taskKey} · ` : ""}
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
        {unread && session ? (
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label={`Mark ${title} as read`}
            title="Mark as read"
            disabled={seen.isPending}
            onClick={() => seen.mutate([session])}
          >
            <Check />
          </Button>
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
      aria-label="Work"
      hidden={!drawer && !open}
      style={resize ? { width, maxWidth: resize.max } : undefined}
      className={cn(
        "dex-session-rail relative flex min-h-0 shrink-0 flex-col bg-sidebar",
        drawer ? "w-full flex-1 overflow-hidden" : "border-l border-border",
        !drawer && !open && "hidden",
      )}
    >
      <div className="dex-session-rail-header flex h-14 shrink-0 items-center gap-1 px-3">
        <h2 className="mr-auto text-2xl font-semibold">Work</h2>
        {unreadRows.length ? (
          <Button
            variant="ghost"
            size="sm"
            className="gap-1 px-1 text-xs text-muted-foreground"
            aria-label={readLabel}
            title={readLabel}
            disabled={seen.isPending}
            onClick={() => seen.mutate(unreadRows)}
          >
            <CheckCheck />
            {unreadRows.length}
          </Button>
        ) : null}
        <select
          aria-label="Filter work by Bot"
          className={cn(fieldClass, "h-9 w-auto min-w-0 max-w-28 px-2 text-sm")}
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
                <QuickAddTask bot={target?.id} bots={bots} selectionActive onCreated={() => setAdd(false)} />
              ) : (
                <>
                  <Button variant="ghost" className="w-full justify-start" onClick={() => setTaskForm(true)}>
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
        {drawer ? (
          <Button variant="ghost" size="icon" aria-label="Close Work" onClick={onNavigate}>
            <X />
          </Button>
        ) : null}
      </div>
      <div className="relative mx-3 mb-2">
        <Search
          aria-hidden
          className="absolute left-2.5 top-1/2 -translate-y-1/2 size-4 text-muted-foreground"
        />
        <Input
          type="search"
          aria-label="Search tasks and sessions"
          placeholder="Search tasks and sessions"
          className="border-transparent bg-accent/70 pl-8 shadow-none"
          value={filter.query}
          onChange={(event) => setFilter({ ...filter, query: event.target.value })}
        />
      </div>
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
          {error ? <Failure title="Could not load work" error={error} retry={onRetry} /> : null}
          {seen.error ? <Failure title="Could not mark as read" error={seen.error} /> : null}
          {!shortcuts.length && loading ? (
            <Loading label="Loading work" bare rows={4} className="p-1" />
          ) : null}
          {!shortcuts.length && !loading && !error ? (
            <p className="p-4 text-center text-sm text-muted-foreground">No matching work.</p>
          ) : null}
          <nav aria-label="Work" className="flex flex-col gap-4">
            {Object.entries(groups).map(([name, group]) =>
              group.length ? (
                <section key={name} aria-label={name}>
                  <h3
                    className={cn(
                      "px-2.5 py-1.5 text-xs font-semibold",
                      name === "Needs you" ? "text-primary" : "text-muted-foreground",
                    )}
                  >
                    {name}
                    {name !== "Recent" && ` · ${group.length}`}
                  </h3>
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
        </div>
        <ScrollFadeOverlay visible={fade} surface="sidebar" edge="bottom" />
      </div>
      <Link
        to="/board"
        onClick={followLink}
        className="flex h-14 shrink-0 items-center gap-2 border-t border-border px-5 text-sm hover:bg-accent"
      >
        <Columns3 className="size-4" />
        View all tasks
        <ArrowUpRight className="ml-auto size-4" />
      </Link>
      {open && resize && width !== undefined ? (
        <SidebarResizer
          side="right"
          label="Resize Work"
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
