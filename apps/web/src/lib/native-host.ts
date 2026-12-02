import type { BoardAttention } from "../api/generated/types.gen";

type Haptic = "selection" | "light" | "medium" | "success" | "warning" | "error";

type HostMessage =
  | { op: "ready" | "unready" }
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
  handlers: { navigate(path: string): void; share(draft: NativeShare): void; hostReady(): void },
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

  function hostReady() {
    if (ready) {
      postNativeHost({ op: "ready" });
      handlers.hostReady();
    }
  }

  window.addEventListener("dex-native-navigate", navigate);
  window.addEventListener("dex-native-share", share);
  window.addEventListener("dex-host-ready", hostReady);

  if (ready) postNativeHost({ op: "ready" });

  return () => {
    window.removeEventListener("dex-native-navigate", navigate);
    window.removeEventListener("dex-native-share", share);
    window.removeEventListener("dex-host-ready", hostReady);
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
