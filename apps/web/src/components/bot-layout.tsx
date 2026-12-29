import { WorkContext, useWorkQuery } from "./work-state";
import {
  lazy,
  Suspense,
  useContext,
  useEffect,
  useEffectEvent,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type { BotSettings as Settings } from "../lib/bot-scope";
import { BotContext, useBotSettings, useBotId } from "../lib/bot-scope";
import { Link, Outlet, useNavigate, useParams, useRouterState } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Clock,
  Files,
  MessageSquare,
  Monitor,
  MoreHorizontal,
  PanelRight,
  Plus,
  Settings as SettingsIcon,
} from "lucide-react";

import {
  getMainSessionOptions,
  getTaskOptions,
  listBotsOptions,
  listRunnersOptions,
  listSessionsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { MainTimeline } from "../routes/session";
import { commandDigit, hasOpenOverlay, isCommandKey } from "../lib/keyboard";
import { useForeground } from "../lib/use-foreground";
import { useNow } from "../lib/clock";
import { useShortcutHints } from "../lib/shortcut-hints";
import {
  nextSessionRailPreference,
  readSessionRailPreference,
  sessionRailMediaQuery,
  sessionRailLimit,
  sessionRailMode,
  workLink,
  workView,
  type WorkBot,
  sessionRailVisible,
  writeSessionRailPreference,
} from "../lib/session-rail";
import { SessionRail } from "./session-rail";
import { useNewSession } from "./bot-navigation";
import { ShortcutBadge } from "./shortcut-badge";
import { Button } from "./ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "./ui/dropdown-menu";
import { StatusBadge } from "./ui/status-badge";
import { taskPrimaryStatus } from "../lib/tasks";
import { SideDrawer } from "./dialog";
import { boardAttentionOptions } from "../lib/board-attention";
import { sessionDetailOptions } from "../lib/prefetch";
import { chatHeaderTitles } from "../lib/session-title";
import { isEventSession } from "../lib/sessions";
import {
  stepSessionCycle,
  switcherCycleTargets,
  switcherTaskAttentionMap,
  type SwitcherCycleSnapshot,
  type SwitcherCycleTarget,
} from "../lib/session-switcher";
import { effectiveSessionRunner } from "../lib/workdir";
import { BotAvatar } from "./bot-avatar";
import { useApp } from "../lib/app-state";
import { instructionsDirty } from "../lib/instructions";
import { playHaptic, useNativeBackOverlay } from "../lib/native-host";
import { useNavigation } from "../lib/navigation-model";
import { Failure, Loading } from "./feedback";
import { InPaneContext, MainPane, MenuButton, MobileBackLink, ShellContext } from "./page";
import { sessionKey, updateRecents, useRecentSessions } from "../lib/recent-sessions";
import { cn } from "../lib/utils";
import "./runner-desktop.css";

const ChatRunnerDesktop = lazy(() =>
  import("./runner-desktop").then((module) => ({ default: module.ChatRunnerDesktop })),
);

const channelNames = new Map([
  ["telegram", "Telegram"],
  ["wechat", "WeChat"],
  ["feishu", "Feishu / Lark"],
]);

type BotCrumb = { label: string; to?: "/b/$botId/bot" | "/automations" };

function botPageCrumbs(segment: string | undefined, detail: string | undefined): BotCrumb[] {
  switch (segment) {
    case "bot":
      return [{ label: "Settings" }];
    case "integrations":
    case "skills":
      return [{ label: "Settings", to: "/b/$botId/bot" }, { label: "Integrations" }];
    case "channels":
      return [
        { label: "Settings", to: "/b/$botId/bot" },
        { label: (detail && channelNames.get(detail)) || "Channels" },
      ];
    case "automations":
      return detail
        ? [{ label: "Automations", to: "/automations" }, { label: "Automation" }]
        : [{ label: "Automations" }];
    default:
      return [];
  }
}

/**
 * Keep Main mounted after a visit to preserve its stream and draft.
 * FullShell forwards live Main notices to the native host.
 */
export function BotLayout() {
  const { botId = "default" } = useParams({ strict: false });

  return (
    <BotContext.Provider key={botId} value={botId}>
      <BotView />
    </BotContext.Provider>
  );
}

function BotView() {
  const botId = useBotId();
  const bots = useQuery(listBotsOptions());
  const listed = bots.data?.bots.find((bot) => bot.id === botId);
  const settings = useBotSettings(botId);

  return bots.data && !listed ? (
    <MainPane>
      <div className="p-8">
        <h1 id="page-title" className="text-xl font-semibold">
          Bot not found
        </h1>
        <p className="mt-2 text-muted-foreground">Dex has no bot with this ID.</p>
        <Link to="/" className="mt-4 block underline">
          Open Dex
        </Link>
      </div>
    </MainPane>
  ) : settings.isPending ? (
    <MainPane>
      <Loading className="p-4 sm:p-6" />
    </MainPane>
  ) : settings.isError ? (
    <MainPane>
      <div className="mx-auto max-w-[720px] px-4 py-10 sm:px-8">
        <Failure
          title="Could not load settings"
          error={settings.error}
          retry={() => void settings.refetch()}
        />
      </div>
    </MainPane>
  ) : (
    <BotPane
      mainId={listed?.activity?.mainSessionId}
      settings={settings.data}
      botConfirmed={!settings.isPlaceholderData}
    />
  );
}

function BotPane({
  settings,
  botConfirmed,
  mainId,
}: {
  settings: Settings;
  botConfirmed: boolean;
  mainId?: number;
}) {
  const { phone, registerSessionRail, reportDockedBoard } = useContext(ShellContext);
  const { draft } = useApp();
  const { model: navModel, attention: attentionCount } = useNavigation();
  const botId = useBotId();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const paneRef = useRef<HTMLElement>(null);
  const now = useNow();
  const showHints = useShortcutHints();
  const [railPreference, setRailPreference] = useState(readSessionRailPreference);
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);
  useNativeBackOverlay(mobileMenuOpen, () => setMobileMenuOpen(false));
  const work = useContext(WorkContext)!;
  const { drawer: drawerRequested, setDrawer: setRailDrawerOpen, drawerReturn, setDrawerReturn } = work;

  const [railPointer, setRailPointer] = useState(
    () => globalThis.matchMedia?.(sessionRailMediaQuery).matches ?? false,
  );

  const [{ width: paneWidth, gap }, setPane] = useState({ width: 0, gap: 0 });
  const railToggle = useRef<HTMLButtonElement>(null);
  // Read the matched path with the Bot params. The pending location can already name another Bot.
  const path = useRouterState({ select: (s) => s.matches.at(-1)!.pathname });

  useEffect(() => {
    const media = globalThis.matchMedia?.(sessionRailMediaQuery);

    if (!media) return;
    const update = () => setRailPointer(media.matches);

    update();
    media.addEventListener("change", update);

    return () => media.removeEventListener("change", update);
  }, []);

  useLayoutEffect(() => {
    const target = paneRef.current?.parentElement ?? paneRef.current;

    if (!target) return;

    const update = () =>
      setPane({
        width: target.getBoundingClientRect().width,
        gap: parseFloat(getComputedStyle(target).columnGap) || 0,
      });

    update();
    const observer = new ResizeObserver(update);
    observer.observe(target);
    window.addEventListener("resize", update);

    return () => {
      observer.disconnect();
      window.removeEventListener("resize", update);
    };
  }, []);

  const subscriptionId = useRouterState({
    select: (s) => new URLSearchParams(s.location.searchStr).get("subscriptionId"),
  });

  const [, , segment, sessionSegment] = path.split("/").filter(Boolean);
  const onMain = segment === undefined;
  const [visitedMain, setVisitedMain] = useState(onMain);
  const cycleRef = useRef<SwitcherCycleSnapshot | null>(null);

  if (onMain && !visitedMain) setVisitedMain(true);
  const sessionId = Number(sessionSegment);
  const openSession = segment === "s" && Number.isSafeInteger(sessionId) && sessionId > 0 ? sessionId : 0;

  // The list supplies only the ID. The normal detail query confirms the Runner binding.
  const detailId = onMain ? mainId : openSession;

  const session = useQuery({
    ...sessionDetailOptions(botId, detailId ?? 0, queryClient),
    enabled: !!detailId,
  });

  const main = useQuery({ ...getMainSessionOptions({ path: { botId } }), enabled: onMain && !mainId });
  const shown = detailId ? session.data : onMain ? main.data : undefined;
  const confirmedShown = detailId && session.isPlaceholderData ? undefined : shown;

  // The chat desktop follows the session's effective Runner, but only once
  // that binding is confirmed. While the session is loading there is no safe
  // default: a child session may override the bot's Runner, and guessing
  // would briefly point the panel (and its input) at the wrong machine.
  // Switching bot, leaving the chat routes, or changing binding closes the
  // panel and disconnects; it never follows to a new machine, and reopening
  // is always an explicit click.
  const eventSession = segment === "event" || isEventSession(confirmedShown);
  const chatRoute = onMain || (openSession > 0 && !eventSession);

  const botList = useQuery(listBotsOptions()).data?.bots;
  const bots = useMemo(() => botList?.filter((bot): bot is WorkBot => !!bot.id) ?? [], [botList]);

  const boardAttentionQuery = useQuery({
    ...boardAttentionOptions(),
    enabled: chatRoute,
  });

  const recents = useRecentSessions();

  const effectiveRunnerId =
    botConfirmed && confirmedShown ? effectiveSessionRunner(confirmedShown, settings.bot) : "";

  const [desktopOpen, setDesktopOpen] = useState(false);
  const foreground = useForeground();
  const remote = chatRoute && Boolean(effectiveRunnerId) && effectiveRunnerId !== "local";

  const runners = useQuery({
    ...listRunnersOptions(),
    enabled: remote && foreground,
    staleTime: 0,
    refetchOnWindowFocus: false,
    refetchInterval: desktopOpen ? 10_000 : false,
  });

  // The local Runner is the workspace host itself; it is not a registered
  // environment, so synthesize its entry instead of looking it up.
  const desktopRunner =
    effectiveRunnerId === "local"
      ? { id: "local", name: "Local", kind: "local", runner: { online: true } }
      : runners.data?.runners.find((env) => env.id === effectiveRunnerId);

  // If the session binds to a newly registered remote Runner while listRunners
  // still holds only local entries, refresh once so the Remote desktop entry appears.
  const refetchRunners = runners.refetch;
  const lastMissingRunner = useRef("");

  const runnerMissing = remote && foreground && runners.isSuccess && !desktopRunner;

  useEffect(() => {
    if (!runnerMissing) {
      lastMissingRunner.current = "";

      return;
    }

    if (lastMissingRunner.current === effectiveRunnerId) return;
    lastMissingRunner.current = effectiveRunnerId;
    void refetchRunners();
  }, [runnerMissing, effectiveRunnerId, refetchRunners]);

  const desktopAvailable =
    botConfirmed &&
    Boolean(confirmedShown) &&
    chatRoute &&
    (effectiveRunnerId === "local" || desktopRunner?.kind === "runner");

  const [desktopBinding, setDesktopBinding] = useState(`${botId}:${effectiveRunnerId}`);

  const binding = `${botId}:${chatRoute ? effectiveRunnerId : ""}`;

  if (binding !== desktopBinding) {
    setDesktopBinding(binding);
    setDesktopOpen(false);
  }

  const mountMain = onMain || visitedMain;
  const visitedSession = useRef<string | undefined>(undefined);
  const loadedTitle = session.data?.title ?? "";

  const recordVisit =
    !eventSession && !!openSession && session.isSuccess && !session.isPlaceholderData && !session.data.main;

  useEffect(() => {
    if (!recordVisit) {
      visitedSession.current = undefined;

      return;
    }

    const visit = { botId, id: openSession, title: loadedTitle, at: Date.now() };
    const key = sessionKey(visit);
    updateRecents(visitedSession.current === key ? { key, title: visit.title } : { visit });
    visitedSession.current = key;
  }, [recordVisit, botId, openSession, loadedTitle]);

  const isChat = chatRoute;
  const railLayout = isChat && sessionRailMode(railPointer, paneWidth);
  const otherRightPanelOpen = desktopOpen && desktopAvailable;

  const railOpen =
    railLayout &&
    sessionRailVisible({
      desktop: railPointer,
      paneWidth,
      preference: railPreference,
      otherPanelOpen: otherRightPanelOpen,
    });

  useLayoutEffect(() => {
    reportDockedBoard?.(railOpen || (isChat && !railLayout));

    return () => reportDockedBoard?.(false);
  }, [railOpen, isChat, railLayout, reportDockedBoard]);

  const href = useRouterState({ select: ({ location }) => location.pathname + location.searchStr });
  const railDrawerOpen = drawerRequested && (!drawerReturn || drawerReturn === href);

  function changeDrawer(open: boolean) {
    setDrawerReturn(null);
    setRailDrawerOpen(open);
  }

  const sessionsShown = railLayout ? railOpen : railDrawerOpen;

  const newSession = useNewSession((targetBotId, id) => {
    setMobileMenuOpen(false);
    void navigate({ to: "/b/$botId/s/$sessionId", params: { botId: targetBotId, sessionId: String(id) } });
  });

  function toggleRail(search = false) {
    if (phone) {
      void navigate({ to: "/board" });

      return;
    }

    if (railLayout) {
      const next = search ? "open" : nextSessionRailPreference(railPreference);

      writeSessionRailPreference(next);
      setRailPreference(next);

      if (search && otherRightPanelOpen) setDesktopOpen(false);
    } else {
      const open = search || !railDrawerOpen;

      if (open && otherRightPanelOpen) setDesktopOpen(false);
      changeDrawer(open);
    }

    if (search) {
      work.setSearchExpanded(true);
      work.setSearchRequest((value) => value + 1);
    }
  }

  const onToggleRail = useEffectEvent(toggleRail);

  useEffect(() => {
    if (!isChat || !registerSessionRail) return;

    registerSessionRail((search) => onToggleRail(search));

    return () => registerSessionRail(null);
  }, [isChat, registerSessionRail]);

  const isMain = onMain || Boolean(shown?.main);
  const currentCycleTarget: SwitcherCycleTarget = isMain ? "main" : openSession;

  // Clear the frozen shortcut snapshot whenever navigation lands on a route other than the last
  // shortcut target (e.g. creating/visiting another session and returning manually to Main).
  useEffect(() => {
    const snapshot = cycleRef.current;

    if (!snapshot) return;

    if (!isChat || snapshot.botId !== botId || snapshot.expected !== currentCycleTarget) {
      cycleRef.current = null;
    }
  }, [isChat, botId, currentCycleTarget]);

  const desktopRunnerName = desktopRunner?.name ?? "";
  const desktopEntryAvailable = desktopAvailable && Boolean(desktopRunner);

  const unreadKeys = useMemo(
    () => new Set((boardAttentionQuery.data?.recent ?? []).map((row) => `${row.botId}:${row.id}`)),
    [boardAttentionQuery.data?.recent],
  );

  const attentionTasks = useMemo(
    () => switcherTaskAttentionMap(undefined, boardAttentionQuery.data?.taskAttention),
    [boardAttentionQuery.data?.taskAttention],
  );

  const { options: workOptions, page, loading, error, refetch } = useWorkQuery(isChat && sessionsShown);
  const view = useMemo(() => workView(bots, page, now), [bots, page, now]);
  const sessionShortcuts = view.shortcuts;

  const railProps = {
    view,
    bots,
    botId,
    currentSessionId: onMain ? undefined : openSession,
    now,
    loading,
    error,
    onRetry: () => {
      void refetch();
    },
  };

  useEffect(() => {
    if (!isChat) return;

    const shortcut = async (event: KeyboardEvent) => {
      const sessionDigit = commandDigit(event, true);
      const drawer = sessionDigit !== undefined ? document.querySelector(".dex-session-drawer") : null;

      const initialPath = window.location.pathname;
      const blocked = () => initialPath !== window.location.pathname || hasOpenOverlay(drawer);

      if (blocked()) return;

      if (sessionDigit !== undefined) {
        event.preventDefault();

        const hidden = sessionsShown
          ? undefined
          : await queryClient.fetchQuery(workOptions).catch(() => undefined);

        if (blocked()) return;

        const shortcuts = sessionsShown ? sessionShortcuts : workView(bots, hidden, Date.now()).shortcuts;
        const match = shortcuts[sessionDigit - 1];

        if (!match) return;

        const link = workLink(match);

        if (railDrawerOpen && link.to === "/board/$taskKey") {
          setDrawerReturn(href);
        } else {
          setDrawerReturn(null);
          setRailDrawerOpen(false);
        }

        void navigate(link);

        return;
      }

      if (!isCommandKey(event)) return;

      if (event.key !== "[" && event.key !== "]") return;

      const direction = event.key === "[" ? 1 : -1;

      event.preventDefault();

      const list = await queryClient
        .fetchQuery(listSessionsOptions({ path: { botId } }))
        .catch(() => undefined);

      if (!list || blocked()) return;

      const stepped = stepSessionCycle(cycleRef.current, botId, currentCycleTarget, direction, () =>
        switcherCycleTargets(botId, currentCycleTarget, recents, list.sessions, {
          now: Date.now(),
          unreadKeys,
          attentionTasks,
        }),
      );

      if (!stepped) return;

      cycleRef.current = stepped.next;

      if (stepped.target === "main") {
        void navigate({ to: "/b/$botId", params: { botId } });
      } else {
        void navigate({
          to: "/b/$botId/s/$sessionId",
          params: { botId, sessionId: String(stepped.target) },
        });
      }
    };

    window.addEventListener("keydown", shortcut);

    return () => window.removeEventListener("keydown", shortcut);
  }, [
    isChat,
    botId,
    currentCycleTarget,
    recents,
    workOptions,
    bots,
    sessionsShown,
    queryClient,
    unreadKeys,
    attentionTasks,
    sessionShortcuts,
    railDrawerOpen,
    href,
    setDrawerReturn,
    setRailDrawerOpen,
    navigate,
  ]);

  const taskKey = isChat && !isMain ? confirmedShown?.taskKey : undefined;

  const taskDetail = useQuery({
    ...getTaskOptions({ path: { taskKey: taskKey ?? "" } }),
    enabled: Boolean(taskKey),
  });

  const taskStatus = taskDetail.data?.task ? taskPrimaryStatus(taskDetail.data.task) : undefined;
  const taskTitle = taskKey ? (taskDetail.data?.task.title ?? confirmedShown?.taskTitle) : undefined;

  const headerTitles = chatHeaderTitles({
    isMain,
    sessionTitle: shown?.title,
    taskTitle,
    loaded: Boolean(shown),
  });

  const sessionTitle = headerTitles.primary;

  const childSession = !isMain && shown?.parentId !== undefined;

  const botThinking =
    navModel.bots.find((entry) => entry.id === botId)?.status === "working" || Boolean(shown?.busy);

  const botDirty = instructionsDirty(draft, settings.bot);

  const mobileTitle = (
    <div className="flex min-w-0 flex-1 flex-col items-center justify-center gap-0.5 px-1.5 py-0.5 text-center">
      <span className="flex min-w-0 max-w-full items-center gap-1 text-xs text-muted-foreground">
        <Link
          to="/b/$botId/bot"
          params={{ botId }}
          aria-label={`Bot settings for ${settings.bot.name}`}
          title={
            botDirty
              ? `Bot settings (${settings.bot.name} · Unsaved draft)`
              : `Bot settings (${settings.bot.name})`
          }
          onClick={() => playHaptic("selection")}
          className="inline-flex min-w-0 max-w-full items-center gap-1 rounded-dex-row px-1.5 py-0.5 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-foreground active:bg-accent"
        >
          <BotAvatar
            bot={settings.bot}
            size={20}
            thinking={botThinking}
            className="size-5 shrink-0 text-xs"
          />
          <span className="truncate">{settings.bot.name}</span>
          {botDirty ? (
            <span
              role="img"
              aria-label="Unsaved draft"
              className="size-1.5 shrink-0 rounded-full bg-orange-solid"
            />
          ) : null}
        </Link>
        {childSession ? <span className="shrink-0">· Child session</span> : null}
      </span>
      <span className="flex min-w-0 max-w-full items-center gap-1 text-sm font-semibold text-foreground">
        <span id="page-title" className="min-w-0 truncate outline-none">
          {sessionTitle}
        </span>
      </span>
    </div>
  );

  return (
    <InPaneContext.Provider value>
      <section
        ref={paneRef}
        className="dex-main-pane flex min-w-0 flex-1 flex-col overflow-hidden bg-sidebar sm:bg-card dex-touch:bg-sidebar"
      >
        <header
          className={cn(
            "dex-pane-titlebar flex h-12 max-sm:h-14 shrink-0 items-center gap-1 border-b border-border/50 bg-sidebar pr-1.5 pl-2 sm:gap-2 sm:bg-card sm:pl-4",
            isChat && "dex-chat-titlebar",
          )}
        >
          <MobileBackLink />
          <MenuButton />
          <div className="flex min-w-0 flex-1 items-center">
            {isChat ? (
              phone ? (
                mobileTitle
              ) : (
                <div className="flex min-w-0 max-w-full items-center gap-1.5">
                  {isMain ? (
                    <span className="flex min-h-8 min-w-0 max-w-36 shrink-0 items-center gap-1.5 rounded-md px-1.5 py-1 text-sm text-muted-foreground">
                      <BotAvatar
                        bot={settings.bot}
                        size={28}
                        thinking={botThinking}
                        className="size-7 shrink-0 text-xs"
                      />
                      <span className="min-w-0 truncate">{settings.bot.name}</span>
                    </span>
                  ) : (
                    <Link
                      to="/b/$botId"
                      params={{ botId }}
                      title={`Back to ${settings.bot.name} Main`}
                      className="flex min-h-8 min-w-0 max-w-36 shrink-0 items-center gap-1.5 rounded-md px-1.5 py-1 text-sm text-muted-foreground outline-none transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
                    >
                      <BotAvatar
                        bot={settings.bot}
                        size={28}
                        thinking={botThinking}
                        className="size-7 shrink-0 text-xs"
                      />
                      <span className="min-w-0 truncate">{settings.bot.name}</span>
                    </Link>
                  )}
                  <span className="shrink-0 text-muted-foreground/70 select-none" aria-hidden>
                    /
                  </span>
                  {taskKey ? (
                    <Link
                      to="/board/$taskKey"
                      params={{ taskKey }}
                      title={`Open Task Timeline (${taskKey})`}
                      aria-label={`${taskKey}: Open Task Timeline`}
                      className="inline-flex h-6 shrink-0 items-center rounded-dex-row bg-muted px-1.5 font-mono text-dex-micro font-medium text-foreground outline-none transition-colors hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring pointer-coarse:min-h-11 pointer-coarse:min-w-11 pointer-coarse:justify-center pointer-coarse:px-2.5"
                    >
                      {taskKey}
                    </Link>
                  ) : null}
                  {headerTitles.taskCrumb ? (
                    <>
                      <span
                        title={headerTitles.taskCrumb}
                        className="min-w-0 max-w-44 shrink truncate text-sm text-muted-foreground"
                      >
                        {headerTitles.taskCrumb}
                      </span>
                      <span className="shrink-0 text-muted-foreground/70 select-none" aria-hidden>
                        /
                      </span>
                    </>
                  ) : null}
                  <span
                    key={path}
                    id="page-title"
                    title={sessionTitle}
                    className="dex-title-swap min-w-0 truncate font-semibold text-foreground outline-none"
                  >
                    {sessionTitle}
                  </span>
                  {taskStatus ? (
                    <StatusBadge
                      status={taskStatus.status}
                      label={taskStatus.label}
                      size="sm"
                      className="shrink-0"
                    />
                  ) : null}
                </div>
              )
            ) : (
              <nav aria-label="Breadcrumb" className="flex min-w-0 items-center gap-1 text-sm">
                {phone && !eventSession ? (
                  <span className="max-w-28 truncate border-r border-border pr-2 mr-1 text-muted-foreground">
                    {settings.bot.name}
                  </span>
                ) : null}
                <Link
                  to="/b/$botId"
                  params={{ botId }}
                  className="flex min-w-0 items-center gap-1.5 rounded-md px-1.5 py-1 text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring max-sm:hidden"
                >
                  <BotAvatar
                    bot={settings.bot}
                    size={28}
                    thinking={botThinking}
                    className="size-7 shrink-0 text-xs"
                  />
                  <span className="truncate">{settings.bot.name}</span>
                </Link>
                {eventSession && subscriptionId ? (
                  <Link
                    to="/integrations/events/$subscriptionId"
                    params={{ subscriptionId }}
                    className="shrink-0 rounded-md px-1 py-0.5 text-muted-foreground hover:bg-accent hover:text-foreground max-sm:hidden"
                  >
                    View Event
                  </Link>
                ) : null}
                {(eventSession
                  ? [{ label: "Event Session", to: undefined }]
                  : botPageCrumbs(segment, sessionSegment)
                ).map((crumb, index, crumbs) => (
                  <span
                    key={crumb.label}
                    className={cn(
                      "flex min-w-0 items-center gap-1",
                      index < crumbs.length - 1 && "max-sm:hidden",
                    )}
                  >
                    <span aria-hidden className="shrink-0 text-muted-foreground max-sm:hidden">
                      /
                    </span>
                    {crumb.to === "/automations" ? (
                      <Link
                        to="/automations"
                        search={{ bot: botId }}
                        className="shrink-0 rounded-md px-1 py-0.5 text-muted-foreground hover:bg-accent hover:text-foreground"
                      >
                        {crumb.label}
                      </Link>
                    ) : crumb.to ? (
                      <Link
                        to={crumb.to}
                        params={{ botId }}
                        className="shrink-0 rounded-md px-1 py-0.5 text-muted-foreground hover:bg-accent hover:text-foreground"
                      >
                        {crumb.label}
                      </Link>
                    ) : (
                      <span
                        id={eventSession ? "page-title" : undefined}
                        tabIndex={eventSession ? -1 : undefined}
                        className="min-w-0 truncate font-medium text-foreground"
                      >
                        {crumb.label}
                      </span>
                    )}
                  </span>
                ))}
              </nav>
            )}
          </div>
          <div className="flex shrink-0 items-center justify-end gap-1">
            {isChat ? (
              phone ? (
                <DropdownMenu open={mobileMenuOpen} onOpenChange={setMobileMenuOpen}>
                  <DropdownMenuTrigger
                    render={
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        aria-label="More"
                        className="relative size-11 shrink-0 text-muted-foreground hover:text-foreground"
                      >
                        <MoreHorizontal className="size-4" aria-hidden />
                        {botDirty ? (
                          <span
                            aria-hidden
                            className="absolute top-2.5 right-2.5 size-1.5 rounded-full bg-orange-solid"
                          />
                        ) : null}
                      </Button>
                    }
                  />
                  <DropdownMenuContent align="end" className="w-52">
                    <DropdownMenuItem
                      disabled={newSession.isPending}
                      onClick={() => newSession.mutate(botId)}
                    >
                      <Plus className="size-4" aria-hidden />
                      New session
                    </DropdownMenuItem>
                    {!isMain ? (
                      <DropdownMenuItem onClick={() => void navigate({ to: "/b/$botId", params: { botId } })}>
                        <MessageSquare className="size-4" aria-hidden />
                        Main chat
                      </DropdownMenuItem>
                    ) : null}
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                      onClick={() => void navigate({ to: "/b/$botId/bot", params: { botId } })}
                    >
                      <SettingsIcon className="size-4" aria-hidden />
                      <span className="flex-1">Bot settings</span>
                      {botDirty ? (
                        <span
                          role="img"
                          aria-label="Unsaved draft"
                          className="size-1.5 shrink-0 rounded-full bg-orange-solid"
                        />
                      ) : null}
                    </DropdownMenuItem>
                    <DropdownMenuItem
                      onClick={() => void navigate({ to: "/automations", search: { bot: botId } })}
                    >
                      <Clock className="size-4" aria-hidden />
                      Automations
                    </DropdownMenuItem>
                    <DropdownMenuItem
                      onClick={() => void navigate({ to: "/artifacts", search: { bot: botId } })}
                    >
                      <Files className="size-4" aria-hidden />
                      Artifacts
                    </DropdownMenuItem>
                    {desktopEntryAvailable ? (
                      <>
                        <DropdownMenuSeparator />
                        <DropdownMenuItem
                          onClick={() => {
                            if (!desktopOpen && remote) void refetchRunners();
                            setDesktopOpen((value) => !value);
                          }}
                        >
                          <Monitor className="size-4" aria-hidden />
                          {desktopOpen ? "Hide remote desktop" : "Remote desktop"}
                        </DropdownMenuItem>
                      </>
                    ) : null}
                  </DropdownMenuContent>
                </DropdownMenu>
              ) : (
                <>
                  {desktopEntryAvailable ? (
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      aria-label={
                        desktopRunnerName ? `Remote desktop: ${desktopRunnerName}` : "Remote desktop"
                      }
                      aria-pressed={desktopOpen}
                      title={desktopRunnerName ? `Remote desktop · ${desktopRunnerName}` : "Remote desktop"}
                      onClick={() => {
                        if (!desktopOpen && remote) void refetchRunners();
                        setDesktopOpen((value) => !value);
                      }}
                      className="size-11 shrink-0 text-muted-foreground hover:text-foreground sm:size-8 pointer-coarse:size-11"
                    >
                      <Monitor className="size-4" aria-hidden />
                    </Button>
                  ) : null}
                  {!otherRightPanelOpen || !railLayout ? (
                    <Button
                      type="button"
                      variant="ghost"
                      size={railLayout ? "icon-sm" : "sm"}
                      aria-label={
                        railLayout ? (sessionsShown ? "Collapse Board" : "Expand Board") : undefined
                      }
                      title={sessionsShown ? "Collapse Board (⌘⌥B)" : "Expand Board (⌘⌥B)"}
                      aria-expanded={sessionsShown}
                      ref={railToggle}
                      aria-controls="chat-session-rail"
                      onClick={() => toggleRail()}
                      className={cn(
                        railLayout ? "size-8" : "min-h-11",
                        " shrink-0 text-muted-foreground hover:text-foreground aria-expanded:bg-transparent aria-expanded:text-muted-foreground hover:aria-expanded:bg-muted hover:aria-expanded:text-foreground dark:hover:aria-expanded:bg-muted/50",
                      )}
                    >
                      {railLayout ? (
                        <PanelRight className="size-4" aria-hidden />
                      ) : (
                        <>
                          Board{" "}
                          {attentionCount > 0 && !sessionsShown && (
                            <span className="rounded-full bg-orange-tint px-1.5 text-xs text-orange">
                              {Math.min(attentionCount, 99)}
                              {attentionCount > 99 ? "+" : ""}
                            </span>
                          )}
                        </>
                      )}
                      {showHints ? (
                        <ShortcutBadge
                          keys="⌘⌥B"
                          className="pointer-events-none absolute top-full right-0 z-40 mt-1"
                        />
                      ) : null}
                    </Button>
                  ) : null}
                </>
              )
            ) : null}
          </div>
        </header>
        {phone && taskKey ? (
          <div data-task-context-bar="" className="shrink-0 border-b border-border/60 bg-muted/40">
            <Link
              to="/board/$taskKey"
              params={{ taskKey }}
              aria-label={`${taskKey}: Open Task Timeline`}
              className="flex min-h-11 w-full min-w-0 items-center justify-between gap-2 px-3 text-xs outline-none transition-colors active:bg-accent/60 focus-visible:ring-2 focus-visible:ring-ring"
            >
              <span className="flex min-w-0 flex-1 items-center gap-2">
                <span className="shrink-0 rounded-dex-row bg-muted px-1.5 py-0.5 font-mono text-dex-micro font-medium text-foreground">
                  {taskKey}
                </span>
                {headerTitles.taskCrumb ? (
                  <span className="min-w-0 truncate font-medium text-muted-foreground">
                    {headerTitles.taskCrumb}
                  </span>
                ) : (
                  <span className="truncate font-medium text-muted-foreground">Task Timeline</span>
                )}
              </span>
              {taskStatus ? (
                <StatusBadge
                  status={taskStatus.status}
                  label={taskStatus.label}
                  size="sm"
                  className="shrink-0"
                />
              ) : null}
            </Link>
          </div>
        ) : null}
        <div
          className={cn(
            "dex-pane-body flex min-h-0 min-w-0 flex-1 overflow-hidden",
            otherRightPanelOpen ? "desktop-host" : "flex-col",
          )}
        >
          <div inert={!onMain} className={cn("min-h-0 min-w-0 flex-1 flex-col", onMain ? "flex" : "hidden")}>
            {mountMain ? <MainTimeline mainId={mainId} settings={settings} visible={onMain} /> : null}
          </div>
          {!onMain ? <Outlet /> : null}
          {otherRightPanelOpen && desktopRunner ? (
            <aside
              key={binding}
              aria-label={`Remote desktop of ${desktopRunner.name}`}
              className="desktop-aside"
            >
              <Suspense fallback={<Loading className="p-4" />}>
                <ChatRunnerDesktop
                  runnerId={effectiveRunnerId}
                  runnerName={desktopRunner.name}
                  online={desktopRunner.runner?.online ?? false}
                  onClose={() => setDesktopOpen(false)}
                />
              </Suspense>
            </aside>
          ) : null}
        </div>
      </section>
      {isChat && railLayout ? (
        <SessionRail
          {...railProps}
          open={railOpen}
          resize={{
            max: sessionRailLimit(paneWidth, gap),
            onCollapse: () => {
              railToggle.current?.focus();
              toggleRail();
            },
          }}
        />
      ) : isChat && !phone && !otherRightPanelOpen ? (
        <SideDrawer
          open={railDrawerOpen}
          onOpenChange={changeDrawer}
          title="Board"
          sheet={phone}
          initialFocus={work.searchRequest !== work.consumedSearchRef.current ? false : undefined}
          className="dex-session-drawer fixed inset-y-0 right-0 top-0 left-auto z-50 flex h-full w-96 max-w-[95vw] translate-x-0 translate-y-0 dex-anim-drawer-in-right flex-col gap-0 rounded-none border-l border-border bg-sidebar p-0 shadow-raised outline-none"
        >
          <SessionRail {...railProps} drawer open={railDrawerOpen} onNavigate={() => changeDrawer(false)} />
        </SideDrawer>
      ) : null}
    </InPaneContext.Provider>
  );
}
