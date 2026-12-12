import { afterEach, expect, test, vi } from "vite-plus/test";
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
