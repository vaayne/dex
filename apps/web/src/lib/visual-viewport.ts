import { useSyncExternalStore } from "react";

/** Effective viewport height below 28rem switches the composer to its compact single-row layout. */
export const SHORT_VIEWPORT_HEIGHT = 448;

let shortViewport = false;
const listeners = new Set<() => void>();

function notify() {
  for (const listener of listeners) listener();
}

function subscribeShortViewport(listener: () => void) {
  listeners.add(listener);

  return () => listeners.delete(listener);
}

export function getShortViewport(): boolean {
  return shortViewport;
}

export function useShortViewport(): boolean {
  return useSyncExternalStore(subscribeShortViewport, getShortViewport, () => false);
}

type ViewportState = {
  active: boolean;
  inset: boolean;
  heightPx: string;
  topPx: string;
  short: boolean;
};

type ViewportRoot = {
  readonly clientHeight: number;
  readonly dataset: DOMStringMap;
  readonly style: Pick<CSSStyleDeclaration, "setProperty" | "removeProperty">;
};

function measureViewport(root: ViewportRoot): ViewportState {
  const win = globalThis.window;

  if (!win) return { active: false, inset: false, heightPx: "", topPx: "", short: false };

  const layoutHeight = Math.min(win.innerHeight, root.clientHeight || win.innerHeight);
  const vv = win.visualViewport;

  if (!vv) {
    return {
      active: false,
      inset: false,
      heightPx: "",
      topPx: "",
      short: layoutHeight > 0 && layoutHeight < SHORT_VIEWPORT_HEIGHT,
    };
  }

  // Keep native pinch-zoom and panning intact whenever the user zooms in or out.
  const zoomed = Math.abs(vv.scale - 1) > 0.01;
  const heightInset = zoomed ? 0 : Math.max(0, layoutHeight - vv.height);
  const offsetTop = zoomed ? 0 : Math.max(0, vv.offsetTop);
  const active = !zoomed && (heightInset > 1 || offsetTop > 1);
  const effectiveHeight = active ? Math.floor(vv.height) : layoutHeight;

  return {
    active,
    inset: heightInset > 1,
    heightPx: active ? `${effectiveHeight}px` : "",
    topPx: active ? `${Math.round(offsetTop)}px` : "",
    short: effectiveHeight > 0 && effectiveHeight < SHORT_VIEWPORT_HEIGHT,
  };
}

/**
 * Keeps the app shell aligned with the visual viewport whenever a browser shrinks or shifts
 * only the visual viewport (e.g. iOS Safari or Android resizes-visual) without double-compensating
 * hosts that already resize the layout viewport (Android resizes-content or native WebViews).
 */
export function applyVisualViewport(
  root: ViewportRoot | undefined = globalThis.document?.documentElement,
): () => void {
  const win = globalThis.window;

  if (!root || !win) return () => {};

  let applied: ViewportState | null = null;
  let frame = 0;

  const commit = (next: ViewportState) => {
    if (
      applied &&
      applied.active === next.active &&
      applied.inset === next.inset &&
      applied.heightPx === next.heightPx &&
      applied.topPx === next.topPx &&
      applied.short === next.short
    ) {
      return;
    }

    applied = next;

    if (next.active) {
      root.dataset.visualViewport = "active";
      root.dataset.visualViewportInset = next.inset ? "true" : "false";
      root.style.setProperty("--dex-viewport-height", next.heightPx);
      root.style.setProperty("--dex-viewport-top", next.topPx);
    } else {
      delete root.dataset.visualViewport;
      delete root.dataset.visualViewportInset;
      root.style.removeProperty("--dex-viewport-height");
      root.style.removeProperty("--dex-viewport-top");
    }

    if (next.short) root.dataset.shortViewport = "true";
    else delete root.dataset.shortViewport;

    if (shortViewport !== next.short) {
      shortViewport = next.short;
      notify();
    }
  };

  const sync = () => {
    frame = 0;
    commit(measureViewport(root));
  };

  const schedule = () => {
    if (frame) return;

    if (win.requestAnimationFrame) frame = win.requestAnimationFrame(sync);
    else sync();
  };

  sync();

  const vv = win.visualViewport;
  vv?.addEventListener("resize", schedule);
  vv?.addEventListener("scroll", schedule);
  win.addEventListener("resize", schedule);
  win.addEventListener("orientationchange", schedule);

  return () => {
    if (frame) win.cancelAnimationFrame?.(frame);

    vv?.removeEventListener("resize", schedule);
    vv?.removeEventListener("scroll", schedule);
    win.removeEventListener("resize", schedule);
    win.removeEventListener("orientationchange", schedule);
    delete root.dataset.visualViewport;
    delete root.dataset.visualViewportInset;
    delete root.dataset.shortViewport;
    root.style.removeProperty("--dex-viewport-height");
    root.style.removeProperty("--dex-viewport-top");

    if (shortViewport) {
      shortViewport = false;
      notify();
    }
  };
}
