import { useConversionRedirect } from "./convert-bot";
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
import { projectBot, BotContext, useBotSettings, useBotId } from "../lib/bot-scope";
import { Navigate, Link, Outlet, useNavigate, useParams, useRouterState } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Monitor, PanelRight } from "lucide-react";

import {
  getMainSessionOptions,
  listProjectsOptions,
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
  sessionRailLimit,
  sessionRailMode,
  workLink,
  workView,
  type WorkBot,
  sessionRailVisible,
  writeSessionRailPreference,
} from "../lib/session-rail";
import { SessionCreation } from "./bot-navigation";
import { SessionRail } from "./session-rail";
import { ShortcutBadge } from "./shortcut-badge";
import { Button } from "./ui/button";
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
import { useNavigation } from "../lib/navigation-model";
import { Failure, Loading } from "./feedback";
import { BackButton, InPaneContext, MainPane, MenuButton, ShellContext } from "./page";
import { sessionKey, updateRecents, useRecentSessions } from "../lib/recent-sessions";
import { cn } from "../lib/utils";
import "./runner-desktop.css";

const ChatRunnerDesktop = lazy(() =>
  import("./runner-desktop").then((module) => ({ default: module.ChatRunnerDesktop })),
);

type BotCrumb = { label: string; to?: "/b/$botId/bot" | "/automations" };

function botPageCrumbs(segment: string | undefined, detail: string | undefined): BotCrumb[] {
  switch (segment) {
    case "bot":
      return [{ label: "Settings" }];
    case "integrations":
    case "skills":
      return [{ label: "Settings", to: "/b/$botId/bot" }, { label: "Integrations" }];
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

  useConversionRedirect(botId);

  const bots = useQuery(listBotsOptions());
  const path = useRouterState({ select: (s) => s.matches.at(-1)!.pathname });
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
  ) : settings.data.bot.settingsReadOnly && /^\/b\/[^/]+(?:\/(bot|integrations))?\/?$/.test(path) ? (
    <ProjectRedirect />
  ) : (
    <BotPane
      mainId={listed?.activity?.mainSessionId}
      settings={settings.data}
      botConfirmed={!settings.isPlaceholderData}
    />
  );
}

function ProjectRedirect() {
  // During replacement the pending URL already lacks the source query.
  const project = useRouterState({
    select: (s) => {
      const source = s.resolvedLocation ?? s.location;
      const ids = new URLSearchParams(source.searchStr).getAll("project");

      return ids.length === 1 ? ids[0] : undefined;
    },
  });

  const projects = useQuery({ ...listProjectsOptions(), enabled: !!project });

  if (project && projects.isPending) return <Loading />;
  const target = projects.data?.projects.find((p) => p.id === project);

  return target ? (
    <Navigate to="/projects/$projectId/settings" params={{ projectId: target.id }} replace />
  ) : (
    <Navigate to="/projects" replace />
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
  const { isMobile, registerSessionRail, reportDockedBoard } = useContext(ShellContext);
  const isDesktop = !isMobile;
  const { model: navModel, attention: attentionCount } = useNavigation();
  const botId = useBotId();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const paneRef = useRef<HTMLElement>(null);
  const now = useNow();
  const showHints = useShortcutHints();
  const [railPreference, setRailPreference] = useState(readSessionRailPreference);
  const [creatingRailSession, setCreatingRailSession] = useState(false);
  const work = useContext(WorkContext)!;

  const { drawer: drawerRequested, setDrawer: setRailDrawerOpen, drawerReturn, setDrawerReturn } = work;

  const [{ width: paneWidth, gap }, setPane] = useState({ width: 0, gap: 0 });
  const railToggle = useRef<HTMLButtonElement>(null);
  const desktopToggle = useRef<HTMLButtonElement>(null);
  // Read the matched path with the Bot params. The pending location can already name another Bot.
  const path = useRouterState({ select: (s) => s.matches.at(-1)!.pathname });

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

  const main = useQuery({
    ...getMainSessionOptions({ path: { botId } }),
    enabled: onMain && !mainId,
  });

  const shown = detailId ? session.data : onMain ? main.data : undefined;
  const confirmedShown = detailId && session.isPlaceholderData ? undefined : shown;
  const projects = useQuery({ ...listProjectsOptions(), enabled: !!confirmedShown?.projectId });
  const displayBot = projectBot(settings.bot, projects.data?.projects, confirmedShown?.projectId);
  const project = projects.data?.projects.find((p) => p.mainSessionId === confirmedShown?.id);

  // Wait for the stored Session and Project location before connecting.
  // A guessed Runner could receive input intended for a different machine.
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

  const effectiveRunnerId = botConfirmed && confirmedShown ? effectiveSessionRunner(confirmedShown) : "";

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
  const railLayout = isChat && sessionRailMode(isDesktop, paneWidth);
  const otherRightPanelOpen = desktopOpen && desktopAvailable;

  const railOpen =
    railLayout &&
    sessionRailVisible({
      desktop: isDesktop,
      paneWidth,
      preference: railPreference,
      otherPanelOpen: otherRightPanelOpen,
    });

  useLayoutEffect(() => {
    reportDockedBoard?.(railOpen);

    return () => reportDockedBoard?.(false);
  }, [railOpen, reportDockedBoard]);

  const href = useRouterState({ select: ({ location }) => location.pathname + location.searchStr });
  const railDrawerOpen = drawerRequested && (!drawerReturn || drawerReturn === href);

  function changeDrawer(open: boolean) {
    setDrawerReturn(null);
    setRailDrawerOpen(open);
  }

  const sessionsShown = railLayout ? railOpen : railDrawerOpen;

  function toggleRail(search = false) {
    if (railLayout) {
      if (otherRightPanelOpen) {
        setDesktopOpen(false);
        writeSessionRailPreference("open");
        setRailPreference("open");
      } else {
        const next = search ? "open" : nextSessionRailPreference(railPreference);

        writeSessionRailPreference(next);
        setRailPreference(next);
      }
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

  const {
    options: workOptions,
    chatBot,
    page,
    loading,
    error,
    refetch,
  } = useWorkQuery(isChat && sessionsShown);

  const view = useMemo(() => workView(bots, page, now), [bots, page, now]);
  const sessionShortcuts = view.shortcuts;
  const railTarget = bots.find((b) => b.id === botId);

  const railProps = {
    projectId: confirmedShown?.projectId,
    projectLoading: isChat && !confirmedShown,
    chatBot,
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
    onOpenCreate: () => {
      changeDrawer(false);
      setCreatingRailSession(true);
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
    sessionTitle: project?.name ?? shown?.title,
    taskTitle,
    loaded: Boolean(shown),
  });

  const sessionTitle = headerTitles.primary;

  const botThinking =
    navModel.bots.find((entry) => entry.id === botId)?.status === "working" || Boolean(shown?.busy);

  const mobileHeaderTitle = isMain ? displayBot.name : sessionTitle;

  const showDesktop = desktopEntryAvailable;

  const mobileTitle = (
    <div className="flex min-w-0 flex-1 items-center justify-center gap-1.5 px-1">
      <BotAvatar bot={displayBot} size={24} thinking={botThinking} className="size-6 shrink-0 text-xs" />
      {taskKey ? (
        <Link
          to="/board/$taskKey"
          params={{ taskKey }}
          title={`Open Task Timeline (${taskKey})`}
          aria-label={`${taskKey}: Open Task Timeline`}
          className="inline-flex h-6 shrink-0 items-center rounded-dex-row bg-muted px-1.5 font-mono text-dex-micro font-medium text-foreground outline-none transition-colors hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring"
        >
          {taskKey}
        </Link>
      ) : null}
      <span
        id="page-title"
        title={mobileHeaderTitle}
        className="min-w-0 truncate text-sm font-semibold text-foreground outline-none"
      >
        {mobileHeaderTitle}
      </span>
      {taskStatus ? (
        <StatusBadge
          status={taskStatus.status}
          label={taskStatus.label}
          size="sm"
          className="hidden shrink-0 sm:inline-flex"
        />
      ) : null}
    </div>
  );

  return (
    <InPaneContext.Provider value>
      <section
        ref={paneRef}
        className="dex-main-pane flex min-w-0 flex-1 flex-col overflow-hidden bg-sidebar lg:bg-card"
      >
        <header
          className={cn(
            "dex-pane-titlebar flex h-12 max-lg:h-14 shrink-0 items-center gap-1 border-b border-border/50 bg-sidebar pr-1.5 pl-2 lg:gap-2 lg:bg-card lg:pl-4",
            isChat && "dex-chat-titlebar",
          )}
        >
          <div className="flex shrink-0 items-center justify-self-start lg:contents">
            <BackButton />
            <MenuButton />
          </div>
          <div className="flex min-w-0 flex-1 items-center">
            {isChat ? (
              isMobile ? (
                mobileTitle
              ) : (
                <div className="flex min-w-0 max-w-full items-center gap-1.5">
                  {displayBot.settingsReadOnly ? null : (
                    <>
                      {isMain || project ? (
                        <span className="flex min-h-8 min-w-0 max-w-36 shrink-0 items-center gap-1.5 rounded-md px-1.5 py-1 text-sm text-muted-foreground">
                          <BotAvatar
                            bot={displayBot}
                            size={28}
                            thinking={botThinking}
                            className="size-7 shrink-0 text-xs"
                          />
                          <span className="min-w-0 truncate">{displayBot.name}</span>
                        </span>
                      ) : (
                        <Link
                          to="/b/$botId"
                          params={{ botId }}
                          title={`Back to ${displayBot.name} Main`}
                          className="flex min-h-8 min-w-0 max-w-36 shrink-0 items-center gap-1.5 rounded-md px-1.5 py-1 text-sm text-muted-foreground outline-none transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
                        >
                          <BotAvatar
                            bot={displayBot}
                            size={28}
                            thinking={botThinking}
                            className="size-7 shrink-0 text-xs"
                          />
                          <span className="min-w-0 truncate">{displayBot.name}</span>
                        </Link>
                      )}
                      <span className="shrink-0 text-muted-foreground/70 select-none" aria-hidden>
                        /
                      </span>
                    </>
                  )}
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
                {isMobile && !eventSession ? (
                  <span className="max-w-28 truncate border-r border-border pr-2 mr-1 text-muted-foreground">
                    {displayBot.name}
                  </span>
                ) : null}
                <Link
                  to="/b/$botId"
                  params={{ botId }}
                  className="flex min-w-0 items-center gap-1.5 rounded-md px-1.5 py-1 text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring max-lg:hidden"
                >
                  <BotAvatar
                    bot={displayBot}
                    size={28}
                    thinking={botThinking}
                    className="size-7 shrink-0 text-xs"
                  />
                  <span className="truncate">{displayBot.name}</span>
                </Link>
                {eventSession && subscriptionId ? (
                  <Link
                    to="/integrations/events/$subscriptionId"
                    params={{ subscriptionId }}
                    className="shrink-0 rounded-md px-1 py-0.5 text-muted-foreground hover:bg-accent hover:text-foreground max-lg:hidden"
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
                      index < crumbs.length - 1 && "max-lg:hidden",
                    )}
                  >
                    <span aria-hidden className="shrink-0 text-muted-foreground max-lg:hidden">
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
              <>
                {showDesktop ? (
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    aria-label={desktopRunnerName ? `Remote desktop: ${desktopRunnerName}` : "Remote desktop"}
                    ref={desktopToggle}
                    aria-pressed={desktopOpen}
                    title={desktopRunnerName ? `Remote desktop · ${desktopRunnerName}` : "Remote desktop"}
                    onClick={() => {
                      if (!desktopOpen && remote) void refetchRunners();
                      setDesktopOpen((value) => !value);
                    }}
                    className="size-11 shrink-0 text-muted-foreground hover:text-foreground lg:size-8 pointer-coarse:size-11"
                  >
                    <Monitor className="size-4" aria-hidden />
                  </Button>
                ) : null}
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label={railLayout ? (sessionsShown ? "Collapse Board" : "Expand Board") : "Board"}
                  aria-description={
                    !sessionsShown && attentionCount > 0 ? `${attentionCount} need attention` : undefined
                  }
                  title={sessionsShown ? "Collapse Board (⌘⌥B)" : "Expand Board (⌘⌥B)"}
                  aria-expanded={sessionsShown}
                  ref={railToggle}
                  aria-controls="chat-session-rail"
                  onClick={() => toggleRail()}
                  className={cn(
                    "relative size-11 lg:size-8 pointer-coarse:size-11",
                    "shrink-0 text-muted-foreground hover:text-foreground aria-expanded:bg-transparent aria-expanded:text-muted-foreground hover:aria-expanded:bg-muted hover:aria-expanded:text-foreground dark:hover:aria-expanded:bg-muted/50",
                  )}
                >
                  <PanelRight className="size-4" aria-hidden />
                  {!sessionsShown && attentionCount > 0 ? (
                    <span
                      aria-hidden
                      className="absolute top-2 right-2 size-1.5 rounded-full bg-orange-solid"
                    />
                  ) : null}
                  {showHints ? (
                    <ShortcutBadge
                      keys="⌘⌥B"
                      className="pointer-events-none absolute top-full right-0 z-40 mt-1"
                    />
                  ) : null}
                </Button>
              </>
            ) : null}
          </div>
        </header>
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
                  onClose={() => {
                    setDesktopOpen(false);
                    desktopToggle.current?.focus();
                  }}
                  onBoard={() => {
                    railToggle.current?.focus();
                    toggleRail();
                  }}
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
      ) : isChat && !otherRightPanelOpen ? (
        <SideDrawer
          open={railDrawerOpen}
          onOpenChange={changeDrawer}
          title="Board"
          initialFocus={work.searchRequest !== work.consumedSearchRef.current ? false : undefined}
          finalFocus={railToggle}
          className="dex-session-drawer fixed inset-y-0 right-0 top-0 left-auto z-50 flex h-full w-96 max-w-[95vw] translate-x-0 translate-y-0 dex-anim-drawer-in-right flex-col gap-0 rounded-none border-l border-border bg-sidebar p-0 pt-(--dex-safe-top) pr-(--dex-safe-right) pb-(--dex-safe-bottom) shadow-raised outline-none"
        >
          <SessionRail {...railProps} drawer open={railDrawerOpen} onNavigate={() => changeDrawer(false)} />
        </SideDrawer>
      ) : null}
      {creatingRailSession && isChat && railTarget && !railProps.projectLoading ? (
        <SessionCreation
          allowTask
          bots={bots}
          botId={railTarget.id}
          projectId={confirmedShown?.projectId}
          onClose={() => setCreatingRailSession(false)}
          open={(targetBotId, id) => {
            changeDrawer(false);
            void navigate({
              to: "/b/$botId/s/$sessionId",
              params: { botId: targetBotId, sessionId: String(id) },
            });
          }}
        />
      ) : null}
    </InPaneContext.Provider>
  );
}
