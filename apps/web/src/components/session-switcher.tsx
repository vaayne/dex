import { playHaptic } from "../lib/native-host";
import { useMemo, useState, type ReactElement } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { Check, CheckCheck, ChevronRight, Plus, Search } from "lucide-react";
import {
  getMainSessionOptions,
  listBotsOptions,
  listSessionsOptions,
  markSessionSeenMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { boardAttentionOptions } from "../lib/board-attention";
import { useNow } from "../lib/clock";
import { refreshBoardAttention, refreshSessions } from "../lib/queries";
import { sessionBotId, refreshRunningSessions, type SessionState } from "../lib/sessions";
import { sessionDisplayTitle } from "../lib/session-title";
import {
  flattenSwitcherTree,
  switcherSessionState,
  switcherStatusLabels,
  switcherTree,
  type SwitcherSession,
} from "../lib/session-switcher";
import { cn } from "../lib/utils";
import { BotAvatar, SessionStatusGlyph } from "./bot-avatar";
import { useNewSession } from "./bot-navigation";
import { BottomSheet } from "./dialog";
import { Failure, Loading } from "./feedback";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";

const indentClass = ["pl-2", "pl-6", "pl-10", "pl-14"];

function isUnread(row: SwitcherSession, state: SessionState, recent: Set<string>) {
  return state === "done" && recent.has(`${row.botId}:${row.id}`);
}

function StatusGlyph({ state, unread }: { state: SessionState; unread: boolean }) {
  switch (state) {
    case "attention":
      return <SessionStatusGlyph ring="needs" />;
    case "failed":
      return <SessionStatusGlyph ring="needs" dot="failed" />;
    case "running":
    case "stalled":
    case "queued":
    case "offline":
      return <SessionStatusGlyph ring="running" />;
    case "done":
      return <SessionStatusGlyph done dot={unread ? "unread" : undefined} />;
    case "idle":
    default:
      return <SessionStatusGlyph dim />;
  }
}

function statusText(state: SessionState, unread: boolean) {
  if (unread) return "Unread";

  return state === "idle" ? "" : switcherStatusLabels[state];
}

/**
 * The one Session switcher surface for the desktop Popover and the phone Drawer. It shows the
 * selected Bot's complete history as a parent/child tree, with Main pinned and the unique New
 * session action at the top.
 */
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

  const mainQuery = useQuery(getMainSessionOptions({ path: { botId: selectedBotId } }));
  const boardQuery = useQuery(boardAttentionOptions());
  const now = useNow();

  const newSession = useNewSession((botId, id) => {
    onClose();
    void navigate({ to: "/b/$botId/s/$sessionId", params: { botId, sessionId: String(id) } });
  });

  const seen = useMutation(markSessionSeenMutation());

  const recent = useMemo(
    () => new Set((boardQuery.data?.recent ?? []).map((row) => `${row.botId}:${row.id}`)),
    [boardQuery.data?.recent],
  );

  const sessions = useMemo(() => sessionsQuery.data?.sessions ?? [], [sessionsQuery.data?.sessions]);
  const tree = useMemo(() => switcherTree(selectedBotId, sessions, query), [selectedBotId, sessions, query]);
  const rows = useMemo(() => flattenSwitcherTree(tree), [tree]);

  const unreadRows = sessions.flatMap((session) => {
    const row = { ...session, botId: sessionBotId(session, selectedBotId) };
    const state = switcherSessionState(row, now);

    return isUnread(row, state, recent) ? [row] : [];
  });

  const markRead = (row: SwitcherSession) => {
    seen.mutate(
      { path: { botId: row.botId, sessionId: row.id } },
      {
        onSuccess: async () => {
          await refreshBoardAttention();
          await refreshSessions(row.botId);

          if (row.botId !== selectedBotId) await refreshSessions(selectedBotId);
        },
      },
    );
  };

  const markAllRead = async () => {
    await Promise.all(
      unreadRows.map((row) => seen.mutateAsync({ path: { botId: row.botId, sessionId: row.id } })),
    );

    await refreshBoardAttention();
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: [{ _id: "listSessions", path: { botId: selectedBotId } }] }),
      ...[...new Set(unreadRows.map((row) => row.botId))].map((botId) => refreshSessions(botId)),
    ]);
  };

  const mainState = mainQuery.data ? switcherSessionState({ ...mainQuery.data }, now) : undefined;
  const mainTitle = "Main chat";
  const mainMatches = !query.trim() || mainTitle.toLowerCase().includes(query.trim().toLowerCase());
  const searching = Boolean(query.trim());

  return (
    <div
      className={cn("flex min-h-0 flex-1 flex-col", mobile && "pb-[env(safe-area-inset-bottom)]")}
      data-testid="session-switcher"
    >
      <div className="flex shrink-0 flex-col gap-2 border-b border-border p-2">
        <Button
          variant="default"
          size="sm"
          className={cn("w-full justify-center gap-1.5", mobile ? "min-h-11" : "min-h-9")}
          disabled={newSession.isPending}
          onClick={() => newSession.mutate(selectedBotId)}
        >
          <Plus className="size-4" aria-hidden />
          New session
        </Button>
        <div className="relative">
          <Search
            aria-hidden
            className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
          />
          <Input
            aria-label="Search sessions"
            placeholder="Search sessions or Task key"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            className={cn("pl-8", mobile ? "min-h-11" : "min-h-9")}
          />
        </div>
        <div className="flex items-center gap-1 overflow-x-auto pb-0.5" aria-label="Switch Bot" role="group">
          {botsQuery.isError ? (
            <button
              type="button"
              className="rounded-md px-2 py-1 text-xs text-red underline-offset-2 hover:underline"
              onClick={() => void botsQuery.refetch()}
            >
              Retry Bots
            </button>
          ) : (
            bots.map((bot) => {
              const selected = bot.id === selectedBotId;

              return (
                <button
                  key={bot.id}
                  type="button"
                  aria-label={`Show ${bot.name} sessions`}
                  aria-pressed={selected}
                  title={bot.name}
                  onClick={() => {
                    playHaptic("selection");
                    setSelectedBotId(bot.id!);
                  }}
                  className={cn(
                    "relative flex shrink-0 items-center justify-center rounded-full p-1 transition-colors hover:bg-accent",
                    mobile ? "size-11" : "size-9",
                    selected && "bg-sidebar-accent",
                  )}
                >
                  <BotAvatar bot={bot} className="size-6 rounded-full text-xs" />
                  {selected ? (
                    <span aria-hidden className="absolute inset-0 rounded-full ring-2 ring-primary" />
                  ) : null}
                </button>
              );
            })
          )}
        </div>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-1.5">
        {mainMatches ? (
          <Link
            to="/b/$botId"
            params={{ botId: selectedBotId }}
            aria-current={selectedIsRouteBot && onMain ? "page" : undefined}
            onClick={() => {
              playHaptic("selection");
              onClose();
            }}
            className={cn(
              "flex min-w-0 items-center gap-2 rounded-lg px-2 text-sm outline-none hover:bg-accent/60 focus-visible:ring-2 focus-visible:ring-ring",
              mobile ? "min-h-11" : "min-h-9",
              selectedIsRouteBot &&
                onMain &&
                "bg-sidebar-accent font-semibold text-sidebar-accent-foreground",
            )}
          >
            <BotAvatar bot={selectedBot} className="size-5 shrink-0 rounded-md text-xs" />
            <span className="min-w-0 flex-1 truncate">{mainTitle}</span>
            {mainState && mainState !== "idle" ? (
              <span className="shrink-0 text-xs text-muted-foreground">
                {switcherStatusLabels[mainState]}
              </span>
            ) : null}
          </Link>
        ) : null}
        {sessionsQuery.isPending ? (
          <Loading bare rows={4} className="p-1" />
        ) : sessionsQuery.isError ? (
          <div className="p-1">
            <Failure
              title="Could not load sessions"
              error={sessionsQuery.error}
              retry={() => void sessionsQuery.refetch()}
            />
          </div>
        ) : rows.length === 0 ? (
          <p className="px-2 py-6 text-center text-sm text-muted-foreground">
            {searching ? "No matching sessions." : "No sessions yet."}
          </p>
        ) : (
          <nav aria-label="Sessions" className="flex flex-col">
            {unreadRows.length > 0 && !searching ? (
              <div className="flex items-center justify-between px-2 py-1">
                <span className="text-xs font-medium text-muted-foreground">Unread</span>
                <button
                  type="button"
                  disabled={seen.isPending}
                  aria-label="Mark all as read"
                  title="Mark all as read"
                  onClick={() => void markAllRead()}
                  className="flex items-center gap-1 rounded-md px-1.5 py-0.5 text-xs text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-50 max-sm:min-h-11"
                >
                  <CheckCheck className="size-3.5" aria-hidden />
                  Mark all read
                </button>
              </div>
            ) : null}
            {rows.map(({ session, depth }) => {
              const state = switcherSessionState(session, now);
              const unread = isUnread(session, state, recent);
              const title = sessionDisplayTitle(session);
              const status = statusText(state, unread);
              const active = selectedIsRouteBot && currentSessionId ? session.id === currentSessionId : false;
              const label = [title, status, selectedBot.name].filter(Boolean).join(", ");

              return (
                <div key={`${session.botId}:${session.id}`} className="group relative">
                  <Link
                    to="/b/$botId/s/$sessionId"
                    params={{ botId: session.botId, sessionId: String(session.id) }}
                    aria-current={active ? "page" : undefined}
                    aria-label={label}
                    title={status ? `${title} · ${status}` : title}
                    onClick={() => {
                      playHaptic("selection");
                      onClose();
                    }}
                    className={cn(
                      "flex min-w-0 items-center gap-2 rounded-lg pr-2 text-sm outline-none hover:bg-accent/60 focus-visible:ring-2 focus-visible:ring-ring",
                      mobile ? "min-h-11" : "min-h-9",
                      indentClass[Math.min(depth, indentClass.length - 1)],
                      active && "bg-sidebar-accent font-semibold text-sidebar-accent-foreground",
                      unread && (mobile ? "pr-12" : "pr-16"),
                    )}
                  >
                    <StatusGlyph state={state} unread={unread} />
                    <span className="min-w-0 flex-1 truncate">{title}</span>
                    {session.taskKey ? (
                      <span className="shrink-0 rounded-full bg-secondary px-1.5 font-mono text-xs text-secondary-foreground">
                        {session.taskKey}
                      </span>
                    ) : null}
                    {status ? <span className="shrink-0 text-xs text-muted-foreground">{status}</span> : null}
                  </Link>
                  {unread ? (
                    <button
                      type="button"
                      aria-label={`Mark ${title} as read`}
                      title="Mark as read"
                      disabled={seen.isPending}
                      onClick={(event) => {
                        event.preventDefault();
                        event.stopPropagation();
                        markRead(session);
                      }}
                      className={cn(
                        "absolute top-1/2 flex -translate-y-1/2 items-center justify-center rounded-md text-muted-foreground opacity-60 transition-opacity hover:bg-accent hover:text-foreground focus-visible:opacity-100 group-hover:opacity-100",
                        mobile ? "right-0 size-11" : "right-1 size-6",
                      )}
                    >
                      <Check className="size-3.5" aria-hidden />
                    </button>
                  ) : null}
                </div>
              );
            })}
          </nav>
        )}
        {seen.isError ? (
          <div className="p-1">
            <Failure title="Could not mark as read" error={seen.error} />
          </div>
        ) : null}
      </div>
      <div className="flex shrink-0 items-center justify-between border-t border-border px-2 py-1.5">
        <Link
          to="/sessions"
          search={{ bot: selectedBotId }}
          onClick={onClose}
          className={cn(
            "flex min-w-0 flex-1 items-center justify-between gap-2 rounded-md px-1 text-sm font-medium text-sidebar-accent-foreground hover:bg-accent/60",
            mobile ? "min-h-11" : "min-h-9",
          )}
        >
          <span>All sessions</span>
          <ChevronRight className="size-4" aria-hidden />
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
        className="w-96 max-w-[calc(100dvw-1rem)] gap-0 overflow-hidden rounded-2xl p-0"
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
    <BottomSheet open={open} onOpenChange={onOpenChange} title="Sessions" className="h-[70dvh] max-h-[75dvh]">
      <SessionSwitcherPanel {...panel} mobile onClose={() => onOpenChange(false)} />
    </BottomSheet>
  );
}
