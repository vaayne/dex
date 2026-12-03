import type { MouseEvent } from "react";
import type { BoardAttention } from "../api/generated/types.gen";

type Haptic = "selection" | "light" | "medium" | "success" | "warning" | "error";

type HostMessage =
  | { op: "ready"; commands: true; chrome: boolean }
  | { op: "windowDrag" | "windowTitleBarDoubleClick" }
  | { op: "unready" }
  | { op: "appearance"; value: "light" | "dark" | "system" }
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
  | { op: "revealArtifact" | "quickLookArtifact"; botId: string; name: string };

type NativeStatus = { op: "status"; working: number; attention: number; title: string; route: string };

export type NativeShare = { text: string; files: File[] };

export type NativeCommand = "settings" | "board" | "search" | "toggleSidebar";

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

export function isNativeMac(userAgent?: string): boolean {
  return isNativeWorkspace(userAgent) && agentTokens(userAgent).includes("DexPlatform/macOS");
}

export function isNativeMobile(userAgent?: string): boolean {
  const tokens = agentTokens(userAgent);

  return (
    tokens.includes("DexWorkspace/1") &&
    (tokens.includes("DexPlatform/iOS") || tokens.includes("DexPlatform/Android"))
  );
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
  const session = busy[0] ?? (attention > 0 ? summary.sessions.find((item) => item.question) : undefined);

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
  return !document.hasFocus() || document.hidden;
}

function isText(value: unknown): value is string {
  // eslint-disable-next-line anti-slop/no-runtime-typeof
  return typeof value === "string";
}

// Set up listeners before announcing readiness. Android may install its token before or after this.
export function listenToNativeShell(
  ready: boolean,
  handlers: {
    navigate(path: string): void;
    share(draft: NativeShare): void;
    command(command: NativeCommand): void;
    commandHost(ownsSearch: boolean): void;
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

  function announceReady() {
    postNativeHost({ op: "ready", commands: true, chrome: mac });
  }

  function hostReady() {
    if (!ready) return;
    announceReady();
    handlers.hostReady();
  }

  window.addEventListener("dex-native-navigate", navigate);
  window.addEventListener("dex-native-share", share);
  window.addEventListener("dex-native-command", command);
  window.addEventListener("dex-native-command-host", commandHost);
  window.addEventListener("dex-native-titlebar", titleBar);
  window.addEventListener("dex-host-ready", hostReady);

  if (ready) announceReady();

  return () => {
    window.removeEventListener("dex-native-navigate", navigate);
    window.removeEventListener("dex-native-share", share);
    window.removeEventListener("dex-native-command", command);
    window.removeEventListener("dex-native-command-host", commandHost);
    window.removeEventListener("dex-native-titlebar", titleBar);
    window.removeEventListener("dex-host-ready", hostReady);

    if (ready) {
      handlers.commandHost(false);

      if (mac && globalThis.document) applyMacTitleBar(document.documentElement);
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
      if (
        !(
          file instanceof Object &&
          "name" in file &&
          isText(file.name) &&
          "mime" in file &&
          isText(file.mime) &&
          "data" in file &&
          isText(file.data)
        )
      )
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

  return { text: value.text, files };
}
