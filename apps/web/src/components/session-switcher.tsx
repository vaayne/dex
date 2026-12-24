import { useMemo, useRef, useState, type KeyboardEvent, type MouseEvent, type RefObject } from "react";
import { defaultFilter } from "cmdk";
import { useMutation, useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import {
  ArrowLeft,
  ArrowRight,
  Check,
  CheckCheck,
  ChevronDown,
  ChevronRight,
  GitBranch,
  Plus,
  Search,
  X,
} from "lucide-react";
import {
  listBotsOptions,
  listSessionsOptions,
  listTasksOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { markSessionSeen } from "../api/generated/sdk.gen";
import { boardAttentionOptions, botStatus } from "../lib/board-attention";
import { useNow } from "../lib/clock";
import { isCommandKey, isPlainKey } from "../lib/keyboard";
import { playHaptic, useNativeBackOverlay } from "../lib/native-host";
import { cancelHoverPrefetch, prefetchSession, scheduleHoverPrefetch } from "../lib/prefetch";
import { refreshBoardAttention, refreshSessions } from "../lib/queries";
import { refreshRunningSessions } from "../lib/sessions";
import { sessionDisplayTitle } from "../lib/session-title";
import {
  mergeSwitcherSessions,
  scoreGlobalSession,
  switcherGroups,
  switcherKey,
  switcherRowStatus,
  switcherSessions,
  switcherSessionState,
  switcherTaskAttentionMap,
  switcherTaskKey,
  switcherTime,
  switcherUnread,
  switcherView,
  type SwitcherFilter,
  type SwitcherNode,
  type SwitcherStatusMeta,
} from "../lib/session-switcher";
import { paletteKey, stepPaletteIndex } from "../lib/session-switcher-keyboard";
import { cn } from "../lib/utils";
import { BotAvatar } from "./bot-avatar";
import { useNewSession } from "./bot-navigation";
import { WorkspaceResults, workspaceMatches } from "./search-results";
import { Failure, Loading } from "./feedback";
import { ScrollFadeOverlay, useScrollFade } from "./scroll-fade";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";
import { StatusBadge } from "./ui/status-badge";

const filters = { all: "All", chats: "Chats", tasks: "Tasks" } as const;
const groupLabels = { active: "Active", recent: "Recent" } as const;

const recentLimit = 30;

const linkClass =
  "dex-switcher-row flex min-w-0 items-center gap-2 rounded-lg px-2 text-sm outline-none hover:bg-accent/60 focus-visible:ring-2 focus-visible:ring-ring data-[palette-active=true]:bg-accent data-[palette-active=true]:ring-2 data-[palette-active=true]:ring-ring";

function StatusDot({ meta }: { meta: SwitcherStatusMeta }) {
  if (meta.beacon) {
    return <span aria-hidden className="dex-beacon" data-tone={meta.beacon} />;
  }

  return <span aria-hidden className="size-2 shrink-0 rounded-full bg-muted-foreground" />;
}

export function SessionSwitcherPanel({
  inputRef,
  initialBotId,
  routeBotId,
  currentSessionId,
  onMain,
  onClose,
  mobile = false,
}: {
  inputRef: RefObject<HTMLInputElement | null>;
  initialBotId?: string;
  routeBotId?: string;
  currentSessionId?: number;
  onMain: boolean;
  onClose: (navigating: boolean) => void;
  mobile?: boolean;
}) {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const [selectedBotId, setSelectedBotId] = useState(initialBotId);
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState<SwitcherFilter>("all");
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const [pendingReadKeys, setPendingReadKeys] = useState<ReadonlySet<string>>(() => new Set());
  const [botMenuOpen, setBotMenuOpen] = useState(false);
  const botTriggerRef = useRef<HTMLButtonElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const [active, setActive] = useState<{ href: string; label: string }>();
  const activeHref = active?.href ?? null;
  const scroller = useRef<HTMLDivElement>(null);
  const fade = useScrollFade(scroller, "bottom");

  function closeBotMenu() {
    setBotMenuOpen(false);
    botTriggerRef.current?.focus();
  }

  useNativeBackOverlay(botMenuOpen, closeBotMenu);

  const botsQuery = useQuery(listBotsOptions());
  const bots = botsQuery.data?.bots ?? [];

  const selectedBot = selectedBotId
    ? (bots.find((bot) => bot.id === selectedBotId) ?? { id: selectedBotId, name: selectedBotId })
    : undefined;

  const sourceIds = selectedBotId ? [selectedBotId] : bots.flatMap(({ id }) => (id ? [id] : []));

  const sessionLists = useQueries({
    queries: sourceIds.map((botId) => ({
      ...listSessionsOptions({ path: { botId } }),
      ...(!selectedBotId && { staleTime: 30_000 }),
      refetchInterval: refreshRunningSessions,
    })),
  });

  const boardQuery = useQuery(boardAttentionOptions());
  const tasksQuery = useQuery(listTasksOptions({ query: { botId: selectedBotId, includeClosed: false } }));
  const now = useNow();

  const newSession = useNewSession((botId, id) => {
    onClose(true);
    void navigate({ to: "/b/$botId/s/$sessionId", params: { botId, sessionId: String(id) } });
  });

  const recent = useMemo(
    () => new Set((boardQuery.data?.recent ?? []).map((row) => `${row.botId}:${row.id}`)),
    [boardQuery.data?.recent],
  );

  const attentionTasks = useMemo(
    () => switcherTaskAttentionMap(tasksQuery.data?.tasks, boardQuery.data?.taskAttention),
    [tasksQuery.data?.tasks, boardQuery.data?.taskAttention],
  );

  const sessions = mergeSwitcherSessions(
    sessionLists.map((list, index) => ({ botId: sourceIds[index]!, sessions: list.data?.sessions ?? [] })),
  );

  const seen = useMutation({
    mutationFn: async (rows: typeof sessions) => {
      const result = await Promise.allSettled(
        rows.map((row) =>
          markSessionSeen({ path: { botId: row.botId, sessionId: row.id }, throwOnError: true }),
        ),
      );

      await Promise.all([
        refreshBoardAttention(),
        ...[...new Set([...sourceIds, ...rows.map((row) => row.botId)])].map(refreshSessions),
      ]);
      const failed = result.find((item) => item.status === "rejected");

      if (failed) throw failed.reason;
    },
    onMutate: (rows) => {
      setPendingReadKeys((previous) => {
        const next = new Set(previous);

        for (const row of rows) next.add(switcherKey(row));

        return next;
      });
    },
    onSettled: (_data, _error, rows) => {
      setPendingReadKeys((previous) => {
        const next = new Set(previous);

        for (const row of rows) next.delete(switcherKey(row));

        return next;
      });
    },
  });

  const current = currentSessionId === undefined ? undefined : `${routeBotId}:${currentSessionId}`;

  const term = query.trim();
  const searching = term.length > 0;
  const names = new Map(bots.map((bot) => [bot.id, bot.name]));
  const pages = selectedBotId ? [] : workspaceMatches(term);

  const mainBots = selectedBot
    ? searching
      ? []
      : [selectedBot]
    : bots.filter((bot) => bot.id && (!term || defaultFilter(bot.name, term, ["Main"]) > 0));

  function botName(session: (typeof sessions)[number]) {
    return names.get(session.botId) ?? session.botName ?? session.botId;
  }

  const view = switcherView(sessions, {
    query,
    filter,
    now,
    recent,
    current,
    attentionTasks,
    score: selectedBotId
      ? undefined
      : (session, value) => scoreGlobalSession(session, value, botName(session)),
  });

  const unreadRows = sessions.filter(
    (row) =>
      !pendingReadKeys.has(switcherKey(row)) && switcherUnread(row, switcherSessionState(row, now), recent),
  );

  const loading = sessionLists.some((list) => list.isPending) || (!selectedBot && botsQuery.isPending);
  const totalBranches = view.groups.recent.length;
  const limited = !selectedBot && !searching && totalBranches > recentLimit;
  const rowHeight = mobile ? "min-h-11" : "min-h-9";

  const hasRows = searching
    ? view.matches.length > 0
    : Object.values(view.groups).some((group) => group.length);

  function followLink(event: MouseEvent<HTMLAnchorElement>) {
    if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;

    if (event.currentTarget.href === window.location.href) event.preventDefault();

    playHaptic("selection");
    // The Shell takes focus only when the page path changes.
    onClose(event.currentTarget.pathname !== window.location.pathname);
  }

  function resetResults() {
    setActive(undefined);
    scroller.current?.scrollTo({ top: 0 });
  }

  function selectScope(id?: string) {
    playHaptic("selection");
    resetResults();
    setSelectedBotId(id);
    closeBotMenu();
  }

  function handleKeyboard(event: KeyboardEvent<HTMLInputElement>) {
    if (routeBotId && event.ctrlKey && event.key === "j" && isCommandKey(event.nativeEvent)) {
      event.preventDefault();
      resetResults();
      setSelectedBotId(selectedBotId ? undefined : routeBotId);

      return;
    }

    const action = paletteKey(event.nativeEvent);

    if (event.defaultPrevented || !action || botMenuOpen) return;

    const links = Array.from(
      panel.current?.querySelectorAll<HTMLAnchorElement>("[data-palette-result]") ?? [],
    );

    const index = links.findIndex((link) => link.pathname + link.search === activeHref);

    event.preventDefault();

    if (action === "open") {
      (links[index] ?? links[0])?.click();

      return;
    }

    const next = links[stepPaletteIndex(index, links.length, action)];

    if (!next) return;

    setActive({
      href: next.pathname + next.search,
      label: next.getAttribute("aria-label") ?? next.textContent?.trim() ?? "",
    });
    next.scrollIntoView({ block: "nearest" });
  }

  function renderRow(
    node: SwitcherNode,
    options?: {
      history?: boolean;
      branch?: { count: number; open: boolean; unread: boolean };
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
    const name = botName(session);
    const href = `/b/${session.botId}/s/${session.id}`;
    const hoverKey = `switcher-session:${key}`;
    const taskKey = switcherTaskKey(node);
    const quiet = Boolean(options?.history && !isCurrent && !statusMeta);

    return (
      <div key={key} className="flex min-w-0 items-center gap-0.5">
        <Link
          to="/b/$botId/s/$sessionId"
          params={{ botId: session.botId, sessionId: String(session.id) }}
          data-palette-result=""
          data-palette-active={activeHref === href || undefined}
          aria-current={isCurrent ? "page" : undefined}
          aria-label={[title, statusMeta?.label, name].filter(Boolean).join(", ")}
          title={statusMeta ? `${title} · ${statusMeta.label}` : title}
          onClick={followLink}
          onPointerEnter={() =>
            scheduleHoverPrefetch(hoverKey, () => prefetchSession(session.botId, session.id))
          }
          onPointerLeave={() => cancelHoverPrefetch(hoverKey)}
          onPointerDown={() => prefetchSession(session.botId, session.id)}
          className={cn(
            linkClass,
            "group/row dex-nav-row flex-1",
            statusMeta ? "flex-col items-stretch justify-center gap-1 py-1.5" : rowHeight,
            isCurrent
              ? "bg-sidebar-accent font-semibold text-sidebar-accent-foreground"
              : quiet
                ? "text-muted-foreground hover:text-foreground"
                : "text-foreground",
          )}
        >
          {statusMeta ? (
            <>
              <span className="flex min-w-0 items-center gap-2">
                <StatusDot meta={statusMeta} />
                <span className="min-w-0 flex-1 truncate font-medium">{title}</span>
                {!selectedBot || session.botId !== selectedBotId ? (
                  <span className="max-w-24 truncate text-xs text-muted-foreground">{name}</span>
                ) : null}
                <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
                  {switcherTime(session.updatedAt, now)}
                </span>
              </span>
              <span className="flex min-w-0 items-center gap-1.5 pl-4">
                <StatusBadge
                  size="sm"
                  dot={false}
                  status={statusMeta.badgeStatus}
                  tone={statusMeta.tone}
                  label={statusMeta.label}
                />
                {taskKey ? (
                  <span className="shrink-0 rounded-full bg-secondary px-1.5 font-mono text-xs text-secondary-foreground">
                    {taskKey}
                  </span>
                ) : null}
              </span>
            </>
          ) : (
            <>
              <span className="min-w-0 flex-1 truncate">{title}</span>
              {taskKey ? (
                <span className="shrink-0 font-mono text-xs text-muted-foreground/80">{taskKey}</span>
              ) : null}
              {!selectedBot || session.botId !== selectedBotId ? (
                <span className="max-w-24 truncate text-xs text-muted-foreground">{name}</span>
              ) : null}
              <span className="shrink-0 font-mono text-xs text-muted-foreground/75 tabular-nums">
                {switcherTime(session.updatedAt, now)}
              </span>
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
            className={cn(
              "shrink-0 gap-1 rounded-md bg-muted/60 px-1.5 font-mono text-xs text-muted-foreground tabular-nums hover:bg-accent hover:text-foreground",
              mobile ? "min-h-11 min-w-11" : "h-7",
            )}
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
            className={cn("shrink-0 text-muted-foreground", mobile && "size-11")}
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

  function renderMain(bot: (typeof mainBots)[number]) {
    const id = bot.id!;
    const isRouteBot = routeBotId === id;
    const mainStatus = botStatus(id, boardQuery.data, now);
    const label = !selectedBot ? bot.name : isRouteBot ? "Main chat" : `Open ${bot.name}`;

    return (
      <Link
        key={id}
        to="/b/$botId"
        params={{ botId: id }}
        data-palette-result=""
        data-palette-active={activeHref === `/b/${id}` || undefined}
        aria-current={isRouteBot && onMain ? "page" : undefined}
        aria-label={selectedBot && isRouteBot && !onMain ? `Main chat, return to ${bot.name}` : label}
        onClick={followLink}
        className={cn(
          linkClass,
          "dex-nav-row",
          rowHeight,
          isRouteBot && onMain
            ? "bg-sidebar-accent font-semibold text-sidebar-accent-foreground"
            : "font-medium text-foreground",
        )}
      >
        <BotAvatar bot={bot} className="size-5 shrink-0 rounded-full" />
        <span className="min-w-0 flex-1 truncate">{label}</span>
        {mainStatus ? (
          <StatusBadge
            size="sm"
            status={mainStatus === "needs" ? "needs_attention" : "working"}
            tone={mainStatus === "needs" ? "notice" : "accent"}
            label={mainStatus === "needs" ? "Needs you" : "Running"}
          />
        ) : null}
        {selectedBot && isRouteBot && onMain ? (
          <span className="shrink-0 text-xs font-normal text-muted-foreground">Pinned</span>
        ) : selectedBot && !isRouteBot ? (
          <ArrowRight className="size-4 shrink-0 text-muted-foreground" aria-hidden />
        ) : (
          <span className="inline-flex shrink-0 items-center gap-1 text-xs font-normal text-muted-foreground">
            {selectedBot ? <ArrowLeft className="size-3.5" aria-hidden /> : null}
            Main
          </span>
        )}
      </Link>
    );
  }

  return (
    <div
      ref={panel}
      className={cn(
        "flex min-h-0 flex-1 flex-col",
        mobile && "pb-[env(safe-area-inset-bottom)] [&_button]:min-h-11",
      )}
      data-testid="session-switcher"
      onKeyDownCapture={(event) => {
        if (event.key !== "Escape" || !botMenuOpen || !isPlainKey(event.nativeEvent)) return;

        event.preventDefault();
        event.stopPropagation();
        closeBotMenu();
      }}
    >
      <div className="relative z-20 flex shrink-0 flex-col gap-2 border-b border-border p-2">
        <div className="flex items-center gap-2">
          <div className="relative min-w-0 flex-1">
            <Search
              aria-hidden
              className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
            />
            <Input
              ref={inputRef}
              autoFocus
              aria-label="Search bots and sessions"
              placeholder={selectedBot ? "Search sessions or T-xxx…" : "Search bots, sessions, or pages…"}
              value={query}
              onKeyDown={handleKeyboard}
              onChange={(event) => {
                resetResults();
                setQuery(event.target.value);
              }}
              className={cn("pl-8", query && (mobile ? "pr-12" : "pr-10"), rowHeight)}
            />
            {query ? (
              <Button
                variant="ghost"
                size="icon-sm"
                type="button"
                aria-label="Clear search"
                className={cn("absolute top-1/2 right-0 -translate-y-1/2", mobile && "min-h-11 min-w-11")}
                onClick={() => {
                  resetResults();
                  setQuery("");
                  inputRef.current?.focus();
                }}
              >
                <X aria-hidden />
              </Button>
            ) : null}
          </div>
          {selectedBotId ? (
            <Button
              variant="secondary"
              size="sm"
              aria-label="New session"
              className={cn("shrink-0 whitespace-nowrap", mobile && "min-h-11")}
              disabled={newSession.isPending}
              onClick={() => newSession.mutate(selectedBotId)}
            >
              <Plus aria-hidden /> New
            </Button>
          ) : null}
        </div>
        <div className="flex min-w-0 items-center justify-between gap-2">
          <div role="group" aria-label="Filter sessions" className="flex shrink-0 items-center gap-0.5">
            {(["all", "chats", "tasks"] as const).map((id) => (
              <Button
                key={id}
                type="button"
                variant="ghost"
                size="sm"
                aria-pressed={filter === id}
                onClick={() => {
                  resetResults();
                  setFilter(id);
                }}
                className={cn(
                  "px-2 aria-pressed:bg-sidebar-accent aria-pressed:text-sidebar-accent-foreground",
                  mobile && "min-h-11 min-w-11",
                )}
              >
                {filters[id]}
              </Button>
            ))}
          </div>
          <div className="min-w-0">
            <Popover open={botMenuOpen} onOpenChange={setBotMenuOpen}>
              <PopoverTrigger
                render={
                  <Button
                    ref={botTriggerRef}
                    variant="ghost"
                    size="sm"
                    type="button"
                    aria-label={`Switch Bot: ${selectedBot?.name ?? "All bots"}`}
                    className={cn("max-w-full gap-1.5 whitespace-nowrap", mobile && "min-h-11")}
                  >
                    {selectedBot ? (
                      <BotAvatar bot={selectedBot} className="size-5 shrink-0 rounded-full" />
                    ) : null}
                    <span className="min-w-0 truncate">{selectedBot?.name ?? "All bots"}</span>
                    <ChevronDown aria-hidden />
                  </Button>
                }
              />
              <PopoverContent
                align="end"
                sideOffset={6}
                className="z-[70] flex max-h-64 w-max min-w-52 max-w-[min(400px,calc(100dvw-2rem))] flex-col gap-0 overflow-y-auto rounded-xl p-1"
              >
                {botsQuery.isError ? (
                  <Button variant="ghost" onClick={() => void botsQuery.refetch()}>
                    Retry Bots
                  </Button>
                ) : null}
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  aria-label="Show all bots"
                  aria-pressed={!selectedBotId}
                  className={cn("w-full shrink-0 justify-start", mobile && "min-h-11")}
                  onClick={() => selectScope()}
                >
                  <span className="flex-1 text-left">All bots</span>
                  {!selectedBotId ? <Check aria-hidden /> : null}
                </Button>
                {bots.map((bot) => {
                  if (!bot.id) return null;

                  const id = bot.id;
                  const selected = id === selectedBotId;

                  const cached = queryClient.getQueryData(
                    listSessionsOptions({ path: { botId: id } }).queryKey,
                  )?.sessions;

                  const total =
                    selected && sessionLists[0]?.data
                      ? sessions.length
                      : cached
                        ? switcherSessions(id, cached).length
                        : undefined;

                  const status = botStatus(id, boardQuery.data, now);

                  return (
                    <Button
                      key={id}
                      type="button"
                      variant="ghost"
                      size="sm"
                      aria-label={`Show ${bot.name} sessions`}
                      aria-pressed={selected}
                      className={cn("w-full min-w-0 shrink-0 justify-start gap-2", mobile && "min-h-11")}
                      onClick={() => selectScope(id)}
                    >
                      <BotAvatar bot={bot} className="size-5 shrink-0 rounded-full" />
                      <span className="min-w-0 flex-1 truncate text-left" title={bot.name}>
                        {bot.name}
                      </span>
                      {status ? (
                        <span
                          role="img"
                          aria-label={status === "needs" ? "Needs you" : "Working"}
                          className={cn(
                            "size-2 shrink-0 rounded-full",
                            status === "needs"
                              ? "bg-orange-solid"
                              : "bg-green-solid motion-safe:animate-pulse",
                          )}
                        />
                      ) : null}
                      {total !== undefined ? (
                        <span className="shrink-0 font-mono text-xs tabular-nums">{total}</span>
                      ) : null}
                      {selected ? <Check aria-hidden /> : null}
                    </Button>
                  );
                })}
              </PopoverContent>
            </Popover>
          </div>
        </div>
      </div>
      <span className="sr-only" aria-live="polite">
        {active?.label}
      </span>
      {selectedBot && mainBots.length ? (
        <div
          data-testid="switcher-pinned-main"
          className="shrink-0 border-b border-border/70 bg-popover px-1.5 py-1.5"
        >
          {mainBots.map(renderMain)}
        </div>
      ) : null}
      <div className="dex-scroll-fade-host relative flex min-h-0 flex-1 flex-col">
        <div ref={scroller} className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-1.5">
          <div>
            {botsQuery.isError ? (
              <Failure
                title="Could not load bots"
                error={botsQuery.error}
                retry={() => void botsQuery.refetch()}
              />
            ) : null}
            {!selectedBot && mainBots.length ? (
              <nav aria-label="Bots" className="flex flex-col gap-0.5">
                <h3 className="px-2 py-1 text-xs font-medium text-muted-foreground">Bots</h3>
                {mainBots.map(renderMain)}
              </nav>
            ) : null}
            {loading ? <Loading label="Loading sessions" bare rows={4} className="p-1" /> : null}
            {sessionLists.map((list, index) =>
              list.isError ? (
                <Failure
                  key={sourceIds[index]}
                  title={
                    selectedBot
                      ? "Could not load sessions"
                      : `Could not load sessions of ${names.get(sourceIds[index]!) ?? sourceIds[index]}`
                  }
                  error={list.error}
                  retry={() => void list.refetch()}
                />
              ) : null,
            )}
            {hasRows ? (
              <nav aria-label="Sessions" className="flex flex-col gap-1">
                {searching
                  ? view.matches.map((node) => renderRow(node))
                  : switcherGroups.map((id) => {
                      const label = groupLabels[id];

                      const group =
                        limited && id !== "active" ? view.groups[id].slice(0, recentLimit) : view.groups[id];

                      if (!group.length) return null;

                      const isHistory = id !== "active";

                      return (
                        <section key={id} aria-label={label} className="flex flex-col gap-0.5">
                          <div className="flex items-center justify-between gap-2 px-2 py-1">
                            <h3
                              className={cn(
                                "text-xs font-medium",
                                isHistory ? "text-muted-foreground/80" : "text-foreground",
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
                                className={cn(
                                  "gap-1 px-1.5 text-xs text-muted-foreground",
                                  mobile && "min-h-11",
                                )}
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
                            const open = expanded[key] ?? defaultOpen;

                            return (
                              <div key={key}>
                                {renderRow(root, {
                                  history: isHistory,
                                  branch: { count: descendants.length, open, unread },
                                })}
                                {open && descendants.length > 0 ? (
                                  <div className="dex-switcher-children ml-3.5 flex flex-col gap-0.5 border-l border-border pl-2.5">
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
            <WorkspaceResults
              pages={pages}
              linkClass={cn(linkClass, rowHeight)}
              activeHref={activeHref}
              close={followLink}
            />
            {!hasRows &&
            !pages.length &&
            (selectedBot || !mainBots.length) &&
            !loading &&
            !sessionLists.some((list) => list.isError) &&
            (!botsQuery.isError || selectedBot) ? (
              <p className="px-2 py-6 text-center text-sm text-muted-foreground">
                {searching ? (selectedBot ? "No matching sessions." : "No matches.") : "No sessions yet."}
              </p>
            ) : null}
            {limited ? (
              <p className="px-2 py-1 text-xs text-muted-foreground">
                Showing {recentLimit} of {totalBranches} recent sessions. Refine the search.
              </p>
            ) : null}
            {newSession.isError ? (
              <Failure title="Could not create session" error={newSession.error} />
            ) : null}
            {seen.isError ? <Failure title="Could not mark as read" error={seen.error} /> : null}
          </div>
        </div>
        <ScrollFadeOverlay visible={fade} surface="popover" edge="bottom" />
      </div>
      {selectedBotId ? (
        <div className="shrink-0 border-t border-border bg-popover px-2 py-1.5">
          <Link
            to="/sessions"
            search={{ bot: selectedBotId }}
            data-palette-result={searching ? undefined : ""}
            data-palette-active={activeHref === `/sessions?bot=${selectedBotId}` || undefined}
            onClick={followLink}
            className={cn(linkClass, "justify-between font-medium text-sidebar-accent-foreground", rowHeight)}
          >
            <span>
              All sessions
              {sessionLists[0]?.data ? (
                <span className="font-mono tabular-nums"> · {sessions.length}</span>
              ) : null}
            </span>
            <ChevronRight className="size-4 shrink-0" aria-hidden />
          </Link>
        </div>
      ) : null}
    </div>
  );
}
