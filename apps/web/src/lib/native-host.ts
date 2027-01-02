import { z } from "zod";
import { createContext, useEffect, useEffectEvent, useSyncExternalStore } from "react";

type Haptic = "selection" | "light" | "medium" | "success" | "warning" | "error";

const nativeCommandSchema = z.enum([
  "search",
  "switcher",
  "toggle-sidebar",
  "toggle-session-rail",
  "settings",
  "board",
  "new-session",
  "new-bot",
  "quota",
]);

export type NativeCommand = z.infer<typeof nativeCommandSchema>;

type HostMessage =
  | {
      op: "tailRemote";
      url?: string;
      x?: number;
      y?: number;
      width?: number;
      height?: number;
      recall?: boolean;
    }
  | { op: "tailRemoteExternal"; url: string }
  | { op: "ready"; embedded: false; surface?: "workspace" | "quick-ask" }
  | { op: "canGoBack"; canGoBack: boolean }
  | { op: "authRequired" }
  | { op: "unready" }
  | { op: "hideQuickAsk" }
  | { op: "openMain"; kind: "board" }
  | { op: "openMain"; kind: "bot"; botId: string }
  | { op: "openMain"; kind: "session"; botId: string; sessionId: number; draft?: string }
  | { op: "openMain"; kind: "task"; taskKey: string }
  | { op: "openMain"; kind: "artifact"; artifactId: string; version?: number }
  | { op: "openMain"; kind: "providers" }
  | { op: "openMain"; kind: "runners" }
  | { op: "openMain"; kind: "bot-settings"; botId: string; section?: "channels" }
  | { op: "openMain"; kind: "sessions"; botId: string }
  | { op: "mcpOAuth"; url: string; nonce: string }
  | { op: "appearance"; value: "light" | "dark" | "system" }
  | { op: "checkAppUpdates" }
  | { op: "badge"; count: number }
  | {
      op: "notify";
      kind: "ask" | "notice";
      botId: string;
      sessionSeg: string;
      itemId: string;
      title: string;
      body: string;
    }
  | { op: "haptic"; name: Haptic }
  | { op: "revealArtifact" | "quickLookArtifact" | "previewArtifact"; artifactId: string; version: number }
  | { op: "saveArtifact"; artifactId: string; version: number }
  | { op: "saveArtifact"; botId: string; name: string };

export type NativeMcpOAuthResult = { status: "ok" | "cancelled" } | { status: "error"; error: string };

const optionalLabel = z.string().min(1).optional().catch(undefined);

const appInfoSchema = z.object({
  version: z.string(),
  build: optionalLabel,
  platform: optionalLabel,
  managed: z.enum(["self", "page", "store", "development", "channel", "unavailable"]),
  store: optionalLabel,
  available: optionalLabel,
  lastCheck: z.number().positive().optional().catch(undefined),
  phase: z.enum(["idle", "downloading", "installing"]).optional().catch(undefined),
  progress: z.number().min(0).max(100).optional().catch(undefined),
});

export type NativeAppInfo = z.infer<typeof appInfoSchema>;

export type NativeAppUpdateManaged = NativeAppInfo["managed"];

export type NativeAppUpdatePhase = NonNullable<NativeAppInfo["phase"]>;

let nativeAppInfo: NativeAppInfo | null = null;
const hostListeners = new Set<() => void>();

function subscribeToHost(listener: () => void) {
  hostListeners.add(listener);

  return () => hostListeners.delete(listener);
}

function notifyHostListeners() {
  hostListeners.forEach((listener) => listener());
}

const readAppInfo = () => nativeAppInfo;

export function useNativeAppInfo() {
  return useSyncExternalStore(subscribeToHost, readAppInfo, readAppInfo);
}

export function checkNativeAppUpdates() {
  postNativeHost({ op: "checkAppUpdates" });
}

let nativeOAuthSupported = false;
const nativeOAuthWaiters = new Map<string, (result: NativeMcpOAuthResult) => void>();

export type NativeShare = { text: string; files: File[]; botId?: string };

const overlays: Array<() => void> = [];
const overlayListeners = new Set<() => void>();

export function registerNativeBackOverlay(handler: () => void) {
  overlays.push(handler);
  overlayListeners.forEach((listener) => listener());

  return () => {
    overlays.splice(overlays.indexOf(handler), 1);
    overlayListeners.forEach((listener) => listener());
  };
}

export function closeTopNativeOverlay() {
  const top = overlays.at(-1);

  if (!top) return false;
  // The dialog unregisters when it closes. A save in progress must continue to take Back.
  top();

  return true;
}

function subscribeToOverlays(listener: () => void) {
  overlayListeners.add(listener);

  return () => overlayListeners.delete(listener);
}

export function useNativeOverlayCount() {
  return useSyncExternalStore(
    subscribeToOverlays,
    () => overlays.length,
    () => 0,
  );
}

export function useNativeBackOverlay(open: boolean, onBack: () => void) {
  const back = useEffectEvent(onBack);

  useEffect(() => {
    if (open) return registerNativeBackOverlay(() => back());
  }, [open]);
}

export function useNativeTailRemoteRecall(active: boolean, onRecall: () => void) {
  const recall = useEffectEvent(onRecall);

  useEffect(() => {
    if (!active) return;
    const handle = () => recall();
    window.addEventListener("dex-native-tailremote-recall", handle);

    return () => window.removeEventListener("dex-native-tailremote-recall", handle);
  }, [active]);
}

declare global {
  interface Window {
    webkit?: { messageHandlers?: { dexHost?: { postMessage(json: string): void } } };
    dexHost?: { postMessage(token: string, json: string): void };
    __dexHostToken?: string;
  }
}

function agentTokens(userAgent?: string) {
  return (userAgent ?? globalThis.navigator?.userAgent ?? "").split(" ");
}

export function isNativeWorkspace(userAgent?: string): boolean {
  return agentTokens(userAgent).includes("DexWorkspace/1");
}

export function isApplePlatform(): boolean {
  const nav = globalThis.navigator;
  const platform = nav?.platform ?? "";
  const ua = nav?.userAgent ?? "";

  return /Mac|iPhone|iPad|iPod/i.test(platform) || /Mac OS X|Macintosh|iPhone|iPad|iPod/i.test(ua);
}

export function isNativeThinShell(userAgent?: string): boolean {
  const tokens = agentTokens(userAgent);

  return tokens.includes("DexWorkspace/1") && tokens.includes("DexShell/2");
}

export function hasNativeBridge(userAgent?: string): boolean {
  return isNativeThinShell(userAgent);
}

export function supportsNativeTailRemoteRecall(userAgent?: string): boolean {
  return isNativeThinShell(userAgent) && agentTokens(userAgent).includes("DexTailRemoteRecall/1");
}

export const ArtifactPreviewVisibility = createContext(true);

export type QuickAskHandoff = {
  openBot: (botId: string) => void;
  openSession: (botId: string, sessionId: number, draft?: string) => void;
  openTask: (taskKey: string) => void;
  openArtifact: (artifactId: string, version?: number) => void;
  openBoard: () => void;
  openProviders: () => void;
  openRunners: () => void;
  openBotSettings: (botId: string, section?: "channels") => void;
  openSessions: (botId: string) => void;
  openHref: (rawHref: string) => boolean;
};

export const QuickAskHandoffContext = createContext<QuickAskHandoff | null>(null);

const artifactVersionPath =
  "/api/artifacts/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})/versions/([1-9]\\d*)";

/** A Version URL: capture 1 is the Artifact ID and capture 2 is the Version number. */
export const artifactVersionUrl = new RegExp(`^${artifactVersionPath}$`);

/** Finds a Dex-relative Version URL inside text, such as a Markdown link. A host before the path does not match. The captures match artifactVersionUrl. */
export const artifactVersionUrlsIn = () => new RegExp(`(?<![\\w.])${artifactVersionPath}(?![\\w/])`, "g");

export type ArtifactLinkTarget =
  | { kind: "version"; artifactId: string; version: number }
  | { kind: "legacy"; botId: string; name: string };

/**
 * Recognizes a Dex Artifact URL: a fixed Version URL, or a legacy Bot artifact URL naming the
 * file Dex upgraded. External hosts and malformed names are not Artifact links.
 */
export function artifactLinkTarget(href: string): ArtifactLinkTarget | undefined {
  const version = artifactVersionUrl.exec(href);

  if (version) return { kind: "version", artifactId: version[1]!, version: Number(version[2]) };

  const match = /^\/api\/bots\/([\w-]+)\/artifacts\/([^/?#]+)$/.exec(href);
  const botId = match?.[1];
  const segment = match?.[2];

  if (!botId || !segment) return undefined;

  let name: string;

  try {
    name = decodeURIComponent(segment);
  } catch {
    return undefined;
  }

  if (
    !name.trim() ||
    name === "." ||
    name === ".." ||
    /[/\\\p{Cc}]/u.test(name) ||
    new TextEncoder().encode(name).length > 255
  )
    return undefined;

  return { kind: "legacy", botId, name };
}

/**
 * Hands an Artifact link to native Save (the explicit Download action). A Version URL names a
 * fixed Version. A legacy URL names the file that Dex upgraded; native downloads the same
 * version 1 bytes through the legacy route.
 */
export function handoffNativeArtifactLink(href: string): boolean {
  if (!hasNativeBridge()) return false;

  const target = artifactLinkTarget(href);

  if (!target) return false;

  if (target.kind === "version")
    postNativeHost({ op: "saveArtifact", artifactId: target.artifactId, version: target.version });
  else postNativeHost({ op: "saveArtifact", botId: target.botId, name: target.name });

  return true;
}

export function isLocalNativeWorkspace(origin?: string, userAgent?: string): boolean {
  if (!isNativeWorkspace(userAgent)) return false;
  const location = globalThis.window?.location ?? globalThis.location;
  const currentOrigin = origin ?? location?.origin;

  return (
    currentOrigin === "dex-local://workspace" ||
    currentOrigin === "https://local.dex.internal" ||
    // WebKit can report an opaque origin for the local scheme.
    (origin === undefined && location?.protocol === "dex-local:" && location.host === "workspace")
  );
}

export function supportsNativeOAuth(): boolean {
  return nativeOAuthSupported;
}

export function runNativeMcpOAuth(url: string, nonce: string): Promise<NativeMcpOAuthResult> {
  if (!nativeOAuthSupported) return Promise.resolve({ status: "cancelled" });

  return new Promise((resolve) => {
    nativeOAuthWaiters.set(nonce, resolve);
    postNativeHost({ op: "mcpOAuth", url, nonce });
  });
}

/** The viewing Mac's own hostname, carried by the native macOS shell so the desktop panel can recognise a same-device Viewer. Empty when the shell did not provide one. */
export function nativeDeviceHostname(userAgent?: string): string {
  const token = agentTokens(userAgent).find((item) => item.startsWith("DexDeviceMachine/"));

  return token ? token.slice("DexDeviceMachine/".length) : "";
}

/**
 * True only when this page runs in a native macOS workspace on the Runner
 * machine itself. The agent reports that machine's hostname with the desktop
 * status; an unknown hostname (old agent, browser, phone) is never same-device,
 * and the official TailRemote Host stays the authority for every other viewer.
 */
export function isSameDeviceDesktop(
  userAgent: string | undefined,
  runnerHostname: string | undefined,
): boolean {
  if (hostPlatform(userAgent) !== "macos") return false;
  const own = nativeDeviceHostname(userAgent).replace(/\.+$/u, "").toLowerCase();
  const runner = (runnerHostname ?? "").trim().replace(/\.+$/u, "").toLowerCase();

  return own !== "" && runner !== "" && own === runner;
}

export function hostPlatform(userAgent?: string): "macos" | "ios" | "android" | "web" {
  const tokens = agentTokens(userAgent);

  if (tokens.includes("DexWorkspace/1")) {
    if (tokens.includes("DexPlatform/macOS")) return "macos";

    if (tokens.includes("DexPlatform/iOS")) return "ios";

    if (tokens.includes("DexPlatform/Android")) return "android";
  }

  return "web";
}

export function applyNativeShellClass(root = globalThis.document?.documentElement, userAgent?: string) {
  const native = isNativeWorkspace(userAgent);

  if (!root) return native;
  const host = hostPlatform(userAgent);
  root.dataset.host = host;
  root.classList.toggle("dex-native", native);
  root.classList.toggle("dex-thin-shell", isNativeThinShell(userAgent));

  const location = globalThis.window?.location;
  root.classList.toggle(
    "dex-macos-vibrancy",
    host === "macos" && location?.protocol === "dex-local:" && location.host === "workspace",
  );

  return native;
}

export function nativePlatformLabel() {
  return { macos: "macOS", ios: "iOS", android: "Android", web: null }[hostPlatform()];
}

export function isNativeMac(userAgent?: string): boolean {
  return hostPlatform(userAgent) === "macos";
}

export function isMacPlatform(): boolean {
  return globalThis.navigator?.platform.includes("Mac") ?? false;
}

export function isNativeMobile(userAgent?: string): boolean {
  const host = hostPlatform(userAgent);

  return host === "ios" || host === "android";
}

export function nativeUpgradeURL() {
  const platform = hostPlatform();

  if (platform === "macos" || platform === "android") return "https://github.com/vaayne/dex/releases";
}

export function postNativeHost(message: HostMessage) {
  if (!hasNativeBridge() || !globalThis.window) return;
  const { __dexHostToken: token, dexHost, webkit } = window;

  if (token && dexHost) dexHost.postMessage(token, JSON.stringify(message));
  else webkit?.messageHandlers?.dexHost?.postMessage(JSON.stringify(message));
}

export function playHaptic(name: Haptic) {
  if (isNativeMobile()) postNativeHost({ op: "haptic", name });
}

export function sessionRoute(botId: string, sessionSeg: string) {
  const base = `/b/${encodeURIComponent(botId)}`;

  return sessionSeg === "main" ? base : `${base}/s/${sessionSeg}`;
}

export function documentInBackground() {
  const focus = document.documentElement.dataset.windowFocused;

  return document.hidden || focus === "false" || (focus !== "true" && !document.hasFocus());
}

// Measured by the host, which already insets and resizes the WebView.
const geometryProperties = [
  "--dex-native-safe-area-top",
  "--dex-native-safe-area-right",
  "--dex-native-safe-area-bottom",
  "--dex-native-safe-area-left",
  "--dex-native-keyboard-height",
  "--dex-traffic-light-width",
  "--dex-titlebar-height",
];

function isText(value: unknown): value is string {
  // eslint-disable-next-line anti-slop/no-runtime-typeof
  return typeof value === "string";
}

const lengthSchema = z.number().nonnegative();

const measurements = z.object({
  top: lengthSchema,
  right: lengthSchema,
  bottom: lengthSchema,
  left: lengthSchema,
  keyboard: lengthSchema,
  trafficLightWidth: lengthSchema.optional().catch(undefined),
  titlebarHeight: lengthSchema.optional().catch(undefined),
});

const features = z.object({
  revealArtifact: z.boolean(),
  sameDeviceDesktop: z.boolean(),
  directDesktopExternal: z.boolean(),
  htmlPreview: z.boolean(),
  artifactViewer: z.boolean(),
  switchWorkspace: z.boolean().optional(),
  localWorkspace: z.boolean().optional(),
  embeddedDesktopViewer: z.boolean().optional(),
  tailRemoteRecall: z.boolean().optional(),
  nativeArtifactDownload: z.boolean().optional(),
  nativeOAuth: z.boolean().optional(),
});

export const hostCapabilitiesSchema = features.extend({
  touch: z.boolean(),
  dynamicType: z.number().positive(),
});

type HostFeatures = {
  revealArtifact: boolean;
  sameDeviceDesktop: boolean;
  directDesktopExternal: boolean;
  htmlPreview: boolean;
  artifactViewer: boolean;
  switchWorkspace: boolean;
  localWorkspace: boolean;
  embeddedDesktopViewer: boolean;
  tailRemoteRecall: boolean;
  nativeArtifactDownload: boolean;
  nativeOAuth: boolean;
};

type NativeCapabilities = Omit<z.infer<typeof hostCapabilitiesSchema>, keyof HostFeatures> & HostFeatures;

export type HostCapabilities = NativeCapabilities & {
  safeArea: { top: number; right: number; bottom: number; left: number };
  keyboardHeight: number;
};

let injected: HostCapabilities | undefined;
const readCapabilities = () => injected;
let nativeKeyboardHeight = 0;
const readKeyboardHeight = () => nativeKeyboardHeight;
let quickAskVisible = true;
const readQuickAskVisible = () => quickAskVisible;

export function useQuickAskVisible(): boolean {
  return useSyncExternalStore(subscribeToHost, readQuickAskVisible, readQuickAskVisible);
}

export function useNativeKeyboardHeight() {
  return useSyncExternalStore(subscribeToHost, readKeyboardHeight, readKeyboardHeight);
}

export function useHostCapabilities(): HostCapabilities {
  return useSyncExternalStore(subscribeToHost, readCapabilities, readCapabilities) ?? hostCapabilities();
}

export function useHostFeatures(): HostFeatures {
  return useHostCapabilities();
}

function defaultHostFeatures(): HostFeatures {
  const platform = hostPlatform();
  const bridge = hasNativeBridge();
  const tokens = agentTokens();
  const local = isLocalNativeWorkspace();
  const localMac = platform === "macos" && local;

  return {
    revealArtifact: localMac,
    sameDeviceDesktop: localMac,
    directDesktopExternal: platform === "android",
    htmlPreview:
      bridge && (platform === "macos" || platform === "ios") && tokens.includes("DexHtmlPreview/1"),
    artifactViewer: bridge && tokens.includes("DexArtifactViewer/1"),
    switchWorkspace: bridge,
    localWorkspace: local,
    embeddedDesktopViewer: bridge && (platform === "macos" || platform === "ios" || platform === "android"),
    tailRemoteRecall: bridge && tokens.includes("DexTailRemoteRecall/1"),
    nativeArtifactDownload: bridge,
    nativeOAuth: nativeOAuthSupported,
  };
}

export function hostCapabilities(): HostCapabilities {
  if (injected) return injected;

  const platform = hostPlatform();

  const touch =
    isNativeMobile() || (platform === "web" && !!globalThis.matchMedia?.("(pointer: coarse)").matches);

  const style = globalThis.document && globalThis.getComputedStyle?.(document.documentElement);

  const inset = (edge: string) =>
    Number.parseFloat(style?.getPropertyValue(`--dex-browser-${edge}`) ?? "") || 0;

  return {
    ...defaultHostFeatures(),
    touch,
    safeArea: { top: inset("top"), right: inset("right"), bottom: inset("bottom"), left: inset("left") },
    dynamicType: 1,
    keyboardHeight: nativeKeyboardHeight,
  };
}

function geometry(event: Event) {
  if (!(event instanceof CustomEvent)) return;
  const sizes = measurements.safeParse(event.detail);

  if (!sizes.success) return;

  const { top, right, bottom, left, keyboard, trafficLightWidth, titlebarHeight } = sizes.data;
  const values = [top, right, bottom, left, keyboard, trafficLightWidth, titlebarHeight];
  const root = document.documentElement;
  const { style } = root;
  geometryProperties.forEach((property, index) => {
    const value = values[index];

    if (value !== undefined) style.setProperty(property, `${value}px`);
    else style.removeProperty(property);
  });

  if (titlebarHeight !== undefined && titlebarHeight > 0) root.dataset.macosTitlebar = "true";
  else delete root.dataset.macosTitlebar;

  const keyboardChanged = nativeKeyboardHeight !== keyboard;
  nativeKeyboardHeight = keyboard;
  const next = hostCapabilitiesSchema.safeParse(event.detail);

  if (next.success) {
    const defaults = defaultHostFeatures();

    injected = {
      ...defaults,
      ...next.data,
      switchWorkspace: next.data.switchWorkspace ?? defaults.switchWorkspace,
      localWorkspace: next.data.localWorkspace ?? defaults.localWorkspace,
      embeddedDesktopViewer: next.data.embeddedDesktopViewer ?? defaults.embeddedDesktopViewer,
      tailRemoteRecall: next.data.tailRemoteRecall ?? defaults.tailRemoteRecall,
      nativeArtifactDownload: next.data.nativeArtifactDownload ?? defaults.nativeArtifactDownload,
      nativeOAuth: next.data.nativeOAuth ?? defaults.nativeOAuth,
      safeArea: { top, right, bottom, left },
      keyboardHeight: keyboard,
    };
  }

  if (next.success || keyboardChanged) notifyHostListeners();
}

function clearGeometry() {
  injected = undefined;
  nativeKeyboardHeight = 0;

  if (globalThis.document) {
    delete document.documentElement.dataset.macosTitlebar;
    geometryProperties.forEach((property) => document.documentElement.style.removeProperty(property));
  }

  notifyHostListeners();
}

function nativeOAuthResult(event: Event) {
  if (!(event instanceof CustomEvent)) return;
  const detail: unknown = event.detail;

  if (!(detail instanceof Object && "nonce" in detail && isText(detail.nonce) && "status" in detail)) return;
  const { nonce, status } = detail;
  const resolve = nativeOAuthWaiters.get(nonce);

  if (!resolve) return;

  nativeOAuthWaiters.delete(nonce);

  if (status === "ok" || status === "cancelled") resolve({ status });
  else
    resolve({
      status: "error",
      error:
        "error" in detail && isText(detail.error)
          ? detail.error
          : "MCP authorization did not complete; return to Integrations and try again",
    });
}

function clearNativeOAuth() {
  nativeOAuthSupported = false;

  for (const resolve of nativeOAuthWaiters.values()) resolve({ status: "cancelled" });
  nativeOAuthWaiters.clear();
}

function nativeDetail<T>(schema: z.ZodType<T>, accept: (value: T) => void) {
  return (event: Event) => {
    if (!(event instanceof CustomEvent)) return;
    const result = schema.safeParse(event.detail);

    if (result.success) accept(result.data);
  };
}

type ThinShellHandlers = {
  surface?: "workspace" | "quick-ask";
  onShare?: (share: NativeShare) => void;
  onSessionDraft?: (payload: { botId: string; sessionId: number; draft: string }) => void;
  onBack?: () => void;
  onReady?: () => void;
  onCommand?: (command: NativeCommand) => void;
};

const sessionDraftPayloadSchema = z.object({
  botId: z.string().regex(/^[\w-]+$/),
  sessionId: z.number().int().positive(),
  draft: z.string(),
});

export function listenToThinShell(navigate: (href: string) => void, handlers: ThinShellHandlers = {}) {
  const events = new AbortController();
  const { signal } = events;
  const open = nativeDetail(z.string().regex(/^\/(?!\/)(?:[^\\#]+|b\/[\w-]+\/bot#channels)$/), navigate);

  function receive(event: Event) {
    const draft = event instanceof CustomEvent && decodeNativeShare(event.detail);

    if (draft) handlers.onShare?.(draft);
  }

  const sessionDraft = nativeDetail(sessionDraftPayloadSchema, (payload) => {
    handlers.onSessionDraft?.(payload);
  });

  const oauth = nativeDetail(z.literal(true), () => {
    nativeOAuthSupported = true;
    notifyHostListeners();
  });

  const quickAskVisibility = nativeDetail(z.boolean(), (visible) => {
    if (quickAskVisible !== visible) {
      quickAskVisible = visible;
      notifyHostListeners();
    }
  });

  window.addEventListener("dex-native-navigate", open, { signal });
  window.addEventListener("dex-native-share", receive, { signal });
  window.addEventListener("dex-native-open-session-draft", sessionDraft, { signal });
  window.addEventListener("dex-native-quick-ask-visible", quickAskVisibility, { signal });
  window.addEventListener("dex-native-oauth", oauth, { signal });
  window.addEventListener("dex-native-oauth-result", nativeOAuthResult, { signal });
  window.addEventListener("dex-native-geometry", geometry, { signal });

  if (isNativeMac()) {
    const focus = nativeDetail(z.boolean().nullable(), (focused) => {
      const root = document.documentElement;

      if (focused === null) delete root.dataset.windowFocused;
      else root.dataset.windowFocused = String(focused);
    });

    window.addEventListener("dex-native-window-focus", focus, { signal });
  }

  const surface = handlers.surface ?? "workspace";

  function ready() {
    clearGeometry();
    postNativeHost(
      surface === "quick-ask"
        ? { op: "ready", embedded: false, surface: "quick-ask" }
        : { op: "ready", embedded: false },
    );
    handlers.onReady?.();
  }

  function appInfo(event: Event) {
    if (!(event instanceof CustomEvent)) return;
    const decoded = decodeNativeAppInfo(event.detail);

    if (decoded) {
      nativeAppInfo = decoded;
      notifyHostListeners();
    }
  }

  window.addEventListener("dex-native-back", () => handlers.onBack?.(), { signal });
  window.addEventListener("dex-host-ready", ready, { signal });
  window.addEventListener("dex-native-app-info", appInfo, { signal });
  const command = nativeDetail(nativeCommandSchema, (value) => handlers.onCommand?.(value));
  window.addEventListener("dex-native-command", command, { signal });
  ready();

  return () => {
    events.abort();

    if (globalThis.document) delete document.documentElement.dataset.windowFocused;
    nativeAppInfo = null;
    quickAskVisible = true;
    clearGeometry();
    clearNativeOAuth();
    postNativeHost({ op: "unready" });
  };
}

// Validate the detail from the native CustomEvent before passing it to Shell.
// eslint-disable-next-line anti-slop/no-unknown-parameters
export function decodeNativeShare(value: unknown): NativeShare | null {
  if (!(value && value instanceof Object && "text" in value && isText(value.text))) return null;
  const files: File[] = [];

  if ("files" in value && Array.isArray(value.files)) {
    const entries: unknown[] = value.files;

    for (const file of entries) {
      if (!(
        file instanceof Object &&
        "name" in file &&
        isText(file.name) &&
        "mime" in file &&
        isText(file.mime) &&
        "data" in file &&
        isText(file.data)
      ))
        continue;

      try {
        const binary = atob(file.data);
        const bytes = new Uint8Array(binary.length);

        for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
        files.push(new File([bytes], file.name, { type: file.mime }));
      } catch {
        // A bad attachment does not discard the text or other attachments.
      }
    }
  }

  const botId =
    "botId" in value && isText(value.botId) && /^[\w-]+$/.test(value.botId) ? value.botId : undefined;

  return botId ? { text: value.text, files, botId } : { text: value.text, files };
}

// eslint-disable-next-line anti-slop/no-unknown-parameters
export function decodeNativeAppInfo(value: unknown): NativeAppInfo | null {
  const info = appInfoSchema.safeParse(value).data;

  if (!info) return null;

  if (info.phase !== "downloading") delete info.progress;

  // Older iOS hosts omit the store for App Store page updates.
  if (!info.store && info.managed === "page" && hostPlatform() === "ios") info.store = "App Store";

  return info;
}
