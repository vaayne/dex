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
import { BotLayout } from "./bot-layout";
import { Shell } from "./shell";

const fixtureTitle = "Embedded Bot configuration";

afterEach(() => vi.unstubAllGlobals());

test("the embedded Bot pane renders its outlet without shell or timeline chrome", async () => {
  vi.stubGlobal("navigator", { userAgent: "DexWorkspace/1 DexPlatform/macOS DexEmbedded/1" });
  const root = createRootRoute({ component: Shell });
  const bot = createRoute({ getParentRoute: () => root, path: "/b/$botId", component: BotLayout });

  const config = createRoute({
    getParentRoute: () => bot,
    path: "/bot",
    component: () => createElement("h1", null, fixtureTitle),
  });

  const router = createRouter({
    routeTree: root.addChildren([bot.addChildren([config])]),
    history: createMemoryHistory({ initialEntries: ["/b/default/bot"] }),
  });

  await router.load();

  const html = renderToStaticMarkup(
    createElement(
      QueryClientProvider,
      { client: new QueryClient() },
      createElement(RouterProvider, { router }),
    ),
  );

  expect(html).toContain(fixtureTitle);
  expect(html).toContain('<main id="main"');
  expect(html).not.toMatch(/<nav|<aside|Open menu|Type a message|Main timeline/);
});
