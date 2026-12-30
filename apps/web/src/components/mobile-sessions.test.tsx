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
} from "../api/generated/@tanstack/react-query.gen";
import type { Session } from "../api/generated/types.gen";
import { AppProvider } from "../lib/app-state";
import type { WorkBot } from "../lib/session-rail";
import { workView } from "../lib/session-rail";
import { BoardPage } from "../routes/board";
import { BotLayout } from "./bot-layout";
import { Shell } from "./shell";
import { SessionRail } from "./session-rail";
import { WorkProvider } from "./work-state";

const fixtureBot: WorkBot = {
  id: "default",
  name: "Dex",
  provider: "faux",
  modelId: "echo",
  thinkingLevel: "off",
  fallbackProvider: "",
  fallbackModelId: "",
  instructions: "",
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

const childSession: Session = {
  ...mainSession,
  id: 12,
  parentId: 1,
  main: false,
  title: "Child session",
};

const taskSession: Session = {
  ...mainSession,
  id: 13,
  main: false,
  title: "Investigate mobile header layout with a very long session title that truncates cleanly",
  taskKey: "T-289",
  taskTitle: "Mobile header slimming",
};

beforeEach(() => {
  vi.stubGlobal("localStorage", { getItem: () => null, setItem: () => {}, removeItem: () => {} });
});

afterEach(() => vi.unstubAllGlobals());

async function renderChatShell({
  phone,
  desktop,
  entry = "/b/default",
}: {
  phone: boolean;
  desktop: boolean;
  entry?: string;
}) {
  const matchMedia = (query: string) => ({
    matches: query === "(width < 40rem)" ? phone : query.includes("min-width: 1024px") ? desktop : false,
    addEventListener() {},
    removeEventListener() {},
  });

  vi.stubGlobal("navigator", { userAgent: "Mozilla/5.0 DexWebTest" });
  vi.stubGlobal("matchMedia", matchMedia);
  vi.stubGlobal("window", {
    location: {
      origin: "https://local.dex.internal",
      host: "local.dex.internal",
      protocol: "https:",
    },
    matchMedia,
  });

  const root = createRootRoute({ component: Shell });
  const bot = createRoute({ getParentRoute: () => root, path: "/b/$botId", component: BotLayout });
  const main = createRoute({ getParentRoute: () => bot, path: "/", component: () => null });

  const session = createRoute({
    getParentRoute: () => bot,
    path: "/s/$sessionId",
    component: () => null,
  });

  const router = createRouter({
    routeTree: root.addChildren([bot.addChildren([main, session])]),
    history: createMemoryHistory({ initialEntries: [entry] }),
  });

  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });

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
  client.setQueryData(
    getSessionOptions({ path: { botId: "default", sessionId: 12 } }).queryKey,
    childSession,
  );
  client.setQueryData(getSessionOptions({ path: { botId: "default", sessionId: 13 } }).queryKey, taskSession);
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
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });

  client.setQueryData(listBotsOptions().queryKey, { bots });
  client.setQueryData(listTasksOptions({ query: { includeClosed: true } }).queryKey, { tasks: [] });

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

describe("T-289 minimal phone Chat header/menu, shared SessionRail, desktop parity, and Tasks-only /board", () => {
  test("desktop and narrow Chat headers keep main Board toggles with no More menu, while phone keeps a single More trigger", async () => {
    const desktopHtml = await renderChatShell({ phone: false, desktop: true });
    expect(desktopHtml).not.toContain('aria-label="More"');
    expect(desktopHtml).toContain('aria-controls="chat-session-rail"');

    const narrowHtml = await renderChatShell({ phone: false, desktop: false });
    expect(narrowHtml).not.toContain('aria-label="More"');
    expect(narrowHtml).toContain('aria-controls="chat-session-rail"');

    const phoneHtml = await renderChatShell({ phone: true, desktop: false });
    expect(phoneHtml.match(/aria-label="More"/g)?.length ?? 0).toBe(1);
    expect(phoneHtml).not.toContain('aria-label="Collapse Board"');
    expect(phoneHtml).not.toContain('aria-label="Expand Board"');
    expect(phoneHtml).not.toContain('aria-controls="chat-session-rail"');
  });

  test("phone Chat header stays single-line without Task bar or subtitles while desktop keeps Main link", async () => {
    const phoneHtml = await renderChatShell({ phone: true, desktop: false });

    const phoneHeader = phoneHtml.match(/<header[^>]*dex-chat-titlebar[^>]*>[\s\S]*?<\/header>/)?.[0] ?? "";

    expect(phoneHeader).toContain(">Dex</span>");
    expect(phoneHeader).not.toContain("Main chat");
    expect(phoneHeader).not.toContain('aria-label="Bot settings for Dex"');
    expect(phoneHeader).not.toContain('href="/b/default/bot"');

    const phoneChildHtml = await renderChatShell({
      phone: true,
      desktop: false,
      entry: "/b/default/s/12",
    });

    const phoneChildHeader =
      phoneChildHtml.match(/<header[^>]*dex-chat-titlebar[^>]*>[\s\S]*?<\/header>/)?.[0] ?? "";

    expect(phoneChildHeader).toContain(">Child session</span>");
    expect(phoneChildHeader).not.toContain("· Child session");
    expect(phoneChildHeader).not.toContain(">Dex</span>");

    const phoneTaskHtml = await renderChatShell({
      phone: true,
      desktop: false,
      entry: "/b/default/s/13",
    });

    const phoneTaskHeader =
      phoneTaskHtml.match(/<header[^>]*dex-chat-titlebar[^>]*>[\s\S]*?<\/header>/)?.[0] ?? "";

    expect(phoneTaskHtml).not.toContain("data-task-context-bar");
    expect(phoneTaskHtml).not.toContain("Open Task Timeline");
    expect(phoneTaskHeader).toContain(taskSession.title);
    expect(phoneTaskHeader).not.toContain("T-289");
    expect(phoneTaskHeader).not.toContain("Mobile header slimming");

    const desktopChildHtml = await renderChatShell({
      phone: false,
      desktop: true,
      entry: "/b/default/s/12",
    });

    expect(desktopChildHtml).toContain('title="Back to Dex Main"');
    expect(desktopChildHtml).toContain('href="/b/default"');
  });

  test.each(["default", "missing"])("TestUser desktop drawer for %s", async (botId) => {
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });

    const view = workView(bots, undefined, 1_700_000_000_000);

    const rootRoute = createRootRoute({
      component: () => (
        <QueryClientProvider client={client}>
          <AppProvider>
            <WorkProvider>
              <SessionRail
                chatBot={undefined}
                open
                drawer
                botId={botId}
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
    expect(html.match(/aria-label="Filter Board by Bot"/g)?.length ?? 0).toBe(0);
    const add = html.match(/<button[^>]*aria-label="New task or session"[^>]*>/)?.[0];
    expect(add).toBeDefined();
    expect(add?.includes(" disabled=")).toBe(botId === "missing");
    expect(html).not.toContain("data-session-rail-mobile-filter");
    expect(html).toContain("max-sm:size-11");
  });

  test("standalone Board page stays Tasks-only without an extra Sessions section", async () => {
    const html = await renderBoardPage();

    expect(html).toContain('aria-label="Search tasks"');
    expect(html).not.toContain('aria-label="Sessions"');
    expect(html).not.toContain('aria-label="Collapse Board"');
    expect(html).not.toContain('aria-label="Expand Board"');
  });
});
