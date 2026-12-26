import { afterEach, expect, test, vi } from "vite-plus/test";
import { hasOpenOverlay } from "./keyboard";
import { hostCapabilities, supportsNativeOAuth } from "./native-host";
import { deepActiveElement, registerSurfaceRoot } from "./portal-container";
import { isNativeHostPath, isSurfacePath, resolveRoute } from "./routes-manifest";
import {
  createNativeSurfaceBridge,
  createShadowSurfaceBridge,
  parseSurfaceInboundEvent,
} from "./surface-bridge";

afterEach(() => {
  vi.unstubAllGlobals();
});

test("shared routes.json resolves canonical routes, ownership, and legacy redirects", () => {
  expect(resolveRoute("/")).toEqual({
    path: "/b/default",
    spec: expect.objectContaining({ id: "bot-main", owner: "surface" }),
    params: { botId: "default" },
  });

  expect(isSurfacePath("/board")).toBe(true);
  expect(isSurfacePath("/board?bot=alpha")).toBe(true);
  expect(isNativeHostPath("/board")).toBe(false);
  expect(isNativeHostPath("/settings")).toBe(true);
  expect(isNativeHostPath("/settings/general")).toBe(true);
  expect(isNativeHostPath("/bots")).toBe(true);

  expect(isSurfacePath("/b/default")).toBe(true);
  expect(isSurfacePath("/b/default/s/42")).toBe(true);
  expect(isSurfacePath("/board/T-12")).toBe(true);
  expect(isSurfacePath("/tasks/T-12")).toBe(true);
  expect(resolveRoute("/tasks/T-12")?.path).toBe("/board/T-12");
  expect(resolveRoute("/b/alpha/skills")?.path).toBe("/b/alpha/integrations?section=skills");
  expect(resolveRoute("/b/alpha/channels")?.path).toBe("/b/alpha/bot#channels");
  expect(resolveRoute("/b/alpha/artifacts?artifact=abc&version=2")?.path).toBe(
    "/artifacts?artifact=abc&version=2",
  );
  expect(resolveRoute("/settings/prompts")?.spec.owner).toBe("surface");

  expect(resolveRoute("//evil.example/board")).toBeNull();
  expect(resolveRoute("/b/default/s/0")).toBeNull();
  expect(resolveRoute("/b/default/s/not-a-number")).toBeNull();
});

test("DexShell/2 surface bridge parses and dispatches inbound events and rejects invalid paths", () => {
  const outbound: string[] = [];
  const seen: string[] = [];

  const bridge = createShadowSurfaceBridge((raw) => outbound.push(raw), {
    onNavigate: (path) => seen.push(`nav:${path}`),
    onAppearance: (value) => seen.push(`theme:${value}`),
    onChatWidth: (value) => seen.push(`width:${value}`),
    onCommand: (cmd) => seen.push(`cmd:${cmd}`),
    onBack: () => seen.push("back"),
  });

  expect(
    bridge.receiveRaw(JSON.stringify({ name: "dex-native-navigate", detail: "/b/alpha/bot#channels" })),
  ).toBe(true);
  expect(bridge.receiveRaw(JSON.stringify({ name: "dex-native-appearance", detail: "dark" }))).toBe(true);
  expect(bridge.receiveRaw(JSON.stringify({ name: "dex-native-chat-width", detail: "wide" }))).toBe(true);
  expect(bridge.receiveRaw(JSON.stringify({ name: "dex-native-command", detail: "search" }))).toBe(true);
  expect(bridge.receiveRaw(JSON.stringify({ name: "dex-native-command", detail: "toggle-desktop" }))).toBe(
    true,
  );
  expect(bridge.receiveRaw(JSON.stringify({ name: "dex-native-back", detail: true }))).toBe(true);
  expect(bridge.receiveRaw(JSON.stringify({ name: "dex-native-navigate", detail: "//evil.com" }))).toBe(
    false,
  );
  expect(parseSurfaceInboundEvent("not-json")).toBeNull();

  expect(seen).toEqual([
    "nav:/b/alpha/bot#channels",
    "theme:dark",
    "width:wide",
    "cmd:search",
    "cmd:toggle-desktop",
    "back",
  ]);

  bridge.emit({ op: "ready", embedded: true });
  bridge.emit({ op: "navigate", path: "/settings/general" });
  bridge.emit({ op: "shortcut", action: "escape" });
  bridge.emit({
    op: "botMeta",
    botId: "alpha",
    isChat: true,
    isMain: false,
    sessionId: 42,
    taskKey: "T-12",
    taskTitle: "Ship surface board",
    desktopAvailable: true,
    desktopOpen: false,
    desktopRunnerName: "Local",
    automationFailed: false,
    instructionsDirty: true,
  });
  expect(outbound.map((raw) => JSON.parse(raw))).toEqual([
    { op: "ready", embedded: true },
    { op: "navigate", path: "/settings/general" },
    { op: "shortcut", action: "escape" },
    {
      op: "botMeta",
      botId: "alpha",
      isChat: true,
      isMain: false,
      sessionId: 42,
      taskKey: "T-12",
      taskTitle: "Ship surface board",
      desktopAvailable: true,
      desktopOpen: false,
      desktopRunnerName: "Local",
      automationFailed: false,
      instructionsDirty: true,
    },
  ]);
});

test("hasOpenOverlay and deepActiveElement inspect registered Shadow DOM surface roots", () => {
  let menuMounted = false;

  const fakeSurfaceRoot = {
    querySelector: (selector: string): Element | null =>
      // SAFETY: querySelector return value is only checked for non-null in hasOpenOverlay.
      menuMounted && selector.includes('[role="menu"]') ? ({} as Element) : null,
  };

  vi.stubGlobal("document", {
    querySelector: () => null,
    activeElement: null,
  });

  const unregister = registerSurfaceRoot(fakeSurfaceRoot);

  try {
    expect(hasOpenOverlay()).toBe(false);
    menuMounted = true;
    expect(hasOpenOverlay()).toBe(true);
  } finally {
    unregister();
  }

  expect(hasOpenOverlay()).toBe(false);

  const leafButton = { tagName: "BUTTON" };
  const shadowHost = { shadowRoot: { activeElement: leafButton } };

  vi.stubGlobal("document", {
    querySelector: () => null,
    activeElement: shadowHost,
  });

  expect(deepActiveElement()).toBe(leafButton);
});

test("native surface bridge installs DexShell/2 host services and sends embedded ready", () => {
  const posted: string[] = [];
  const dataset: Record<string, string> = {};
  const styles = new Map<string, string>();

  const win = Object.assign(new EventTarget(), {
    webkit: {
      messageHandlers: {
        dexHost: {
          postMessage: (json: string) => posted.push(json),
        },
      },
    },
  });

  vi.stubGlobal("window", win);
  vi.stubGlobal("navigator", { userAgent: "DexWorkspace/1 DexPlatform/macOS DexShell/2" });
  vi.stubGlobal("document", {
    documentElement: {
      dataset,
      style: { setProperty: styles.set.bind(styles), removeProperty: styles.delete.bind(styles) },
    },
  });

  const seen: string[] = [];

  const bridge = createNativeSurfaceBridge({
    onNavigate: (path) => seen.push(`nav:${path}`),
    onAppearance: (value) => seen.push(`theme:${value}`),
    onChatWidth: (value) => seen.push(`width:${value}`),
    onCommand: (cmd) => seen.push(`cmd:${cmd}`),
  });

  try {
    expect(posted.map((raw) => JSON.parse(raw))).toEqual([{ op: "ready", embedded: true }]);

    win.dispatchEvent(new CustomEvent("dex-native-oauth", { detail: true }));
    expect(supportsNativeOAuth()).toBe(true);

    win.dispatchEvent(new CustomEvent("dex-native-window-focus", { detail: false }));
    expect(dataset.windowFocused).toBe("false");

    win.dispatchEvent(
      new CustomEvent("dex-native-geometry", {
        detail: {
          top: 0,
          right: 0,
          bottom: 0,
          left: 0,
          keyboard: 0,
          shell: "mac",
          navigation: "split",
          touch: false,
          dynamicType: 1,
          revealArtifact: true,
          sameDeviceDesktop: true,
          directDesktopExternal: false,
          htmlPreview: true,
          artifactViewer: true,
        },
      }),
    );
    expect(hostCapabilities().artifactViewer).toBe(true);

    win.dispatchEvent(new CustomEvent("dex-native-appearance", { detail: "dark" }));
    win.dispatchEvent(new CustomEvent("dex-native-chat-width", { detail: "wide" }));
    win.dispatchEvent(new CustomEvent("dex-native-command", { detail: "toggle-desktop" }));
    expect(seen).toEqual(["theme:dark", "width:wide", "cmd:toggle-desktop"]);
  } finally {
    bridge.dispose();
  }

  expect(supportsNativeOAuth()).toBe(false);
  expect(posted.map((raw) => JSON.parse(raw)).at(-1)).toEqual({ op: "unready" });
});
