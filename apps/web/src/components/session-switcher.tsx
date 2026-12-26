import {
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type MouseEvent,
  type ReactNode,
  type RefObject,
} from "react";
import { defaultFilter } from "cmdk";
import { useMutation, useQueries, useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import {
  Check,
  CheckCheck,
  ChevronLeft,
  ChevronRight,
  GitBranch,
  LayoutGrid,
  Plus,
  Search,
  X,
} from "lucide-react";
import {
  listBotsOptions,
  listPromptsOptions,
  listSessionsOptions,
  listTasksOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { markSessionSeen } from "../api/generated/sdk.gen";
import type { PromptSummary } from "../api/generated/types.gen";
import { usePromptDraft } from "../lib/app-state";
import { expandPrompt } from "../lib/prompts";
import { parseCommand } from "./slash-commands";
import { boardAttentionOptions, botStatus } from "../lib/board-attention";
import { useNow } from "../lib/clock";
import { isCommandKey, isPlainKey } from "../lib/keyboard";
import { playHaptic } from "../lib/native-host";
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
  switcherSessionState,
  switcherTaskAttentionMap,
  switcherTaskKey,
  switcherTime,
  switcherUnread,
  switcherView,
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
import { IconButton } from "./icon-button";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { StatusBadge } from "./ui/status-badge";

const scopeClass =
  "size-16 shrink-0 flex-col gap-1 rounded-xl p-1 text-xs aria-pressed:bg-sidebar-accent aria-pressed:text-sidebar-accent-foreground";

const compactScopeClass =
  "h-8 shrink-0 gap-1.5 rounded-full px-2.5 text-xs dex-touch:h-11 aria-pressed:bg-sidebar-accent aria-pressed:text-sidebar-accent-foreground";

const groupLabels = { active: "Active", recent: "Recent" } as const;

const recentLimit = 30;

const linkClass =
  "dex-switcher-row flex min-w-0 items-center gap-2 rounded-lg px-2 text-sm outline-none hover:bg-accent/60 focus-visible:ring-2 focus-visible:ring-ring data-[palette-active=true]:bg-accent data-[palette-active=true]:ring-1 data-[palette-active=true]:ring-ring/50";

function revealScope(button: HTMLButtonElement | null) {
  button?.scrollIntoView({ block: "nearest", inline: "nearest" });
}

function BotScope({ mobile, children }: { mobile: boolean; children: ReactNode }) {
  const strip = useRef<HTMLDivElement>(null);
  const [overflow, setOverflow] = useState(false);
  const [canLeft, setCanLeft] = useState(false);
  const [canRight, setCanRight] = useState(false);

  useLayoutEffect(() => {
    const viewport = strip.current;

    if (!viewport) return;

    const row = viewport.firstElementChild!;

    const update = () => {
      setCanLeft(viewport.scrollLeft > 0);
      setCanRight(viewport.scrollLeft + viewport.clientWidth < viewport.scrollWidth - 0.5);
    };

    const resize = new ResizeObserver(() => {
      // Compare with the full bar so the arrows cannot cause their own overflow.
      setOverflow(row.clientWidth > viewport.parentElement!.clientWidth);
      revealScope(row.querySelector('button[aria-pressed="true"]'));
      update();
    });

    resize.observe(viewport);
    resize.observe(row);
    viewport.addEventListener("scroll", update);

    return () => {
      resize.disconnect();
      viewport.removeEventListener("scroll", update);
    };
  }, []);

  if (mobile) {
    return (
      <div
        role="group"
        aria-label="Bot scope"
        className="flex max-h-35 min-w-0 flex-wrap justify-center gap-1 overflow-y-auto overscroll-contain p-1 [scrollbar-width:none]"
      >
        {children}
      </div>
    );
  }

  function scroll(direction: number) {
    const viewport = strip.current!;
    // Overlap each page so a Bot at the edge is fully visible on the next page.
    viewport.scrollBy({ left: direction * viewport.clientWidth * 0.7 });
  }

  return (
    <div className="flex min-w-0 items-center gap-1">
      {overflow && (
        <IconButton
          label="Scroll bots left"
          className="relative dex-hit dex-touch:size-11"
          disabled={!canLeft}
          onClick={() => scroll(-1)}
        >
          <ChevronLeft className="size-4" aria-hidden />
        </IconButton>
      )}
      <div
        ref={strip}
        role="group"
        aria-label="Bot scope"
        className="min-w-0 flex-1 overflow-x-auto overscroll-contain [scrollbar-width:none]"
      >
        <div className="flex w-max items-center gap-1 p-0.5">{children}</div>
      </div>
      {overflow && (
        <IconButton
          label="Scroll bots right"
          className="relative dex-hit dex-touch:size-11"
          disabled={!canRight}
          onClick={() => scroll(1)}
        >
          <ChevronRight className="size-4" aria-hidden />
        </IconButton>
      )}
    </div>
  );
}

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
  const [selectedBotId, setSelectedBotId] = useState(initialBotId);
  const [query, setQuery] = useState("");
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const [pendingReadKeys, setPendingReadKeys] = useState<ReadonlySet<string>>(() => new Set());
  const panel = useRef<HTMLDivElement>(null);
  const [active, setActive] = useState<{ href: string; label: string }>();
  const scroller = useRef<HTMLDivElement>(null);
  const fade = useScrollFade(scroller, "bottom");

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
  const promptCommand = parseCommand(query.trimStart());
  const promptQuery = useQuery({ ...listPromptsOptions(), enabled: !!promptCommand });

  const promptRows = promptCommand
    ? (promptQuery.data?.prompts ?? []).filter(({ name }) => name.startsWith(promptCommand.name))
    : [];

  const appendPrompt = usePromptDraft();
  const promptTarget = selectedBotId ?? routeBotId ?? bots[0]?.id;
  const useCurrentChat = promptTarget === routeBotId && (onMain || currentSessionId !== undefined);
  const promptKey = JSON.stringify([query, promptTarget, currentSessionId, onMain]);
  const promptRequest = useRef<{ request: AbortController; key: string } | null>(null);
  const [pendingPrompt, setPendingPrompt] = useState(false);
  const [promptError, setPromptError] = useState<unknown>();

  useLayoutEffect(() => {
    if (promptRequest.current && promptRequest.current.key !== promptKey) {
      promptRequest.current.request.abort();
      promptRequest.current = null;
    }
  }, [promptKey]);

  useLayoutEffect(() => () => promptRequest.current?.request.abort(), []);

  async function insertPrompt(prompt: PromptSummary) {
    if (!promptCommand || !promptTarget || promptRequest.current) return;

    const request = new AbortController();
    promptRequest.current = { request, key: promptKey };
    setPendingPrompt(true);
    setPromptError(undefined);

    try {
      const text = await expandPrompt(prompt, promptCommand.suffix, request.signal);

      if (request.signal.aborted) return;

      appendPrompt(promptTarget, useCurrentChat ? currentSessionId : undefined, text);
      onClose(!useCurrentChat);

      if (!useCurrentChat) void navigate({ to: "/b/$botId", params: { botId: promptTarget } });
    } catch (error) {
      if (!request.signal.aborted) setPromptError(error);
    } finally {
      if (promptRequest.current?.request === request) promptRequest.current = null;

      if (!promptRequest.current) setPendingPrompt(false);
    }
  }

  const names = new Map(bots.map((bot) => [bot.id, bot.name]));
  const pages = workspaceMatches(term);
  const matchesFooter = !searching || defaultFilter("All sessions", term) > 0;
  const targetBotId = selectedBotId ?? routeBotId;
  const pinned = selectedBot ?? bots.find((bot) => bot.id === routeBotId);

  const mainBots = (selectedBot ? [selectedBot] : bots).filter(
    (bot) => bot.id && (searching ? defaultFilter(bot.name, term, ["Main"]) > 0 : bot.id !== targetBotId),
  );

  function botName(session: (typeof sessions)[number]) {
    return names.get(session.botId) ?? session.botName ?? session.botId;
  }

  const view = switcherView(sessions, {
    query,
    now,
    recent,
    current,
    attentionTasks,
    score: (session, value) => scoreGlobalSession(session, value, botName(session)),
  });

  const unreadRows = sessions.filter(
    (row) =>
      !pendingReadKeys.has(switcherKey(row)) && switcherUnread(row, switcherSessionState(row, now), recent),
  );

  const loading = sessionLists.some((list) => list.isPending) || (!selectedBot && botsQuery.isPending);
  const totalBranches = view.groups.recent.length;
  const limited = !searching && totalBranches > recentLimit;
  const rowHeight = mobile ? "min-h-11" : "min-h-9";

  const hasRows = searching
    ? view.matches.length > 0
    : Object.values(view.groups).some((group) => group.length);

  const footerHref = selectedBotId ? `/sessions?bot=${selectedBotId}` : "/sessions";

  const firstSession =
    view.matches[0]?.session ?? view.groups.active[0]?.root.session ?? view.groups.recent[0]?.root.session;

  const firstHref =
    pinned && !searching
      ? `/b/${pinned.id}`
      : firstSession
        ? `/b/${firstSession.botId}/s/${firstSession.id}`
        : mainBots[0]
          ? `/b/${mainBots[0].id}`
          : (pages[0]?.to ?? (matchesFooter ? footerHref : null));

  const activeHref = active?.href ?? (promptCommand ? promptRows[0]?.id : firstHref);

  function followLink(event: MouseEvent<HTMLAnchorElement>) {
    if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;

    if (event.currentTarget.href === window.location.href) event.preventDefault();

    playHaptic("selection");
    // The Shell takes focus only when the page path changes.
    onClose(event.currentTarget.pathname !== window.location.pathname);
  }

  function resetResults() {
    setActive(undefined);
    setPromptError(undefined);
    scroller.current?.scrollTo({ top: 0 });
  }

  function selectScope(id?: string) {
    playHaptic("selection");
    resetResults();
    setSelectedBotId(id);
    inputRef.current?.focus({ preventScroll: true });
  }

  function handleKeyboard(event: KeyboardEvent<HTMLInputElement>) {
    if (routeBotId && event.ctrlKey && event.key === "j" && isCommandKey(event.nativeEvent)) {
      event.preventDefault();
      selectScope(selectedBotId ? undefined : routeBotId);

      return;
    }

    if (
      (event.key === "ArrowLeft" || event.key === "ArrowRight") &&
      ((!query && isPlainKey(event.nativeEvent)) || (event.ctrlKey && isCommandKey(event.nativeEvent)))
    ) {
      event.preventDefault();
      const ids = [undefined, ...bots.flatMap(({ id }) => (id ? [id] : []))];

      const next = stepPaletteIndex(
        ids.indexOf(selectedBotId),
        ids.length,
        event.key === "ArrowLeft" ? -1 : 1,
      );

      selectScope(ids[next]);

      return;
    }

    const action = paletteKey(event.nativeEvent);

    if (event.defaultPrevented || !action) return;

    const links = Array.from(
      panel.current?.querySelectorAll<HTMLAnchorElement | HTMLButtonElement>(
        promptCommand ? "button[data-palette-result]" : "a[data-palette-result]",
      ) ?? [],
    );

    const resultKey = (row: HTMLAnchorElement | HTMLButtonElement) =>
      row instanceof HTMLAnchorElement ? row.pathname + row.search : row.dataset.paletteResult;

    const index = links.findIndex((link) => resultKey(link) === activeHref);

    event.preventDefault();

    if (action === "open") {
      (links[index] ?? links[0])?.click();

      return;
    }

    const next = links[stepPaletteIndex(index, links.length, action)];

    if (!next) return;

    setActive({
      href: resultKey(next) ?? "",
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
            statusMeta
              ? mobile
                ? "flex-col items-stretch justify-center gap-1 py-1.5"
                : rowHeight
              : rowHeight,
            isCurrent
              ? "bg-sidebar-accent font-semibold text-sidebar-accent-foreground"
              : quiet
                ? "text-muted-foreground hover:text-foreground"
                : "text-foreground",
          )}
        >
          {statusMeta ? (
            mobile ? (
              <>
                <span className="flex min-w-0 items-center gap-2">
                  <StatusDot meta={statusMeta} />
                  <span className="min-w-0 flex-1 truncate font-medium">{title}</span>
                  <span className="max-w-24 truncate text-xs text-muted-foreground">{name}</span>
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
                <StatusDot meta={statusMeta} />
                <span className="min-w-0 flex-1 truncate font-medium">{title}</span>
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
                <span className="max-w-24 shrink-0 truncate text-xs text-muted-foreground">{name}</span>
                <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
                  {switcherTime(session.updatedAt, now)}
                </span>
              </>
            )
          ) : (
            <>
              <span className="min-w-0 flex-1 truncate">{title}</span>
              {taskKey ? (
                <span className="shrink-0 font-mono text-xs text-muted-foreground/80">{taskKey}</span>
              ) : null}
              <span className="max-w-24 truncate text-xs text-muted-foreground">{name}</span>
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

    return (
      <Link
        key={id}
        to="/b/$botId"
        params={{ botId: id }}
        data-palette-result=""
        data-palette-active={activeHref === `/b/${id}` || undefined}
        aria-current={isRouteBot && onMain ? "page" : undefined}
        aria-label={isRouteBot && !onMain ? `Main chat, return to ${bot.name}` : `Open ${bot.name}`}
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
        <span className="min-w-0 flex-1 truncate">{bot.name}</span>
        {mainStatus ? (
          <StatusBadge
            size="sm"
            status={mainStatus === "needs" ? "needs_attention" : "working"}
            tone={mainStatus === "needs" ? "notice" : "accent"}
            label={mainStatus === "needs" ? "Needs you" : "Running"}
          />
        ) : null}
        <span className="shrink-0 text-xs font-normal text-muted-foreground">Main</span>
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
    >
      <div
        className={cn(
          "relative z-20 flex shrink-0 flex-col border-b border-border p-2",
          mobile ? "gap-2" : "gap-1.5",
        )}
      >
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
              placeholder="Search…"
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
          {targetBotId ? (
            <Button
              variant="secondary"
              size="sm"
              aria-label="New session"
              title={`New session in ${pinned?.name ?? targetBotId}`}
              className={cn("shrink-0 whitespace-nowrap", mobile && "min-h-11")}
              disabled={newSession.isPending}
              onClick={() => newSession.mutate(targetBotId)}
            >
              <Plus aria-hidden /> New
            </Button>
          ) : null}
        </div>
        <BotScope mobile={mobile}>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className={mobile ? scopeClass : compactScopeClass}
            ref={!selectedBotId ? revealScope : undefined}
            aria-label="Show all bots"
            aria-pressed={!selectedBotId}
            onClick={() => selectScope()}
          >
            {mobile ? (
              <>
                <span className="grid size-8 shrink-0 place-items-center rounded-full bg-muted">
                  <LayoutGrid className="size-4" aria-hidden />
                </span>
                All
              </>
            ) : (
              <>
                <span className="grid size-5 shrink-0 place-items-center rounded-full bg-muted">
                  <LayoutGrid className="size-3.5" aria-hidden />
                </span>
                <span className="max-w-28 truncate">All</span>
              </>
            )}
          </Button>
          {bots.map((bot) => {
            if (!bot.id) return null;
            const status = botStatus(bot.id, boardQuery.data, now);

            return (
              <Button
                key={bot.id}
                type="button"
                variant="ghost"
                size="sm"
                className={mobile ? scopeClass : compactScopeClass}
                aria-label={`Show ${bot.name} sessions`}
                ref={bot.id === selectedBotId ? revealScope : undefined}
                aria-pressed={bot.id === selectedBotId}
                onClick={() => selectScope(bot.id)}
              >
                <span className={cn("relative shrink-0", mobile ? "size-8" : "size-5")}>
                  <BotAvatar
                    bot={bot}
                    size={mobile ? 32 : 20}
                    className={cn("rounded-full", mobile ? "size-8" : "size-5")}
                  />
                  {status ? (
                    <span
                      role="img"
                      aria-label={status === "needs" ? "Needs you" : "Working"}
                      className={cn(
                        "absolute right-0 bottom-0 rounded-full ring-2 ring-popover",
                        mobile ? "size-2" : "size-1.5",
                        status === "needs" ? "bg-orange-solid" : "bg-green-solid motion-safe:animate-pulse",
                      )}
                    />
                  ) : null}
                </span>
                {mobile ? (
                  <span className="w-full truncate text-center" title={bot.name}>
                    {bot.name}
                  </span>
                ) : (
                  <span className="max-w-28 truncate" title={bot.name}>
                    {bot.name}
                  </span>
                )}
              </Button>
            );
          })}
        </BotScope>
      </div>
      <span className="sr-only" aria-live="polite">
        {active?.label}
      </span>
      {pinned && !searching ? (
        <div
          data-testid="switcher-pinned-main"
          className={cn("shrink-0 border-b border-border/70 bg-popover px-1.5", mobile ? "py-1.5" : "py-1")}
        >
          {renderMain(pinned)}
        </div>
      ) : null}
      <div className="dex-scroll-fade-host relative flex min-h-0 flex-1 flex-col">
        <div
          ref={scroller}
          className={cn("min-h-0 flex-1 overflow-y-auto overscroll-contain", mobile ? "p-1.5" : "p-1")}
        >
          {promptCommand ? (
            <div className="flex flex-col gap-1">
              {promptQuery.isPending ? <Loading label="Loading Prompts" bare /> : null}
              {promptQuery.isError ? (
                <Failure title="Could not load Prompts" error={promptQuery.error} />
              ) : null}
              {promptError ? <Failure title="Could not insert Prompt" error={promptError} /> : null}
              {promptQuery.isSuccess && !promptRows.length ? (
                <p className="px-2 py-6 text-center text-sm text-muted-foreground">No matching Prompts.</p>
              ) : null}
              {promptRows.map((prompt) => (
                <Button
                  key={prompt.id}
                  type="button"
                  variant="ghost"
                  aria-label={`Insert /${prompt.name}`}
                  data-palette-result={prompt.id}
                  data-palette-active={activeHref === prompt.id || undefined}
                  disabled={pendingPrompt || !promptTarget}
                  className={cn(linkClass, rowHeight, "justify-start font-mono")}
                  onClick={() => void insertPrompt(prompt)}
                >
                  /{prompt.name}
                </Button>
              ))}
            </div>
          ) : null}
          <div hidden={!!promptCommand}>
            {botsQuery.isError ? (
              <Failure
                title="Could not load bots"
                error={botsQuery.error}
                retry={() => void botsQuery.refetch()}
              />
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
              <nav aria-label="Sessions" className={cn("flex flex-col", mobile ? "gap-1" : "gap-0.5")}>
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
                          <div
                            className={cn(
                              "flex items-center justify-between gap-2 px-2",
                              mobile ? "py-1" : "py-0.5",
                            )}
                          >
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
            {mainBots.length > 0 ? (
              <nav aria-label="Bots" className="flex flex-col gap-0.5">
                <h3 className="px-2 py-1 text-xs font-medium text-muted-foreground">Bots</h3>
                {mainBots.map(renderMain)}
              </nav>
            ) : null}
            <WorkspaceResults
              pages={pages}
              linkClass={cn(linkClass, rowHeight)}
              activeHref={activeHref}
              close={followLink}
            />
            {!hasRows &&
            !matchesFooter &&
            !pages.length &&
            !mainBots.length &&
            !loading &&
            !sessionLists.some((list) => list.isError) &&
            (!botsQuery.isError || selectedBot) ? (
              <p className="px-2 py-6 text-center text-sm text-muted-foreground">No matching sessions.</p>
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
      {mobile ? (
        <div className="shrink-0 border-t border-border bg-popover px-2 py-1.5">
          <Link
            to="/sessions"
            search={{ bot: selectedBotId }}
            data-palette-result={matchesFooter && !promptCommand ? "" : undefined}
            data-palette-active={activeHref === footerHref || undefined}
            onClick={followLink}
            className={cn(linkClass, "justify-between font-medium text-sidebar-accent-foreground", rowHeight)}
          >
            <span>
              All sessions
              {!loading && sessionLists.every((list) => list.data) ? (
                <span className="font-mono tabular-nums"> · {sessions.length}</span>
              ) : null}
            </span>
            <ChevronRight className="size-4 shrink-0" aria-hidden />
          </Link>
        </div>
      ) : (
        <div className="flex shrink-0 items-center gap-3 border-t border-border bg-popover px-2 py-1">
          <Link
            to="/sessions"
            search={{ bot: selectedBotId }}
            data-palette-result={matchesFooter && !promptCommand ? "" : undefined}
            data-palette-active={activeHref === footerHref || undefined}
            onClick={followLink}
            className={cn(
              linkClass,
              "min-h-8 min-w-0 flex-1 justify-between font-medium whitespace-nowrap text-sidebar-accent-foreground dex-touch:min-h-11",
            )}
          >
            <span className="min-w-0 truncate">
              All sessions
              {!loading && sessionLists.every((list) => list.data) ? (
                <span className="font-mono tabular-nums"> · {sessions.length}</span>
              ) : null}
            </span>
            <ChevronRight className="size-4 shrink-0" aria-hidden />
          </Link>
          <p className="flex shrink-0 items-center gap-3 py-1 text-xs whitespace-nowrap text-muted-foreground">
            <span>{query ? "Ctrl + " : ""}← → Bot</span>
            <span>↑ ↓ Select</span>
            <span>{promptCommand ? "Enter Insert" : "Enter Open"}</span>
            <span>Esc Close</span>
          </p>
        </div>
      )}
    </div>
  );
}
