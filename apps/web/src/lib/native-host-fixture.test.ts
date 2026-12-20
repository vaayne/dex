import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import ts from "typescript";
import { afterEach, expect, test, vi } from "vite-plus/test";
import { listenNativeChatWidth } from "./chat-width";
import {
  decodeNativeAppInfo,
  hostCapabilities,
  listenToEmbeddedShell,
  listenToNativeShell,
  runNativeMcpOAuth,
  supportsNativeOAuth,
} from "./native-host";
import fixture from "../../../../docs/fixtures/host-bridge.json";

test("the Web bridge accepts every sample and lists every operation and enum value", () => {
  // JSON imports widen literals to string. Check the original literals in the
  // same module as HostMessage so the private wire types stay private.
  const path = fileURLToPath(new URL("./native-host.ts", import.meta.url));

  const options = {
    strict: true,
    skipLibCheck: true,
    target: ts.ScriptTarget.ESNext,
    module: ts.ModuleKind.Preserve,
  };

  const host = ts.createCompilerHost(options);
  const read = host.readFile;
  const samples = [...fixture.webToHost, ...fixture.platform, ...fixture.legacy];
  host.readFile = (name) =>
    name !== path
      ? read(name)
      : `${read(name)}
    const samples = ${JSON.stringify(samples)} as const satisfies readonly HostMessage[];
    const enums = ${JSON.stringify(fixture.enums)} as const;
    type Check<T extends true> = T;
    type Covers<A,B> = [A,B] extends [B,A] ? true : false;
    type Ops = Check<Covers<typeof samples[number]["op"],HostMessage["op"]>>;
    type Values = Check<Covers<{[K in keyof typeof enums]: typeof enums[K][number]},{
      readonly navigationItem: NavigationItem;
      readonly sessionAction: SessionAction;
      readonly sessionState: SessionState;
      readonly sessionKind: SessionKind;
      readonly sessionCommand: SessionCommand;
      readonly dataAction: Exclude<NativeAction["action"], NavigationItem | SessionAction>;
      readonly appearance: Extract<HostMessage,{op:"appearance"}>["value"];
      readonly chatWidth: Extract<HostMessage,{op:"chatWidth"}>["value"];
      readonly haptic: Haptic;
      readonly notify: Extract<HostMessage,{op:"notify"}>["kind"];
      readonly command: NativeCommand;
      readonly mobileTab: MobileTab;
      readonly managed: NativeAppUpdateManaged;
      readonly phase: NativeAppUpdatePhase;
      readonly oauth: NativeMcpOAuthResult["status"];
      readonly quotaKind: QuotaSummary["kind"];
    }>>;
  `;
  const program = ts.createProgram([path], options, host);
  const errors = program.getSemanticDiagnostics(program.getSourceFile(path));
  expect(errors.map((error) => ts.flattenDiagnosticMessageText(error.messageText, "\n"))).toEqual([]);
});

const events = fixture.hostToWeb;

test("the fixture covers the Web listeners, including component-only signals", () => {
  const names = new Set<string>();

  for (const file of [
    "native-host.ts",
    "chat-width.ts",
    "../components/theme.tsx",
    "../components/bot-layout.tsx",
    "../components/provider-quota.tsx",
  ]) {
    const source = readFileSync(new URL(file, import.meta.url), "utf8");

    for (const match of source.matchAll(/addEventListener\("(dex-native-[a-z-]+)"/g)) names.add(match[1]);
  }

  expect(names).toEqual(new Set(Object.keys(events)));
  // These four listeners live inside React effects, outside the shell entry points.
  expect(fixture.enums.appearance).toContain(events["dex-native-appearance"]);
  expect([true, false, "phone"]).toContain(events["dex-native-quota-visible"]);
  expect(events["dex-native-quota-open"]).toBe(true);
  expect(events["dex-native-desktop-toggle"]).toBe(true);
});

afterEach(() => vi.unstubAllGlobals());

function emit(name: keyof typeof events) {
  window.dispatchEvent(new CustomEvent(name, { detail: events[name] }));
}

test("the embedded shell accepts the host samples and resolves the matching OAuth request", async () => {
  vi.stubGlobal("window", new EventTarget());
  const received: unknown[] = [];

  const stop = listenToEmbeddedShell((path) => received.push(path), {
    onAction: (action) => received.push(action),
    onShare: (draft) => received.push(draft),
    onCanvasVisible: (visible) => received.push(visible),
  });

  try {
    emit("dex-native-action");
    window.dispatchEvent(
      new CustomEvent("dex-native-action", { detail: { action: "openSession", sessionId: "2" } }),
    );
    emit("dex-native-navigate");
    emit("dex-native-share");
    emit("dex-native-canvas-visible");
    expect(received).toEqual([
      events["dex-native-action"],
      events["dex-native-navigate"],
      events["dex-native-share"],
      events["dex-native-canvas-visible"],
    ]);
    const info = decodeNativeAppInfo(events["dex-native-app-info"]);
    expect(info).not.toBeNull();
    expect(info).toEqual(events["dex-native-app-info"]);
    emit("dex-native-oauth");
    expect(supportsNativeOAuth()).toBe(true);
    const request = fixture.webToHost.find((message) => message.op === "mcpOAuth");

    if (!request?.nonce || !request.url) throw new Error("Missing OAuth request sample");

    const response = events["dex-native-oauth-result"];
    expect(response.nonce).toBe(request.nonce);
    const result = runNativeMcpOAuth(request.url, request.nonce);
    emit("dex-native-oauth-result");
    await expect(result).resolves.toEqual({ status: response.status });
  } finally {
    stop();
  }
});

test.each(["macOS", "iOS"])("the %s shell applies the host samples", (platform) => {
  const styles = new Map<string, string>();
  const classes = new Map<string, boolean>();
  const dataset: Record<string, string> = {};
  const received: unknown[] = [];
  vi.stubGlobal("window", new EventTarget());
  vi.stubGlobal("navigator", { userAgent: `DexWorkspace/1 DexPlatform/${platform} DexMobileTabs/1` });
  vi.stubGlobal("document", {
    documentElement: {
      dataset,
      classList: { toggle: classes.set.bind(classes) },
      style: { setProperty: styles.set.bind(styles), removeProperty: styles.delete.bind(styles) },
    },
  });

  const stop = listenToNativeShell(true, {
    navigate: () => {},
    share: () => {},
    hostReady: () => {},
    command: (name) => received.push(name),
    commandHost: (ownsSearch) => received.push(ownsSearch),
    mobileTabs: (active) => received.push(active),
    mobileTab: (tab) => received.push(tab),
    mobileBack: () => received.push(true),
  });

  const stopWidth = listenNativeChatWidth();

  try {
    if (platform === "macOS") {
      emit("dex-native-command");
      emit("dex-native-command-host");
      expect(received).toEqual([events["dex-native-command"], events["dex-native-command-host"]]);
      emit("dex-native-window-focus");
      expect(dataset.windowFocused).toBe(String(events["dex-native-window-focus"]));
      emit("dex-native-titlebar");
      const bar = events["dex-native-titlebar"];
      expect(styles.get("--dex-titlebar-left")).toBe(`${bar.left}px`);
      expect(classes.get("dex-macos-chrome")).toBe(bar.merged);
      expect(classes.get("dex-macos-vibrancy")).toBe(bar.material);
      emit("dex-native-chat-width");
      expect(dataset.chatWidth ?? "centered").toBe(events["dex-native-chat-width"]);
    } else {
      emit("dex-native-mobile-tabs");
      emit("dex-native-tab");
      emit("dex-native-back");
      expect(received).toEqual([
        events["dex-native-mobile-tabs"],
        events["dex-native-tab"],
        events["dex-native-back"],
      ]);
      emit("dex-native-geometry");
      const { top, right, bottom, left, keyboard, ...features } = events["dex-native-geometry"];
      const insets = { top, right, bottom, left };
      expect(hostCapabilities()).toEqual({ ...features, safeArea: insets, keyboardHeight: keyboard });

      for (const edge of ["top", "right", "bottom", "left"] as const) {
        expect(styles.get(`--dex-native-safe-area-${edge}`)).toBe(`${insets[edge]}px`);
      }

      expect(styles.get("--dex-native-keyboard-height")).toBe(`${keyboard}px`);
    }
  } finally {
    stopWidth();
    stop?.();
  }
});
