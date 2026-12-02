import { afterEach, expect, test, vi } from "vite-plus/test";
import {
  decodeNativeShare,
  nativeStatus,
  listenToNativeShell,
  type NativeShare,
  playHaptic,
  postNativeHost,
} from "./native-host";

function androidHost() {
  const messages: unknown[] = [];

  const page = Object.assign(new EventTarget(), {
    dexHost: {
      postMessage(token: string, data: string) {
        messages.push([token, JSON.parse(data)]);
      },
    },
  });

  vi.stubGlobal("window", page);
  vi.stubGlobal("navigator", { userAgent: "DexWorkspace/1 DexPlatform/Android" });

  return { page, messages };
}

afterEach(() => vi.unstubAllGlobals());

test("a shell waiting for authentication does not accept a share or send ready", () => {
  const { page, messages } = androidHost();
  const shares: NativeShare[] = [];

  Object.assign(page, { __dexHostToken: "token-first" });

  const handlers = {
    navigate: () => {},
    share: (draft: NativeShare) => shares.push(draft),
    hostReady: () => {},
  };

  const stop = listenToNativeShell(false, handlers);
  const share = () => page.dispatchEvent(new CustomEvent("dex-native-share", { detail: { text: "Link" } }));
  page.dispatchEvent(new Event("dex-host-ready"));
  share();
  expect(messages).toEqual([]);
  expect(shares).toEqual([]);
  stop?.();

  const signedIn = listenToNativeShell(true, handlers);
  share();
  signedIn?.();
  expect(shares).toEqual([{ text: "Link", files: [] }]);
  expect(messages).toEqual([
    ["token-first", { op: "unready" }],
    ["token-first", { op: "ready" }],
    ["token-first", { op: "unready" }],
  ]);
});

test("Android sends ready when the token arrives after the authenticated shell", () => {
  const { page, messages } = androidHost();
  const routes: string[] = [];

  const stop = listenToNativeShell(true, {
    navigate: (path) => routes.push(path),
    share: () => {},
    hostReady: () => {},
  });

  expect(messages).toEqual([]);
  Object.assign(page, { __dexHostToken: "shell-first" });
  page.dispatchEvent(new Event("dex-host-ready"));
  expect(messages).toEqual([["shell-first", { op: "ready" }]]);

  for (const detail of ["/b/default/s/41", "/board", "/boardwalk", "//other.test", "/b/../sign-in", null])
    page.dispatchEvent(new CustomEvent("dex-native-navigate", { detail }));
  stop?.();
  expect(routes).toEqual(["/b/default/s/41", "/board"]);
});

test("status waits for Board attention and picks a safe Session or Board route", () => {
  const busy = { id: 23, botId: "side-bot", busy: true, main: false, title: "Check build" };

  const question = {
    id: 1,
    botId: "default",
    busy: false,
    main: true,
    title: "Review",
    question: { id: "ask:1", text: "Review now?", options: [] },
  };

  expect(nativeStatus(undefined, 0)).toBeUndefined();
  expect(nativeStatus({ sessions: [question, busy] }, 1)).toEqual({
    op: "status",
    working: 1,
    attention: 1,
    title: "Check build",
    route: "/b/side-bot/s/23",
  });
  expect(nativeStatus({ sessions: [question] }, 1)?.route).toBe("/b/default");
  expect(nativeStatus({ sessions: [] }, 1)?.route).toBe("/board");
  expect(nativeStatus({ sessions: [{ ...busy, botId: ".." }] }, 0)?.route).toBe("/board");
  expect(nativeStatus({ sessions: [] }, 0)?.route).toBe("");
});

test("Android resends status when the page token arrives", () => {
  const { page, messages } = androidHost();
  const status = nativeStatus({ sessions: [] }, 2)!;

  const stop = listenToNativeShell(true, {
    navigate: () => {},
    share: () => {},
    hostReady: () => postNativeHost(status),
  });

  postNativeHost(status);
  expect(messages).toEqual([]);
  Object.assign(page, { __dexHostToken: "late-token" });
  page.dispatchEvent(new Event("dex-host-ready"));
  expect(messages).toEqual([
    ["late-token", { op: "ready" }],
    ["late-token", status],
  ]);
  stop?.();
});

test("Apple receives host operations and only mobile gets haptics", () => {
  const messages: unknown[] = [];
  vi.stubGlobal("window", {
    webkit: {
      messageHandlers: { dexHost: { postMessage: (data: string) => messages.push(JSON.parse(data)) } },
    },
  });
  vi.stubGlobal("navigator", { userAgent: "DexWorkspace/1 DexPlatform/macOS" });
  postNativeHost({ op: "badge", count: 3 });
  playHaptic("light");
  vi.stubGlobal("navigator", { userAgent: "DexWorkspace/1 DexPlatform/iOS" });
  playHaptic("success");
  vi.stubGlobal("navigator", { userAgent: "DexPlatform/iOS" });
  playHaptic("light");
  expect(messages).toEqual([
    { op: "badge", count: 3 },
    { op: "haptic", name: "success" },
  ]);
});

test("a share decodes files as browser attachments", async () => {
  const share = decodeNativeShare({
    text: "Notes",
    files: [{ name: "notes.txt", mime: "text/plain", data: "aGk=" }],
  });

  expect(share?.text).toBe("Notes");
  expect(share?.files[0]?.name).toBe("notes.txt");
  expect(share?.files[0]?.type).toBe("text/plain");
  expect(await share?.files[0]?.text()).toBe("hi");
  expect(decodeNativeShare({ text: 42 })).toBeNull();
});
