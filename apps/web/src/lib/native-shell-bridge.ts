import { useEffect, useSyncExternalStore } from "react";
import { z } from "zod";

export const nativeShellSurfaceSchema = z.enum([
  "connect",
  "switcher",
  "incompatible",
  "quick-ask-notice",
  "quick-ask-incompatible",
]);

export type NativeShellSurface = z.infer<typeof nativeShellSurfaceSchema>;

export const nativeShellStateSchema = z.object({
  surface: nativeShellSurfaceSchema,
  phase: z.enum(["edit", "checking", "clearing", "offline", "online"]),
  mac: z.boolean(),
  currentTarget: z.string(),
  attemptTarget: z.string(),
  savedWorkspaces: z.array(z.string()),
  needTokenTarget: z.string(),
  statusText: z.string(),
  isError: z.boolean(),
  canRetry: z.boolean(),
  canReturn: z.boolean(),
  busy: z.boolean(),
  addingServer: z.boolean(),
  defaultAddress: z.string(),
  noticeTitle: z.string().optional(),
  noticeDetail: z.string().optional(),
  appearance: z.enum(["system", "light", "dark"]).optional(),
});

export type NativeShellState = z.infer<typeof nativeShellStateSchema>;

export type NativeShellMessage =
  | { op: "ready" }
  | { op: "connect"; address: string; token?: string }
  | { op: "selectWorkspace"; target: string }
  | { op: "forgetWorkspace"; target: string }
  | { op: "retry" }
  | { op: "returnToWorkspace" }
  | { op: "showAddServer"; show: boolean }
  | { op: "openSwitcher" }
  | { op: "closeSwitcher" }
  | { op: "openMain" }
  | { op: "hideQuickAsk" };

type ShellBridgeWindow = Window & {
  __dexShellToken?: string;
  __dexShellState?: unknown;
  dexShell?: { postMessage(token: string, message: string): void };
  webkit?: { messageHandlers?: { dexShell?: { postMessage(message: string): void } } };
};

function shellWindow(): ShellBridgeWindow | undefined {
  return globalThis.window;
}

export function isNativeShellSurface(): boolean {
  const win = shellWindow();

  if (!win) return false;

  return (
    globalThis.navigator?.userAgent?.includes("DexShellSurface/1") ||
    Boolean(win.dexShell) ||
    Boolean(win.webkit?.messageHandlers?.dexShell)
  );
}

let currentState: NativeShellState | null = null;
const listeners = new Set<() => void>();

function notify() {
  listeners.forEach((listener) => listener());
}

function applyParsedState(parsed: NativeShellState) {
  currentState = parsed;
  const root = globalThis.document?.documentElement;

  if (root && parsed.appearance) {
    if (parsed.appearance === "dark") root.classList.add("dark");
    else if (parsed.appearance === "light") root.classList.remove("dark");
  }

  notify();
}

export function setNativeShellStateForTest(state: NativeShellState | null) {
  currentState = state;
  notify();
}

export function postNativeShell(message: NativeShellMessage): boolean {
  const win = shellWindow();

  if (!win) return false;

  const payload = JSON.stringify(message);

  if (win.webkit?.messageHandlers?.dexShell) {
    win.webkit.messageHandlers.dexShell.postMessage(payload);

    return true;
  }

  // eslint-disable-next-line no-underscore-dangle
  const bridgeToken = win.__dexShellToken;

  if (win.dexShell && bridgeToken) {
    win.dexShell.postMessage(bridgeToken, payload);

    return true;
  }

  return false;
}

export function useNativeShellState(): NativeShellState | null {
  useEffect(() => {
    const win = shellWindow();

    if (!win) return;

    // eslint-disable-next-line no-underscore-dangle
    const initial = nativeShellStateSchema.safeParse(win.__dexShellState);

    if (initial.success) applyParsedState(initial.data);

    const onState = (event: Event) => {
      if (!(event instanceof CustomEvent)) return;

      const parsed = nativeShellStateSchema.safeParse(event.detail);

      if (parsed.success) applyParsedState(parsed.data);
    };

    const onReady = () => {
      postNativeShell({ op: "ready" });
    };

    win.addEventListener("dex-shell-state", onState);
    win.addEventListener("dex-shell-ready", onReady);
    postNativeShell({ op: "ready" });

    return () => {
      win.removeEventListener("dex-shell-state", onState);
      win.removeEventListener("dex-shell-ready", onReady);
    };
  }, []);

  return useSyncExternalStore(
    (listener) => {
      listeners.add(listener);

      return () => listeners.delete(listener);
    },
    () => currentState,
    () => currentState,
  );
}
