import { z } from "zod";
import type { ChatWidth } from "./chat-width";
import {
  decodeNativeShare,
  hasNativeBridge,
  listenToNativeHostServices,
  postNativeHostRaw,
  type NativeCommand,
  type NativeShare,
} from "./native-host";

export type SurfaceAppearance = "light" | "dark" | "system";

export type SurfaceShortcutAction = NativeCommand | "escape";

const surfaceCommandSchema = z.enum([
  "search",
  "switcher",
  "toggle-sidebar",
  "toggle-session-rail",
  "toggle-desktop",
  "settings",
  "board",
  "new-session",
]);

export type SurfaceCommand = z.infer<typeof surfaceCommandSchema>;

export type SurfaceBotMeta = {
  botId: string;
  isChat: boolean;
  isMain: boolean;
  sessionId?: number;
  taskKey?: string;
  taskTitle?: string;
  desktopAvailable: boolean;
  desktopOpen: boolean;
  desktopRunnerName?: string;
  automationFailed: boolean;
  instructionsDirty: boolean;
};

/**
 * Outbound DexShell/2 surface messages sent from the keep-alive Web Surface to
 * the host shell (either `dexHost` on native WebView or the JS callback on Web
 * Shadow DOM).
 */
export type SurfaceOutboundMessage =
  | { op: "ready"; embedded: true }
  | { op: "navigate"; path: string }
  | { op: "openExternal"; url: string }
  | { op: "shortcut"; action: SurfaceShortcutAction }
  | { op: "appearance"; value: SurfaceAppearance }
  | { op: "chatWidth"; value: ChatWidth }
  | { op: "canGoBack"; canGoBack: boolean }
  | ({ op: "botMeta" } & SurfaceBotMeta);

const safeInternalPathSchema = z.string().regex(/^\/(?!\/)[^\\]+$/);
const appearanceSchema = z.enum(["light", "dark", "system"]);
const chatWidthSchema = z.enum(["centered", "wide"]);

/**
 * Inbound DexShell/2 events delivered either as `window` CustomEvents (native
 * WebView) or as `{ name, detail }` JSON envelopes via `handle.post(rawJson)`
 * (Web Shadow DOM).
 */
const surfaceInboundEventSchema = z.discriminatedUnion("name", [
  z.object({ name: z.literal("dex-native-navigate"), detail: safeInternalPathSchema }),
  z.object({ name: z.literal("dex-native-appearance"), detail: appearanceSchema }),
  z.object({ name: z.literal("dex-native-chat-width"), detail: chatWidthSchema }),
  z.object({ name: z.literal("dex-native-command"), detail: surfaceCommandSchema }),
  z.object({ name: z.literal("dex-native-back"), detail: z.boolean().optional() }),
]);

export type SurfaceInboundEvent = z.infer<typeof surfaceInboundEventSchema>;

export function parseSurfaceInboundEvent(raw: string): SurfaceInboundEvent | null {
  try {
    const parsed: unknown = JSON.parse(raw);
    const result = surfaceInboundEventSchema.safeParse(parsed);

    return result.success ? result.data : null;
  } catch {
    return null;
  }
}

export function resolveSurfaceDark(appearance: SurfaceAppearance): boolean {
  if (appearance === "dark") return true;

  if (appearance === "light") return false;

  return Boolean(globalThis.matchMedia?.("(prefers-color-scheme: dark)").matches);
}

export type SurfaceBridgeHandlers = {
  onNavigate: (path: string) => void;
  onAppearance: (appearance: SurfaceAppearance) => void;
  onChatWidth: (chatWidth: ChatWidth) => void;
  onCommand?: (command: SurfaceCommand) => void;
  onBack?: () => void;
  onShare?: (share: NativeShare) => void;
  onReady?: () => void;
};

export type SurfaceBridge = {
  emit: (message: SurfaceOutboundMessage) => void;
  receiveRaw: (rawJson: string) => boolean;
  dispose: () => void;
};

/**
 * Creates a DexShell/2 surface bridge for the Web Shadow DOM transport
 * (`core.Native` direct callbacks, zero iframe).
 */
export function createShadowSurfaceBridge(
  onOutbound: (rawJson: string) => void,
  handlers: SurfaceBridgeHandlers,
): SurfaceBridge {
  return {
    emit(message) {
      onOutbound(JSON.stringify(message));
    },
    receiveRaw(rawJson) {
      const event = parseSurfaceInboundEvent(rawJson);

      if (!event) return false;

      switch (event.name) {
        case "dex-native-navigate":
          handlers.onNavigate(event.detail);

          return true;
        case "dex-native-appearance":
          handlers.onAppearance(event.detail);

          return true;
        case "dex-native-chat-width":
          handlers.onChatWidth(event.detail);

          return true;
        case "dex-native-command":
          handlers.onCommand?.(event.detail);

          return true;
        case "dex-native-back":
          handlers.onBack?.();

          return true;
      }
    },
    dispose() {},
  };
}

/**
 * Creates a DexShell/2 surface bridge for native WebView hosting
 * (`WKWebView` / Android `WorkspaceView`). Uses the existing `dexHost` and
 * `dex-native-*` CustomEvent channels with `embedded: true`.
 */
export function createNativeSurfaceBridge(handlers: SurfaceBridgeHandlers): SurfaceBridge {
  const abort = new AbortController();
  const { signal } = abort;
  const services = listenToNativeHostServices(signal);

  const emit = (message: SurfaceOutboundMessage) => {
    if (hasNativeBridge()) postNativeHostRaw(JSON.stringify(message));
  };

  const onNavigate = (event: Event) => {
    if (!(event instanceof CustomEvent)) return;

    const parsed = safeInternalPathSchema.safeParse(event.detail);

    if (parsed.success) handlers.onNavigate(parsed.data);
  };

  const onAppearance = (event: Event) => {
    if (!(event instanceof CustomEvent)) return;

    const parsed = appearanceSchema.safeParse(event.detail);

    if (parsed.success) handlers.onAppearance(parsed.data);
  };

  const onChatWidth = (event: Event) => {
    if (!(event instanceof CustomEvent)) return;

    const parsed = chatWidthSchema.safeParse(event.detail);

    if (parsed.success) handlers.onChatWidth(parsed.data);
  };

  const onCommand = (event: Event) => {
    if (!(event instanceof CustomEvent)) return;

    const parsed = surfaceCommandSchema.safeParse(event.detail);

    if (parsed.success) handlers.onCommand?.(parsed.data);
  };

  const onShare = (event: Event) => {
    if (!(event instanceof CustomEvent)) return;

    const draft = decodeNativeShare(event.detail);

    if (draft) handlers.onShare?.(draft);
  };

  const onBack = () => handlers.onBack?.();

  const onHostReady = () => {
    services.reset();
    emit({ op: "ready", embedded: true });
    handlers.onReady?.();
  };

  window.addEventListener("dex-native-navigate", onNavigate, { signal });
  window.addEventListener("dex-native-appearance", onAppearance, { signal });
  window.addEventListener("dex-native-chat-width", onChatWidth, { signal });
  window.addEventListener("dex-native-command", onCommand, { signal });
  window.addEventListener("dex-native-share", onShare, { signal });
  window.addEventListener("dex-native-back", onBack, { signal });
  window.addEventListener("dex-host-ready", onHostReady, { signal });

  onHostReady();

  return {
    emit,
    receiveRaw(rawJson) {
      const event = parseSurfaceInboundEvent(rawJson);

      if (!event) return false;

      window.dispatchEvent(new CustomEvent(event.name, { detail: event.detail }));

      return true;
    },
    dispose() {
      abort.abort();
      services.cleanup();

      if (hasNativeBridge()) postNativeHostRaw(JSON.stringify({ op: "unready" }));
    },
  };
}
