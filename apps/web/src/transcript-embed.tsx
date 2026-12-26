import {
  createContext,
  lazy,
  StrictMode,
  Suspense,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { createRoot } from "react-dom/client";
import { QueryClientProvider, useQuery } from "@tanstack/react-query";
import {
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  lazyRouteComponent,
  notFound,
  redirect,
  useParams,
  useRouterState,
  type RouteComponent,
} from "@tanstack/react-router";
import { z } from "zod";
import { getMainSessionOptions, listRunnersOptions } from "./api/generated/@tanstack/react-query.gen";
import { AppProvider, useApp } from "./lib/app-state";
import { BotContext, useBotId, useBotSettings, type BotSettings } from "./lib/bot-scope";
import { useChangeStream } from "./lib/change-stream";
import { getChatWidth, setChatWidth, type ChatWidth } from "./lib/chat-width";
import { instructionsDirty } from "./lib/instructions";
import { hasOpenOverlay, isEditable, workspaceCommand } from "./lib/keyboard";
import {
  applyNativeShellClass,
  closeTopNativeOverlay,
  sessionRoute,
  type NativeShare,
} from "./lib/native-host";
import { NavigationContext, useNavigationModel } from "./lib/navigation-model";
import { deepActiveElement, PortalContainerContext, registerSurfaceRoot } from "./lib/portal-container";
import { scheduleWorkspaceWarmup, sessionDetailOptions } from "./lib/prefetch";
import { errorText, queryClient } from "./lib/queries";
import { isSurfacePath, resolveRoute, routeManifest } from "./lib/routes-manifest";
import { putMainSessionDraft } from "./lib/session-draft";
import { isEventSession } from "./lib/sessions";
import {
  createNativeSurfaceBridge,
  createShadowSurfaceBridge,
  resolveSurfaceDark,
  type SurfaceAppearance,
  type SurfaceBotMeta,
  type SurfaceBridge,
  type SurfaceCommand,
  type SurfaceOutboundMessage,
} from "./lib/surface-bridge";
import { cn } from "./lib/utils";
import { effectiveSessionRunner } from "./lib/workdir";
import { Failure, Loading } from "./components/feedback";
import type { BotIntegrationSection } from "./components/integration-tabs";
import { FramedPage, InPaneContext, MainPane, Section, ShellContext } from "./components/page";
import { QuotaScope } from "./components/provider-quota";
import { Button } from "./components/ui/button";
import { MainTimeline, SessionPage } from "./routes/session";
import { TaskDetailPane } from "./routes/task-detail";
import type { IntegrationsSearch } from "./routes/integrations";
import "./components/runner-desktop.css";
import "./styles.css";

const BoardPage = lazyRouteComponent(() => import("./routes/board"), "BoardPage");
const ArtifactsPage = lazyRouteComponent(() => import("./routes/artifacts"), "ArtifactsPage");
const SessionsPage = lazyRouteComponent(() => import("./routes/sessions"), "SessionsPage");
const AutomationPage = lazyRouteComponent(() => import("./routes/automations"), "AutomationPage");
const AutomationsPage = lazyRouteComponent(() => import("./routes/automations"), "AutomationsPage");
const BotPage = lazyRouteComponent(() => import("./routes/bot"), "BotPage");
const BotIntegrationsPage = lazyRouteComponent(() => import("./routes/skills"), "BotIntegrationsPage");
const ChannelPage = lazyRouteComponent(() => import("./routes/channels"), "ChannelPage");
const IntegrationsPage = lazyRouteComponent(() => import("./routes/integrations"), "IntegrationsPage");
const EventPage = lazyRouteComponent(() => import("./routes/event"), "EventPage");
const ProvidersPage = lazyRouteComponent(() => import("./routes/providers"), "ProvidersPage");
const RunnersPage = lazyRouteComponent(() => import("./routes/runners"), "RunnersPage");
const PromptsPage = lazyRouteComponent(() => import("./routes/prompts"), "PromptsPage");
const AboutPage = lazyRouteComponent(() => import("./routes/about"), "AboutPage");

const ChatRunnerDesktop = lazy(() =>
  import("./components/runner-desktop").then((module) => ({ default: module.ChatRunnerDesktop })),
);

// Replaced during build by shadowDomCompatPlugin with the hashed assets/transcript-document-*.css file.
const bundledDocCssAsset = "__DEX_TRANSCRIPT_DOC_CSS__";

export type SurfaceMountOptions = {
  cssHref: string;
  docCssHref?: string;
};

export type SurfaceMountHandle = {
  post: (rawJson: string) => void;
  unmount: () => void;
};

type MountFn = (
  hostEl: HTMLElement,
  cssOrOptions: string | SurfaceMountOptions,
  onEvent: (rawJson: string) => void,
) => SurfaceMountHandle;

declare global {
  interface Window {
    dexTranscriptMount?: MountFn;
    dexSurfaceMountCount?: number;
  }
}

type SurfaceState = {
  path: string;
  appearance: SurfaceAppearance;
  chatWidth: ChatWidth;
};

type SurfaceController = {
  subscribe: (listener: () => void) => () => void;
  getState: () => SurfaceState;
  setPath: (rawPath: string) => void;
  setAppearance: (appearance: SurfaceAppearance) => void;
  setChatWidth: (chatWidth: ChatWidth) => void;
  emit: (message: SurfaceOutboundMessage) => void;
  registerDesktopToggle: (toggle: (() => void) | null) => void;
  handleBack: () => void;
  handleShare: (share: NativeShare) => void;
  handleCommand: (command: SurfaceCommand) => void;
  standalone: boolean;
  hostElement: () => HTMLElement | null;
  rootContainer: () => HTMLElement | null;
  portalContainer: () => HTMLElement | undefined;
};

const SurfaceControllerContext = createContext<SurfaceController | null>(null);

function withPagePreload(
  component: RouteComponent,
  lazyPage: Pick<RouteComponent, "preload">,
): RouteComponent {
  return Object.assign(component, { preload: () => lazyPage.preload?.() });
}

function sectionSearch({ section }: { section?: unknown }): { section?: BotIntegrationSection } {
  return section === "skills" || section === "mcp" || section === "plugins" || section === "secrets"
    ? { section }
    : {};
}

function createSurfaceController(options: {
  standalone: boolean;
  getHostElement: () => HTMLElement | null;
  getRootContainer: () => HTMLElement | null;
  emit: (message: SurfaceOutboundMessage) => void;
}): SurfaceController {
  let state: SurfaceState = {
    path: routeManifest.defaultPath,
    appearance: "system",
    chatWidth: getChatWidth(),
  };

  const listeners = new Set<() => void>();
  let desktopToggle: (() => void) | null = null;

  const notify = () => {
    for (const listener of listeners) listener();
  };

  const controller: SurfaceController = {
    subscribe: (listener) => {
      listeners.add(listener);

      return () => {
        listeners.delete(listener);
      };
    },
    getState: () => state,
    standalone: options.standalone,
    hostElement: options.getHostElement,
    rootContainer: options.getRootContainer,
    portalContainer: () => (options.standalone ? undefined : (options.getRootContainer() ?? undefined)),
    emit: options.emit,
    registerDesktopToggle: (toggle) => {
      desktopToggle = toggle;
    },
    setPath: (rawPath) => {
      const resolved = resolveRoute(rawPath);
      const nextPath = resolved && resolved.spec.owner === "surface" ? resolved.path : "";

      if (nextPath && state.path !== nextPath) {
        state = { ...state, path: nextPath };
        notify();
      }
    },
    setAppearance: (appearance) => {
      if (state.appearance !== appearance) {
        state = { ...state, appearance };
        notify();
      }
    },
    setChatWidth: (chatWidth) => {
      if (state.chatWidth !== chatWidth) {
        state = { ...state, chatWidth };
        notify();
      }
    },
    handleBack: () => {
      const container = options.getRootContainer();
      const focused = deepActiveElement(container);

      const target =
        focused instanceof HTMLElement && focused !== document.body ? focused : (container ?? document.body);

      const event = new KeyboardEvent("keydown", {
        key: "Escape",
        code: "Escape",
        keyCode: 27,
        bubbles: true,
        cancelable: true,
        composed: true,
      });

      target.dispatchEvent(event);

      if (!event.defaultPrevented) closeTopNativeOverlay();
    },
    handleShare: (share) => {
      const targetBot = share.botId ?? "default";
      putMainSessionDraft(targetBot, share.text, share.files);
      controller.setPath(sessionRoute(targetBot, "main"));
    },
    handleCommand: (command) => {
      if (command === "toggle-desktop") {
        desktopToggle?.();

        return;
      }

      options.emit({ op: "shortcut", action: command });
    },
  };

  return controller;
}

function SurfaceShell({ controller }: { controller: SurfaceController }) {
  useChangeStream();
  const navigation = useNavigationModel();
  const [surface, setSurface] = useState<SurfaceState>(() => controller.getState());
  const portalTarget = controller.portalContainer();

  useEffect(() => controller.subscribe(() => setSurface(controller.getState())), [controller]);

  useEffect(() => {
    const container = controller.rootContainer();

    if (!container || controller.standalone) return;

    return registerSurfaceRoot(container);
  }, [controller]);

  useEffect(() => {
    const applyAppearance = () => {
      const dark = resolveSurfaceDark(surface.appearance);
      const container = controller.rootContainer();
      const host = controller.hostElement();

      if (container) {
        container.classList.toggle("dark", dark);

        if (surface.chatWidth === "wide") container.dataset.chatWidth = "wide";
        else delete container.dataset.chatWidth;
      }

      if (host) {
        host.classList.toggle("dark", dark);

        if (surface.chatWidth === "wide") host.dataset.chatWidth = "wide";
        else delete host.dataset.chatWidth;
      }

      if (controller.standalone) {
        document.documentElement.classList.toggle("dark", dark);
      }

      setChatWidth(surface.chatWidth);
    };

    applyAppearance();

    if (surface.appearance !== "system") return;

    const media = globalThis.matchMedia?.("(prefers-color-scheme: dark)");

    if (!media) return;

    media.addEventListener("change", applyAppearance);

    return () => media.removeEventListener("change", applyAppearance);
  }, [controller, surface.appearance, surface.chatWidth]);

  useEffect(() => {
    const container = controller.rootContainer();
    const listenTarget: EventTarget = controller.standalone ? window : (container?.getRootNode() ?? document);

    const isEventInSurface = (event: Event) => {
      if (controller.standalone || !container) return true;

      const target = event.composedPath()[0] ?? event.target;

      if (!(target instanceof Node)) return true;

      const root = container.getRootNode();

      return root === document || root.contains(target);
    };

    const onKeyDownCapture = (event: Event) => {
      if (!(event instanceof KeyboardEvent) || !isEventInSurface(event)) return;

      const command = workspaceCommand(event);

      if (!command || command === "help") return;

      if (hasOpenOverlay(container) && command !== "toggle-session-rail") return;

      event.preventDefault();
      event.stopPropagation();
      controller.emit({ op: "shortcut", action: command });
    };

    // Bubble-phase Escape forwarding lets Base UI popups (DropdownMenu, Popover, Dialog),
    // Composer slash menus, and SessionPage stop-run handle Escape first.
    const onKeyDownBubble = (event: Event) => {
      if (!(event instanceof KeyboardEvent) || event.key !== "Escape") return;

      if (event.defaultPrevented || !isEventInSurface(event) || hasOpenOverlay(container)) return;

      if (isEditable(event.composedPath()[0] ?? event.target)) return;

      event.preventDefault();
      controller.emit({ op: "shortcut", action: "escape" });
    };

    listenTarget.addEventListener("keydown", onKeyDownCapture, true);
    listenTarget.addEventListener("keydown", onKeyDownBubble, false);

    return () => {
      listenTarget.removeEventListener("keydown", onKeyDownCapture, true);
      listenTarget.removeEventListener("keydown", onKeyDownBubble, false);
    };
  }, [controller]);

  const shellContextValue = useMemo(
    () => ({
      openSearch: () => controller.emit({ op: "shortcut", action: "search" }),
      openSwitcher: () => controller.emit({ op: "shortcut", action: "switcher" }),
    }),
    [controller],
  );

  const handleClickCapture = (event: React.MouseEvent<HTMLDivElement>) => {
    if (!(event.target instanceof Element)) return;

    const anchor = event.target.closest("a");

    if (!anchor) return;

    const rawHref = anchor.getAttribute("href");

    if (!rawHref || rawHref.startsWith("#")) return;

    if (rawHref.startsWith("/") && !rawHref.startsWith("//")) {
      if (/^\/(?:api|mcp)\//.test(rawHref)) return;

      const resolved = resolveRoute(rawHref);

      if (resolved && resolved.spec.owner === "native") {
        event.preventDefault();
        event.stopPropagation();
        controller.emit({ op: "navigate", path: resolved.path });
      }

      return;
    }

    try {
      const url = new URL(rawHref, window.location.origin);

      if (url.origin === window.location.origin) {
        const nextPath = `${url.pathname}${url.search}${url.hash}`;

        if (/^\/(?:api|mcp)\//.test(url.pathname)) return;

        const resolved = resolveRoute(nextPath);

        if (resolved && resolved.spec.owner === "native") {
          event.preventDefault();
          event.stopPropagation();
          controller.emit({ op: "navigate", path: resolved.path });
        }

        return;
      }

      if (url.protocol === "http:" || url.protocol === "https:") {
        event.preventDefault();
        event.stopPropagation();
        controller.emit({ op: "openExternal", url: url.href });
      }
    } catch {
      // Leave unparseable links alone.
    }
  };

  return (
    <SurfaceControllerContext.Provider value={controller}>
      <PortalContainerContext.Provider value={portalTarget}>
        <NavigationContext.Provider value={navigation}>
          <QuotaScope>
            <AppProvider>
              <InPaneContext.Provider value={true}>
                <ShellContext.Provider value={shellContextValue}>
                  <div
                    className="flex h-full min-h-0 w-full flex-1 flex-col overflow-hidden bg-card text-foreground"
                    onClickCapture={handleClickCapture}
                  >
                    <Outlet />
                  </div>
                </ShellContext.Provider>
              </InPaneContext.Provider>
            </AppProvider>
          </QuotaScope>
        </NavigationContext.Provider>
      </PortalContainerContext.Provider>
    </SurfaceControllerContext.Provider>
  );
}

/**
 * Keep visited MainTimeline mounted while navigating between a bot's sessions
 * so drafts, uploads, and Main stream state survive without remounting.
 */
function SurfaceBotLayout() {
  const { botId = "default" } = useParams({ strict: false });

  return (
    <BotContext.Provider key={botId} value={botId}>
      <SurfaceBotView />
    </BotContext.Provider>
  );
}

const emptyBotMeta: SurfaceBotMeta = {
  botId: "",
  isChat: false,
  isMain: false,
  desktopAvailable: false,
  desktopOpen: false,
  automationFailed: false,
  instructionsDirty: false,
};

function SurfaceBotView() {
  const botId = useBotId();
  const settings = useBotSettings(botId);

  if (settings.isPending) {
    return (
      <MainPane>
        <Loading className="p-4 sm:p-6" />
      </MainPane>
    );
  }

  if (settings.isError) {
    return (
      <MainPane>
        <div className="mx-auto max-w-[720px] px-4 py-10 sm:px-8">
          <Failure
            title="Could not load settings"
            error={settings.error}
            retry={() => void settings.refetch()}
          />
        </div>
      </MainPane>
    );
  }

  return <SurfaceBotPane settings={settings.data} botConfirmed={!settings.isPlaceholderData} />;
}

function SurfaceBotPane({ settings, botConfirmed }: { settings: BotSettings; botConfirmed: boolean }) {
  const botId = useBotId();
  const controller = useContext(SurfaceControllerContext);
  const { draft } = useApp();
  const path = useRouterState({ select: (s) => s.matches.at(-1)?.pathname ?? "" });
  const [, , segment, sessionSegment] = path.split("/").filter(Boolean);
  const onMain = segment === undefined;
  const [visitedMain, setVisitedMain] = useState(onMain);

  if (onMain && !visitedMain) setVisitedMain(true);

  const parsedSessionId = Number(sessionSegment);

  const openSession =
    segment === "s" && Number.isSafeInteger(parsedSessionId) && parsedSessionId > 0 ? parsedSessionId : 0;

  const session = useQuery({
    ...sessionDetailOptions(botId, openSession, queryClient),
    enabled: openSession > 0,
  });

  const main = useQuery({ ...getMainSessionOptions({ path: { botId } }), enabled: onMain });
  const shown = onMain ? main.data : openSession > 0 ? session.data : undefined;

  const confirmedShown = onMain
    ? main.data
    : openSession > 0 && !session.isPlaceholderData
      ? session.data
      : undefined;

  const eventSession = segment === "event" || isEventSession(confirmedShown);
  const chatRoute = onMain || (openSession > 0 && !eventSession);

  const effectiveRunnerId =
    botConfirmed && confirmedShown ? effectiveSessionRunner(confirmedShown, settings.bot) : "";

  const runners = useQuery({
    ...listRunnersOptions(),
    refetchInterval: ({ state }) =>
      state.data?.runners.some((env) => env.kind === "runner") ? 10000 : false,
  });

  const desktopRunner =
    effectiveRunnerId === "local"
      ? { id: "local", name: "Local", kind: "local", runner: { online: true } }
      : runners.data?.runners.find((env) => env.id === effectiveRunnerId);

  const refetchRunners = runners.refetch;
  const lastMissingRunner = useRef("");

  const runnerMissing =
    Boolean(effectiveRunnerId) && effectiveRunnerId !== "local" && runners.isSuccess && !desktopRunner;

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
    (effectiveRunnerId === "local" || desktopRunner?.kind === "runner") &&
    Boolean(desktopRunner);

  const [desktopOpen, setDesktopOpen] = useState(false);
  const [desktopBinding, setDesktopBinding] = useState(`${botId}:${effectiveRunnerId}`);
  const binding = `${botId}:${chatRoute ? effectiveRunnerId : ""}`;

  if (binding !== desktopBinding) {
    setDesktopBinding(binding);
    setDesktopOpen(false);
  }

  const otherRightPanelOpen = desktopOpen && desktopAvailable;

  useEffect(() => {
    if (!controller || !desktopAvailable) {
      controller?.registerDesktopToggle(null);

      return;
    }

    controller.registerDesktopToggle(() => setDesktopOpen((value) => !value));

    return () => controller.registerDesktopToggle(null);
  }, [controller, desktopAvailable]);

  const isMain = onMain || Boolean(shown?.main);
  const activeSessionId = isMain ? shown?.id : openSession || shown?.id;
  const taskKey = !isMain && shown?.taskKey ? shown.taskKey : undefined;
  const taskTitle = !isMain && shown?.taskTitle ? shown.taskTitle : undefined;
  const desktopRunnerName = desktopAvailable && desktopRunner ? desktopRunner.name : undefined;
  const automationFailed = Boolean(settings.bot.activity?.automationFailed);
  const dirty = instructionsDirty(draft, settings.bot);

  const botMeta = useMemo<SurfaceBotMeta>(() => {
    const meta: SurfaceBotMeta = {
      botId,
      isChat: chatRoute,
      isMain,
      desktopAvailable,
      desktopOpen: otherRightPanelOpen,
      automationFailed,
      instructionsDirty: dirty,
    };

    if (activeSessionId) meta.sessionId = activeSessionId;

    if (taskKey) meta.taskKey = taskKey;

    if (taskTitle) meta.taskTitle = taskTitle;

    if (desktopRunnerName) meta.desktopRunnerName = desktopRunnerName;

    return meta;
  }, [
    botId,
    chatRoute,
    isMain,
    activeSessionId,
    taskKey,
    taskTitle,
    desktopAvailable,
    otherRightPanelOpen,
    desktopRunnerName,
    automationFailed,
    dirty,
  ]);

  const lastBotMetaRef = useRef("");

  useEffect(() => {
    if (!controller) return;

    const encoded = JSON.stringify(botMeta);

    if (lastBotMetaRef.current === encoded) return;
    lastBotMetaRef.current = encoded;
    controller.emit({ op: "botMeta", ...botMeta });
  }, [controller, botMeta]);

  useEffect(() => {
    return () => {
      if (!controller || !lastBotMetaRef.current) return;
      lastBotMetaRef.current = "";
      controller.emit({ op: "botMeta", ...emptyBotMeta });
    };
  }, [controller]);

  return (
    <div
      className={cn(
        "dex-pane-body flex min-h-0 min-w-0 flex-1 overflow-hidden",
        otherRightPanelOpen ? "desktop-host" : "flex-col",
      )}
    >
      <div inert={!onMain} className={cn("min-h-0 min-w-0 flex-1 flex-col", onMain ? "flex" : "hidden")}>
        {onMain || visitedMain ? <MainTimeline settings={settings} visible={onMain} /> : null}
      </div>
      {!onMain ? <Outlet /> : null}
      {otherRightPanelOpen && desktopRunner ? (
        <aside key={binding} aria-label={`Remote desktop of ${desktopRunner.name}`} className="desktop-aside">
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
  );
}

function SurfaceSessionRoute() {
  const { sessionId } = useParams({ strict: false });
  const parsedId = Number(sessionId);

  if (!Number.isSafeInteger(parsedId) || parsedId <= 0) {
    return (
      <div className="flex flex-1 items-center justify-center p-6 text-sm text-muted-foreground">
        Invalid session ID.
      </div>
    );
  }

  return <SessionPage sessionId={parsedId} />;
}

function SurfaceEventSessionRoute() {
  const { sessionId } = useParams({ strict: false });
  const parsedId = Number(sessionId);

  if (!Number.isSafeInteger(parsedId) || parsedId <= 0) {
    return (
      <div className="flex flex-1 items-center justify-center p-6 text-sm text-muted-foreground">
        Invalid event session ID.
      </div>
    );
  }

  return <SessionPage sessionId={parsedId} readOnly />;
}

function SurfaceTaskDetailRoute() {
  const { taskKey } = useParams({ strict: false });

  if (!taskKey) {
    return (
      <div className="flex flex-1 items-center justify-center p-6 text-sm text-muted-foreground">
        Task not found.
      </div>
    );
  }

  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto overscroll-contain bg-card px-4 py-6 sm:px-6">
      <TaskDetailPane key={taskKey} taskKey={taskKey} embedded />
    </div>
  );
}

function createSurfaceRouter(controller: SurfaceController) {
  const rootRoute = createRootRoute({
    component: () => <SurfaceShell controller={controller} />,
    errorComponent: ({ error, reset }) => (
      <FramedPage title="Could not open this page" description={errorText(error)}>
        <Section title="What to do" caption="The error can be temporary.">
          <Button size="sm" variant="secondary" onClick={reset}>
            Try again
          </Button>
        </Section>
      </FramedPage>
    ),
  });

  const botLayout = createRoute({
    getParentRoute: () => rootRoute,
    path: "/b/$botId",
    component: SurfaceBotLayout,
  });

  const botMainRoute = createRoute({
    getParentRoute: () => botLayout,
    path: "/",
    component: () => null,
  });

  const botSessionRoute = createRoute({
    getParentRoute: () => botLayout,
    path: "/s/$sessionId",
    component: SurfaceSessionRoute,
  });

  const botEventSessionRoute = createRoute({
    getParentRoute: () => botLayout,
    path: "/event/$sessionId",
    validateSearch: z.object({ subscriptionId: z.string().optional().catch(undefined) }),
    component: SurfaceEventSessionRoute,
  });

  const botSettingsRoute = createRoute({
    getParentRoute: () => botLayout,
    path: "/bot",
    component: BotPage,
  });

  const botIntegrationsRoute = createRoute({
    getParentRoute: () => botLayout,
    path: "/integrations",
    validateSearch: sectionSearch,
    component: withPagePreload(function SurfaceBotIntegrationsRoute() {
      const { section } = botIntegrationsRoute.useSearch();
      const navigate = botIntegrationsRoute.useNavigate();

      return (
        <BotIntegrationsPage
          section={section}
          onSectionChange={(nextSection) => void navigate({ search: { section: nextSection } })}
        />
      );
    }, BotIntegrationsPage),
  });

  const botChannelRoute = createRoute({
    getParentRoute: () => botLayout,
    path: "/channels/$channelId",
    beforeLoad: ({ params }) => {
      if (params.channelId !== "wechat" && params.channelId !== "telegram" && params.channelId !== "feishu") {
        throw notFound();
      }
    },
    component: withPagePreload(function SurfaceChannelRoute() {
      const { channelId } = botChannelRoute.useParams();

      return (
        <ChannelPage
          key={channelId}
          channel={channelId === "wechat" ? "wechat" : channelId === "feishu" ? "feishu" : "telegram"}
        />
      );
    }, ChannelPage),
  });

  const botAutomationRoute = createRoute({
    getParentRoute: () => botLayout,
    path: "/automations/$automationId",
    component: withPagePreload(function SurfaceAutomationRoute() {
      const { automationId } = botAutomationRoute.useParams();

      return <AutomationPage key={automationId} automationId={automationId} />;
    }, AutomationPage),
  });

  const legacyBotSkills = createRoute({
    getParentRoute: () => botLayout,
    path: "/skills",
    beforeLoad: ({ params }) => {
      throw redirect({ to: "/b/$botId/integrations", params, search: { section: "skills" }, replace: true });
    },
  });

  const legacyBotChannels = createRoute({
    getParentRoute: () => botLayout,
    path: "/channels",
    beforeLoad: ({ params }) => {
      throw redirect({ to: "/b/$botId/bot", params, hash: "channels", replace: true });
    },
  });

  const legacyBotSecrets = createRoute({
    getParentRoute: () => botLayout,
    path: "/secrets",
    beforeLoad: ({ params }) => {
      throw redirect({ to: "/b/$botId/integrations", params, search: { section: "secrets" }, replace: true });
    },
  });

  const legacyBotAutomations = createRoute({
    getParentRoute: () => botLayout,
    path: "/automations",
    beforeLoad: ({ params }) => {
      throw redirect({ to: "/automations", search: { bot: params.botId }, replace: true });
    },
  });

  const legacyBotSessions = createRoute({
    getParentRoute: () => botLayout,
    path: "/sessions",
    beforeLoad: ({ params }) => {
      throw redirect({ to: "/sessions", search: { bot: params.botId }, replace: true });
    },
  });

  const legacyBotArtifacts = createRoute({
    getParentRoute: () => botLayout,
    path: "/artifacts",
    beforeLoad: ({ location }) => {
      throw redirect({
        href: `/artifacts${location.searchStr}${location.hash ? `#${location.hash}` : ""}`,
        replace: true,
      });
    },
  });

  const boardRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/board",
    validateSearch: z
      .object({
        bot: z.string().min(1).optional().catch(undefined),
        task: z.string().min(1).optional().catch(undefined),
      })
      .catch({}),
    component: withPagePreload(function SurfaceBoardRoute() {
      const { bot, task } = boardRoute.useSearch();
      const navigate = boardRoute.useNavigate();

      return (
        <BoardPage
          bot={bot}
          task={task}
          onBotChange={(id) => void navigate({ search: (prev) => ({ ...prev, bot: id }) })}
          onTaskChange={(taskKey) =>
            void navigate({ search: (prev) => ({ ...prev, task: taskKey }), replace: true })
          }
        />
      );
    }, BoardPage),
  });

  const taskDetailRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/board/$taskKey",
    component: SurfaceTaskDetailRoute,
  });

  const taskDetailAliasRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/tasks/$taskKey",
    beforeLoad: ({ params }) => {
      throw redirect({ to: "/board/$taskKey", params, replace: true });
    },
  });

  const artifactsRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/artifacts",
    validateSearch: z
      .object({
        artifact: z.string().min(1).optional().catch(undefined),
        version: z.coerce.number().int().positive().optional().catch(undefined),
        session: z.coerce.number().int().positive().optional().catch(undefined),
        bot: z.string().min(1).optional().catch(undefined),
      })
      .catch({}),
    component: withPagePreload(function SurfaceArtifactsRoute() {
      const { artifact, version, session, bot } = artifactsRoute.useSearch();
      const navigate = artifactsRoute.useNavigate();

      return (
        <ArtifactsPage
          artifactId={artifact}
          versionNumber={version}
          sessionId={session}
          botFilter={bot}
          onSelectArtifact={(id) =>
            void navigate({
              search: (prev) => ({ ...prev, artifact: id, version: undefined, session: undefined }),
              replace: true,
            })
          }
          onSelectVersion={(nextVersion) =>
            void navigate({ search: (prev) => ({ ...prev, version: nextVersion }), replace: true })
          }
          onBotFilterChange={(nextBot) =>
            void navigate({
              search: (prev) => ({
                ...prev,
                bot: nextBot,
                version: undefined,
                artifact: undefined,
                session: undefined,
              }),
              replace: true,
            })
          }
        />
      );
    }, ArtifactsPage),
  });

  const sessionsRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/sessions",
    validateSearch: z.object({
      bot: z.string().optional().catch(undefined),
      q: z.union([z.string(), z.number(), z.boolean()]).transform(String).optional().catch(undefined),
    }),
    component: withPagePreload(function SurfaceSessionsRoute() {
      const { bot, q } = sessionsRoute.useSearch();
      const navigate = sessionsRoute.useNavigate();

      return (
        <SessionsPage
          botFilter={bot}
          query={q ?? ""}
          onFilter={(next) => void navigate({ search: (search) => ({ ...search, bot: next }) })}
          onQuery={(next) =>
            void navigate({ search: (search) => ({ ...search, q: next || undefined }), replace: true })
          }
        />
      );
    }, SessionsPage),
  });

  const automationsRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/automations",
    validateSearch: z.object({ bot: z.string().min(1).optional().catch(undefined) }).catch({}),
    component: withPagePreload(function SurfaceAutomationsRoute() {
      const { bot } = automationsRoute.useSearch();
      const navigate = automationsRoute.useNavigate();

      return (
        <AutomationsPage
          botFilter={bot}
          onBotFilterChange={(next) => void navigate({ search: next ? { bot: next } : {} })}
        />
      );
    }, AutomationsPage),
  });

  const integrationsRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/integrations",
    validateSearch: (search: {
      section?: unknown;
      add?: unknown;
      target?: unknown;
      plugin?: unknown;
    }): IntegrationsSearch => ({
      section:
        search.section === "events" || search.section === "tools"
          ? search.section
          : sectionSearch(search).section,
      plugin: z.string().safeParse(search.plugin).data,
      add: search.add === "mcp" || search.add === "skill" ? search.add : undefined,
      target: search.target === undefined ? undefined : (z.string().safeParse(search.target).data ?? ""),
    }),
    component: withPagePreload(function SurfaceIntegrationsRoute() {
      const { section, add, target, plugin } = integrationsRoute.useSearch();
      const navigate = integrationsRoute.useNavigate();

      return (
        <IntegrationsPage
          plugin={plugin}
          section={section}
          add={add}
          target={target}
          onSectionChange={(nextSection) => void navigate({ search: { section: nextSection, target } })}
          onAdd={() => void navigate({ search: { section: "mcp", add: "mcp", target } })}
          onClose={() => void navigate({ search: { section, target }, replace: true })}
        />
      );
    }, IntegrationsPage),
  });

  const eventDetailRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/integrations/events/$subscriptionId",
    component: withPagePreload(function SurfaceEventRoute() {
      const { subscriptionId } = eventDetailRoute.useParams();

      return <EventPage subscriptionId={subscriptionId} />;
    }, EventPage),
  });

  const providersRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/settings/providers",
    component: ProvidersPage,
  });

  const runnersRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/settings/runners",
    validateSearch: z.object({ desktop: z.string().min(1).optional().catch(undefined) }).catch({}),
    component: withPagePreload(function SurfaceRunnersRoute() {
      const { desktop } = runnersRoute.useSearch();

      return <RunnersPage desktopRunnerId={desktop} />;
    }, RunnersPage),
  });

  const promptsRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/settings/prompts",
    component: PromptsPage,
  });

  const aboutRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/settings/about",
    component: AboutPage,
  });

  const legacySettingsSecrets = createRoute({
    getParentRoute: () => rootRoute,
    path: "/settings/secrets",
    beforeLoad: () => {
      throw redirect({ to: "/integrations", search: { section: "secrets" }, replace: true });
    },
  });

  const legacySettingsPlugins = createRoute({
    getParentRoute: () => rootRoute,
    path: "/settings/plugins",
    beforeLoad: () => {
      throw redirect({ to: "/integrations", search: { section: "plugins" }, replace: true });
    },
  });

  const legacySettingsIntegrations = createRoute({
    getParentRoute: () => rootRoute,
    path: "/settings/integrations",
    beforeLoad: () => {
      throw redirect({ to: "/integrations", search: { section: "plugins" }, replace: true });
    },
  });

  // Native host-owned routes forward to the NSGo host without unmounting Chat.
  const delegateToHost = ({ location }: { location: { href: string } }) => {
    const resolved = resolveRoute(location.href);

    if (resolved) controller.emit({ op: "navigate", path: resolved.path });

    throw redirect({ href: controller.getState().path, replace: true });
  };

  const empty = () => null;

  const indexRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/",
    beforeLoad: () => {
      throw redirect({ href: routeManifest.defaultPath, replace: true });
    },
  });

  const botsNativeRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/bots",
    beforeLoad: delegateToHost,
    component: empty,
  });

  const settingsNativeRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/settings",
    beforeLoad: delegateToHost,
    component: empty,
  });

  const settingsGeneralNativeRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/settings/general",
    beforeLoad: delegateToHost,
    component: empty,
  });

  const catchAllRoute = createRoute({ getParentRoute: () => rootRoute, path: "$", component: empty });

  const initialPath = isSurfacePath(controller.getState().path)
    ? controller.getState().path
    : routeManifest.defaultPath;

  return createRouter({
    routeTree: rootRoute.addChildren([
      indexRoute,
      botsNativeRoute,
      boardRoute,
      settingsNativeRoute,
      settingsGeneralNativeRoute,
      taskDetailRoute,
      taskDetailAliasRoute,
      artifactsRoute,
      sessionsRoute,
      automationsRoute,
      integrationsRoute,
      eventDetailRoute,
      providersRoute,
      runnersRoute,
      promptsRoute,
      aboutRoute,
      legacySettingsSecrets,
      legacySettingsPlugins,
      legacySettingsIntegrations,
      botLayout.addChildren([
        botMainRoute,
        botSessionRoute,
        botEventSessionRoute,
        botSettingsRoute,
        botIntegrationsRoute,
        botChannelRoute,
        botAutomationRoute,
        legacyBotSkills,
        legacyBotChannels,
        legacyBotSecrets,
        legacyBotAutomations,
        legacyBotSessions,
        legacyBotArtifacts,
      ]),
      catchAllRoute,
    ]),
    history: createMemoryHistory({ initialEntries: [initialPath] }),
  });
}

function SurfaceBridgeApp({ controller }: { controller: SurfaceController }) {
  const router = useMemo(() => createSurfaceRouter(controller), [controller]);
  const hostSyncingRef = useRef(false);
  const lastHostPathRef = useRef(controller.getState().path);

  useEffect(() => {
    return scheduleWorkspaceWarmup(queryClient, {
      preloadRoutes: () => {
        void Promise.all([
          BoardPage.preload?.(),
          ArtifactsPage.preload?.(),
          IntegrationsPage.preload?.(),
          SessionsPage.preload?.(),
        ]);
      },
    });
  }, []);

  useEffect(() => {
    const syncFromHost = () => {
      const nextPath = controller.getState().path;

      if (!nextPath || !isSurfacePath(nextPath)) return;

      const currentPath = `${router.state.location.pathname}${router.state.location.searchStr ?? ""}${router.state.location.hash ? `#${router.state.location.hash}` : ""}`;

      if (currentPath === nextPath) {
        lastHostPathRef.current = nextPath;

        return;
      }

      hostSyncingRef.current = true;
      lastHostPathRef.current = nextPath;
      void router.navigate({ href: nextPath, replace: true }).finally(() => {
        hostSyncingRef.current = false;
      });
    };

    syncFromHost();

    return controller.subscribe(syncFromHost);
  }, [controller, router]);

  useEffect(() => {
    return router.subscribe("onResolved", ({ toLocation }) => {
      if (hostSyncingRef.current) return;

      const nextPath = `${toLocation.pathname}${toLocation.searchStr ?? ""}${toLocation.hash ? `#${toLocation.hash}` : ""}`;

      if (nextPath === lastHostPathRef.current) return;

      lastHostPathRef.current = nextPath;

      if (isSurfacePath(nextPath)) {
        controller.emit({ op: "navigate", path: nextPath });
      }
    });
  }, [controller, router]);

  return <RouterProvider router={router} />;
}

function resolveDocCssHref(cssHref: string, explicitDocCssHref?: string): string {
  if (explicitDocCssHref) return new URL(explicitDocCssHref, window.location.href).href;

  const baseCssUrl = new URL(cssHref, window.location.href);

  if (bundledDocCssAsset && !bundledDocCssAsset.startsWith("__DEX_")) {
    return new URL(`../${bundledDocCssAsset}`, baseCssUrl).href;
  }

  return new URL("transcript-document.css", baseCssUrl).href;
}

function ensureDocumentStyles(cssHref: string, explicitDocCssHref?: string) {
  const docHref = resolveDocCssHref(cssHref, explicitDocCssHref);

  if (document.head.querySelector(`link[data-dex-transcript-doc="${docHref}"]`)) return;

  const link = document.createElement("link");
  link.rel = "stylesheet";
  link.href = docHref;
  link.dataset.dexTranscriptDoc = docHref;
  document.head.appendChild(link);
}

function mountIntoRoot(mountPoint: HTMLElement, controller: SurfaceController) {
  window.dexSurfaceMountCount = (window.dexSurfaceMountCount ?? 0) + 1;

  const root = createRoot(mountPoint);

  root.render(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <SurfaceBridgeApp controller={controller} />
      </QueryClientProvider>
    </StrictMode>,
  );

  return {
    root,
    unmount: () => {
      root.unmount();
    },
  };
}

function isMountOptions(value: string | SurfaceMountOptions): value is SurfaceMountOptions {
  return value instanceof Object;
}

const mountSurfaceShadow: MountFn = (hostEl, cssOrOptions, onEvent) => {
  const parsedOptions: SurfaceMountOptions = isMountOptions(cssOrOptions)
    ? cssOrOptions
    : { cssHref: cssOrOptions, docCssHref: undefined };

  ensureDocumentStyles(parsedOptions.cssHref, parsedOptions.docCssHref);

  const shadow = hostEl.shadowRoot ?? hostEl.attachShadow({ mode: "open" });
  shadow.innerHTML = "";

  const styleLink = document.createElement("link");
  styleLink.rel = "stylesheet";
  styleLink.href = parsedOptions.cssHref;
  shadow.appendChild(styleLink);

  const container = document.createElement("div");
  container.className =
    "dex-transcript-root flex h-full w-full min-h-0 flex-col overflow-hidden bg-card font-sans text-foreground antialiased";
  shadow.appendChild(container);

  let bridge: SurfaceBridge | null = null;

  const controller = createSurfaceController({
    standalone: false,
    getHostElement: () => hostEl,
    getRootContainer: () => container,
    emit: (message) => bridge?.emit(message),
  });

  bridge = createShadowSurfaceBridge(onEvent, {
    onNavigate: (path) => controller.setPath(path),
    onAppearance: (appearance) => controller.setAppearance(appearance),
    onChatWidth: (chatWidth) => controller.setChatWidth(chatWidth),
    onCommand: (command) => controller.handleCommand(command),
    onBack: () => controller.handleBack(),
  });

  const mounted = mountIntoRoot(container, controller);
  queueMicrotask(() => {
    bridge?.emit({ op: "ready", embedded: true });
  });

  return {
    post: (rawJson: string) => {
      bridge?.receiveRaw(rawJson);
    },
    unmount: () => {
      bridge?.dispose();
      mounted.unmount();
    },
  };
};

window.dexTranscriptMount = mountSurfaceShadow;

// Standalone HTML mode (used inside macOS/iOS/Android native WebView via DexShell/2).
const standaloneEl = document.getElementById("dex-transcript-standalone");

if (standaloneEl) {
  applyNativeShellClass();
  standaloneEl.className =
    "dex-transcript-root flex h-dvh w-full min-h-0 flex-col overflow-hidden bg-card font-sans text-foreground antialiased";

  let bridge: SurfaceBridge | null = null;

  const controller = createSurfaceController({
    standalone: true,
    getHostElement: () => document.documentElement,
    getRootContainer: () => standaloneEl,
    emit: (message) => bridge?.emit(message),
  });

  bridge = createNativeSurfaceBridge({
    onNavigate: (path) => controller.setPath(path),
    onAppearance: (appearance) => controller.setAppearance(appearance),
    onChatWidth: (chatWidth) => controller.setChatWidth(chatWidth),
    onCommand: (command) => controller.handleCommand(command),
    onBack: () => controller.handleBack(),
    onShare: (share) => controller.handleShare(share),
  });

  mountIntoRoot(standaloneEl, controller);
}
