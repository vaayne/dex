import { useId, useLayoutEffect, useMemo, useRef, useState, type MouseEvent } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Check, CheckCheck, ChevronRight, GitBranch, Plus } from "lucide-react";
import type { BoardAttention, Bot, Session, TaskSummary } from "../api/generated/types.gen";
import { listBotsOptions } from "../api/generated/@tanstack/react-query.gen";
import { botStatus } from "../lib/board-attention";
import { useNow } from "../lib/clock";
import { playHaptic } from "../lib/native-host";
import { cancelHoverPrefetch, prefetchSession, scheduleHoverPrefetch } from "../lib/prefetch";
import { sessionRailShortcutTargets } from "../lib/session-rail";
import { markSessionsSeen } from "../lib/session-seen";
import { useShortcutHints } from "../lib/shortcut-hints";
import { sessionDisplayTitle } from "../lib/session-title";
import {
  switcherGroups,
  switcherKey,
  switcherRowStatus,
  switcherSessionState,
  switcherSessions,
  switcherTaskAttentionMap,
  switcherTaskKey,
  switcherTime,
  switcherUnread,
  switcherView,
  type SwitcherNode,
  type SwitcherSession,
  type SwitcherStatusMeta,
} from "../lib/session-switcher";
import { cn } from "../lib/utils";
import { BotAvatar } from "./bot-avatar";
import { useNewSession } from "./bot-navigation";
import { Failure, Loading } from "./feedback";
import { ScrollFadeOverlay, useScrollFade } from "./scroll-fade";
import { ShortcutBadge } from "./shortcut-badge";
import { Button } from "./ui/button";
import { StatusBadge } from "./ui/status-badge";

const groupLabels = { active: "Active", recent: "Recent" } as const;

const linkClass =
  "dex-switcher-row flex min-w-0 flex-1 items-center gap-2 rounded-lg px-2.5 text-dex-detail dex-touch:text-dex-body font-medium outline-none hover:bg-accent/60 focus-visible:ring-2 focus-visible:ring-ring disabled:pointer-events-none disabled:opacity-50";

const activeRowClass =
  'relative bg-sidebar-accent font-semibold text-sidebar-accent-foreground ring-1 ring-primary/15 focus-visible:ring-2 focus-visible:ring-ring before:content-[""] before:absolute before:left-0 before:top-2 before:bottom-2 before:w-1 before:rounded-full before:bg-primary';

function rowOptionId(key: string) {
  return `session-rail-option-${key.replace(/[^a-zA-Z0-9_-]+/g, "-")}`;
}

function RailStatusDot({ meta }: { meta: SwitcherStatusMeta }) {
  if (meta.beacon) {
    return <span aria-hidden className="dex-beacon" data-tone={meta.beacon} />;
  }

  return <span aria-hidden className="size-2 shrink-0 rounded-full bg-muted-foreground" />;
}

export type SessionRailProps = {
  open: boolean;
  drawer?: boolean;
  onNavigate?: () => void;
  botId: string;
  bot: Bot;
  currentSessionId?: number;
  onMain: boolean;
  sessions?: readonly Session[];
  loading: boolean;
  error?: unknown;
  onRetry?: () => void;
  board?: BoardAttention;
  tasks?: readonly TaskSummary[];
};

/**
 * Desktop Chat session rail. It stays in BotPane so a single click switches
 * Sessions without closing the rail or resetting the list scroll position.
 * On narrow desktop widths, BotPane renders the same component inside a right
 * drawer. BotPane owns its queries and unread refresh.
 */
export function SessionRail({
  open,
  drawer = false,
  onNavigate,
  botId,
  bot,
  currentSessionId,
  onMain,
  sessions,
  loading,
  error,
  onRetry,
  board,
  tasks,
}: SessionRailProps) {
  const navigate = useNavigate();
  const now = useNow();
  const showHints = useShortcutHints();
  const botsQuery = useQuery(listBotsOptions());
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const [pendingReadKeys, setPendingReadKeys] = useState<ReadonlySet<string>>(() => new Set());
  const scroller = useRef<HTMLDivElement>(null);
  const savedScroll = useRef(0);
  const listId = useId();
  const fade = useScrollFade(scroller, "bottom", open);

  // A Session in another Bot opens on its own Bot route.
  const rows = useMemo(() => switcherSessions(botId, sessions ?? []), [botId, sessions]);

  const recent = useMemo(
    () => new Set((board?.recent ?? []).map((row) => `${row.botId}:${row.id}`)),
    [board?.recent],
  );

  const attentionTasks = useMemo(
    () => switcherTaskAttentionMap(tasks, board?.taskAttention),
    [tasks, board?.taskAttention],
  );

  const current = !onMain && currentSessionId !== undefined ? `${botId}:${currentSessionId}` : undefined;
  const view = switcherView(rows, { query: "", now, recent, current, attentionTasks });

  const shortcutLabels = useMemo(() => {
    const labels = new Map<string, string>();

    for (const item of sessionRailShortcutTargets(view.groups)) {
      if (item.target === "session") labels.set(item.key, `⌘⌥${item.slot}`);
    }

    return labels;
  }, [view.groups]);

  const unreadRows = rows.filter(
    (row) =>
      !pendingReadKeys.has(switcherKey(row)) && switcherUnread(row, switcherSessionState(row, now), recent),
  );

  const hasRows = Object.values(view.groups).some((group) => group.length > 0);
  const hasAnySession = rows.length > 0;

  const newSession = useNewSession((targetBotId, id) => {
    onNavigate?.();
    void navigate({
      to: "/b/$botId/s/$sessionId",
      params: { botId: targetBotId, sessionId: String(id) },
    });
  });

  const seen = useMutation({
    mutationFn: (selected: readonly SwitcherSession[]) => markSessionsSeen(selected, [botId]),
    onMutate: (selected) => {
      setPendingReadKeys((previous) => {
        const next = new Set(previous);

        for (const row of selected) next.add(switcherKey(row));

        return next;
      });
    },
    onSettled: (_data, _error, selected) => {
      setPendingReadKeys((previous) => {
        const next = new Set(previous);

        for (const row of selected) next.delete(switcherKey(row));

        return next;
      });
    },
  });

  // Collapsing uses hidden layout to release the width. Keep the scroll position
  // for the next expand without moving it during Session switches.
  useLayoutEffect(() => {
    if (!open) return;

    const node = scroller.current;

    if (node) node.scrollTop = savedScroll.current;
  }, [open]);

  function followLink(event: MouseEvent<HTMLAnchorElement>) {
    if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;

    if (event.currentTarget.pathname === window.location.pathname) event.preventDefault();

    playHaptic("selection");
    onNavigate?.();
  }

  function ownerName(session: { botId?: string; botName?: string }) {
    if (session.botId === undefined || session.botId === botId) return undefined;

    return (
      session.botName ?? botsQuery.data?.bots.find((item) => item.id === session.botId)?.name ?? session.botId
    );
  }

  function sessionBot(session: { botId?: string; botName?: string }) {
    if (session.botId === undefined || session.botId === botId) return bot;

    return (
      botsQuery.data?.bots.find((item) => item.id === session.botId) ?? {
        id: session.botId,
        name: session.botName ?? session.botId,
      }
    );
  }

  function renderRow(
    node: SwitcherNode,
    options?: {
      history?: boolean;
      branch?: { count: number; open: boolean; unread: boolean };
      shortcut?: string;
    },
  ) {
    const { session } = node;
    const key = switcherKey(session);
    const isCurrent = key === current;
    const state = switcherSessionState(session, now);
    const unread = !pendingReadKeys.has(key) && switcherUnread(session, state, recent);
    const branch = options?.branch;
    const signal = unread || !!(branch && !branch.open && branch.unread);
    const statusMeta = switcherRowStatus(session, state, signal, attentionTasks);
    const title = sessionDisplayTitle(session);
    const foreign = ownerName(session);
    const rowBot = sessionBot(session);
    const hoverKey = `rail-session:${key}`;
    const taskKey = switcherTaskKey(node);
    const quiet = Boolean(options?.history && !isCurrent && !statusMeta);

    return (
      <div key={key} className="flex min-w-0 items-center gap-0.5">
        <Link
          to="/b/$botId/s/$sessionId"
          params={{ botId: session.botId, sessionId: String(session.id) }}
          id={rowOptionId(key)}
          data-rail-row=""
          data-rail-key={key}
          aria-current={isCurrent ? "page" : undefined}
          aria-label={[title, statusMeta?.label, foreign].filter(Boolean).join(", ")}
          title={statusMeta ? `${title} · ${statusMeta.label}` : title}
          onClick={followLink}
          onPointerEnter={() =>
            scheduleHoverPrefetch(hoverKey, () => prefetchSession(session.botId, session.id))
          }
          onPointerLeave={() => cancelHoverPrefetch(hoverKey)}
          onPointerDown={() => prefetchSession(session.botId, session.id)}
          className={cn(
            linkClass,
            "group/row dex-nav-row",
            statusMeta ? "py-1.5" : "min-h-9",
            isCurrent
              ? activeRowClass
              : quiet
                ? "text-muted-foreground hover:text-foreground"
                : "text-foreground",
          )}
        >
          <span className="relative flex size-5 shrink-0 items-center justify-center">
            <BotAvatar bot={rowBot} size={20} className="size-5 shrink-0 rounded-full" />
            {statusMeta ? (
              <span className="absolute -right-0.5 -bottom-0.5 flex rounded-full ring-2 ring-sidebar">
                <RailStatusDot meta={statusMeta} />
              </span>
            ) : null}
          </span>
          {statusMeta ? (
            <span className="flex min-w-0 flex-1 flex-col gap-0.5">
              <span className="flex min-w-0 items-center gap-2">
                <span className="min-w-0 flex-1 truncate font-medium">{title}</span>
                {options?.shortcut ? (
                  <ShortcutBadge keys={options.shortcut} />
                ) : (
                  <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
                    {switcherTime(session.updatedAt, now)}
                  </span>
                )}
              </span>
              <span className="flex min-w-0 items-center gap-1.5">
                <StatusBadge
                  size="sm"
                  dot={false}
                  status={statusMeta.badgeStatus}
                  tone={statusMeta.tone}
                  label={statusMeta.label}
                  className="shrink-0"
                />
                {taskKey ? (
                  <span className="shrink-0 rounded-full bg-secondary px-1.5 font-mono text-xs text-secondary-foreground">
                    {taskKey}
                  </span>
                ) : null}
                {foreign ? (
                  <span className="min-w-0 truncate text-xs text-muted-foreground">{foreign}</span>
                ) : null}
              </span>
            </span>
          ) : (
            <>
              <span className="min-w-0 flex-1 truncate">{title}</span>
              {taskKey ? (
                <span className="shrink-0 font-mono text-xs text-muted-foreground">{taskKey}</span>
              ) : null}
              {foreign ? (
                <span className="max-w-16 shrink-0 truncate text-xs text-muted-foreground">{foreign}</span>
              ) : null}
              {options?.shortcut ? (
                <ShortcutBadge keys={options.shortcut} />
              ) : (
                <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
                  {switcherTime(session.updatedAt, now)}
                </span>
              )}
            </>
          )}
        </Link>
        {branch?.count ? (
          <Button
            variant="ghost"
            size="sm"
            type="button"
            aria-label={`${title}, ${branch.count} child ${branch.count === 1 ? "session" : "sessions"}`}
            aria-expanded={branch.open}
            title={`${branch.count} child ${branch.count === 1 ? "session" : "sessions"}`}
            onClick={(event) => {
              event.stopPropagation();
              setExpanded((choices) => ({ ...choices, [key]: !branch.open }));
            }}
            className="h-7 shrink-0 gap-1 rounded-md bg-muted/60 px-1.5 font-mono text-xs text-muted-foreground tabular-nums hover:bg-accent hover:text-foreground"
          >
            <GitBranch className="size-3.5 shrink-0" aria-hidden />
            <span>{branch.count}</span>
            <ChevronRight
              className={cn(
                "size-3.5 shrink-0 transition-transform duration-150",
                branch.open && "rotate-90",
              )}
              aria-hidden
            />
          </Button>
        ) : null}
        {unread ? (
          <Button
            variant="ghost"
            size="icon-sm"
            type="button"
            aria-label={`Mark ${title} as read`}
            title="Mark as read"
            disabled={seen.isPending}
            className="shrink-0 text-muted-foreground"
            onClick={() => {
              seen.mutate([session]);
            }}
          >
            <Check aria-hidden />
          </Button>
        ) : null}
      </div>
    );
  }

  function renderMain() {
    const mainStatus = botStatus(botId, board, now);

    return (
      <Link
        to="/b/$botId"
        params={{ botId }}
        activeOptions={{ exact: true }}
        aria-current={onMain ? "page" : undefined}
        aria-label={onMain ? "Main chat" : "Return to Main chat"}
        title={`${bot.name} · Main chat`}
        onClick={followLink}
        className={cn(
          linkClass,
          "dex-nav-row min-h-9",
          onMain ? activeRowClass : "font-medium text-foreground",
        )}
      >
        <BotAvatar bot={bot} size={20} className="size-5 shrink-0 rounded-full" />
        <span className="min-w-0 flex-1 truncate">Main chat</span>
        {showHints ? (
          <ShortcutBadge keys="⌘⌥1" className="ml-auto" />
        ) : mainStatus ? (
          <StatusBadge
            size="sm"
            status={mainStatus === "needs" ? "needs_attention" : "working"}
            tone={mainStatus === "needs" ? "notice" : "accent"}
            label={mainStatus === "needs" ? "Needs you" : "Running"}
          />
        ) : null}
      </Link>
    );
  }

  return (
    <aside
      id="chat-session-rail"
      data-testid="session-rail"
      aria-label="Sessions"
      hidden={!drawer && !open}
      className={cn(
        "dex-session-rail flex shrink-0 flex-col overflow-hidden bg-sidebar",
        drawer ? "w-full flex-1 border-l-0" : "w-68 border-l border-border",
        !drawer && !open && "hidden",
      )}
    >
      <div className="dex-session-rail-header flex h-12 shrink-0 items-center justify-between gap-2 px-2">
        <h2 className="px-2.5 text-dex-detail font-semibold text-foreground">Sessions</h2>
        <div className="flex shrink-0 items-center gap-1">
          {showHints ? <ShortcutBadge keys="⌘N" /> : null}
          <button
            type="button"
            aria-label="New session"
            title={`New session in ${bot.name} (⌘N)`}
            disabled={newSession.isPending}
            onClick={() => newSession.mutate(botId)}
            className="flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground disabled:pointer-events-none disabled:opacity-50"
          >
            <Plus className="size-3.5" aria-hidden />
          </button>
        </div>
      </div>
      <div data-testid="rail-main" className="shrink-0 px-2 pb-2">
        {renderMain()}
      </div>
      <div className="dex-scroll-fade-host relative flex min-h-0 flex-1 flex-col">
        <div
          ref={scroller}
          id={listId}
          role="region"
          aria-label="Session list"
          className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-2 pt-1 pb-3"
          onScroll={(event) => {
            if (open) savedScroll.current = event.currentTarget.scrollTop;
          }}
        >
          <div>
            {error ? <Failure title="Could not load sessions" error={error} retry={onRetry} /> : null}
            {loading && !hasAnySession ? (
              <Loading label="Loading sessions" bare rows={4} className="p-1" />
            ) : null}
            {hasRows ? (
              <nav aria-label="Sessions" className="flex flex-col gap-3">
                {switcherGroups.map((id) => {
                  const label = groupLabels[id];
                  const group = view.groups[id];

                  if (!group.length) return null;

                  const isHistory = id !== "active";

                  return (
                    <section key={id} aria-label={label} className="flex flex-col gap-0.5">
                      <div className="flex items-center justify-between gap-2 px-2.5 pt-1 pb-1.5">
                        <h3
                          className={cn(
                            "text-dex-micro font-semibold tracking-wider uppercase",
                            isHistory ? "text-muted-foreground" : "text-foreground",
                          )}
                        >
                          {label}
                        </h3>
                        {id === "active" && unreadRows.length > 0 ? (
                          <Button
                            variant="ghost"
                            size="sm"
                            type="button"
                            disabled={seen.isPending}
                            className="h-7 gap-1 px-1.5 text-xs text-muted-foreground"
                            onClick={() => {
                              seen.mutate(unreadRows);
                            }}
                          >
                            <CheckCheck aria-hidden /> Mark all read ({unreadRows.length})
                          </Button>
                        ) : null}
                      </div>
                      {group.map(({ root, descendants, unread, expanded: defaultOpen }) => {
                        const key = switcherKey(root.session);
                        const branchOpen = expanded[key] ?? defaultOpen;

                        return (
                          <div key={key}>
                            {renderRow(root, {
                              history: isHistory,
                              branch: { count: descendants.length, open: branchOpen, unread },
                              shortcut: showHints ? shortcutLabels.get(key) : undefined,
                            })}
                            {branchOpen && descendants.length > 0 ? (
                              <div className="dex-switcher-children ml-3 flex flex-col gap-0.5 border-l border-border pl-2">
                                {descendants.map((node) => renderRow(node, { history: isHistory }))}
                              </div>
                            ) : null}
                          </div>
                        );
                      })}
                    </section>
                  );
                })}
              </nav>
            ) : null}
            {!hasRows && !loading && !error ? (
              <p className="px-2 py-6 text-center text-sm text-muted-foreground">No sessions yet.</p>
            ) : null}
            {newSession.isError ? (
              <Failure title="Could not create session" error={newSession.error} />
            ) : null}
            {seen.isError ? <Failure title="Could not mark as read" error={seen.error} /> : null}
          </div>
        </div>
        <ScrollFadeOverlay visible={fade} surface="sidebar" edge="bottom" />
      </div>
    </aside>
  );
}
