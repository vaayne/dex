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
} from "../api/generated/@tanstack/react-query.gen";
import type { Bot, Session } from "../api/generated/types.gen";
import { AppProvider } from "../lib/app-state";
import { handoffNativeArtifactLink } from "../lib/native-host";
import { BotLayout } from "./bot-layout";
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
      runnerId: "",
    };

    const session: Session = {
      id: 1,
      channel: "web",
      main: true,
      readOnly: false,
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
      localClis: [],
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
  expect(handoffNativeArtifactLink(`/api/bots/default/artifacts/${id}/versions/2`)).toBe(true);
  expect(postMessage).toHaveBeenCalledWith(
    JSON.stringify({ op: "saveArtifact", botId: "default", artifactId: id, version: 2 }),
  );
  expect(handoffNativeArtifactLink(`/api/bots/default/artifacts/${id}/versions/0`)).toBe(false);
  expect(handoffNativeArtifactLink("/api/bots/default/artifacts/%2E%2E")).toBe(false);
  expect(handoffNativeArtifactLink("/api/bots/default/artifacts/other%2Fnotes.txt")).toBe(false);
  expect(handoffNativeArtifactLink("https://outside.test/api/bots/default/artifacts/notes.txt")).toBe(false);
  expect(postMessage).toHaveBeenCalledTimes(2);
});
