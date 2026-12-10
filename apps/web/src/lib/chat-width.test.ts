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
import type { Bot } from "../api/generated/types.gen";
import { BotNavigation } from "../components/bot-navigation";
import { AppProvider } from "./app-state";
import { BotContext } from "./bot-scope";
import {
  applySavedChatWidth,
  chatWidthStorageKey,
  getChatWidth,
  listenNativeChatWidth,
  setChatWidth,
  toggleChatWidth,
} from "./chat-width";

function stubEnvironment(options?: { userAgent?: string; postMessage?: (json: string) => void }) {
  const store = new Map<string, string>();
  const dataset: Record<string, string | undefined> = {};
  const page = new EventTarget();

  vi.stubGlobal("localStorage", {
    getItem: (key: string) => store.get(key) ?? null,
    setItem: (key: string, value: string) => {
      store.set(key, value);
    },
    removeItem: (key: string) => {
      store.delete(key);
    },
  });

  vi.stubGlobal("document", {
    documentElement: { dataset },
  });

  vi.stubGlobal("navigator", {
    userAgent: options?.userAgent ?? "Mozilla/5.0",
  });

  vi.stubGlobal("window", {
    addEventListener: page.addEventListener.bind(page),
    removeEventListener: page.removeEventListener.bind(page),
    dispatchEvent: page.dispatchEvent.bind(page),
    webkit: options?.postMessage
      ? { messageHandlers: { dexHost: { postMessage: options.postMessage } } }
      : undefined,
  });

  return { store, dataset, page };
}

afterEach(() => vi.unstubAllGlobals());

test("chat width defaults to centered, toggles, persists, and syncs with native host", () => {
  const postMessage = vi.fn();

  const { store, dataset } = stubEnvironment({
    userAgent: "DexWorkspace/1 DexPlatform/macOS DexEmbedded/1",
    postMessage,
  });

  expect(getChatWidth()).toBe("centered");

  toggleChatWidth();
  expect(getChatWidth()).toBe("wide");
  expect(store.get(chatWidthStorageKey)).toBe("wide");
  expect(dataset.chatWidth).toBe("wide");
  expect(postMessage).toHaveBeenCalledWith(JSON.stringify({ op: "chatWidth", value: "wide" }));

  setChatWidth("centered");
  expect(getChatWidth()).toBe("centered");
  expect(store.get(chatWidthStorageKey)).toBe("centered");
  expect(dataset.chatWidth).toBeUndefined();
  expect(postMessage).toHaveBeenLastCalledWith(JSON.stringify({ op: "chatWidth", value: "centered" }));
});

test("applySavedChatWidth restores wide mode and ignores unknown stored values", () => {
  const { store, dataset } = stubEnvironment();

  store.set(chatWidthStorageKey, "wide");
  applySavedChatWidth();
  expect(dataset.chatWidth).toBe("wide");

  store.set(chatWidthStorageKey, "unexpected");
  applySavedChatWidth();
  expect(getChatWidth()).toBe("centered");
  expect(dataset.chatWidth).toBeUndefined();
});

test("listenNativeChatWidth applies valid native width updates without echoing back", () => {
  const postMessage = vi.fn();

  const { store, dataset, page } = stubEnvironment({
    userAgent: "DexWorkspace/1 DexPlatform/macOS DexEmbedded/1",
    postMessage,
  });

  const stop = listenNativeChatWidth();

  page.dispatchEvent(new CustomEvent("dex-native-chat-width", { detail: "wide" }));
  expect(getChatWidth()).toBe("wide");
  expect(store.get(chatWidthStorageKey)).toBe("wide");
  expect(dataset.chatWidth).toBe("wide");
  expect(postMessage).not.toHaveBeenCalled();

  page.dispatchEvent(new CustomEvent("dex-native-chat-width", { detail: "invalid" }));
  expect(getChatWidth()).toBe("wide");

  page.dispatchEvent(new CustomEvent("dex-native-chat-width", { detail: "centered" }));
  expect(getChatWidth()).toBe("centered");
  expect(dataset.chatWidth).toBeUndefined();

  stop();
});

test("BotNavigation shows the wide-screen reading width toggle only on chat views", async () => {
  const store = new Map<string, string>();

  vi.stubGlobal("localStorage", {
    getItem: (key: string) => store.get(key) ?? null,
    setItem: (key: string, value: string) => {
      store.set(key, value);
    },
    removeItem: (key: string) => {
      store.delete(key);
    },
  });

  const bot: Bot = {
    id: "default",
    name: "Dex",
    provider: "faux",
    modelId: "echo",
    thinkingLevel: "off",
    fallbackProvider: "",
    fallbackModelId: "",
    instructions: "",
    runnerId: "",
  };

  async function renderNav(showWidthToggle: boolean) {
    const root = createRootRoute({
      component: () => createElement(BotNavigation, { bot, sessionId: 1, showWidthToggle }),
    });

    const botRoute = createRoute({ getParentRoute: () => root, path: "/b/$botId", component: () => null });

    const router = createRouter({
      routeTree: root.addChildren([botRoute]),
      history: createMemoryHistory({ initialEntries: ["/b/default"] }),
    });

    await router.load();
    const client = new QueryClient();

    return renderToStaticMarkup(
      createElement(
        QueryClientProvider,
        { client },
        createElement(
          AppProvider,
          null,
          createElement(BotContext.Provider, { value: "default" }, createElement(RouterProvider, { router })),
        ),
      ),
    );
  }

  const hiddenHtml = await renderNav(false);
  expect(hiddenHtml).not.toContain("Use wide reading width");
  expect(hiddenHtml).not.toContain("Use centered reading width");

  const centeredHtml = await renderNav(true);
  expect(centeredHtml).toContain('aria-label="Use wide reading width"');
  expect(centeredHtml).toContain('aria-pressed="false"');
  expect(centeredHtml).toContain("hidden shrink-0 lg:inline-flex");

  store.set(chatWidthStorageKey, "wide");
  const wideHtml = await renderNav(true);
  expect(wideHtml).toContain('aria-label="Use centered reading width"');
  expect(wideHtml).toContain('aria-pressed="true"');
});
