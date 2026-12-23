import { useMemo, useRef, useState, type ReactElement } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import {
  ArrowLeft,
  ArrowRight,
  Check,
  CheckCheck,
  ChevronDown,
  ChevronRight,
  Plus,
  Search,
  X,
} from "lucide-react";
import { listBotsOptions, listSessionsOptions } from "../api/generated/@tanstack/react-query.gen";
import { markSessionSeen } from "../api/generated/sdk.gen";
import { boardAttentionOptions, botStatus } from "../lib/board-attention";
import { useNow } from "../lib/clock";
import { playHaptic, useNativeBackOverlay } from "../lib/native-host";
import { cancelHoverPrefetch, prefetchSession, scheduleHoverPrefetch } from "../lib/prefetch";
import { refreshBoardAttention, refreshSessions } from "../lib/queries";
import { refreshRunningSessions, type SessionState } from "../lib/sessions";
import { sessionDisplayTitle } from "../lib/session-title";
import {
  switcherGroups,
  switcherKey,
  switcherSessions,
  switcherSessionState,
  switcherStatusLabels,
  switcherTaskKey,
  switcherTime,
  switcherUnread,
  switcherView,
  type SwitcherFilter,
  type SwitcherNode,
} from "../lib/session-switcher";
import { cn } from "../lib/utils";
import { BotAvatar } from "./bot-avatar";
import { useNewSession } from "./bot-navigation";
import { BottomSheet } from "./dialog";
import { Failure, Loading, Spinner } from "./feedback";
import { ScrollFadeOverlay, useScrollFade } from "./scroll-fade";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";

const filters = { all: "All", chats: "Chats", tasks: "Tasks" } as const;
const groupLabels = { active: "Active", today: "Today", earlier: "Earlier" } as const;

const linkClass =
  "flex min-w-0 items-center gap-2 rounded-lg px-2 text-sm hover:bg-accent/60 focus-visible:ring-2 focus-visible:ring-ring";

function StatusGlyph({ state, unread }: { state: SessionState; unread: boolean }) {
  const running = state === "running" || state === "stalled" || state === "queued" || state === "offline";

  const tone = unread
    ? "bg-blue-solid"
    : state === "attention"
      ? "bg-orange-solid"
      : state === "failed"
        ? "bg-red-solid"
        : undefined;

  return (
    <>
      {running ? <Spinner className="shrink-0" /> : null}
      {tone ? <span aria-hidden className={cn("size-2 shrink-0 rounded-full", tone)} /> : null}
    </>
  );
}

export function SessionSwitcherPanel({
  routeBotId,
  currentSessionId,
  onMain,
  onClose,
  mobile = false,
}: {
  routeBotId: string;
  currentSessionId?: number;
  onMain: boolean;
  onClose: () => void;
  mobile?: boolean;
}) {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const [selectedBotId, setSelectedBotId] = useState(routeBotId);
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState<SwitcherFilter>("all");
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const [pendingReadKeys, setPendingReadKeys] = useState<ReadonlySet<string>>(() => new Set());
  const [botMenuOpen, setBotMenuOpen] = useState(false);
  const botTriggerRef = useRef<HTMLButtonElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const scroller = useRef<HTMLDivElement>(null);
  const fade = useScrollFade(scroller, "bottom");

  function closeBotMenu() {
    setBotMenuOpen(false);
    botTriggerRef.current?.focus();
  }

  useNativeBackOverlay(botMenuOpen, closeBotMenu);

  const botsQuery = useQuery(listBotsOptions());
  const bots = botsQuery.data?.bots ?? [];

  const selectedBot = bots.find((bot) => bot.id === selectedBotId) ?? {
    id: selectedBotId,
    name: selectedBotId,
  };

  const selectedIsRouteBot = selectedBotId === routeBotId;

  const sessionsQuery = useQuery({
    ...listSessionsOptions({ path: { botId: selectedBotId } }),
    refetchInterval: refreshRunningSessions,
  });

  const boardQuery = useQuery(boardAttentionOptions());
  const now = useNow();

  const newSession = useNewSession((botId, id) => {
    onClose();
    void navigate({ to: "/b/$botId/s/$sessionId", params: { botId, sessionId: String(id) } });
  });

  const recent = useMemo(
    () => new Set((boardQuery.data?.recent ?? []).map((row) => `${row.botId}:${row.id}`)),
    [boardQuery.data?.recent],
  );

  const sessions = useMemo(
    () => switcherSessions(selectedBotId, sessionsQuery.data?.sessions ?? []),
    [selectedBotId, sessionsQuery.data?.sessions],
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
        ...[...new Set([selectedBotId, ...rows.map((row) => row.botId)])].map(refreshSessions),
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
  const view = switcherView(selectedBotId, sessions, { query, filter, now, recent, current });

  const unreadRows = sessions.filter(
    (row) =>
      !pendingReadKeys.has(switcherKey(row)) && switcherUnread(row, switcherSessionState(row, now), recent),
  );

  const searching = Boolean(query.trim());
  const rowHeight = mobile ? "min-h-11" : "min-h-9";

  const hasRows = searching
    ? view.matches.length > 0
    : Object.values(view.groups).some((group) => group.length);

  function followLink() {
    playHaptic("selection");
    onClose();
  }

  function renderRow(node: SwitcherNode, branch?: { count: number; open: boolean; unread: boolean }) {
    const { session } = node;
    const key = switcherKey(session);
    const state = switcherSessionState(session, now);
    const unread = !pendingReadKeys.has(key) && switcherUnread(session, state, recent);
    const signal = unread || !!(branch && !branch.open && branch.unread);
    const title = sessionDisplayTitle(session);
    const hoverKey = `switcher-session:${key}`;

    const status = signal
      ? "Unread"
      : state === "idle" || state === "done"
        ? ""
        : switcherStatusLabels[state];

    const taskKey = switcherTaskKey(node);

    return (
      <div key={key} className="flex min-w-0 items-center">
        <Link
          to="/b/$botId/s/$sessionId"
          params={{ botId: session.botId, sessionId: String(session.id) }}
          aria-current={key === current ? "page" : undefined}
          aria-label={[title, status, selectedBot.name].filter(Boolean).join(", ")}
          title={status ? `${title} · ${status}` : title}
          onClick={followLink}
          onPointerEnter={() =>
            scheduleHoverPrefetch(hoverKey, () => prefetchSession(session.botId, session.id))
          }
          onPointerLeave={() => cancelHoverPrefetch(hoverKey)}
          onPointerDown={() => prefetchSession(session.botId, session.id)}
          className={cn(
            linkClass,
            "dex-nav-row flex-1",
            rowHeight,
            key === current && "bg-sidebar-accent font-semibold text-sidebar-accent-foreground",
          )}
        >
          <StatusGlyph state={state} unread={signal} />
          <span className="min-w-0 flex-1 truncate">{title}</span>
          {taskKey ? (
            <span className="shrink-0 rounded-full bg-secondary px-1.5 font-mono text-xs text-secondary-foreground">
              {taskKey}
            </span>
          ) : null}
          <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
            {switcherTime(session.updatedAt, now)}
          </span>
        </Link>
        {branch?.count ? (
          <Button
            variant="ghost"
            size="sm"
            type="button"
            aria-label={`${title}, ${branch.count} child ${branch.count === 1 ? "session" : "sessions"}`}
            aria-expanded={branch.open}
            onClick={(event) => {
              event.stopPropagation();
              setExpanded((choices) => ({ ...choices, [key]: !branch.open }));
            }}
            className={cn(
              "shrink-0 gap-1 px-1.5 font-mono text-xs tabular-nums",
              mobile && "min-h-11 min-w-11",
            )}
          >
            {branch.count}
            {branch.open ? <ChevronDown aria-hidden /> : <ChevronRight aria-hidden />}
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
            onClick={() => seen.mutate([session])}
          >
            <Check aria-hidden />
          </Button>
        ) : null}
      </div>
    );
  }

  return (
    <div
      className={cn(
        "flex min-h-0 flex-1 flex-col",
        mobile && "pb-[env(safe-area-inset-bottom)] [&_button]:min-h-11",
      )}
      data-testid="session-switcher"
      onKeyDownCapture={(event) => {
        if (event.key !== "Escape" || !botMenuOpen) return;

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
              ref={searchRef}
              aria-label="Search sessions"
              placeholder="Search sessions or T-xxx…"
              value={query}
              onChange={(event) => setQuery(event.target.value)}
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
                  setQuery("");
                  searchRef.current?.focus();
                }}
              >
                <X aria-hidden />
              </Button>
            ) : null}
          </div>
          <Button
            variant="default"
            size="sm"
            aria-label="New session"
            className={cn("shrink-0 whitespace-nowrap", mobile && "min-h-11")}
            disabled={newSession.isPending}
            onClick={() => newSession.mutate(selectedBotId)}
          >
            <Plus aria-hidden /> New
          </Button>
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
                onClick={() => setFilter(id)}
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
                    aria-label={`Switch Bot: ${selectedBot.name}`}
                    className={cn("max-w-full gap-1.5 whitespace-nowrap", mobile && "min-h-11")}
                  >
                    <BotAvatar bot={selectedBot} className="size-5 shrink-0 rounded-full" />
                    <span className="min-w-0 truncate">{selectedBot.name}</span>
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
                {bots.map((bot) => {
                  if (!bot.id) return null;

                  const id = bot.id;
                  const selected = id === selectedBotId;

                  const cached = queryClient.getQueryData(
                    listSessionsOptions({ path: { botId: id } }).queryKey,
                  )?.sessions;

                  const total =
                    selected && sessionsQuery.data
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
                      onClick={() => {
                        playHaptic("selection");
                        setSelectedBotId(id);
                        closeBotMenu();
                      }}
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
      <div className="dex-scroll-fade-host relative flex min-h-0 flex-1 flex-col">
        <div ref={scroller} className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-1.5">
          <div>
            {!searching && !(selectedIsRouteBot && onMain) ? (
              <Link
                to="/b/$botId"
                params={{ botId: selectedBotId }}
                onClick={followLink}
                className={cn(linkClass, rowHeight)}
              >
                {selectedIsRouteBot ? (
                  <ArrowLeft className="size-4 shrink-0" aria-hidden />
                ) : (
                  <BotAvatar bot={selectedBot} className="size-5 shrink-0 rounded-full" />
                )}
                <span className="min-w-0 truncate">
                  {selectedIsRouteBot ? "Back to" : "Open"} {selectedBot.name}
                </span>
                {selectedIsRouteBot ? null : <ArrowRight className="size-4 shrink-0" aria-hidden />}
              </Link>
            ) : null}
            {sessionsQuery.isPending ? (
              <Loading bare rows={4} className="p-1" />
            ) : sessionsQuery.isError ? (
              <Failure
                title="Could not load sessions"
                error={sessionsQuery.error}
                retry={() => void sessionsQuery.refetch()}
              />
            ) : !hasRows ? (
              <p className="px-2 py-6 text-center text-sm text-muted-foreground">
                {searching ? "No matching sessions." : "No sessions yet."}
              </p>
            ) : (
              <nav aria-label="Sessions" className="flex flex-col">
                {searching
                  ? view.matches.map((node) => renderRow(node))
                  : switcherGroups.map((id) => {
                      const label = groupLabels[id];
                      const group = view.groups[id];

                      if (!group.length) return null;

                      return (
                        <section key={id} aria-label={label} className="flex flex-col">
                          <div className="flex items-center justify-between gap-2 px-2 py-1">
                            <h3 className="text-xs font-medium text-muted-foreground">{label}</h3>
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
                                onClick={() => seen.mutate(unreadRows)}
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
                                {renderRow(root, { count: descendants.length, open, unread })}
                                {open && descendants.length > 0 ? (
                                  <div className="ml-3.5 flex flex-col gap-0.5 border-l border-border pl-2.5">
                                    {descendants.map((node) => renderRow(node))}
                                  </div>
                                ) : null}
                              </div>
                            );
                          })}
                        </section>
                      );
                    })}
              </nav>
            )}
            {seen.isError ? <Failure title="Could not mark as read" error={seen.error} /> : null}
          </div>
        </div>
        <ScrollFadeOverlay visible={fade} surface="popover" edge="bottom" />
      </div>
      <div className="shrink-0 border-t border-border bg-popover px-2 py-1.5">
        <Link
          to="/sessions"
          search={{ bot: selectedBotId }}
          onClick={onClose}
          className={cn(linkClass, "justify-between font-medium text-sidebar-accent-foreground", rowHeight)}
        >
          <span>
            All sessions
            {sessionsQuery.data ? <span className="font-mono tabular-nums"> · {sessions.length}</span> : null}
          </span>
          <ChevronRight className="size-4 shrink-0" aria-hidden />
        </Link>
      </div>
    </div>
  );
}

export function SessionSwitcherPopover({
  open,
  onOpenChange,
  trigger,
  ...panel
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  trigger: ReactElement;
  routeBotId: string;
  currentSessionId?: number;
  onMain: boolean;
}) {
  return (
    <Popover open={open} onOpenChange={onOpenChange}>
      <PopoverTrigger render={trigger} />
      <PopoverContent
        align="start"
        className="flex max-h-[min(72dvh,560px,var(--available-height))] w-[27.5rem] max-w-[calc(100dvw-1rem)] flex-col gap-0 overflow-hidden rounded-2xl p-0"
      >
        {open ? <SessionSwitcherPanel {...panel} onClose={() => onOpenChange(false)} /> : null}
      </PopoverContent>
    </Popover>
  );
}

export function SessionSwitcherSheet({
  open,
  onOpenChange,
  ...panel
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  routeBotId: string;
  currentSessionId?: number;
  onMain: boolean;
}) {
  return (
    <BottomSheet
      open={open}
      onOpenChange={onOpenChange}
      title="Sessions"
      className="h-[70dvh] max-h-[75dvh] [&>[data-drawer-content]]:flex-1"
    >
      <SessionSwitcherPanel {...panel} mobile onClose={() => onOpenChange(false)} />
    </BottomSheet>
  );
}
