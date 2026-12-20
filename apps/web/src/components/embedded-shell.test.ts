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
import { afterEach, expect, test, vi } from "vite-plus/test";
import {
  getBotOptions,
  getMainSessionOptions,
  getSessionOptions,
  getSettingsOptions,
  listBotsOptions,
  listModelsOptions,
  listRunnersOptions,
} from "../api/generated/@tanstack/react-query.gen";
import type { Bot, Session } from "../api/generated/types.gen";
import { AppProvider } from "../lib/app-state";
import { artifactPreviewKind } from "../lib/artifact-preview";
import { artifactLinkTarget, handoffNativeArtifactLink } from "../lib/native-host";
import { GeneralSettingsPage } from "../routes/general-settings";
import { BotLayout, buildEmbeddedDesktopMessage, buildEmbeddedTitleMessage } from "./bot-layout";
import { Shell } from "./shell";

const agent = "DexWorkspace/1 DexPlatform/macOS DexEmbedded/1";
const fixtureTitle = "Embedded Bot configuration";

afterEach(() => vi.unstubAllGlobals());

test.each(["/b/default", "/b/default/bot"])(
  "the embedded Bot pane renders %s without a second header",
  async (path) => {
    vi.stubGlobal("navigator", { userAgent: agent });
    const root = createRootRoute({ component: Shell });
    const bot = createRoute({ getParentRoute: () => root, path: "/b/$botId", component: BotLayout });
    const main = createRoute({ getParentRoute: () => bot, path: "/", component: () => null });

    const config = createRoute({
      getParentRoute: () => bot,
      path: "/bot",
      component: () => createElement("h1", null, fixtureTitle),
    });

    const router = createRouter({
      routeTree: root.addChildren([bot.addChildren([main, config])]),
      history: createMemoryHistory({ initialEntries: [path] }),
    });

    const client = new QueryClient();
    const botId = "default";

    const fixture: Bot = {
      id: botId,
      name: "Dex QA",
      provider: "faux",
      modelId: "echo",
      thinkingLevel: "off",
      fallbackProvider: "",
      fallbackModelId: "",
      instructions: "",
      workdir: { runnerId: "", path: "" },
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
    client.setQueryData(getBotOptions({ path: { botId } }).queryKey, fixture);
    client.setQueryData(getSettingsOptions().queryKey, {
      providers: [],
      builtins: [],
      apis: {},
      quietHours: { start: "", end: "", timezone: "UTC" },
    });
    client.setQueryData(getMainSessionOptions({ path: { botId } }).queryKey, session);
    client.setQueryData(getSessionOptions({ path: { botId, sessionId: 1 } }).queryKey, session);
    await router.load();

    const html = renderToStaticMarkup(
      createElement(
        QueryClientProvider,
        { client },
        createElement(AppProvider, null, createElement(RouterProvider, { router })),
      ),
    );

    expect(html).toContain(path.endsWith("/bot") ? fixtureTitle : "Message Dex QA");
    expect(html).toContain('<main id="main"');
    expect(html).not.toMatch(/<nav|<aside|dex-pane-titlebar|Open menu/);
  },
);

test("an embedded Markdown artifact link sends the Version or the decoded legacy file name to native Save", () => {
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

test("every embedded platform resolves the same Artifact link and preview kind", () => {
  const id = "01a25955-d110-74f3-b4b8-bd5bdfce5d6f";
  const href = `/api/artifacts/${id}/versions/2`;

  const results = ["macOS", "iOS", "Android"].map((platform) => {
    vi.stubGlobal("navigator", {
      userAgent: `DexWorkspace/1 DexPlatform/${platform} DexEmbedded/1`,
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
  "embedded %s General Settings renders Settings navigation, Appearance, and Workspace",
  async (platform) => {
    vi.stubGlobal("navigator", { userAgent: `DexWorkspace/1 DexPlatform/${platform} DexEmbedded/1` });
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
      workdir: { runnerId: "", path: "" },
    };

    client.setQueryData(getBotOptions({ path: { botId: "default" } }).queryKey, bot);
    client.setQueryData(getSettingsOptions().queryKey, {
      providers: [],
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

test("buildEmbeddedTitleMessage sends channel, automation, and parent metadata immediately and enriches parent fields once loaded", () => {
  const initial = buildEmbeddedTitleMessage("/b/coder/s/12", {
    main: false,
    title: "Child work",
    channel: "web",
    parentId: 5,
    parentBotId: "default",
    parentBotName: "Dex",
  });

  expect(initial).toEqual({
    op: "embeddedTitle",
    route: "/b/coder/s/12",
    title: "Child work",
    main: false,
    channel: "web",
    parentId: 5,
    parentBotId: "default",
    parentBotName: "Dex",
  });

  const enriched = buildEmbeddedTitleMessage(
    "/b/coder/s/12",
    {
      main: false,
      title: "Child work",
      channel: "web",
      parentId: 5,
      parentBotId: "default",
      parentBotName: "Dex",
    },
    { main: true, title: "" },
  );

  expect(enriched).toMatchObject({
    parentTitle: "",
    parentMain: true,
  });

  const auto = buildEmbeddedTitleMessage("/b/default/s/20", {
    main: false,
    title: "Daily check",
    channel: "automation",
    automationId: "daily",
    taskKey: "T-57",
    taskTitle: "ACL simplification",
  });

  expect(auto).toEqual({
    op: "embeddedTitle",
    route: "/b/default/s/20",
    title: "Daily check",
    main: false,
    channel: "automation",
    automationId: "daily",
    taskKey: "T-57",
    taskTitle: "ACL simplification",
  });
});

test("the Web header Remote desktop entry is icon-only with an accessible name and a 44px touch target", async () => {
  // Given a signed-in Web (non-embedded) chat whose Runner is the local host.
  vi.stubGlobal("navigator", { userAgent: "Mozilla/5.0 DexWebTest" });
  vi.stubGlobal("localStorage", { getItem: () => null, setItem: () => {}, removeItem: () => {} });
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
    workdir: { runnerId: "", path: "" },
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

  // Then the entry shows the Monitor icon alone: the Runner name and the
  // "Remote desktop" wording live only in aria-label/title, the open state
  // is reported, and the touch target is 44px (size-11) dropping to the
  // 32px pointer size at sm, like the neighbouring session actions.
  const labelAt = html.indexOf('aria-label="Remote desktop: Local"');
  expect(labelAt).toBeGreaterThanOrEqual(0);
  const buttonHtml = html.slice(html.lastIndexOf("<button", labelAt), html.indexOf("</button>", labelAt));
  expect(buttonHtml).toContain('title="Remote desktop: Local"');
  expect(buttonHtml).toContain('aria-pressed="false"');
  expect(buttonHtml).toContain("<svg");
  expect(buttonHtml).not.toMatch(/>\s*Local\s*<\//);
  expect(buttonHtml).not.toMatch(/>\s*Remote desktop[^<]*<\//);
  expect(buttonHtml).toMatch(/\bsize-11\b/);
  expect(buttonHtml).toContain("sm:size-8");
});

test("buildEmbeddedDesktopMessage mirrors the header toggle and clears stale runners", () => {
  expect(
    buildEmbeddedDesktopMessage("/b/default/s/12", { available: true, open: true, runnerName: "Netcup" }),
  ).toEqual({
    op: "embeddedDesktop",
    route: "/b/default/s/12",
    available: true,
    open: true,
    runnerName: "Netcup",
  });

  expect(
    buildEmbeddedDesktopMessage("/b/default", { available: false, open: true, runnerName: "Netcup" }),
  ).toEqual({
    op: "embeddedDesktop",
    route: "/b/default",
    available: false,
    open: false,
    runnerName: "",
  });
});

test.each([
  ["iOS DexMobileTabs/1", false],
  ["macOS", true],
  ["Android DexMobileTabs/1", true],
  ["unknown DexEmbedded/10", false],
] as const)("an old %s workspace shows only the upgrade notice", (platform, linked) => {
  vi.stubGlobal("navigator", { userAgent: "DexWorkspace/1 DexPlatform/" + platform });
  const html = renderToStaticMarkup(createElement(Shell));
  expect(html).toContain("This Dex app version is no longer supported. Update to v0.21.0 or later.");

  if (linked) expect(html).toContain('href="https://github.com/vaayne/dex/releases"');
  else expect(html).not.toContain("href=");
});
