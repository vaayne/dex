import { useContext, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import {
  CalendarClock,
  ChevronRight,
  FoldHorizontal,
  FolderOpen,
  ListTree,
  MessageCircleDashed,
  Settings,
  UnfoldHorizontal,
} from "lucide-react";
import type { Bot } from "../api/generated/types.gen";
import { createBotSession } from "../api/generated/sdk.gen";
import {
  listArtifactsOptions,
  listBotsOptions,
  listSessionsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { useBotId } from "../lib/bot-scope";
import { toggleChatWidth, useChatWidth } from "../lib/chat-width";
import { useApp } from "../lib/app-state";
import { useNow } from "../lib/clock";
import { instructionsDirty } from "../lib/instructions";
import { playHaptic, useNativeBackOverlay } from "../lib/native-host";
import { errorText, refreshSessions } from "../lib/queries";
import { isStalled, sessionBotId } from "../lib/sessions";
import { cn } from "../lib/utils";
import { ArtifactIcon } from "../routes/artifacts";
import { boardAttentionOptions } from "../lib/board-attention";
import { ShellContext } from "./page";
import { Button, buttonVariants } from "./ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";

/**
 * Opens a session without a project. The server reuses the newest empty session, which keeps its
 * own settings. The current project is not copied: its path can be invalid on another Runner.
 */
function useNewSession() {
  const botId = useBotId();
  const navigate = useNavigate();
  const { notify } = useApp();

  return useMutation({
    mutationFn: async () => (await createBotSession({ path: { botId }, throwOnError: true })).data,
    onSuccess: async (session) => {
      await refreshSessions(botId);
      await navigate({ to: "/b/$botId/s/$sessionId", params: { botId, sessionId: String(session.id) } });
    },
    onError: (cause) => notify(`Could not open a new session. ${errorText(cause)}`),
  });
}

/**
 * Unified top-right controls for a Bot chat (all 5 actions flat, no overflow menu):
 * 1. New isolated session (MessageCircleDashed temporary chat icon)
 * 2. Sessions (quiet ListTree icon when idle; morphs into a live running/stalled pill when background sessions run)
 * 3. Artifacts toggle when viewing a session
 * 4. Automations
 * 5. Bot settings
 */
export function BotNavigation({
  bot,
  sessionId,
  showWidthToggle = false,
}: {
  bot: Bot;
  sessionId?: number;
  showWidthToggle?: boolean;
}) {
  const botId = bot.id!;
  const chatWidth = useChatWidth();
  const wide = chatWidth === "wide";
  const widthLabel = wide ? "Use centered reading width" : "Use wide reading width";
  const { draft } = useApp();
  const dirty = instructionsDirty(draft, bot.instructions);
  const [activityOpen, setActivityOpen] = useState(false);
  const [artifactsOpen, setArtifactsOpen] = useState(false);
  const [artifactsSession, setArtifactsSession] = useState(sessionId);
  const newSession = useNewSession();
  const bots = useQuery(listBotsOptions());
  const sessions = useQuery(listSessionsOptions({ path: { botId } }));
  const attention = useQuery(boardAttentionOptions());
  const listsSessions = useContext(ShellContext).sidebar?.listsSessions;

  const sessionArtifacts = useQuery({
    ...listArtifactsOptions({ query: { botId, sessionId: sessionId! } }),
    enabled: artifactsOpen && Boolean(sessionId),
    staleTime: 0,
  });

  const now = useNow();
  const activity = bots.data?.bots.find((item) => item.id === botId)?.activity;
  const automations = activity?.enabledAutomations ?? 0;
  const failed = activity?.automationFailed ?? false;

  if (artifactsSession !== sessionId) {
    setArtifactsSession(sessionId);
    setArtifactsOpen(false);
  }

  useNativeBackOverlay(activityOpen, () => setActivityOpen(false));
  useNativeBackOverlay(artifactsOpen, () => setArtifactsOpen(false));

  const spawned = (sessions.data?.sessions ?? []).filter((s) => !s.archivedAt && !s.main);
  const stalledSessions = spawned.filter((s) => isStalled(s, now));
  const runningSessions = spawned.filter((s) => s.busy && !isStalled(s, now));

  const recentActivity = [...stalledSessions, ...runningSessions, ...spawned.filter((s) => !s.busy)].slice(
    0,
    5,
  );

  const stalledCount = stalledSessions.length;
  const runningCount = runningSessions.length;
  // The open wide sidebar already lists these. Automation runs are not listed there, so they keep the pill.
  const listed = new Set(attention.data?.sessions.filter((s) => !s.main).map((s) => s.id));
  const pillRunning = listsSessions && runningSessions.every((s) => listed.has(s.id)) ? 0 : runningCount;
  const hasLiveActivity = stalledCount > 0 || pillRunning > 0;

  const activityLabel = stalledCount
    ? `Sessions: ${stalledCount} stalled`
    : pillRunning
      ? `Sessions: ${pillRunning} running`
      : "Sessions";

  const automationLabel = [
    "Automations",
    automations ? `${automations} on` : "",
    failed ? "latest run failed" : "",
  ]
    .filter(Boolean)
    .join(", ");

  const selectTab = () => playHaptic("selection");
  const settingsLabel = dirty ? "Bot settings, unsaved instructions draft" : "Bot settings";

  const onChildSession = Boolean(
    sessionId && sessions.data?.sessions.some((s) => s.id === sessionId && !s.main),
  );

  return (
    <>
      <Button
        variant="ghost"
        size="icon-sm"
        aria-label="New isolated session"
        title="New isolated session"
        disabled={newSession.isPending}
        onClick={() => newSession.mutate()}
        className="shrink-0 text-muted-foreground"
      >
        <MessageCircleDashed size={15} aria-hidden />
      </Button>

      <Popover open={activityOpen} onOpenChange={setActivityOpen}>
        <PopoverTrigger
          render={
            <Button
              variant="ghost"
              size={hasLiveActivity ? "sm" : "icon-sm"}
              aria-label={activityLabel}
              title={activityLabel}
              className={cn(
                "shrink-0",
                stalledCount > 0
                  ? "h-7 gap-1.5 rounded-full border border-orange/30 bg-orange-tint px-2.5 text-xs font-medium text-orange hover:bg-orange-tint/80"
                  : pillRunning > 0
                    ? "h-7 gap-1.5 rounded-full border border-primary/30 bg-primary/10 px-2.5 text-xs font-medium text-primary hover:bg-primary/15"
                    : "text-muted-foreground",
              )}
            />
          }
        >
          {stalledCount > 0 ? (
            <>
              <span aria-hidden className="size-1.5 rounded-full bg-orange" />
              <span className="font-mono tabular-nums">
                {stalledCount}
                <span className="hidden sm:inline"> stalled</span>
              </span>
            </>
          ) : pillRunning > 0 ? (
            <>
              <span aria-hidden className="size-1.5 animate-pulse rounded-full bg-primary" />
              <span className="font-mono tabular-nums">{pillRunning}</span>
            </>
          ) : (
            <ListTree size={15} aria-hidden />
          )}
        </PopoverTrigger>
        <PopoverContent align="end" className="w-80 max-w-[calc(100vw-1rem)] p-0">
          <div className="flex items-center justify-between border-b border-border px-3 py-2">
            <span className="text-xs font-semibold text-foreground">{bot.name} sessions</span>
            <span className="font-mono text-xs text-muted-foreground tabular-nums">
              {spawned.length} {spawned.length === 1 ? "session" : "sessions"}
            </span>
          </div>
          {!onChildSession && recentActivity.length === 0 ? (
            <p className="px-3 py-5 text-center text-xs text-muted-foreground">
              No background sessions yet. Ask {bot.name} in Main to start work.
            </p>
          ) : (
            <div className="flex flex-col gap-0.5 p-1.5">
              {onChildSession ? (
                <Link
                  to="/b/$botId"
                  params={{ botId }}
                  onClick={() => {
                    selectTab();
                    setActivityOpen(false);
                  }}
                  className="flex items-center gap-2 rounded-md px-2 py-2 text-xs hover:bg-accent"
                >
                  <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-primary" />
                  <span className="min-w-0 flex-1 truncate font-medium text-foreground">Main Chat</span>
                  <ChevronRight size={13} className="shrink-0 text-muted-foreground" aria-hidden />
                </Link>
              ) : null}
              {recentActivity.map((item) => {
                const targetBotId = sessionBotId(item, botId);
                const sid = String(item.id);
                const stalled = isStalled(item, now);
                const title = item.title?.trim() || `Session #${sid}`;

                return (
                  <Link
                    key={sid}
                    to="/b/$botId/s/$sessionId"
                    params={{ botId: targetBotId, sessionId: sid }}
                    onClick={() => {
                      selectTab();
                      setActivityOpen(false);
                    }}
                    className="flex items-center gap-2 rounded-md px-2 py-2 text-xs hover:bg-accent"
                  >
                    <span
                      aria-hidden
                      className={cn(
                        "size-1.5 shrink-0 rounded-full",
                        stalled ? "bg-orange" : item.busy ? "animate-pulse bg-primary" : "bg-green",
                      )}
                    />
                    <span className="min-w-0 flex-1 truncate font-medium text-foreground">{title}</span>
                    {stalled ? (
                      <span className="shrink-0 font-mono text-xs text-orange">stalled</span>
                    ) : (
                      <span className="sr-only">{item.busy ? "running" : "done"}</span>
                    )}
                    <ChevronRight size={13} className="shrink-0 text-muted-foreground" aria-hidden />
                  </Link>
                );
              })}
            </div>
          )}
          <div className="border-t border-border bg-sidebar px-3 py-2">
            <Link
              to="/b/$botId/sessions"
              params={{ botId }}
              onClick={() => {
                selectTab();
                setActivityOpen(false);
              }}
              className="flex items-center justify-between text-xs font-medium text-primary hover:underline"
            >
              <span>All sessions</span>
              <ChevronRight size={13} aria-hidden />
            </Link>
          </div>
        </PopoverContent>
      </Popover>

      {sessionId ? (
        <Popover open={artifactsOpen} onOpenChange={setArtifactsOpen}>
          <PopoverTrigger
            render={
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label="Artifacts"
                title="Artifacts"
                className={cn("shrink-0 text-muted-foreground", artifactsOpen && "bg-accent text-foreground")}
              />
            }
          >
            <FolderOpen size={15} aria-hidden />
          </PopoverTrigger>
          <PopoverContent align="end" className="w-80 max-w-[calc(100vw-1rem)] p-0">
            <div className="flex items-center justify-between border-b border-border px-3 py-2">
              <span className="text-xs font-semibold text-foreground">Session artifacts</span>
              <span className="font-mono text-xs text-muted-foreground tabular-nums">
                {sessionArtifacts.data
                  ? `${sessionArtifacts.data.artifacts.length} ${sessionArtifacts.data.artifacts.length === 1 ? "file" : "files"}`
                  : "…"}
              </span>
            </div>
            {sessionArtifacts.isPending ? (
              <p className="px-3 py-5 text-center text-xs text-muted-foreground">Loading artifacts…</p>
            ) : sessionArtifacts.isError ? (
              <div className="flex flex-col items-center gap-2 px-3 py-5 text-center">
                <p className="text-xs text-destructive">Could not load artifacts.</p>
                <Button size="xs" variant="secondary" onClick={() => void sessionArtifacts.refetch()}>
                  Retry
                </Button>
              </div>
            ) : !sessionArtifacts.data.artifacts.length ? (
              <p className="px-3 py-5 text-center text-xs text-muted-foreground">
                No artifacts in this session yet.
              </p>
            ) : (
              <div className="flex max-h-72 flex-col gap-0.5 overflow-y-auto p-1.5">
                {sessionArtifacts.data.artifacts.map((item) => (
                  <Link
                    key={item.id}
                    to="/b/$botId/artifacts"
                    params={{ botId }}
                    search={{ artifact: item.id, session: sessionId }}
                    onClick={() => {
                      selectTab();
                      setArtifactsOpen(false);
                    }}
                    className="flex items-center gap-2 rounded-md px-2 py-2 text-xs hover:bg-accent"
                  >
                    <ArtifactIcon name={item.name} className="size-3.5 shrink-0 text-muted-foreground" />
                    <span className="min-w-0 flex-1 truncate font-medium text-foreground">{item.name}</span>
                    <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
                      v{item.version}
                    </span>
                    <ChevronRight size={13} className="shrink-0 text-muted-foreground" aria-hidden />
                  </Link>
                ))}
              </div>
            )}
            <div className="border-t border-border bg-sidebar px-3 py-2">
              <Link
                to="/b/$botId/artifacts"
                params={{ botId }}
                search={{ session: sessionId }}
                onClick={() => {
                  selectTab();
                  setArtifactsOpen(false);
                }}
                className="flex items-center justify-between text-xs font-medium text-primary hover:underline"
              >
                <span>All artifacts</span>
                <ChevronRight size={13} aria-hidden />
              </Link>
            </div>
          </PopoverContent>
        </Popover>
      ) : (
        <Link
          to="/b/$botId/artifacts"
          params={{ botId }}
          onClick={selectTab}
          aria-label="Artifacts"
          title="Artifacts"
          className={cn(
            buttonVariants({ variant: "ghost", size: "icon-sm" }),
            "shrink-0 text-muted-foreground",
          )}
        >
          <FolderOpen size={15} aria-hidden />
        </Link>
      )}

      {showWidthToggle ? (
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          aria-label={widthLabel}
          title={widthLabel}
          aria-pressed={wide}
          onClick={toggleChatWidth}
          className={cn(
            "hidden shrink-0 lg:inline-flex",
            wide ? "bg-accent text-foreground" : "text-muted-foreground",
          )}
        >
          {wide ? <FoldHorizontal size={15} aria-hidden /> : <UnfoldHorizontal size={15} aria-hidden />}
        </Button>
      ) : null}

      <Link
        to="/b/$botId/automations"
        params={{ botId }}
        onClick={selectTab}
        aria-label={automationLabel}
        title={automationLabel}
        className={cn(
          buttonVariants({ variant: "ghost", size: "icon-sm" }),
          "relative shrink-0 text-muted-foreground",
        )}
      >
        <CalendarClock size={15} aria-hidden />
        {failed ? <span aria-hidden className="absolute top-1 right-1 size-1.5 rounded-full bg-red" /> : null}
      </Link>

      <Link
        to="/b/$botId/bot"
        params={{ botId }}
        onClick={selectTab}
        aria-label={settingsLabel}
        title={settingsLabel}
        className={cn(
          buttonVariants({ variant: "ghost", size: "icon-sm" }),
          "relative shrink-0 text-muted-foreground",
        )}
      >
        <Settings size={15} aria-hidden />
        {dirty ? (
          <span aria-hidden className="absolute top-1 right-1 size-1.5 rounded-full bg-orange" />
        ) : null}
      </Link>
    </>
  );
}
