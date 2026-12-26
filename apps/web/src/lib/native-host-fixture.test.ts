import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import ts from "typescript";
import { afterEach, expect, test, vi } from "vite-plus/test";
import {
  decodeNativeAppInfo,
  hostCapabilities,
  listenToThinShell,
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
  const samples = [...fixture.webToHost, ...fixture.platform];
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
      readonly appearance: Extract<HostMessage,{op:"appearance"}>["value"];
      readonly haptic: Haptic;
      readonly notify: Extract<HostMessage,{op:"notify"}>["kind"];
      readonly managed: NativeAppUpdateManaged;
      readonly phase: NativeAppUpdatePhase;
      readonly oauth: NativeMcpOAuthResult["status"];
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
    "../components/theme.tsx",
    "../components/provider-quota.tsx",
    "../lab-transcript.tsx",
  ]) {
    const source = readFileSync(new URL(file, import.meta.url), "utf8");

    for (const match of source.matchAll(/addEventListener\("(dex-native-[a-z-]+)"/g)) names.add(match[1]);
  }

  expect(names).toEqual(new Set(Object.keys(events)));
  expect(fixture.enums.appearance).toContain(events["dex-native-appearance"]);
});

afterEach(() => vi.unstubAllGlobals());

function emit(name: keyof typeof events) {
  window.dispatchEvent(new CustomEvent(name, { detail: events[name] }));
}

test("the thin shell accepts the host samples and resolves the matching OAuth request", async () => {
  vi.stubGlobal("window", new EventTarget());
  vi.stubGlobal("navigator", { userAgent: "DexWorkspace/1 DexPlatform/macOS DexShell/2" });
  const dataset: Record<string, string> = {};
  const styles = new Map<string, string>();
  vi.stubGlobal("document", {
    documentElement: {
      dataset,
      style: { setProperty: styles.set.bind(styles), removeProperty: styles.delete.bind(styles) },
    },
  });
  const received: unknown[] = [];

  const stop = listenToThinShell((path) => received.push(path), {
    onBack: () => received.push(true),
    onCommand: (command) => received.push(command),
    onShare: (draft) => received.push(draft),
  });

  try {
    emit("dex-native-window-focus");
    expect(dataset).toEqual({ windowFocused: String(events["dex-native-window-focus"]) });
    emit("dex-native-geometry");
    const { top, right, bottom, left, keyboard, ...features } = events["dex-native-geometry"];
    const insets = { top, right, bottom, left };
    expect(hostCapabilities()).toEqual({ ...features, safeArea: insets, keyboardHeight: keyboard });

    for (const edge of ["top", "right", "bottom", "left"] as const) {
      expect(styles.get("--dex-native-safe-area-" + edge)).toBe(insets[edge] + "px");
    }

    expect(styles.get("--dex-native-keyboard-height")).toBe(keyboard + "px");
    emit("dex-native-back");
    emit("dex-native-command");
    window.dispatchEvent(new CustomEvent("dex-native-command", { detail: "openSession" }));
    emit("dex-native-navigate");
    window.dispatchEvent(new CustomEvent("dex-native-navigate", { detail: "//outside.test" }));
    emit("dex-native-share");
    expect(received).toEqual([
      events["dex-native-back"],
      events["dex-native-command"],
      events["dex-native-navigate"],
      events["dex-native-share"],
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
