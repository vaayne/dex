import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from "@tanstack/react-router";
import { afterEach, beforeEach, expect, test, vi } from "vite-plus/test";
import {
  getBotOptions,
  getMainSessionOptions,
  getSessionOptions,
  getSettingsOptions,
  getTaskOptions,
  listBotsOptions,
  listModelsOptions,
  listRunnersOptions,
} from "../api/generated/@tanstack/react-query.gen";
import type { Bot, Session } from "../api/generated/types.gen";
import { AppProvider } from "../lib/app-state";
import { artifactPreviewKind } from "../lib/artifact-preview";
import { artifactLinkTarget, handoffNativeArtifactLink } from "../lib/native-host";
import { GeneralSettingsPage } from "../routes/general-settings";
import { BotLayout } from "./bot-layout";
import { Shell } from "./shell";

const agent = "DexWorkspace/1 DexPlatform/macOS DexShell/2";

beforeEach(() => {
  vi.stubGlobal("localStorage", { getItem: () => null, setItem: () => {}, removeItem: () => {} });
  vi.stubGlobal("sessionStorage", { getItem: () => null, setItem: () => {}, removeItem: () => {} });
});

afterEach(() => vi.unstubAllGlobals());

test("a native Markdown artifact link sends the Version or the decoded legacy file name to native Save", () => {
  vi.stubGlobal("navigator", { userAgent: agent });
  const postMessage = vi.fn();
  vi.stubGlobal("window", { webkit: { messageHandlers: { dexHost: { postMessage } } } });
  expect(handoffNativeArtifactLink("/api/bots/default/artifacts/notes%20%231.txt")).toBe(true);
  expect(postMessage).toHaveBeenCalledWith(
    JSON.stringify({ op: "saveArtifact", botId: "default", name: "notes #1.txt" }),
  );
  const id = "01a25955-d110-74f3-b4b8-bd5bdfce5d6f";
  expect(handoffNativeArtifactLink(`/api/artifacts/${id}/versions/2`)).toBe(true);
  expect(postMessage).toHaveBeenCalledWith(
    JSON.stringify({ op: "saveArtifact", artifactId: id, version: 2 }),
  );
  expect(handoffNativeArtifactLink(`/api/artifacts/${id}/versions/0`)).toBe(false);
  expect(handoffNativeArtifactLink("/api/bots/default/artifacts/%2E%2E")).toBe(false);
  expect(handoffNativeArtifactLink("/api/bots/default/artifacts/other%2Fnotes.txt")).toBe(false);
  expect(handoffNativeArtifactLink("https://outside.test/api/bots/default/artifacts/notes.txt")).toBe(false);
  expect(postMessage).toHaveBeenCalledTimes(2);
});

test("every native platform resolves the same Artifact link and preview kind", () => {
  const id = "01a25955-d110-74f3-b4b8-bd5bdfce5d6f";
  const href = `/api/artifacts/${id}/versions/2`;

  const results = ["macOS", "iOS", "Android"].map((platform) => {
    vi.stubGlobal("navigator", {
      userAgent: `DexWorkspace/1 DexPlatform/${platform} DexShell/2`,
    });

    return {
      target: artifactLinkTarget(href),
      kinds: ["report.html", "notes.md", "shot.png", "form.pdf", "bundle.zip"].map((name) =>
        artifactPreviewKind(name, ""),
      ),
    };
  });

  expect(results[0]).toEqual({
    target: { kind: "version", artifactId: id, version: 2 },
    kinds: ["html", "markdown", "image", "pdf", undefined],
  });
  expect(results[1]).toEqual(results[0]);
  expect(results[2]).toEqual(results[0]);
});

test.each(["Android", "iOS"])(
  "native %s General Settings renders Settings navigation, Appearance, and Workspace",
  async (platform) => {
    vi.stubGlobal("navigator", { userAgent: `DexWorkspace/1 DexPlatform/${platform} DexShell/2` });
    vi.stubGlobal("window", {
      location: { origin: "https://local.dex.internal", host: "local.dex.internal", protocol: "https:" },
      matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
    });
    const root = createRootRoute({ component: Shell });

    const general = createRoute({
      getParentRoute: () => root,
      path: "/settings/general",
      component: GeneralSettingsPage,
    });

    const router = createRouter({
      routeTree: root.addChildren([general]),
      history: createMemoryHistory({ initialEntries: ["/settings/general"] }),
    });

    const client = new QueryClient();

    const bot: Bot = {
      id: "default",
      name: "Dex",
      provider: "faux",
      modelId: "echo",
      thinkingLevel: "off",
      fallbackProvider: "",
      fallbackModelId: "",
      instructions: "",
    };

    client.setQueryData(getBotOptions({ path: { botId: "default" } }).queryKey, bot);
    client.setQueryData(getSettingsOptions().queryKey, {
      providers: [],
      providerGroups: [],
      builtins: [],
      apis: {},
      quietHours: { start: "", end: "", timezone: "UTC" },
    });
    client.setQueryData(listModelsOptions().queryKey, { models: [] });
    client.setQueryData(listRunnersOptions().queryKey, { runners: [] });
    await router.load();

    const html = renderToStaticMarkup(
      createElement(
        QueryClientProvider,
        { client },
        createElement(AppProvider, null, createElement(RouterProvider, { router })),
      ),
    );

    expect(html).toContain('aria-label="Settings pages"');
    expect(html).toContain("Appearance");
    expect(html).toContain("Switch workspace");
    expect(html).toMatch(/hidden lg:block[\s\S]*Wide reading width/);
  },
);

test("the Web header is read-only and Board precedes the tools menu", async () => {
  // Given a signed-in browser chat with the Local Runner.
  const matchMedia = (query: string) => ({
    matches: query === "(min-width: 64rem)",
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

  const client = new QueryClient();

  const fixture: Bot = {
    id: "default",
    name: "Dex QA",
    provider: "faux",
    modelId: "echo",
    thinkingLevel: "off",
    fallbackProvider: "",
    fallbackModelId: "",
    instructions: "",
  };

  const session: Session = {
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

  client.setQueryData(listBotsOptions().queryKey, { bots: [fixture] });
  client.setQueryData(getBotOptions({ path: { botId: "default" } }).queryKey, fixture);
  client.setQueryData(getSettingsOptions().queryKey, {
    providers: [],
    providerGroups: [],
    builtins: [],
    apis: {},
    quietHours: { start: "", end: "", timezone: "UTC" },
  });
  client.setQueryData(getMainSessionOptions({ path: { botId: "default" } }).queryKey, session);
  client.setQueryData(getSessionOptions({ path: { botId: "default", sessionId: 1 } }).queryKey, session);
  await router.load();

  // When the header renders the session actions.
  const html = renderToStaticMarkup(
    createElement(
      QueryClientProvider,
      { client },
      createElement(AppProvider, null, createElement(RouterProvider, { router })),
    ),
  );

  // Then the title is static on desktop, Remote desktop renders directly when available,
  // no overflow ••• menu appears, and the sessions panel toggle sits at the trailing edge.
  expect(html).toContain("Main chat");
  expect(html).not.toContain('aria-label="Switch session: Dex QA, Main chat"');
  expect(html).not.toContain('aria-label="More"');
  expect(html).toContain('aria-controls="chat-session-rail"');
  expect(html).not.toContain('aria-label="New isolated session"');
  expect(html).not.toContain('aria-label="Session artifacts"');
  expect(html).toContain('aria-label="Remote desktop: Local"');
});

test("desktop task session header merges task key, status, and single title without a second bar", async () => {
  const matchMedia = (query: string) => ({
    matches: query === "(min-width: 64rem)",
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

  const sessionRoute = createRoute({
    getParentRoute: () => bot,
    path: "/s/$sessionId",
    component: () => null,
  });

  const router = createRouter({
    routeTree: root.addChildren([bot.addChildren([sessionRoute])]),
    history: createMemoryHistory({ initialEntries: ["/b/default/s/42"] }),
  });

  const client = new QueryClient();

  const fixture: Bot = {
    id: "default",
    name: "Dex",
    provider: "faux",
    modelId: "echo",
    thinkingLevel: "off",
    fallbackProvider: "",
    fallbackModelId: "",
    instructions: "",
  };

  const sameTitle = "修复 macOS 客户端左侧栏无法拖动调宽";

  const session: Session = {
    id: 42,
    channel: "web",
    main: false,
    runnerEditable: false,
    cwd: "",
    title: sameTitle,
    taskKey: "T-285",
    taskTitle: sameTitle,
    createdAt: 0,
    updatedAt: 0,
    busy: false,
    settings: {},
  };

  client.setQueryData(listBotsOptions().queryKey, { bots: [fixture] });
  client.setQueryData(getBotOptions({ path: { botId: "default" } }).queryKey, fixture);
  client.setQueryData(getSettingsOptions().queryKey, {
    providers: [],
    providerGroups: [],
    builtins: [],
    apis: {},
    quietHours: { start: "", end: "", timezone: "UTC" },
  });
  client.setQueryData(getSessionOptions({ path: { botId: "default", sessionId: 42 } }).queryKey, session);
  client.setQueryData(getTaskOptions({ path: { taskKey: "T-285" } }).queryKey, {
    task: {
      id: "task-285",
      number: 285,
      key: "T-285",
      title: sameTitle,
      status: "in_progress",
      blocked: false,
      blockerCount: 0,
      ownerBotId: "default",
      assigneeBotId: "default",
      responsibleSessionId: 42,
      createdAt: 0,
      updatedAt: 0,
      revision: 1,
    },
    entries: [],
    sessions: [],
    blockers: [],
    questions: [],
    links: [],
  });
  await router.load();

  const html = renderToStaticMarkup(
    createElement(
      QueryClientProvider,
      { client },
      createElement(AppProvider, null, createElement(RouterProvider, { router })),
    ),
  );

  expect(html).not.toContain("data-task-context-bar");
  expect(html).toContain('aria-label="T-285: Open Task Timeline"');
  expect(html).toContain('href="/board/T-285"');
  expect(html).toContain("In Progress");
  // The task title appears once in the header text (plus once in its title attribute), never in a second bar.
  expect(html.split(`>${sameTitle}<`).length - 1).toBe(1);
});

test.each([
  ["iOS DexMobileTabs/1", false],
  ["macOS", true],
  ["macOS DexEmbedded/1", true],
  ["iOS DexEmbedded/1", false],
  ["Android DexMobileTabs/1", true],
  ["unknown DexShell/20", false],
] as const)("an old %s workspace shows only the upgrade notice", (platform, linked) => {
  vi.stubGlobal("navigator", { userAgent: "DexWorkspace/1 DexPlatform/" + platform });
  const html = renderToStaticMarkup(createElement(Shell));
  expect(html).toContain("This Dex app version is no longer supported. Update the Dex app.");

  if (linked) expect(html).toContain('href="https://github.com/vaayne/dex/releases"');
  else expect(html).not.toContain("href=");
});

test.each(["macOS", "iOS", "Android"])(
  "native %s with legacy DexNativeNav/1 still renders the unified Web shell",
  async (platform) => {
    vi.stubGlobal("navigator", {
      userAgent: `DexWorkspace/1 DexPlatform/${platform} DexShell/2 DexNativeNav/1 DexPhoneChats/1`,
    });
    vi.stubGlobal("window", {
      location: { origin: "https://local.dex.internal", host: "local.dex.internal", protocol: "https:" },
      matchMedia: () => ({ matches: platform !== "macOS", addEventListener() {}, removeEventListener() {} }),
    });
    const root = createRootRoute({ component: Shell });
    const bots = createRoute({ getParentRoute: () => root, path: "/bots", component: () => null });

    const router = createRouter({
      routeTree: root.addChildren([bots]),
      history: createMemoryHistory({ initialEntries: ["/bots"] }),
    });

    const client = new QueryClient();
    await router.load();

    const html = renderToStaticMarkup(
      createElement(
        QueryClientProvider,
        { client },
        createElement(AppProvider, null, createElement(RouterProvider, { router })),
      ),
    );

    expect(html).not.toContain('data-native-nav="true"');
    expect(html).not.toContain('aria-label="Primary navigation"');
  },
);
