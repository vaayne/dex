import { afterEach, expect, test, vi } from "vite-plus/test";
import {
  applySavedChatWidth,
  chatWidthStorageKey,
  getChatWidth,
  setChatWidth,
  toggleChatWidth,
} from "./chat-width";

function stubEnvironment() {
  const store = new Map<string, string>();
  const dataset: Record<string, string | undefined> = {};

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

  return { store, dataset };
}

afterEach(() => vi.unstubAllGlobals());

test("chat width defaults to centered, toggles, and persists", () => {
  const { store, dataset } = stubEnvironment();

  expect(getChatWidth()).toBe("centered");

  toggleChatWidth();
  expect(getChatWidth()).toBe("wide");
  expect(store.get(chatWidthStorageKey)).toBe("wide");
  expect(dataset.chatWidth).toBe("wide");

  setChatWidth("centered");
  expect(getChatWidth()).toBe("centered");
  expect(store.get(chatWidthStorageKey)).toBe("centered");
  expect(dataset.chatWidth).toBeUndefined();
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
