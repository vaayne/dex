import { z } from "zod";
import { createContext, type MouseEvent, useEffect, useEffectEvent, useSyncExternalStore } from "react";
import type { BoardAttention } from "../api/generated/types.gen";

type Haptic = "selection" | "light" | "medium" | "success" | "warning" | "error";

type HostMessage =
  | { op: "tailRemote"; url?: string; x?: number; y?: number; width?: number; height?: number }
  | { op: "tailRemoteExternal"; url: string }
  | { op: "embeddedQuota"; route: string; quota: QuotaSummary | null }
  | { op: "quotaClosed" }
  | { op: "ready"; commands: true; chrome: boolean; mobileTabs: boolean }
  | { op: "ready"; embedded: true }
  | { op: "openNativeRoute" | "embeddedRoute"; route: string }
  | {
      op: "embeddedTitle";
      route: string;
      title: string;
      main: boolean;
      channel?: string;
      automationId?: string;
      parentId?: number;
      parentBotId?: string;
      parentBotName?: string;
      parentTitle?: string;
      parentMain?: boolean;
      taskKey?: string;
      taskTitle?: string;
    }
  | { op: "embeddedDesktop"; route: string; available: boolean; open: boolean; runnerName: string }
  | { op: "embeddedOverlay"; open: boolean }
  | { op: "authRequired" }
  | { op: "mobileNav"; tab: MobileTab | "none"; canGoBack: boolean; hideTabBar: boolean }
  | { op: "windowDrag" | "windowTitleBarDoubleClick" }
  | { op: "unready" }
  | { op: "mcpOAuth"; url: string; nonce: string }
  | { op: "appearance"; value: "light" | "dark" | "system" }
  | { op: "chatWidth"; value: "centered" | "wide" }
  | { op: "checkAppUpdates" }
  | { op: "badge"; count: number }
  | NativeStatus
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

type NativeStatus = { op: "status"; working: number; attention: number; title: string; route: string };

export type NativeMcpOAuthResult = { status: "ok" | "cancelled" } | { status: "error"; error: string };

export type NativeAppUpdateManaged = "self" | "page" | "store" | "development" | "channel" | "unavailable";

export type NativeAppUpdatePhase = "idle" | "downloading" | "installing";

export type NativeAppInfo = {
  version: string;
  build?: string;
  managed: NativeAppUpdateManaged;
  store?: string;
  available?: string;
  lastCheck?: number;
  phase?: NativeAppUpdatePhase;
  progress?: number;
};

let nativeAppInfo: NativeAppInfo | null = null;
const appInfoListeners = new Set<() => void>();

function setNativeAppInfo(next: NativeAppInfo | null) {
  nativeAppInfo = next;
  appInfoListeners.forEach((listener) => listener());
}

function subscribeToAppInfo(listener: () => void) {
  appInfoListeners.add(listener);

  return () => appInfoListeners.delete(listener);
}

export function useNativeAppInfo(): NativeAppInfo | null {
  return useSyncExternalStore(
    subscribeToAppInfo,
    () => nativeAppInfo,
    () => nativeAppInfo,
  );
}

export function checkNativeAppUpdates() {
  postNativeHost({ op: "checkAppUpdates" });
}

let nativeOAuthSupported = false;
const nativeOAuthWaiters = new Map<string, (result: NativeMcpOAuthResult) => void>();

export type NativeShare = { text: string; files: File[]; botId?: string };

export type NativeCommand = "settings" | "board" | "search" | "toggleSidebar";

export const mobileTabRoutes = {
  bots: "/bots",
  board: "/board",
  integrations: "/integrations",
  settings: "/settings",
} as const;

export type MobileTab = keyof typeof mobileTabRoutes;

export type MobileParent = { to: string; label: string | null };

export function mobileParentRoute(path: string, botName?: string, lastBot?: string): MobileParent | null {
  const [area, id, subpage, detail] = path.split("/").filter(Boolean);

  if (area === "sessions")
    return lastBot ? { to: `/b/${lastBot}`, label: "Chat" } : { to: "/bots", label: "Bots" };

  if (area === "artifacts") return { to: "/bots", label: null };

  if (!id) return null;

  switch (area) {
    case "b":
      if (subpage === "integrations" || subpage === "secrets" || (subpage === "channels" && detail))
        return { to: `/b/${id}/bot`, label: "Bot settings" };

      if (subpage === "automations" && detail) return { to: `/b/${id}/automations`, label: "Automations" };

      return subpage ? { to: `/b/${id}`, label: botName || "Chat" } : { to: "/bots", label: "Bots" };
    case "board":
      return { to: "/board", label: "Board" };
    case "settings":
      return { to: "/settings", label: "Settings" };
    default:
      return null;
  }
}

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
    if (open && isNativeMobile()) return registerNativeBackOverlay(() => back());
  }, [open]);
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

export function isEmbeddedNativeWeb(userAgent?: string): boolean {
  return isNativeWorkspace(userAgent) && agentTokens(userAgent).includes("DexEmbedded/1");
}

export function supportsNativeHtmlPreview(userAgent?: string): boolean {
  const platform = hostPlatform(userAgent);

  return (
    (platform === "macos" || platform === "ios") &&
    isEmbeddedNativeWeb(userAgent) &&
    agentTokens(userAgent).includes("DexHtmlPreview/1")
  );
}

export function supportsNativeArtifactViewer(userAgent?: string): boolean {
  return isEmbeddedNativeWeb(userAgent) && agentTokens(userAgent).includes("DexArtifactViewer/1");
}

export const ArtifactPreviewVisibility = createContext(true);

export function isNativeOwnedRoute(path: string, userAgent?: string): boolean {
  // A phone embedded pane renders the Settings index itself: the native shell
  // sends the pane to /settings and expects it to stay there.
  if (/^\/settings\/?$/.test(path) && isEmbeddedNativeMobile(userAgent)) return false;

  return /^\/(?:bots|sessions|settings|b\/[\w-]+\/sessions)\/?$/.test(path);
}

export function handoffNativeRoute(pathname: string, href: string): boolean {
  if (!isNativeOwnedRoute(pathname)) return false;
  postNativeHost({ op: "openNativeRoute", route: href });

  return true;
}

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
  if (!isEmbeddedNativeWeb()) return false;

  const target = artifactLinkTarget(href);

  if (!target) return false;

  if (target.kind === "version")
    postNativeHost({ op: "saveArtifact", artifactId: target.artifactId, version: target.version });
  else postNativeHost({ op: "saveArtifact", botId: target.botId, name: target.name });

  return true;
}

export function isLocalNativeWorkspace(origin?: string, userAgent?: string): boolean {
  if (!isNativeWorkspace(userAgent)) return false;
  const location = globalThis.location;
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

/** A phone or tablet embedded pane, whose native shell sends it to /settings for the index. */
export function isEmbeddedNativeMobile(userAgent?: string): boolean {
  return isEmbeddedNativeWeb(userAgent) && isNativeMobile(userAgent);
}

export function supportsNativeMobileTabs(userAgent?: string): boolean {
  return isNativeMobile(userAgent) && agentTokens(userAgent).includes("DexMobileTabs/1");
}

export function postNativeHost(message: HostMessage) {
  if (!isNativeWorkspace() || !globalThis.window) return;
  const { __dexHostToken: token, dexHost, webkit } = window;

  if (token && dexHost) dexHost.postMessage(token, JSON.stringify(message));
  else webkit?.messageHandlers?.dexHost?.postMessage(JSON.stringify(message));
}

export function applyMacTitleBar(
  root: HTMLElement,
  state?: { left: number; merged: boolean; material: boolean },
) {
  root.classList.toggle("dex-macos-chrome", state?.merged === true);
  root.classList.toggle("dex-macos-vibrancy", state?.merged === true && state.material);

  if (state?.merged) root.style.setProperty("--dex-titlebar-left", `${state.left}px`);
  else root.style.removeProperty("--dex-titlebar-left");
}

export function applyMobileTabsClass(root: HTMLElement, enabled: boolean) {
  root.classList.toggle("dex-mobile-tabs", enabled);
}

export function titleBarDragProps() {
  if (!isNativeMac()) return {};

  return {
    onMouseDown(event: MouseEvent<HTMLElement>) {
      const { target, currentTarget, button, detail } = event;

      if (!document.documentElement.classList.contains("dex-macos-chrome") || button !== 0) return;

      // React also bubbles events from portals that live outside the header in the DOM.
      if (!(target instanceof Node) || !currentTarget.contains(target)) return;
      const element = target instanceof Element ? target : target.parentElement;

      if (
        element?.closest(
          'button, a, input, textarea, select, [role="button"], [role="menuitem"], [contenteditable], [data-no-drag]',
        )
      )
        return;

      if (detail !== 1 && detail !== 2) return;

      event.preventDefault();
      postNativeHost({ op: detail === 1 ? "windowDrag" : "windowTitleBarDoubleClick" });
    },
  };
}

export function playHaptic(name: Haptic) {
  if (isNativeMobile()) postNativeHost({ op: "haptic", name });
}

export function sessionRoute(botId: string, sessionSeg: string) {
  const base = `/b/${encodeURIComponent(botId)}`;

  return sessionSeg === "main" ? base : `${base}/s/${sessionSeg}`;
}

export function nativeStatus(summary: Pick<BoardAttention, "sessions"> | undefined, attention: number) {
  if (!summary) return;

  const busy = summary.sessions.filter((session) => session.busy);

  const waiting =
    attention > 0 ? summary.sessions.find((item) => item.state === "attention" || item.question) : undefined;

  const session = waiting ?? busy[0];

  const safe =
    session &&
    /^[\w-]+$/.test(session.botId) &&
    (session.main || (Number.isSafeInteger(session.id) && session.id > 0));

  const route = safe
    ? sessionRoute(session.botId, session.main ? "main" : String(session.id))
    : attention > 0 || busy.length > 0
      ? "/board"
      : "";

  return {
    op: "status",
    working: busy.length,
    attention,
    title: session?.title ?? "",
    route,
  } satisfies NativeStatus;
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
];

// eslint-disable-next-line anti-slop/no-unknown-parameters
function isNativeLength(value: unknown): value is number {
  // eslint-disable-next-line anti-slop/no-runtime-typeof
  return typeof value === "number" && Number.isFinite(value) && value >= 0;
}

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
});

const features = z.object({
  revealArtifact: z.boolean(),
  sameDeviceDesktop: z.boolean(),
  directDesktopExternal: z.boolean(),
  htmlPreview: z.boolean(),
  artifactViewer: z.boolean(),
});

const capabilities = features.extend({
  shell: z.enum(["iphone", "ipad", "androidPhone", "androidTablet", "mac"]),
  navigation: z.enum(["tabs", "split", "rail", "drawer"]),
  touch: z.boolean(),
  dynamicType: z.number().positive(),
});

type HostFeatures = z.infer<typeof features>;

type NativeCapabilities = z.infer<typeof capabilities>;

type HostCapabilities = Omit<NativeCapabilities, "shell"> & {
  shell: NativeCapabilities["shell"] | "web";
  safeArea: { top: number; right: number; bottom: number; left: number };
  keyboardHeight: number;
};

let injected: HostCapabilities | undefined;
const capabilityListeners = new Set<() => void>();

function setCapabilities(next?: HostCapabilities) {
  injected = next;
  capabilityListeners.forEach((listener) => listener());
}

function subscribeToCapabilities(listener: () => void) {
  capabilityListeners.add(listener);

  return () => capabilityListeners.delete(listener);
}

function fallbackFeatures(): HostFeatures {
  const localMac = isNativeMac() && isLocalNativeWorkspace();

  return {
    revealArtifact: localMac,
    sameDeviceDesktop: localMac,
    directDesktopExternal: hostPlatform() === "android",
    htmlPreview: supportsNativeHtmlPreview(),
    artifactViewer: supportsNativeArtifactViewer(),
  };
}

export function useHostFeatures(): HostFeatures {
  const current = useSyncExternalStore(
    subscribeToCapabilities,
    () => injected,
    () => injected,
  );

  return current ?? fallbackFeatures();
}

export function hostCapabilities(): HostCapabilities {
  if (injected) return injected;

  const platform = hostPlatform();

  const touch =
    isNativeMobile() || (platform === "web" && !!globalThis.matchMedia?.("(pointer: coarse)").matches);

  const width = globalThis.innerWidth ?? 0;
  const tablet = width >= 640 && (globalThis.innerHeight ?? 0) >= 500;
  const style = globalThis.document && globalThis.getComputedStyle?.(document.documentElement);

  const inset = (edge: string) =>
    Number.parseFloat(style?.getPropertyValue(`--dex-browser-${edge}`) ?? "") || 0;

  let shell: HostCapabilities["shell"] = "web";

  if (platform === "macos") shell = "mac";

  if (platform === "ios" && width) shell = tablet ? "ipad" : "iphone";

  if (platform === "android" && width) shell = tablet ? "androidTablet" : "androidPhone";

  return {
    ...fallbackFeatures(),
    shell,
    navigation: tablet
      ? width >= 1024 || touch
        ? "split"
        : "rail"
      : isNativeMobile() && width
        ? "tabs"
        : "drawer",
    touch,
    safeArea: { top: inset("top"), right: inset("right"), bottom: inset("bottom"), left: inset("left") },
    dynamicType: 1,
    keyboardHeight: 0,
  };
}

function geometry(event: Event) {
  if (!(event instanceof CustomEvent)) return;
  const sizes = measurements.safeParse(event.detail);

  if (!sizes.success) return;

  // Older hosts send only these five measurements.
  const { top, right, bottom, left, keyboard } = sizes.data;
  const values = [top, right, bottom, left, keyboard];
  geometryProperties.forEach((property, index) =>
    document.documentElement.style.setProperty(property, `${values[index]}px`),
  );

  const next = capabilities.safeParse(event.detail);

  if (next.success)
    setCapabilities({ ...next.data, safeArea: { top, right, bottom, left }, keyboardHeight: keyboard });
}

function clearGeometry() {
  setCapabilities();

  if (!globalThis.document) return;
  geometryProperties.forEach((property) => document.documentElement.style.removeProperty(property));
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

export function listenToEmbeddedShell(
  navigate: (href: string) => void,
  handlers: {
    onShare?: (share: NativeShare) => void;
    onBack?: () => void;
    onReady?: () => void;
    onCanvasVisible?: (visible: boolean) => void;
  } = {},
) {
  function share(event: Event) {
    if (!(event instanceof CustomEvent)) return;
    const draft = decodeNativeShare(event.detail);

    if (draft) handlers.onShare?.(draft);
  }

  function back() {
    handlers.onBack?.();
  }

  function route(event: Event) {
    if (!(event instanceof CustomEvent)) return;
    const href: unknown = event.detail;

    if (isText(href) && /^\/(?!\/)[^\\#]+$/.test(href)) navigate(href);
  }

  function canvasVisibility(event: Event) {
    if (event instanceof CustomEvent && (event.detail === false || event.detail === true))
      handlers.onCanvasVisible?.(event.detail);
  }

  function ready() {
    if (injected) clearGeometry();
    postNativeHost({ op: "ready", embedded: true });
    handlers.onReady?.();
  }

  function oauth(event: Event) {
    if (event instanceof CustomEvent && event.detail === true) nativeOAuthSupported = true;
  }

  function appInfo(event: Event) {
    if (!(event instanceof CustomEvent)) return;
    const decoded = decodeNativeAppInfo(event.detail);

    if (decoded) {
      // Older iOS hosts omit the store for App Store page updates.
      if (!decoded.store && decoded.managed === "page" && hostPlatform() === "ios")
        decoded.store = "App Store";
      setNativeAppInfo(decoded);
    }
  }

  window.addEventListener("dex-native-geometry", geometry);
  window.addEventListener("dex-native-navigate", route);
  window.addEventListener("dex-native-share", share);
  window.addEventListener("dex-native-back", back);
  window.addEventListener("dex-native-oauth", oauth);
  window.addEventListener("dex-native-oauth-result", nativeOAuthResult);
  window.addEventListener("dex-host-ready", ready);
  window.addEventListener("dex-native-canvas-visible", canvasVisibility);
  window.addEventListener("dex-native-app-info", appInfo);
  ready();

  return () => {
    window.removeEventListener("dex-native-geometry", geometry);
    clearGeometry();
    window.removeEventListener("dex-native-navigate", route);
    window.removeEventListener("dex-native-share", share);
    window.removeEventListener("dex-native-back", back);
    window.removeEventListener("dex-native-oauth", oauth);
    window.removeEventListener("dex-native-oauth-result", nativeOAuthResult);
    window.removeEventListener("dex-host-ready", ready);
    window.removeEventListener("dex-native-canvas-visible", canvasVisibility);
    window.removeEventListener("dex-native-app-info", appInfo);
    setNativeAppInfo(null);
    clearNativeOAuth();
    postNativeHost({ op: "unready" });
  };
}

// Set up listeners before announcing readiness. Android may install its token before or after this.
export function listenToNativeShell(
  ready: boolean,
  handlers: {
    navigate(path: string): void;
    share(draft: NativeShare): void;
    command(command: NativeCommand): void;
    commandHost(ownsSearch: boolean): void;
    mobileTabs(active: boolean): void;
    mobileTab(tab: MobileTab): void;
    mobileBack(): void;
    hostReady(): void;
  },
) {
  if (!isNativeWorkspace()) return;

  function navigate(event: Event) {
    if (!ready || !(event instanceof CustomEvent)) return;
    const path: unknown = event.detail;

    if (isText(path) && /^\/(?:b\/[\w-]+(?:\/[\w-]+)*|board(?:\/[\w-]+)*)$/.test(path))
      handlers.navigate(path);
  }

  function share(event: Event) {
    if (!ready || !(event instanceof CustomEvent)) return;
    const draft = decodeNativeShare(event.detail);

    if (draft) handlers.share(draft);
  }

  function command(event: Event) {
    if (!ready || !isNativeMac() || !(event instanceof CustomEvent)) return;
    const name: unknown = event.detail;

    if (name === "settings" || name === "board" || name === "search" || name === "toggleSidebar")
      handlers.command(name);
  }

  function commandHost(event: Event) {
    if (ready && isNativeMac() && event instanceof CustomEvent && event.detail === true)
      handlers.commandHost(true);
  }

  const mac = isNativeMac();
  const mobile = supportsNativeMobileTabs();

  function windowFocus(event: Event) {
    if (!ready || !mac || !(event instanceof CustomEvent)) return;
    const root = document.documentElement;
    const detail: unknown = event.detail;

    if (detail === null) delete root.dataset.windowFocused;
    else if (detail === true || detail === false) root.dataset.windowFocused = String(detail);
  }

  function mobileTabs(event: Event) {
    if (!ready || !mobile || !(event instanceof CustomEvent)) return;
    const active = event.detail === true;

    if (!active && event.detail !== false) return;
    applyMobileTabsClass(document.documentElement, active);
    handlers.mobileTabs(active);
  }

  function mobileTab(event: Event) {
    if (!ready || !mobile || !(event instanceof CustomEvent)) return;
    const tab: unknown = event.detail;

    if (tab === "bots" || tab === "board" || tab === "integrations" || tab === "settings")
      handlers.mobileTab(tab);
  }

  function mobileBack(event: Event) {
    if (ready && mobile && event instanceof CustomEvent && event.detail === true) handlers.mobileBack();
  }

  function titleBar(event: Event) {
    if (!ready || !mac || !(event instanceof CustomEvent)) return;
    const detail: unknown = event.detail;

    if (!(detail instanceof Object && "left" in detail && "merged" in detail && "material" in detail)) return;
    const { left, merged, material } = detail;

    // eslint-disable-next-line anti-slop/no-runtime-typeof
    if (typeof left !== "number" || !Number.isFinite(left) || left < 0) return;

    applyMacTitleBar(document.documentElement, {
      left,
      merged: merged === true,
      material: material === true,
    });
  }

  function oauthCapability(event: Event) {
    if (ready && event instanceof CustomEvent && event.detail === true) nativeOAuthSupported = true;
  }

  function oauthResult(event: Event) {
    if (ready) nativeOAuthResult(event);
  }

  function announceReady() {
    postNativeHost({ op: "ready", commands: true, chrome: mac, mobileTabs: mobile });
  }

  function hostReady() {
    if (!ready) return;
    clearGeometry();
    announceReady();
    handlers.hostReady();
  }

  window.addEventListener("dex-native-navigate", navigate);
  window.addEventListener("dex-native-share", share);
  window.addEventListener("dex-native-command", command);
  window.addEventListener("dex-native-command-host", commandHost);
  window.addEventListener("dex-native-titlebar", titleBar);
  window.addEventListener("dex-native-window-focus", windowFocus);

  if (ready) window.addEventListener("dex-native-geometry", geometry);
  window.addEventListener("dex-native-mobile-tabs", mobileTabs);
  window.addEventListener("dex-native-tab", mobileTab);
  window.addEventListener("dex-native-back", mobileBack);
  window.addEventListener("dex-native-oauth", oauthCapability);
  window.addEventListener("dex-native-oauth-result", oauthResult);
  window.addEventListener("dex-host-ready", hostReady);

  if (ready) announceReady();

  return () => {
    window.removeEventListener("dex-native-navigate", navigate);
    window.removeEventListener("dex-native-share", share);
    window.removeEventListener("dex-native-command", command);
    window.removeEventListener("dex-native-command-host", commandHost);
    window.removeEventListener("dex-native-titlebar", titleBar);
    window.removeEventListener("dex-native-window-focus", windowFocus);
    window.removeEventListener("dex-native-geometry", geometry);
    window.removeEventListener("dex-native-mobile-tabs", mobileTabs);
    window.removeEventListener("dex-native-tab", mobileTab);
    window.removeEventListener("dex-native-back", mobileBack);
    window.removeEventListener("dex-native-oauth", oauthCapability);
    window.removeEventListener("dex-native-oauth-result", oauthResult);
    window.removeEventListener("dex-host-ready", hostReady);

    clearNativeOAuth();

    if (ready) {
      handlers.commandHost(false);

      if (mac && globalThis.document) {
        const root = document.documentElement;

        delete root.dataset.windowFocused;
        applyMacTitleBar(root);
      }

      clearGeometry();

      if (mobile) {
        if (globalThis.document) applyMobileTabsClass(document.documentElement, false);
        handlers.mobileTabs(false);
      }
    }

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

function isManagedKind(value: unknown): value is NativeAppUpdateManaged {
  return (
    value === "self" ||
    value === "page" ||
    value === "store" ||
    value === "development" ||
    value === "channel" ||
    value === "unavailable"
  );
}

function isUpdatePhase(value: unknown): value is NativeAppUpdatePhase {
  return value === "idle" || value === "downloading" || value === "installing";
}

// Validate the detail from the native dex-native-app-info CustomEvent.
// eslint-disable-next-line anti-slop/no-unknown-parameters
export function decodeNativeAppInfo(value: unknown): NativeAppInfo | null {
  if (!(value && value instanceof Object && "version" in value && isText(value.version))) return null;

  if (!("managed" in value && isManagedKind(value.managed))) return null;

  const info: NativeAppInfo = {
    version: value.version,
    managed: value.managed,
  };

  if ("build" in value && isText(value.build) && value.build) info.build = value.build;

  if ("store" in value && isText(value.store) && value.store) info.store = value.store;

  if ("available" in value && isText(value.available) && value.available) info.available = value.available;

  if ("lastCheck" in value && isNativeLength(value.lastCheck) && value.lastCheck > 0)
    info.lastCheck = value.lastCheck;

  if ("phase" in value && isUpdatePhase(value.phase)) info.phase = value.phase;

  if (
    info.phase === "downloading" &&
    "progress" in value &&
    isNativeLength(value.progress) &&
    value.progress <= 100
  )
    info.progress = value.progress;

  return info;
}

export type QuotaSummary = {
  current: boolean;
  name: string;
  mode: string;
  label: string;
  warning: boolean;
  extra: string;
  others: number;
  status: string;
  windows: { label: string; text: string; value: number; low: boolean }[];
  kind: "codex" | "claude" | "antigravity" | "gemini" | "deepseek" | "cursor" | "opencode" | "unknown";
};
