import { z } from "zod";
import { StrictMode, useEffect } from "react";
import { createRoot } from "react-dom/client";
import { QueryClientProvider } from "@tanstack/react-query";
import {
  createRootRoute,
  createRoute,
  createRouter,
  lazyRouteComponent,
  type RouteComponent,
  RouterProvider,
  redirect,
  notFound,
  Link,
} from "@tanstack/react-router";
import { getHealthOptions } from "./api/generated/@tanstack/react-query.gen";
import { errorText, queryClient } from "./lib/queries";
import type { IntegrationsSearch } from "./routes/integrations";
import { Shell } from "./components/shell";
import { BotLayout } from "./components/bot-layout";
import { SessionPage } from "./routes/session";
import type { BotIntegrationSection } from "./components/integration-tabs";
import { AppProvider } from "./lib/app-state";
import { FramedPage, Section } from "./components/page";
import { Button, buttonVariants } from "./components/ui/button";
import { applySavedTheme } from "./components/theme";
import { applySavedChatWidth } from "./lib/chat-width";
import { SignIn } from "./components/sign-in";
import { clearLegacyQueryCache, reportNativeAuthRequired, useSignedOut } from "./lib/session";
import {
  loadAboutPage,
  loadArtifactsPage,
  loadAutomationsPage,
  loadBoardPage,
  loadBotIntegrationsPage,
  loadBotPage,
  loadBotsPage,
  loadChannelPage,
  loadEventPage,
  loadGeneralSettingsPage,
  loadIntegrationsPage,
  loadPromptsPage,
  loadUsersPage,
  loadProvidersPage,
  loadRunnersPage,
  loadSessionsPage,
  loadSettingsIndexPage,
  loadTaskDetailPage,
} from "./lib/route-preload";
import { applyNativeShellClass, hasNativeBridge, isNativeMobileThinShell } from "./lib/native-host";
import "./styles.css";

const BoardPage = lazyRouteComponent(loadBoardPage, "BoardPage");
const BotsPage = lazyRouteComponent(loadBotsPage, "BotsPage");
const SessionsPage = lazyRouteComponent(loadSessionsPage, "SessionsPage");
const IntegrationsPage = lazyRouteComponent(loadIntegrationsPage, "IntegrationsPage");
const TaskDetailPage = lazyRouteComponent(loadTaskDetailPage, "TaskDetailPage");
const ArtifactsPage = lazyRouteComponent(loadArtifactsPage, "ArtifactsPage");
const AutomationPage = lazyRouteComponent(loadAutomationsPage, "AutomationPage");
const AutomationsPage = lazyRouteComponent(loadAutomationsPage, "AutomationsPage");
const BotPage = lazyRouteComponent(loadBotPage, "BotPage");

const GeneralSettingsPage = lazyRouteComponent(loadGeneralSettingsPage, "GeneralSettingsPage");

const PromptsPage = lazyRouteComponent(loadPromptsPage, "PromptsPage");
const UsersPage = lazyRouteComponent(loadUsersPage, "UsersPage");
const SettingsIndexPage = lazyRouteComponent(loadSettingsIndexPage, "SettingsIndexPage");
const ProvidersPage = lazyRouteComponent(loadProvidersPage, "ProvidersPage");
const ChannelPage = lazyRouteComponent(loadChannelPage, "ChannelPage");
const BotIntegrationsPage = lazyRouteComponent(loadBotIntegrationsPage, "BotIntegrationsPage");
const RunnersPage = lazyRouteComponent(loadRunnersPage, "RunnersPage");
const AboutPage = lazyRouteComponent(loadAboutPage, "AboutPage");

function Missing({ title, description }: { title: string; description: string }) {
  return (
    <FramedPage title={title} description={description}>
      <Section title="Go back">
        <Link className={buttonVariants({ size: "sm", variant: "secondary" })} to="/">
          Open timeline
        </Link>
      </Section>
    </FramedPage>
  );
}

const root = createRootRoute({
  component: Shell,
  notFoundComponent: () => <Missing title="Page not found" description="dex has no page at this address." />,
});

// The pages of a bot share its tabs. The bot pane draws the main timeline itself.
const botPages = createRoute({ getParentRoute: () => root, path: "/b/$botId", component: BotLayout });

const home = createRoute({ getParentRoute: () => botPages, path: "/", component: () => null });

const session = createRoute({
  getParentRoute: () => botPages,
  path: "/s/$sessionId",
  component: SessionRoute,
});

function SessionRoute() {
  const { sessionId } = session.useParams();
  const id = Number(sessionId);

  return Number.isSafeInteger(id) && id > 0 ? (
    <SessionPage sessionId={id} />
  ) : (
    <Missing title="Session not found" description="The session ID in the address is not valid." />
  );
}

const eventSession = createRoute({
  getParentRoute: () => botPages,
  path: "/event/$sessionId",
  validateSearch: z.object({ subscriptionId: z.string().optional().catch(undefined) }),
  component: EventSessionRoute,
});

function EventSessionRoute() {
  const id = Number(eventSession.useParams().sessionId);

  return Number.isSafeInteger(id) && id > 0 ? (
    <SessionPage sessionId={id} readOnly />
  ) : (
    <Missing title="Event Session not found" description="The session ID in the address is not valid." />
  );
}

const page = <P extends string>(path: P, component: RouteComponent) =>
  createRoute({ getParentRoute: () => root, path, component });

const botPage = <P extends string>(path: P, component: RouteComponent) =>
  createRoute({ getParentRoute: () => botPages, path, component });

// Router preloads only the registered component, not the lazy page it renders.
function withPagePreload(
  component: RouteComponent,
  lazyPage: Pick<RouteComponent, "preload">,
): RouteComponent {
  return Object.assign(component, { preload: () => lazyPage.preload?.() });
}

const botSettings = botPage("/bot", BotPage);
const bots = page("/bots", BotsPage);

const skills = createRoute({
  getParentRoute: () => botPages,
  path: "/skills",
  beforeLoad: ({ params }) => {
    throw redirect({ to: "/b/$botId/integrations", params, search: { section: "skills" }, replace: true });
  },
});

function sectionSearch({ section }: { section?: unknown }): { section?: BotIntegrationSection } {
  return section === "skills" || section === "mcp" || section === "plugins" || section === "secrets"
    ? { section }
    : {};
}

const botIntegrations = createRoute({
  getParentRoute: () => botPages,
  path: "/integrations",
  validateSearch: sectionSearch,
  component: withPagePreload(BotIntegrationsRoute, BotIntegrationsPage),
});

function BotIntegrationsRoute() {
  const { section } = botIntegrations.useSearch();
  const navigate = botIntegrations.useNavigate();

  return (
    <BotIntegrationsPage
      section={section}
      onSectionChange={(nextSection) => void navigate({ search: { section: nextSection } })}
    />
  );
}

const botChannels = createRoute({
  getParentRoute: () => botPages,
  path: "/channels",
  beforeLoad: ({ params }) => {
    throw redirect({ to: "/b/$botId/bot", params, hash: "channels", replace: true });
  },
});

const botSecrets = createRoute({
  getParentRoute: () => botPages,
  path: "/secrets",
  beforeLoad: ({ params }) => {
    throw redirect({ to: "/b/$botId/integrations", params, search: { section: "secrets" }, replace: true });
  },
});

const legacyAutomations = createRoute({
  getParentRoute: () => botPages,
  path: "/automations",
  beforeLoad: ({ params }) => {
    throw redirect({ to: "/automations", search: { bot: params.botId }, replace: true });
  },
});

const globalAutomations = createRoute({
  getParentRoute: () => root,
  path: "/automations",
  validateSearch: (search: { bot?: unknown }) => {
    // eslint-disable-next-line anti-slop/no-runtime-typeof
    if (typeof search.bot === "string" && search.bot) return { bot: search.bot };

    return {};
  },
  component: withPagePreload(AutomationsRoute, AutomationsPage),
});

function AutomationsRoute() {
  const { bot } = globalAutomations.useSearch();
  const navigate = globalAutomations.useNavigate();

  return (
    <AutomationsPage
      botFilter={bot}
      onBotFilterChange={(next) => void navigate({ search: next ? { bot: next } : {} })}
    />
  );
}

const board = createRoute({
  getParentRoute: () => root,
  path: "/board",
  // The router parses the query string before it checks the Board search fields.
  validateSearch: (search: { bot?: unknown; task?: unknown }) => {
    // eslint-disable-next-line anti-slop/no-runtime-typeof
    const bot = typeof search.bot === "string" && search.bot ? search.bot : undefined;

    // eslint-disable-next-line anti-slop/no-runtime-typeof
    const task = typeof search.task === "string" && search.task ? search.task : undefined;

    if (bot && task) return { bot, task };

    if (bot) return { bot };

    if (task) return { task };

    return {};
  },
  component: withPagePreload(BoardRoute, BoardPage),
});

function BoardRoute() {
  const { bot, task } = board.useSearch();
  const navigate = board.useNavigate();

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
}

const integrations = createRoute({
  getParentRoute: () => root,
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
    // eslint-disable-next-line anti-slop/no-runtime-typeof
    plugin: typeof search.plugin === "string" ? search.plugin : undefined,
    add: search.add === "mcp" || search.add === "skill" ? search.add : undefined,
    // The router parses JSON in the URL. Keep an invalid target distinct from an absent target.
    // eslint-disable-next-line anti-slop/no-runtime-typeof
    target: typeof search.target === "string" ? search.target : search.target === undefined ? undefined : "",
  }),
  component: withPagePreload(IntegrationsRoute, IntegrationsPage),
});

function IntegrationsRoute() {
  const { section, add, target, plugin } = integrations.useSearch();
  const navigate = integrations.useNavigate();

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
}

const EventPage = lazyRouteComponent(loadEventPage, "EventPage");
const eventDetail = page("/integrations/events/$subscriptionId", withPagePreload(EventRoute, EventPage));

function EventRoute() {
  const { subscriptionId } = eventDetail.useParams();

  return <EventPage subscriptionId={subscriptionId} />;
}

const taskDetail = page("/board/$taskKey", withPagePreload(TaskDetailRoute, TaskDetailPage));

function TaskDetailRoute() {
  const { taskKey } = taskDetail.useParams();

  return <TaskDetailPage key={taskKey} taskKey={taskKey} />;
}

const prompts = page("/settings/prompts", PromptsPage);
const users = page("/settings/users", UsersPage);
const generalSettings = page("/settings/general", GeneralSettingsPage);
const providers = page("/settings/providers", ProvidersPage);

const runners = createRoute({
  getParentRoute: () => root,
  path: "/settings/runners",
  validateSearch: (search: { desktop?: unknown }) => {
    // eslint-disable-next-line anti-slop/no-runtime-typeof
    if (typeof search.desktop === "string" && search.desktop) return { desktop: search.desktop };

    return {};
  },
  component: withPagePreload(RunnersRoute, RunnersPage),
});

function RunnersRoute() {
  const { desktop } = runners.useSearch();

  return <RunnersPage desktopRunnerId={desktop} />;
}

const sharedSecrets = createRoute({
  getParentRoute: () => root,
  path: "/settings/secrets",
  beforeLoad: () => {
    throw redirect({ to: "/integrations", search: { section: "secrets" }, replace: true });
  },
});

const plugins = createRoute({
  getParentRoute: () => root,
  path: "/settings/plugins",
  beforeLoad: () => {
    throw redirect({ to: "/integrations", search: { section: "plugins" }, replace: true });
  },
});

const about = page("/settings/about", AboutPage);

// Keep the dynamic import inside the development branch so production emits no preview chunk.
const devRoutes = import.meta.env.DEV
  ? [
      createRoute({
        getParentRoute: () => root,
        path: "/design-preview",
        component: lazyRouteComponent(() => import("./routes/design-preview"), "DesignPreviewPage"),
      }),
    ]
  : [];

const channel = createRoute({
  getParentRoute: () => botPages,
  path: "/channels/$channelId",
  beforeLoad: ({ params }) => {
    if (params.channelId !== "wechat" && params.channelId !== "telegram" && params.channelId !== "feishu")
      throw notFound();
  },
  component: withPagePreload(ChannelRoute, ChannelPage),
});

function ChannelRoute() {
  const { channelId } = channel.useParams();

  return (
    <ChannelPage
      key={channelId}
      channel={channelId === "wechat" ? "wechat" : channelId === "feishu" ? "feishu" : "telegram"}
    />
  );
}

// Legacy links open the Plugins section in Integrations.
const globalIntegrations = createRoute({
  getParentRoute: () => root,
  path: "/settings/integrations",
  beforeLoad: () => {
    throw redirect({ to: "/integrations", search: { section: "plugins" }, replace: true });
  },
});

const defaultSettings = createRoute({
  getParentRoute: () => root,
  path: "/settings",
  beforeLoad: () => {
    const isMobileViewport = typeof window !== "undefined" && window.matchMedia("(width < 40rem)").matches;

    if (!isMobileViewport) {
      throw redirect({ to: "/settings/general", replace: true });
    }
  },
  component: SettingsIndexPage,
});

const automation = createRoute({
  getParentRoute: () => botPages,
  path: "/automations/$automationId",
  component: withPagePreload(AutomationRoute, AutomationPage),
});

function AutomationRoute() {
  const { automationId } = automation.useParams();

  return <AutomationPage key={automationId} automationId={automationId} />;
}

const sessions = createRoute({
  getParentRoute: () => root,
  path: "/sessions",
  validateSearch: z.object({
    bot: z.string().optional().catch(undefined),
    q: z.union([z.string(), z.number(), z.boolean()]).transform(String).optional().catch(undefined),
  }),
  component: withPagePreload(SessionsRoute, SessionsPage),
});

function SessionsRoute() {
  const { bot, q } = sessions.useSearch();
  const navigate = sessions.useNavigate();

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
}

const legacySessions = createRoute({
  getParentRoute: () => botPages,
  path: "/sessions",
  beforeLoad: ({ params }) => {
    throw redirect({ to: "/sessions", search: { bot: params.botId }, replace: true });
  },
});

type ArtifactsSearch = { artifact?: string; version?: number; session?: number; bot?: string };

const artifacts = createRoute({
  getParentRoute: () => root,
  path: "/artifacts",
  validateSearch: (search: {
    artifact?: unknown;
    version?: unknown;
    session?: unknown;
    bot?: unknown;
  }): ArtifactsSearch => {
    const out: ArtifactsSearch = {};

    // eslint-disable-next-line anti-slop/no-runtime-typeof
    if (typeof search.artifact === "string" && search.artifact) out.artifact = search.artifact;

    const versionNumber = Number(search.version);

    if (Number.isSafeInteger(versionNumber) && versionNumber > 0) out.version = versionNumber;

    const sessionNumber = Number(search.session);

    if (Number.isSafeInteger(sessionNumber) && sessionNumber > 0) out.session = sessionNumber;

    // eslint-disable-next-line anti-slop/no-runtime-typeof
    if (typeof search.bot === "string" && search.bot) out.bot = search.bot;

    return out;
  },
  component: withPagePreload(ArtifactsRoute, ArtifactsPage),
});

function ArtifactsRoute() {
  const { artifact, version, session: sessionId, bot } = artifacts.useSearch();
  const navigate = artifacts.useNavigate();

  return (
    <ArtifactsPage
      artifactId={artifact}
      versionNumber={version}
      sessionId={sessionId}
      botFilter={bot}
      onSelectArtifact={(id) =>
        void navigate({
          search: (prev) => ({ ...prev, artifact: id, version: undefined, session: undefined }),
          replace: true,
        })
      }
      onSelectVersion={(nextVersion) =>
        void navigate({
          search: (prev) => ({ ...prev, version: nextVersion }),
          replace: true,
        })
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
}

const legacyArtifacts = createRoute({
  getParentRoute: () => botPages,
  path: "/artifacts",
  beforeLoad: ({ location }) => {
    throw redirect({
      href: `/artifacts${location.searchStr}${location.hash ? `#${location.hash}` : ""}`,
      replace: true,
    });
  },
});

const index = createRoute({
  getParentRoute: () => root,
  path: "/",
  beforeLoad: async () => {
    const health = await queryClient.ensureQueryData(getHealthOptions());

    if (health.defaultBotId) {
      throw redirect({ to: "/b/$botId", params: { botId: health.defaultBotId }, replace: true });
    }

    if (isNativeMobileThinShell()) {
      const phone = window.matchMedia("(width < 40rem)").matches;
      const { origin, href, protocol, host } = window.location;
      let saved: URL | undefined;

      try {
        const route = localStorage.getItem("dex.last-route");

        if (route) saved = new URL(route, origin === "null" ? href : origin);
      } catch {
        // Use the startup route if storage or the saved URL is invalid.
      }

      if (
        saved &&
        ((origin !== "null" && saved.origin === origin) ||
          // WebKit can give the local workspace scheme an opaque origin.
          (saved.origin === "null" && saved.protocol === protocol && saved.host === host)) &&
        !saved.pathname.startsWith("//") &&
        saved.pathname !== "/" &&
        (phone || saved.pathname !== "/bots")
      ) {
        throw redirect({ href: saved.pathname + saved.search, replace: true });
      }

      if (phone) throw redirect({ to: "/bots", replace: true });
    }

    throw redirect({ to: "/b/$botId", params: { botId: "default" }, replace: true });
  },
});

const router = createRouter({
  defaultPreload: "intent",
  routeTree: root.addChildren([
    botPages.addChildren([
      home,
      session,
      eventSession,
      legacySessions,
      legacyArtifacts,
      channel,
      legacyAutomations,
      automation,
      botSettings,
      skills,
      botIntegrations,
      botChannels,
      botSecrets,
    ]),
    index,
    bots,
    sessions,
    board,
    globalAutomations,
    artifacts,
    integrations,
    eventDetail,
    taskDetail,
    generalSettings,
    prompts,
    users,
    providers,
    runners,
    sharedSecrets,
    globalIntegrations,
    plugins,
    about,
    ...devRoutes,
    defaultSettings,
  ]),
  defaultErrorComponent: ({ error, reset }) => (
    <FramedPage title="Could not open this page" description={errorText(error)}>
      <Section title="What to do" caption="The error can be temporary.">
        <Button size="sm" variant="secondary" onClick={reset}>
          Try again
        </Button>
      </Section>
    </FramedPage>
  ),
});

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}

// The theme class and reading width are set before the first paint, so the page does not flash.
applySavedTheme();

applySavedChatWidth();

applyNativeShellClass();

clearLegacyQueryCache();

function NativeSignInHandoff() {
  useEffect(() => {
    window.addEventListener("dex-host-ready", reportNativeAuthRequired);
    reportNativeAuthRequired();

    return () => window.removeEventListener("dex-host-ready", reportNativeAuthRequired);
  }, []);

  return null;
}

function App() {
  if (!useSignedOut()) return <RouterProvider router={router} />;

  return hasNativeBridge() ? <NativeSignInHandoff /> : <SignIn />;
}

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <AppProvider>
        <App />
      </AppProvider>
    </QueryClientProvider>
  </StrictMode>,
);
