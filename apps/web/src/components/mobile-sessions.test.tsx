import { createElement } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from "@tanstack/react-router";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, test, vi } from "vite-plus/test";
import {
  getBotOptions,
  getMainSessionOptions,
  getSessionOptions,
  getSettingsOptions,
  listBotsOptions,
  listRunnersOptions,
  listTasksOptions,
  listWorkSessionsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import type { Session, TaskSummary, WorkPage } from "../api/generated/types.gen";
import { AppProvider } from "../lib/app-state";
import type { WorkBot } from "../lib/session-rail";
import { initialWork, workView } from "../lib/session-rail";
import { BoardPage } from "../routes/board";
import { BotLayout } from "./bot-layout";
import { Shell } from "./shell";
import { SessionRail } from "./session-rail";
import { WorkContext, WorkProvider } from "./work-state";

const fixtureBot: WorkBot = {
  id: "default",
  name: "Dex",
  provider: "faux",
  modelId: "echo",
  thinkingLevel: "off",
  fallbackProvider: "",
  fallbackModelId: "",
  instructions: "",
  workdir: { runnerId: "", path: "" },
};

const bots: WorkBot[] = [
  fixtureBot,
  {
    ...fixtureBot,
    id: "coder",
    name: "Coder Bot With A Very Long Display Name",
  },
];

const mainSession: Session = {
  id: 1,
  channel: "web",
  main: true,
  runnerEditable: false,
  cwd: "",
  title: "",
  createdAt: 0,
  updatedAt: 0,
  busy: false,
  settings: {},
};

beforeEach(() => {
  vi.stubGlobal("localStorage", { getItem: () => null, setItem: () => {}, removeItem: () => {} });
});

afterEach(() => vi.unstubAllGlobals());

async function renderChatShell({ phone, desktop }: { phone: boolean; desktop: boolean }) {
  const matchMedia = (query: string) => ({
    matches: query === "(width < 40rem)" ? phone : query.includes("min-width: 1024px") ? desktop : false,
    addEventListener() {},
    removeEventListener() {},
  });

  vi.stubGlobal("navigator", { userAgent: "Mozilla/5.0 DexWebTest" });
  vi.stubGlobal("matchMedia", matchMedia);
  vi.stubGlobal("window", {
    location: { origin: "https://local.dex.internal", host: "local.dex.internal", protocol: "https:" },
    matchMedia,
  });

  const root = createRootRoute({ component: Shell });
  const bot = createRoute({ getParentRoute: () => root, path: "/b/$botId", component: BotLayout });
  const main = createRoute({ getParentRoute: () => bot, path: "/", component: () => null });

  const router = createRouter({
    routeTree: root.addChildren([bot.addChildren([main])]),
    history: createMemoryHistory({ initialEntries: ["/b/default"] }),
  });

  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  client.setQueryData(listBotsOptions().queryKey, { bots });
  client.setQueryData(getBotOptions({ path: { botId: "default" } }).queryKey, fixtureBot);
  client.setQueryData(getSettingsOptions().queryKey, {
    providers: [],
    providerGroups: [],
    builtins: [],
    apis: {},
    quietHours: { start: "", end: "", timezone: "UTC" },
  });
  client.setQueryData(listRunnersOptions().queryKey, { runners: [] });
  client.setQueryData(getMainSessionOptions({ path: { botId: "default" } }).queryKey, mainSession);
  client.setQueryData(getSessionOptions({ path: { botId: "default", sessionId: 1 } }).queryKey, mainSession);
  await router.load();

  return renderToStaticMarkup(
    createElement(
      QueryClientProvider,
      { client },
      createElement(AppProvider, null, createElement(RouterProvider, { router })),
    ),
  );
}

async function renderBoardPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });

  const workPage: WorkPage = {
    needs: [],
    pinned: [],
    active: [],
    recent: [
      {
        root: {
          key: "session:default:12",
          botId: "default",
          updatedAt: 1_700_000_000_000,
          session: {
            id: 12,
            channel: "web",
            main: false,
            runnerEditable: false,
            cwd: "",
            title: "Standalone mobile session",
            createdAt: 1_700_000_000_000,
            updatedAt: 1_700_000_000_000,
            busy: false,
            settings: {},
          },
          results: [],
        },
        children: [
          {
            key: "session:coder:19",
            botId: "coder",
            updatedAt: 1_700_000_000_000,
            session: {
              id: 19,
              channel: "web",
              main: false,
              parentId: 12,
              runnerEditable: false,
              cwd: "",
              title: "Child verification run",
              createdAt: 1_700_000_000_000,
              updatedAt: 1_700_000_000_000,
              busy: false,
              settings: {},
            },
            results: [],
          },
        ],
      },
    ],
    unread: [],
    remaining: 0,
    attentionCount: 0,
  };

  client.setQueryData(listBotsOptions().queryKey, { bots });
  client.setQueryData(listTasksOptions({ query: { includeClosed: true } }).queryKey, { tasks: [] });
  client.setQueryData(listWorkSessionsOptions({ query: { limit: 5 } }).queryKey, workPage);

  const root = createRootRoute({
    component: () => (
      <QueryClientProvider client={client}>
        <AppProvider>
          <WorkProvider>
            <BoardPage />
          </WorkProvider>
        </AppProvider>
      </QueryClientProvider>
    ),
  });

  const router = createRouter({
    routeTree: root,
    history: createMemoryHistory({ initialEntries: ["/board"] }),
  });

  await router.load();

  return renderToStaticMarkup(<RouterProvider router={router} />);
}

async function renderBoardWithState({
  tasks,
  workPage,
  query = "",
  limit = 5,
}: {
  tasks: TaskSummary[];
  workPage: WorkPage;
  query?: string;
  limit?: number;
}) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const trimmed = query.trim();

  client.setQueryData(listBotsOptions().queryKey, { bots });
  client.setQueryData(listTasksOptions({ query: { includeClosed: true } }).queryKey, { tasks });
  client.setQueryData(
    listWorkSessionsOptions({
      query: {
        q: trimmed || undefined,
        limit: trimmed ? undefined : limit,
      },
    }).queryKey,
    workPage,
  );

  const workValue = {
    filter: { ...initialWork, query, limit },
    setFilter: () => {},
    scroll: { current: 0 },
    saveScroll: () => {},
    boardScroll: { current: { key: "", top: 0 } },
    saveBoardScroll: () => {},
    drawer: false,
    setDrawer: () => {},
    drawerReturn: null,
    setDrawerReturn: () => {},
    fullBoardReturn: null,
    setFullBoardReturn: () => {},
    searchExpanded: false,
    setSearchExpanded: () => {},
    searchRequest: 0,
    consumedSearchRef: { current: 0 },
    setSearchRequest: () => {},
  };

  const root = createRootRoute({
    component: () =>
      createElement(
        QueryClientProvider,
        { client },
        createElement(
          AppProvider,
          null,
          createElement(WorkContext.Provider, { value: workValue }, createElement(BoardPage)),
        ),
      ),
  });

  const router = createRouter({
    routeTree: root,
    history: createMemoryHistory({ initialEntries: ["/board"] }),
  });

  await router.load();

  return renderToStaticMarkup(<RouterProvider router={router} />);
}

describe("T-289 unified Chat header More entry and Board Sessions", () => {
  test.each([
    ["desktop", { phone: false, desktop: true }],
    ["narrow", { phone: false, desktop: false }],
    ["phone", { phone: true, desktop: false }],
  ])(
    "%s Chat header renders only one More trigger and no standalone Board or PanelRight button",
    async (_, viewport) => {
      const html = await renderChatShell(viewport);

      expect(html.match(/aria-label="More"/g)?.length ?? 0).toBe(1);
      expect(html).not.toContain('aria-label="Collapse Board"');
      expect(html).not.toContain('aria-label="Expand Board"');
      expect(html).not.toContain('aria-controls="chat-session-rail"');
    },
  );

  test("standalone Board page shows standalone Sessions alongside Tasks without nesting a Board trigger", async () => {
    const html = await renderBoardPage();

    expect(html).toContain('aria-label="Sessions"');
    expect(html).toContain("Standalone mobile session");
    expect(html).toContain('href="/b/default/s/12"');
    expect(html).not.toContain('aria-label="Collapse Board"');
    expect(html).not.toContain('aria-label="Expand Board"');
  });

  test("SessionRail drawer gives phone touch controls 44px targets and dedicated mobile filter row", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const view = workView(bots, undefined, 1_700_000_000_000);

    const rootRoute = createRootRoute({
      component: () => (
        <QueryClientProvider client={client}>
          <AppProvider>
            <WorkProvider>
              <SessionRail
                open
                drawer
                botId="default"
                bots={bots}
                view={view}
                now={1_700_000_000_000}
                loading={false}
                onRetry={() => {}}
                onNavigate={() => {}}
              />
            </WorkProvider>
          </AppProvider>
        </QueryClientProvider>
      ),
    });

    const router = createRouter({
      routeTree: rootRoute,
      history: createMemoryHistory({ initialEntries: ["/"] }),
    });

    await router.load();
    const html = renderToStaticMarkup(<RouterProvider router={router} />);

    expect(html).toContain(">Board</h2>");
    expect(html).toContain('aria-label="Close Board"');
    expect(html).toContain("max-sm:size-11");
  });

  test("Board keeps Show more reachable when 5 newer Tasks fill mixed Recent and omits misleading mixed remaining count", async () => {
    const recentTasks: TaskSummary[] = Array.from({ length: 5 }, (_, index) => ({
      id: `task-${index + 1}`,
      number: index + 1,
      key: `T-${index + 1}`,
      title: `Recent task ${index + 1}`,
      status: "ready",
      assigneeBotId: "default",
      revision: 1,
      blocked: false,
      blockerCount: 0,
      createdAt: 1_700_000_000_000 + index,
      updatedAt: 1_700_000_000_000 + index,
    }));

    const workPage: WorkPage = {
      needs: [],
      pinned: [],
      active: [],
      recent: recentTasks.map((task) => ({
        root: {
          key: `task:${task.key}`,
          botId: "default",
          updatedAt: task.updatedAt,
          task: {
            key: task.key,
            title: task.title,
            status: task.status,
            workState: task.workState,
            needsAttention: false,
          },
          results: [],
        },
        children: [],
      })),
      unread: [],
      remaining: 3,
      attentionCount: 0,
    };

    const html = await renderBoardWithState({ tasks: recentTasks, workPage });

    expect(html).toContain('aria-label="Sessions"');
    expect(html).toContain(">Show more<");
    expect(html).not.toContain("Show more · 3");
  });

  test("Board search matching a Task child session shows both the child session and its linked Task once", async () => {
    const linkedTask: TaskSummary = {
      id: "task-42",
      number: 42,
      key: "T-42",
      title: "Ship release pipeline",
      status: "in_progress",
      workState: "working",
      assigneeBotId: "default",
      revision: 1,
      blocked: false,
      blockerCount: 0,
      createdAt: 1_700_000_000_000,
      updatedAt: 1_700_000_000_000,
    };

    const workPage: WorkPage = {
      needs: [],
      pinned: [],
      active: [
        {
          root: {
            key: "task:T-42",
            botId: "default",
            updatedAt: 1_700_000_000_000,
            task: {
              key: linkedTask.key,
              title: linkedTask.title,
              status: linkedTask.status,
              workState: linkedTask.workState,
              needsAttention: false,
            },
            results: [],
          },
          children: [
            {
              key: "session:coder:19",
              botId: "coder",
              updatedAt: 1_700_000_000_000,
              session: {
                id: 19,
                channel: "web",
                main: false,
                parentId: 12,
                runnerEditable: false,
                cwd: "",
                title: "Child verification run",
                createdAt: 1_700_000_000_000,
                updatedAt: 1_700_000_000_000,
                busy: false,
                settings: {},
              },
              results: [],
            },
            {
              key: "session:coder:20",
              botId: "coder",
              updatedAt: 1_700_000_000_000,
              session: {
                id: 20,
                channel: "web",
                main: false,
                parentId: 12,
                runnerEditable: false,
                cwd: "",
                title: "Unrelated sibling session",
                createdAt: 1_700_000_000_000,
                updatedAt: 1_700_000_000_000,
                busy: false,
                settings: {},
              },
              results: [],
            },
          ],
        },
      ],
      recent: [],
      unread: [],
      remaining: 0,
      attentionCount: 0,
    };

    const html = await renderBoardWithState({
      tasks: [linkedTask],
      workPage,
      query: "Child verification run",
    });

    expect(html).not.toContain("No matching items.");
    expect(html).toContain("Ship release pipeline");
    expect(html.match(/Ship release pipeline/g)?.length ?? 0).toBe(1);
    expect(html).toContain("Child verification run");
    expect(html).toContain('href="/b/coder/s/19"');
    expect(html).toContain('href="/board/T-42"');
    expect(html).not.toContain("Unrelated sibling session");
  });
});
