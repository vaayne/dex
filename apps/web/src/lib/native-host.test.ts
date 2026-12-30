import { afterEach, expect, test, vi } from "vite-plus/test";
import {
  checkNativeAppUpdates,
  hostCapabilities,
  closeTopNativeOverlay,
  decodeNativeAppInfo,
  decodeNativeShare,
  isNativeThinShell,
  listenToThinShell,
  requestNativeSidebarToggle,
  supportsNativeNav,
  supportsPhoneChats,
  useNativeKeyboardHeight,
  useNativeNav,
  isLocalNativeWorkspace,
  isSameDeviceDesktop,
  nativeDeviceHostname,
  runNativeMcpOAuth,
  supportsNativeOAuth,
  supportsNativeTailRemoteRecall,
  artifactLinkTarget,
  playHaptic,
  postNativeHost,
  registerNativeBackOverlay,
  useNativeAppInfo,
} from "./native-host";
import fixture from "../../../../docs/fixtures/host-bridge.json";

function androidHost(userAgent = "DexWorkspace/1 DexPlatform/Android DexShell/2") {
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
  ["", 390, 900, "web", "drawer"],
  ["", 640, 420, "web", "split"],
  ["", 1440, 900, "web", "split"],
  ["iOS", 390, 900, "iphone", "tabs"],
  ["iOS", 820, 420, "ipad", "split"],
  ["Android", 390, 900, "androidPhone", "tabs"],
  ["Android", 820, 420, "androidTablet", "split"],
  ["macOS", 820, 420, "mac", "split"],
  ["macOS", 1440, 900, "mac", "split"],
] as const)(
  "reads the initial capabilities for %s at %ix%i",
  (platform, width, height, shell, navigation) => {
    androidHost(platform ? `DexWorkspace/1 DexShell/2 DexPlatform/${platform}` : "Mozilla/5.0");
    vi.stubGlobal("innerWidth", width);
    vi.stubGlobal("innerHeight", height);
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
  },
);

test.each([
  ["iphone", "tabs"],
  ["ipad", "split"],
  ["androidPhone", "tabs"],
  ["androidTablet", "split"],
  ["mac", "rail"],
] as const)("the %s event replaces UA features until the next handshake", (shell, navigation) => {
  const { page } = androidHost("DexWorkspace/1 DexShell/2 DexPlatform/macOS DexHtmlPreview/1");
  const styles = new Map<string, string>();
  const dataset: Record<string, string> = {};
  vi.stubGlobal("document", {
    documentElement: {
      dataset,
      style: { setProperty: styles.set.bind(styles), removeProperty: styles.delete.bind(styles) },
    },
  });
  const stop = listenToThinShell(() => {});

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

test.each([
  ["DexWorkspace/1 DexShell/2 DexPlatform/macOS DexHtmlPreview/1", true, false],
  ["DexWorkspace/1 DexShell/2 DexPlatform/iOS", false, false],
  ["DexWorkspace/1 DexShell/2 DexPlatform/Android DexHtmlPreview/1 DexArtifactViewer/1", false, true],
  ["DexWorkspace/1 DexPlatform/macOS DexHtmlPreview/1 DexArtifactViewer/1", false, false],
])("only supported native hosts get interactive HTML surfaces: %s", (agent, inline, viewer) => {
  androidHost(agent);
  expect(hostCapabilities()).toMatchObject({ htmlPreview: inline, artifactViewer: viewer });
});

afterEach(() => vi.unstubAllGlobals());

test("only an authenticated native shell can open MCP OAuth and receive its result", async () => {
  const { page, messages } = androidHost();

  Object.assign(page, { __dexHostToken: "oauth-page" });

  const notify = (detail: boolean | string) =>
    page.dispatchEvent(new CustomEvent("dex-native-oauth", { detail }));

  notify(true);
  expect(supportsNativeOAuth()).toBe(false);
  const stop = listenToThinShell(() => {});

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

    stop();
    expect(supportsNativeOAuth()).toBe(false);
    await expect(pending).resolves.toEqual({ status: "cancelled" });
  } finally {
    stop?.();
  }
});

test("a macOS native workspace knows its own hostname for desktop same-device checks", () => {
  const mac = "DexWorkspace/1 DexPlatform/macOS DexShell/2 DexDeviceMachine/MacBook-Pro.local";
  expect(nativeDeviceHostname(mac)).toBe("MacBook-Pro.local");
  expect(nativeDeviceHostname("DexWorkspace/1 DexPlatform/iOS")).toBe("");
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

test("only native shells advertising DexTailRemoteRecall/1 use native floating recall", () => {
  expect(
    supportsNativeTailRemoteRecall(
      "Mozilla/5.0 DexWorkspace/1 DexShell/2 DexPlatform/iOS DexTailRemoteRecall/1",
    ),
  ).toBe(true);
  expect(
    supportsNativeTailRemoteRecall(
      "Mozilla/5.0 DexWorkspace/1 DexPlatform/Android DexShell/2 DexTailRemoteRecall/1",
    ),
  ).toBe(true);
  expect(supportsNativeTailRemoteRecall("Mozilla/5.0 DexWorkspace/1 DexShell/2 DexPlatform/iOS")).toBe(false);
  expect(supportsNativeTailRemoteRecall("Mozilla/5.0 Browser DexTailRemoteRecall/1")).toBe(false);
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

test("Apple receives host operations and only mobile gets haptics", () => {
  const messages: unknown[] = [];
  vi.stubGlobal("window", {
    webkit: {
      messageHandlers: { dexHost: { postMessage: (data: string) => messages.push(JSON.parse(data)) } },
    },
  });
  vi.stubGlobal("navigator", { userAgent: "DexWorkspace/1 DexPlatform/macOS DexShell/2" });
  postNativeHost({ op: "badge", count: 3 });
  playHaptic("light");
  vi.stubGlobal("navigator", { userAgent: "DexWorkspace/1 DexPlatform/iOS DexShell/2" });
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

test("app info decodes updater state and clears on shell cleanup", async () => {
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

  const { page, messages } = androidHost("DexWorkspace/1 DexPlatform/Android DexShell/2");
  Object.assign(page, { __dexHostToken: "app-info-token" });

  function Probe() {
    const info = useNativeAppInfo();

    return createElement("span", null, info ? `${info.version}:${info.managed}` : "none");
  }

  const stop = listenToThinShell(() => {});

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

const thinAgent = "DexWorkspace/1 DexPlatform/Android DexShell/2";

test("the thin shell requires both tokens", () => {
  expect(isNativeThinShell(thinAgent)).toBe(true);
  expect(isNativeThinShell("DexWorkspace/1 DexEmbedded/1")).toBe(false);
  expect(isNativeThinShell("DexShell/2")).toBe(false);
  expect(isNativeThinShell("DexWorkspace/1 DexShell/20")).toBe(false);
});

test("only the thin native host receives its badge and haptics", () => {
  const { page, messages } = androidHost(thinAgent);
  Object.assign(page, { __dexHostToken: "thin-page" });
  postNativeHost({ op: "badge", count: 3 });
  playHaptic("selection");
  vi.stubGlobal("navigator", { userAgent: "Mozilla/5.0" });
  postNativeHost({ op: "badge", count: 8 });
  playHaptic("light");
  expect(messages).toEqual([
    ["thin-page", { op: "badge", count: 3 }],
    ["thin-page", { op: "haptic", name: "selection" }],
  ]);
});

test("the thin shell announces readiness and handles valid commands and Back", () => {
  const { page, messages } = androidHost(thinAgent);
  Object.assign(page, { __dexHostToken: "thin-page" });
  const actions: string[] = [];

  const stop = listenToThinShell((href) => actions.push(href), {
    onReady: () => actions.push("ready"),
    onCommand: (command) => actions.push(command),
    onBack: () => actions.push("back"),
  });

  try {
    page.dispatchEvent(new Event("dex-host-ready"));
    page.dispatchEvent(new CustomEvent("dex-native-command", { detail: "search" }));
    page.dispatchEvent(new CustomEvent("dex-native-command", { detail: "unknown" }));
    page.dispatchEvent(new CustomEvent("dex-native-back"));
    expect(actions).toEqual(["ready", "ready", "search", "back"]);
  } finally {
    stop();
  }

  expect(messages).toEqual([
    ["thin-page", { op: "ready", embedded: false }],
    ["thin-page", { op: "ready", embedded: false }],
    ["thin-page", { op: "unready" }],
  ]);
});

test("the thin shell navigates only to workspace paths and preserves the query string", () => {
  const { page } = androidHost(thinAgent);
  const paths: string[] = [];
  const stop = listenToThinShell((path) => paths.push(path));

  try {
    for (const detail of [
      "/integrations?section=skills",
      "//outside.test",
      "https://outside.test/board",
      "/board#hash",
      "/board\\x",
    ]) {
      page.dispatchEvent(new CustomEvent("dex-native-navigate", { detail }));
    }

    expect(paths).toEqual(["/integrations?section=skills"]);
  } finally {
    stop();
  }
});

test("the thin shell reads keyboard and optional title bar measurements until the next handshake", async () => {
  const { createElement } = await import("react");
  const { renderToStaticMarkup } = await import("react-dom/server");
  const { page } = androidHost(thinAgent);
  const styles = new Map<string, string>();
  const dataset: Record<string, string> = {};
  vi.stubGlobal("document", {
    documentElement: {
      dataset,
      style: { setProperty: styles.set.bind(styles), removeProperty: styles.delete.bind(styles) },
    },
  });

  const emit = (keyboard: number, extra: Record<string, number> = {}) =>
    page.dispatchEvent(
      new CustomEvent("dex-native-geometry", {
        detail: { top: 0, right: 0, bottom: 34, left: 0, keyboard, ...extra },
      }),
    );

  const keyboard = () =>
    renderToStaticMarkup(
      createElement(function Keyboard() {
        return createElement("span", null, useNativeKeyboardHeight());
      }),
    );

  const stop = listenToThinShell(() => {});

  try {
    emit(291);
    expect(keyboard()).toBe("<span>291</span>");
    expect(hostCapabilities().keyboardHeight).toBe(291);
    expect(dataset.macosTitlebar).toBeUndefined();
    emit(0, { trafficLightWidth: 76, titlebarHeight: 52 });
    expect(keyboard()).toBe("<span>0</span>");
    expect(styles.get("--dex-traffic-light-width")).toBe("76px");
    expect(styles.get("--dex-titlebar-height")).toBe("52px");
    expect(dataset.macosTitlebar).toBe("true");
    emit(0);
    expect(dataset.macosTitlebar).toBeUndefined();
    emit(0, { trafficLightWidth: 76, titlebarHeight: 32 });
    expect(dataset.macosTitlebar).toBe("true");
    emit(291, { trafficLightWidth: -1 });
    expect(keyboard()).toBe("<span>291</span>");
    page.dispatchEvent(new Event("dex-host-ready"));
    expect(keyboard()).toBe("<span>0</span>");
    expect(styles.size).toBe(0);
    expect(dataset.macosTitlebar).toBeUndefined();
    emit(100, { trafficLightWidth: 80, titlebarHeight: 52 });
  } finally {
    stop();
  }

  expect(keyboard()).toBe("<span>0</span>");
  expect(styles.size).toBe(0);
  expect(dataset.macosTitlebar).toBeUndefined();
});

test("only native mobile hosts can negotiate phone Chats", () => {
  const tokens = "DexWorkspace/1 DexShell/2 DexNativeNav/1 DexPhoneChats/1";

  expect(supportsPhoneChats(`${tokens} DexPlatform/macOS`)).toBe(false);
  expect(supportsPhoneChats(tokens)).toBe(false);
  expect(supportsPhoneChats(`${tokens} DexPlatform/iOS`)).toBe(true);
  expect(supportsPhoneChats(`${tokens} DexPlatform/Android`)).toBe(true);
  expect(supportsPhoneChats("DexWorkspace/1 DexShell/2 DexPlatform/iOS DexNativeNav/1")).toBe(false);
});

test("supportsNativeNav requires both DexShell/2 and DexNativeNav/1 and reports ready flag", async () => {
  const { createElement } = await import("react");
  const { renderToStaticMarkup } = await import("react-dom/server");
  expect(supportsNativeNav("DexWorkspace/1 DexPlatform/macOS DexShell/2 DexNativeNav/1")).toBe(true);
  expect(supportsNativeNav("DexWorkspace/1 DexPlatform/Android DexShell/2 DexNativeNav/1")).toBe(true);
  expect(supportsNativeNav("DexWorkspace/1 DexPlatform/macOS DexShell/2")).toBe(false);
  expect(supportsNativeNav("Mozilla/5.0 DexNativeNav/1")).toBe(false);

  const page = new EventTarget();
  const posted: string[] = [];
  vi.stubGlobal("navigator", { userAgent: "DexWorkspace/1 DexPlatform/macOS DexShell/2 DexNativeNav/1" });
  vi.stubGlobal("window", {
    addEventListener: page.addEventListener.bind(page),
    removeEventListener: page.removeEventListener.bind(page),
    dispatchEvent: page.dispatchEvent.bind(page),
    webkit: { messageHandlers: { dexHost: { postMessage: (raw: string) => posted.push(raw) } } },
  });
  vi.stubGlobal("document", {
    documentElement: {
      dataset: {},
      style: { setProperty: () => {}, removeProperty: () => {} },
    },
  });

  const readNav = () =>
    renderToStaticMarkup(
      createElement(function Nav() {
        const nav = useNativeNav();

        return createElement("span", null, `${nav.active}:${nav.sidebarOpen}`);
      }),
    );

  const stop = listenToThinShell(() => {});

  try {
    expect(posted).toContain(JSON.stringify({ op: "ready", embedded: false, nativeNav: true }));
    expect(readNav()).toBe("<span>true:true</span>");
    page.dispatchEvent(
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
          revealArtifact: false,
          sameDeviceDesktop: false,
          directDesktopExternal: false,
          htmlPreview: false,
          artifactViewer: false,
          nativeNav: true,
          sidebarOpen: false,
        },
      }),
    );
    expect(readNav()).toBe("<span>true:false</span>");
    requestNativeSidebarToggle();
    expect(posted).toContain(JSON.stringify({ op: "toggleSidebar" }));
  } finally {
    stop();
  }
});
