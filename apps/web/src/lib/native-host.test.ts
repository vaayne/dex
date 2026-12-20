import { afterEach, expect, test, vi } from "vite-plus/test";
import { syncSavedNativeAppearance } from "../components/theme";
import {
  checkNativeAppUpdates,
  hostCapabilities,
  closeTopNativeOverlay,
  decodeNativeAppInfo,
  mobileParentRoute,
  mobileTabRoutes,
  supportsNativeMobileTabs,
  decodeNativeShare,
  documentInBackground,
  nativeStatus,
  handoffNativeRoute,
  isEmbeddedNativeMobile,
  isEmbeddedNativeWeb,
  isLocalNativeWorkspace,
  isNativeOwnedRoute,
  isSameDeviceDesktop,
  nativeDeviceHostname,
  listenToEmbeddedShell,
  listenToNativeShell,
  runNativeMcpOAuth,
  supportsNativeOAuth,
  artifactLinkTarget,
  type NativeCommand,
  type NativeShare,
  playHaptic,
  postNativeHost,
  registerNativeBackOverlay,
  useNativeAppInfo,
} from "./native-host";
import fixture from "../../../../docs/fixtures/host-bridge.json";

function androidHost(userAgent = "DexWorkspace/1 DexPlatform/Android DexMobileTabs/1") {
  const messages: unknown[] = [];

  const page = Object.assign(new EventTarget(), {
    dexHost: {
      postMessage(token: string, data: string) {
        messages.push([token, JSON.parse(data)]);
      },
    },
  });

  vi.stubGlobal("window", page);
  vi.stubGlobal("navigator", { userAgent });

  return { page, messages };
}

test.each([
  ["", 390, "web", "drawer"],
  ["", 1440, "web", "split"],
  ["iOS", 390, "iphone", "tabs"],
  ["iOS", 820, "ipad", "split"],
  ["Android", 390, "androidPhone", "tabs"],
  ["Android", 820, "androidTablet", "split"],
  ["macOS", 820, "mac", "rail"],
  ["macOS", 1440, "mac", "split"],
] as const)("reads the initial capabilities for %s at %i", (platform, width, shell, navigation) => {
  androidHost(platform ? `DexWorkspace/1 DexEmbedded/1 DexPlatform/${platform}` : "Mozilla/5.0");
  vi.stubGlobal("innerWidth", width);
  vi.stubGlobal("innerHeight", 900);
  vi.stubGlobal("location", new URL("dex-local://workspace/"));
  expect(hostCapabilities()).toMatchObject({
    shell,
    navigation,
    touch: platform === "iOS" || platform === "Android",
    revealArtifact: platform === "macOS",
    sameDeviceDesktop: platform === "macOS",
    directDesktopExternal: platform === "Android",
    htmlPreview: false,
    artifactViewer: false,
  });
});

test.each([
  ["iphone", "tabs"],
  ["ipad", "split"],
  ["androidPhone", "tabs"],
  ["androidTablet", "split"],
  ["mac", "rail"],
] as const)("the %s event replaces UA features until the next handshake", (shell, navigation) => {
  const { page } = androidHost("DexWorkspace/1 DexEmbedded/1 DexPlatform/macOS DexHtmlPreview/1");
  const styles = new Map<string, string>();
  vi.stubGlobal("document", {
    documentElement: {
      style: { setProperty: styles.set.bind(styles), removeProperty: styles.delete.bind(styles) },
    },
  });
  const stop = listenToEmbeddedShell(() => {});

  const detail = {
    ...fixture.hostToWeb["dex-native-geometry"],
    shell,
    navigation,
    touch: shell !== "mac",
    htmlPreview: false,
    directDesktopExternal: shell.startsWith("android"),
  };

  const emit = (value: Partial<typeof detail>) =>
    page.dispatchEvent(new CustomEvent("dex-native-geometry", { detail: value }));

  try {
    emit({ top: 10, right: 0, bottom: 0, left: 0, keyboard: 0 });
    expect(styles.get("--dex-native-safe-area-top")).toBe("10px");
    page.dispatchEvent(new Event("dex-host-ready"));
    expect(styles.size).toBe(0);
    expect(hostCapabilities().htmlPreview).toBe(true);
    emit(detail);
    expect(hostCapabilities()).toMatchObject({ shell, navigation, htmlPreview: false, artifactViewer: true });
    emit({ ...detail, keyboard: 280, dynamicType: 1.5, artifactViewer: false });
    page.dispatchEvent(
      new CustomEvent("dex-native-geometry", { detail: { ...detail, revealArtifact: "false" } }),
    );
    expect(hostCapabilities()).toMatchObject({
      keyboardHeight: 280,
      dynamicType: 1.5,
      artifactViewer: false,
    });
    page.dispatchEvent(new Event("dex-host-ready"));
    expect(hostCapabilities().htmlPreview).toBe(true);
    emit(detail);
  } finally {
    stop();
  }

  expect(hostCapabilities().htmlPreview).toBe(true);
  expect(styles.size).toBe(0);
});

test("the embedded agent requires both capability tokens", () => {
  expect(isEmbeddedNativeWeb("DexWorkspace/1 DexPlatform/iOS DexEmbedded/1")).toBe(true);
  expect(isEmbeddedNativeWeb("DexEmbedded/1")).toBe(false);
  expect(isEmbeddedNativeWeb("DexWorkspace/1 DexEmbedded/10")).toBe(false);
});

test.each([
  ["DexWorkspace/1 DexEmbedded/1 DexPlatform/macOS DexHtmlPreview/1", true, false],
  ["DexWorkspace/1 DexEmbedded/1 DexPlatform/iOS", false, false],
  ["DexWorkspace/1 DexEmbedded/1 DexPlatform/Android DexHtmlPreview/1 DexArtifactViewer/1", false, true],
  ["DexWorkspace/1 DexPlatform/macOS DexHtmlPreview/1 DexArtifactViewer/1", false, false],
])("only supported embedded hosts get interactive HTML surfaces: %s", (agent, inline, viewer) => {
  androidHost(agent);
  expect(hostCapabilities()).toMatchObject({ htmlPreview: inline, artifactViewer: viewer });
});

test.each([
  ["/bots", true],
  ["/b/default", false],
  ["/b/default/s/9223372036854775807", false],
  ["/b/default/s/9223372036854775808", false],
  ["/b/default/s/0", false],
  ["/b/default/sessions", true],
  ["/b/default/channels", false],
  ["/board", false],
  ["/board/T-27", false],
  ["/settings", true],
  ["/settings/providers", false],
])("matches native ownership for %s", (path, owned) => {
  expect(isNativeOwnedRoute(path)).toBe(owned);
});

test.each([
  ["DexWorkspace/1 DexPlatform/iOS DexEmbedded/1", false],
  ["DexWorkspace/1 DexPlatform/Android DexEmbedded/1", false],
  ["DexWorkspace/1 DexPlatform/macOS DexEmbedded/1", true],
  ["DexWorkspace/1 DexPlatform/iOS DexMobileTabs/1", true],
])("a mobile embedded pane renders the Settings index itself: %s", (userAgent, owned) => {
  expect(isNativeOwnedRoute("/settings", userAgent)).toBe(owned);
  expect(isNativeOwnedRoute("/settings/general", userAgent)).toBe(false);
  expect(isNativeOwnedRoute("/bots", userAgent)).toBe(true);
});

test.each([
  ["DexWorkspace/1 DexPlatform/iOS DexEmbedded/1", true],
  ["DexWorkspace/1 DexPlatform/Android DexEmbedded/1", true],
  ["DexWorkspace/1 DexPlatform/macOS DexEmbedded/1", false],
  ["DexWorkspace/1 DexPlatform/iOS DexMobileTabs/1", false],
])("detects a mobile embedded pane in %s", (userAgent, embeddedMobile) => {
  expect(isEmbeddedNativeMobile(userAgent)).toBe(embeddedMobile);
});

test("a mobile embedded pane does not hand the Settings index back to the native shell", () => {
  const { messages, page } = androidHost("DexWorkspace/1 DexPlatform/iOS DexEmbedded/1");

  Object.assign(page, { __dexHostToken: "embedded-page" });

  try {
    expect(handoffNativeRoute("/settings", "/settings")).toBe(false);
    expect(handoffNativeRoute("/b/default/sessions", "/b/default/sessions")).toBe(true);
    expect(messages).toEqual([["embedded-page", { op: "openNativeRoute", route: "/b/default/sessions" }]]);
  } finally {
    vi.unstubAllGlobals();
  }
});

test("an embedded pane keeps its query and hands native destinations to the host", () => {
  const { messages, page } = androidHost("DexWorkspace/1 DexPlatform/Android DexEmbedded/1");
  const navigated: string[] = [];
  const shares: Array<string | undefined> = [];
  let backs = 0;

  const stop = listenToEmbeddedShell((href) => navigated.push(href), {
    onShare: (share) => shares.push(share.botId),
    onBack: () => {
      backs++;
    },
  });

  try {
    Object.assign(page, { __dexHostToken: "embedded-page" });
    page.dispatchEvent(new Event("dex-host-ready"));
    page.dispatchEvent(new CustomEvent("dex-native-navigate", { detail: "/integrations?section=skills" }));
    page.dispatchEvent(new CustomEvent("dex-native-navigate", { detail: "//outside.test" }));
    expect(navigated).toEqual(["/integrations?section=skills"]);
    expect(handoffNativeRoute("/b/default/sessions", "/b/default/sessions")).toBe(true);
    expect(handoffNativeRoute("/board", "/board?bot=default")).toBe(false);
    page.dispatchEvent(
      new CustomEvent("dex-native-share", { detail: { text: "Notes", botId: "researcher" } }),
    );
    page.dispatchEvent(new CustomEvent("dex-native-back"));
    expect(shares).toEqual(["researcher"]);
    expect(backs).toBe(1);
    expect(messages).toEqual([
      ["embedded-page", { op: "ready", embedded: true }],
      ["embedded-page", { op: "openNativeRoute", route: "/b/default/sessions" }],
    ]);
  } finally {
    stop();
  }
});

const mobileHandlers = {
  mobileTabs: () => {},
  mobileTab: () => {},
  mobileBack: () => {},
};

afterEach(() => vi.unstubAllGlobals());

test("a shell waiting for authentication does not accept a share or send ready", () => {
  const { page, messages } = androidHost();
  const shares: NativeShare[] = [];

  Object.assign(page, { __dexHostToken: "token-first" });

  const handlers = {
    ...mobileHandlers,
    navigate: () => {},
    share: (draft: NativeShare) => shares.push(draft),
    command: () => {},
    commandHost: () => {},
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
    ["token-first", { op: "ready", commands: true, chrome: false, mobileTabs: true }],
    ["token-first", { op: "unready" }],
  ]);
});

test("only an authenticated native shell can open MCP OAuth and receive its result", async () => {
  const { page, messages } = androidHost();

  Object.assign(page, { __dexHostToken: "oauth-page" });

  const handlers = {
    ...mobileHandlers,
    navigate: () => {},
    share: () => {},
    command: () => {},
    commandHost: () => {},
    hostReady: () => {},
  };

  const notify = (detail: boolean | string) =>
    page.dispatchEvent(new CustomEvent("dex-native-oauth", { detail }));

  const signingIn = listenToNativeShell(false, handlers);

  try {
    notify(true);
    expect(supportsNativeOAuth()).toBe(false);
  } finally {
    signingIn?.();
  }

  let stop = listenToNativeShell(true, handlers);

  try {
    expect(supportsNativeOAuth()).toBe(false);
    notify("true");
    expect(supportsNativeOAuth()).toBe(false);
    notify(true);
    expect(supportsNativeOAuth()).toBe(true);

    const url = "https://dex.example/mcp/oauth/start?ticket=one";
    const outcomes = [{ status: "ok" }, { status: "cancelled" }, { status: "error", error: "Try again." }];

    const deliver = (detail: { nonce: string; status: string; error?: string }) =>
      page.dispatchEvent(new CustomEvent("dex-native-oauth-result", { detail }));

    const sessions = outcomes.map(({ status }) => {
      const pending = runNativeMcpOAuth(url, status);

      expect(messages.at(-1)).toEqual(["oauth-page", { op: "mcpOAuth", url, nonce: status }]);

      return pending;
    });

    deliver({ nonce: "wrong", status: "error", error: "Different session" });

    for (const outcome of outcomes.toReversed()) deliver({ nonce: outcome.status, ...outcome });

    await expect(Promise.all(sessions)).resolves.toEqual(outcomes);

    const pending = runNativeMcpOAuth(url, "shutdown");

    stop?.();
    stop = undefined;
    expect(supportsNativeOAuth()).toBe(false);
    await expect(pending).resolves.toEqual({ status: "cancelled" });
  } finally {
    stop?.();
  }
});

test("a macOS native workspace knows its own hostname for desktop same-device checks", () => {
  const mac = "DexWorkspace/1 DexPlatform/macOS DexEmbedded/1 DexDeviceMachine/MacBook-Pro.local";
  expect(nativeDeviceHostname(mac)).toBe("MacBook-Pro.local");
  expect(nativeDeviceHostname("DexWorkspace/1 DexPlatform/iOS DexMobileTabs/1")).toBe("");
  expect(nativeDeviceHostname("Mozilla/5.0 Browser")).toBe("");
  // Given the Viewer runs in the macOS native workspace on the Runner machine itself.
  expect(isSameDeviceDesktop(mac, "macbook-pro.local")).toBe(true);
  expect(isSameDeviceDesktop(mac, "MacBook-Pro.local.")).toBe(true);
  // A different Runner machine, an unknown Runner hostname, and non-macOS viewers are cross-device.
  expect(isSameDeviceDesktop(mac, "Mac-Mini.local")).toBe(false);
  expect(isSameDeviceDesktop(mac, "")).toBe(false);
  expect(isSameDeviceDesktop(mac, undefined)).toBe(false);
  expect(
    isSameDeviceDesktop(
      "DexWorkspace/1 DexPlatform/iOS DexDeviceMachine/MacBook-Pro.local",
      "MacBook-Pro.local",
    ),
  ).toBe(false);
  expect(isSameDeviceDesktop("Mozilla/5.0 Browser", "MacBook-Pro.local")).toBe(false);
});

test("only native pages on the local workspace origins use local OAuth", () => {
  expect(isLocalNativeWorkspace("https://local.dex.internal", "DexWorkspace/1 DexPlatform/Android")).toBe(
    true,
  );
  expect(isLocalNativeWorkspace("dex-local://workspace", "DexWorkspace/1 DexPlatform/iOS")).toBe(true);
  expect(isLocalNativeWorkspace("https://local.dex.internal", "Browser")).toBe(false);
  expect(isLocalNativeWorkspace("https://dex.example", "DexWorkspace/1 DexPlatform/macOS")).toBe(false);
  vi.stubGlobal("location", new URL("dex-local://workspace/integrations"));
  expect(isLocalNativeWorkspace(undefined, "DexWorkspace/1 DexPlatform/macOS")).toBe(true);
});

test.each([
  ["DexWorkspace/1 DexPlatform/Android DexMobileTabs/1", true],
  ["DexWorkspace/1 DexPlatform/iOS DexMobileTabs/1", true],
  ["DexWorkspace/1 DexPlatform/macOS DexMobileTabs/1", false],
  ["DexWorkspace/1 DexPlatform/Android", false],
  ["DexWorkspace/1 DexPlatform/iOS DexMobileTabs/10", false],
  ["DexPlatform/iOS DexMobileTabs/1", false],
])("detects four-tab support in %s", (userAgent, supported) => {
  expect(supportsNativeMobileTabs(userAgent)).toBe(supported);
});

test("the native Settings tab opens its index", () => {
  expect(mobileTabRoutes.settings).toBe("/settings");
});

test.each([
  ["/bots", null],
  ["/board", null],
  ["/integrations", null],
  ["/settings", null],
  ["/settings/general", { to: "/settings", label: "Settings" }],
  ["/settings/about", { to: "/settings", label: "Settings" }],
  ["/b/default", { to: "/bots", label: "Bots" }],
  ["/b/default/s/17/", { to: "/b/default", label: "Chat" }],
  ["/b/default/bot", { to: "/b/default", label: "Chat" }],
  ["/b/default/integrations", { to: "/b/default/bot", label: "Bot settings" }],
  ["/b/default/secrets", { to: "/b/default/bot", label: "Bot settings" }],
  ["/b/default/channels/telegram", { to: "/b/default/bot", label: "Bot settings" }],
  ["/b/default/automations/daily", { to: "/b/default/automations", label: "Automations" }],
  ["/board/DEX-17", { to: "/board", label: "Board" }],
  ["/settings/providers", { to: "/settings", label: "Settings" }],
])("uses the same mobile Back destination from %s", (path, parent) => {
  expect(mobileParentRoute(path)).toEqual(parent);
});

test("Android sends ready when the token arrives after the authenticated shell", () => {
  const { page, messages } = androidHost();
  const routes: string[] = [];

  const stop = listenToNativeShell(true, {
    ...mobileHandlers,
    navigate: (path) => routes.push(path),
    share: () => {},
    command: () => {},
    commandHost: () => {},
    hostReady: () => {},
  });

  expect(messages).toEqual([]);
  Object.assign(page, { __dexHostToken: "shell-first" });
  page.dispatchEvent(new Event("dex-host-ready"));
  expect(messages).toEqual([
    ["shell-first", { op: "ready", commands: true, chrome: false, mobileTabs: true }],
  ]);

  for (const detail of ["/b/default/s/41", "/board", "/boardwalk", "//other.test", "/b/../sign-in", null])
    page.dispatchEvent(new CustomEvent("dex-native-navigate", { detail }));
  stop?.();
  expect(routes).toEqual(["/b/default/s/41", "/board"]);
});

test("only the ready native Shell accepts menu commands and releases shortcut ownership on cleanup", () => {
  const { page } = androidHost();
  vi.stubGlobal("navigator", { userAgent: "DexWorkspace/1 DexPlatform/macOS" });

  const commands: NativeCommand[] = [];
  const ownership: boolean[] = [];
  const routes: string[] = [];
  const root = { dataset: {}, classList: { toggle: () => {} }, style: { removeProperty: () => {} } };

  vi.stubGlobal("document", { documentElement: root, hasFocus: () => true, hidden: false });

  const handlers = {
    ...mobileHandlers,
    navigate: (path: string) => routes.push(path),
    share: () => {},
    command: (command: NativeCommand) => commands.push(command),
    commandHost: (ownsSearch: boolean) => ownership.push(ownsSearch),
    hostReady: () => {},
  };

  const send = (name: string, detail: string | boolean) =>
    page.dispatchEvent(new CustomEvent(name, { detail }));

  const signingIn = listenToNativeShell(false, handlers);

  send("dex-native-command", "settings");
  send("dex-native-command-host", true);
  send("dex-native-window-focus", false);
  expect(root.dataset).toEqual({});
  expect(documentInBackground()).toBe(false);
  expect(commands).toEqual([]);
  expect(ownership).toEqual([]);
  signingIn?.();

  const ready = listenToNativeShell(true, handlers);

  send("dex-native-command-host", "true");
  expect(ownership).not.toContain(true);
  send("dex-native-command-host", true);
  send("dex-native-window-focus", false);
  expect(documentInBackground()).toBe(true);

  for (const command of ["settings", "board", "search", "toggleSidebar", "/settings/general"])
    send("dex-native-command", command);

  send("dex-native-navigate", "/settings/general");
  ready?.();
  send("dex-native-command", "board");
  send("dex-native-window-focus", false);
  expect(root.dataset).toEqual({});
  expect(documentInBackground()).toBe(false);
  expect(commands).toEqual(["settings", "board", "search", "toggleSidebar"]);
  expect(routes).toEqual([]);
  expect(ownership.slice(-2)).toEqual([true, false]);
});

test("status waits for Board attention and picks a safe Session or Board route", () => {
  const busy = {
    id: 23,
    botId: "side-bot",
    busy: true,
    main: false,
    title: "Check build",
    state: "running",
  } as const;

  const question = {
    id: 1,
    botId: "default",
    busy: false,
    main: true,
    title: "Review",
    state: "attention" as const,
    question: { id: "ask:1", text: "Review now?", options: [] },
  };

  expect(nativeStatus(undefined, 0)).toBeUndefined();
  expect(nativeStatus({ sessions: [question, busy] }, 1)).toEqual({
    op: "status",
    working: 1,
    attention: 1,
    title: "Review",
    route: "/b/default",
  });
  expect(nativeStatus({ sessions: [question] }, 1)?.route).toBe("/b/default");
  expect(nativeStatus({ sessions: [{ ...busy, state: "attention", busy: false }] }, 1)?.route).toBe(
    "/b/side-bot/s/23",
  );
  expect(nativeStatus({ sessions: [] }, 1)?.route).toBe("/board");
  expect(nativeStatus({ sessions: [{ ...busy, botId: ".." }] }, 0)?.route).toBe("/board");
  expect(nativeStatus({ sessions: [] }, 0)?.route).toBe("");
});

test("the ready mobile Shell takes validated tab and Back events and clears native tab styles on cleanup", () => {
  const { page } = androidHost();
  const events: Array<string | boolean> = [];
  const classes = new Set<string>();
  const styles = new Map<string, string>();

  vi.stubGlobal("document", {
    documentElement: {
      dataset: {},
      classList: {
        toggle: (name: string, active: boolean) => (active ? classes.add(name) : classes.delete(name)),
      },
      style: { setProperty: styles.set.bind(styles), removeProperty: styles.delete.bind(styles) },
    },
  });

  const handlers = {
    navigate: () => {},
    share: () => {},
    command: () => {},
    commandHost: () => {},
    mobileTabs: (active: boolean) => events.push(active),
    mobileTab: (tab: string) => events.push(tab),
    mobileBack: () => events.push("back"),
    hostReady: () => {},
  };

  const send = (name: string, detail: string | boolean) =>
    page.dispatchEvent(new CustomEvent(`dex-native-${name}`, { detail }));

  const geometry = () =>
    page.dispatchEvent(
      new CustomEvent("dex-native-geometry", {
        detail: { top: 0, right: 24, bottom: 0, left: 0, keyboard: 300 },
      }),
    );

  const signingIn = listenToNativeShell(false, handlers);

  geometry();
  expect(styles.size).toBe(0);
  send("mobile-tabs", true);
  send("tab", "chat");
  send("back", true);
  expect(events).toEqual([]);
  signingIn?.();

  vi.stubGlobal("navigator", { userAgent: "DexWorkspace/1 DexPlatform/macOS" });
  const desktop = listenToNativeShell(true, handlers);
  send("mobile-tabs", true);
  send("tab", "settings");
  send("back", true);
  expect(events).toEqual([]);
  desktop?.();

  vi.stubGlobal("navigator", { userAgent: "DexWorkspace/1 DexPlatform/Android" });
  const legacy = listenToNativeShell(true, handlers);
  send("mobile-tabs", true);
  send("tab", "bots");
  send("back", true);
  expect(events).toEqual([]);
  legacy?.();

  vi.stubGlobal("navigator", { userAgent: "DexWorkspace/1 DexPlatform/Android DexMobileTabs/1" });
  const ready = listenToNativeShell(true, handlers);
  send("mobile-tabs", "true");
  send("tab", "none");
  send("back", false);
  expect(events).toEqual([]);
  send("mobile-tabs", true);
  expect(classes.has("dex-mobile-tabs")).toBe(true);
  geometry();
  expect(styles.get("--dex-native-keyboard-height")).toBe("300px");
  page.dispatchEvent(new Event("dex-host-ready"));
  expect(styles.size).toBe(0);
  geometry();
  expect(styles.get("--dex-native-safe-area-right")).toBe("24px");
  send("tab", "board");
  send("back", true);
  ready?.();
  geometry();
  expect(styles.size).toBe(0);
  send("tab", "chat");
  expect(classes.has("dex-mobile-tabs")).toBe(false);
  expect(events).toEqual([true, "board", "back", false]);
});

test("Back does not pass a saving overlay or close two overlays at once", () => {
  const closed: string[] = [];
  let saving = true;

  const closeArtifacts = registerNativeBackOverlay(() => {
    closed.push("Artifacts");
    closeArtifacts();
  });

  const closeRename = registerNativeBackOverlay(() => {
    if (!saving) {
      closed.push("Rename");
      closeRename();
    }
  });

  expect(closeTopNativeOverlay()).toBe(true);
  expect(closeTopNativeOverlay()).toBe(true);
  expect(closed).toEqual([]);

  saving = false;
  expect(closeTopNativeOverlay()).toBe(true);
  expect(closed).toEqual(["Rename"]);
  expect(closeTopNativeOverlay()).toBe(true);
  expect(closed).toEqual(["Rename", "Artifacts"]);
  expect(closeTopNativeOverlay()).toBe(false);
});

test("Android resends readiness, appearance, navigation, and status after the page token", () => {
  const { page, messages } = androidHost();
  const status = nativeStatus({ sessions: [] }, 2)!;
  const nav = { op: "mobileNav", tab: "none", canGoBack: true, hideTabBar: true } as const;
  const storage = new Map([["dex-theme", "dark"]]);

  vi.stubGlobal("localStorage", { getItem: storage.get.bind(storage) });

  const stop = listenToNativeShell(true, {
    ...mobileHandlers,
    navigate: () => {},
    share: () => {},
    command: () => {},
    commandHost: () => {},
    hostReady: () => {
      syncSavedNativeAppearance();
      postNativeHost(nav);
      postNativeHost(status);
    },
  });

  syncSavedNativeAppearance();
  postNativeHost(status);
  expect(messages).toEqual([]);
  Object.assign(page, { __dexHostToken: "late-token" });
  page.dispatchEvent(new Event("dex-host-ready"));
  storage.set("dex-theme", "system");
  syncSavedNativeAppearance();
  expect(messages).toEqual([
    ["late-token", { op: "ready", commands: true, chrome: false, mobileTabs: true }],
    ["late-token", { op: "appearance", value: "dark" }],
    ["late-token", nav],
    ["late-token", status],
    ["late-token", { op: "appearance", value: "system" }],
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
    botId: "test-bot_1",
    files: [{ name: "notes.txt", mime: "text/plain", data: "aGk=" }],
  });

  expect(share?.text).toBe("Notes");
  expect(share?.botId).toBe("test-bot_1");
  expect(decodeNativeShare({ text: "Notes", botId: "../other" })?.botId).toBeUndefined();
  expect(share?.files[0]?.name).toBe("notes.txt");
  expect(share?.files[0]?.type).toBe("text/plain");
  expect(await share?.files[0]?.text()).toBe("hi");
  expect(decodeNativeShare({ text: 42 })).toBeNull();
});

test("app info decodes updater state and clears on embedded cleanup", async () => {
  const { createElement } = await import("react");
  const { renderToStaticMarkup } = await import("react-dom/server");

  expect(
    decodeNativeAppInfo({
      version: "0.22.0",
      build: "42",
      managed: "self",
      available: "0.23.0",
      lastCheck: 1_700_000_000_000,
      phase: "downloading",
      progress: 65,
    }),
  ).toEqual({
    version: "0.22.0",
    build: "42",
    managed: "self",
    available: "0.23.0",
    lastCheck: 1_700_000_000_000,
    phase: "downloading",
    progress: 65,
  });

  // Progress is only kept during downloading.
  expect(
    decodeNativeAppInfo({ version: "0.22.0", managed: "self", phase: "installing", progress: 50 }),
  ).toEqual({
    version: "0.22.0",
    managed: "self",
    phase: "installing",
  });
  expect(decodeNativeAppInfo({ version: "0.22.0", managed: "unknown" })).toBeNull();
  expect(decodeNativeAppInfo({ version: 123, managed: "self" })).toBeNull();

  const { page, messages } = androidHost("DexWorkspace/1 DexPlatform/Android DexEmbedded/1");
  Object.assign(page, { __dexHostToken: "app-info-token" });

  function Probe() {
    const info = useNativeAppInfo();

    return createElement("span", null, info ? `${info.version}:${info.managed}` : "none");
  }

  const stop = listenToEmbeddedShell(() => {});

  try {
    expect(renderToStaticMarkup(createElement(Probe))).toBe("<span>none</span>");
    page.dispatchEvent(
      new CustomEvent("dex-native-app-info", {
        detail: { version: "0.22.0", managed: "self", phase: "idle" },
      }),
    );
    expect(renderToStaticMarkup(createElement(Probe))).toBe("<span>0.22.0:self</span>");

    checkNativeAppUpdates();
    expect(messages).toContainEqual(["app-info-token", { op: "checkAppUpdates" }]);
  } finally {
    stop();
  }

  expect(renderToStaticMarkup(createElement(Probe))).toBe("<span>none</span>");
});

test("artifactLinkTarget recognizes version and legacy Dex artifact URLs only", () => {
  const id = "01a25955-d110-74f3-b4b8-bd5bdfce5d6f";

  expect(artifactLinkTarget(`/api/artifacts/${id}/versions/2`)).toEqual({
    kind: "version",
    artifactId: id,
    version: 2,
  });
  expect(artifactLinkTarget("/api/bots/default/artifacts/notes%20%231.txt")).toEqual({
    kind: "legacy",
    botId: "default",
    name: "notes #1.txt",
  });
  expect(artifactLinkTarget(`/api/artifacts/${id}/versions/0`)).toBeUndefined();
  expect(artifactLinkTarget("/api/bots/default/artifacts/%2E%2E")).toBeUndefined();
  expect(artifactLinkTarget("https://outside.test/api/bots/default/artifacts/notes.txt")).toBeUndefined();
  expect(artifactLinkTarget("/api/other")).toBeUndefined();
});
