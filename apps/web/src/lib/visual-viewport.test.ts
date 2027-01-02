import { afterEach, expect, test, vi } from "vite-plus/test";
import { applyVisualViewport, getShortViewport, SHORT_VIEWPORT_HEIGHT } from "./visual-viewport";

function createRoot(initialClientHeight: number) {
  const styles = new Map<string, string>();
  const dataset: DOMStringMap = {};

  return {
    clientHeight: initialClientHeight,
    dataset,
    style: {
      setProperty: (name: string, value: string) => {
        styles.set(name, value);
      },
      removeProperty: (name: string) => {
        const prev = styles.get(name) ?? "";
        styles.delete(name);

        return prev;
      },
    },
    styles,
  };
}

function createTarget() {
  const listeners = new Map<string, Set<() => void>>();

  return {
    addEventListener(type: string, fn: () => void) {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type)!.add(fn);
    },
    removeEventListener(type: string, fn: () => void) {
      listeners.get(type)?.delete(fn);
    },
    emit(type: string) {
      for (const fn of listeners.get(type) ?? []) fn();
    },
    listenerCount(type: string) {
      return listeners.get(type)?.size ?? 0;
    },
  };
}

function stubViewportHost(initial: {
  innerHeight: number;
  vvHeight: number;
  offsetTop?: number;
  scale?: number;
}) {
  const winEvents = createTarget();
  const vvEvents = createTarget();

  const state = {
    innerHeight: initial.innerHeight,
    vvHeight: initial.vvHeight,
    offsetTop: initial.offsetTop ?? 0,
    scale: initial.scale ?? 1,
  };

  const pendingFrames = new Map<number, () => void>();
  let nextFrameId = 1;

  const visualViewport = {
    get height() {
      return state.vvHeight;
    },
    get offsetTop() {
      return state.offsetTop;
    },
    get scale() {
      return state.scale;
    },
    addEventListener: vvEvents.addEventListener,
    removeEventListener: vvEvents.removeEventListener,
  };

  const win = {
    get innerHeight() {
      return state.innerHeight;
    },
    visualViewport,
    addEventListener: winEvents.addEventListener,
    removeEventListener: winEvents.removeEventListener,
    requestAnimationFrame(cb: () => void) {
      const id = nextFrameId++;
      pendingFrames.set(id, cb);

      return id;
    },
    cancelAnimationFrame(id: number) {
      pendingFrames.delete(id);
    },
  };

  vi.stubGlobal("window", win);

  return {
    state,
    winEvents,
    vvEvents,
    flushFrames() {
      const callbacks = [...pendingFrames.values()];
      pendingFrames.clear();

      for (const cb of callbacks) cb();
    },
    pendingCount: () => pendingFrames.size,
  };
}

afterEach(() => {
  vi.unstubAllGlobals();
});

test("tracks visualViewport shrink and offsetTop under resizes-visual, and clears on dismiss or pinch-zoom", () => {
  const host = stubViewportHost({ innerHeight: 1237, vvHeight: 1237 });
  const root = createRoot(1237);
  const stop = applyVisualViewport(root);

  try {
    // At rest, layout and visual viewport match: no override is applied.
    expect(root.dataset.visualViewport).toBeUndefined();
    expect(root.styles.get("--dex-viewport-height")).toBeUndefined();
    expect(getShortViewport()).toBe(false);

    // Keyboard opens without shrinking layout viewport (resizes-visual on 1679x1237).
    host.state.vvHeight = 610.6;
    host.state.offsetTop = 24.4;
    // Same-frame resize + scroll coalesce into one rAF commit.
    host.vvEvents.emit("resize");
    host.vvEvents.emit("scroll");
    expect(host.pendingCount()).toBe(1);
    host.flushFrames();

    expect(root.dataset.visualViewport).toBe("active");
    expect(root.dataset.visualViewportInset).toBe("true");
    expect(root.styles.get("--dex-viewport-height")).toBe("610px");
    expect(root.styles.get("--dex-viewport-top")).toBe("24px");
    expect(getShortViewport()).toBe(false);

    // Pinch-zoom (scale > 1) disables the override so browser zoom stays intact.
    host.state.scale = 2;
    host.vvEvents.emit("resize");
    host.flushFrames();
    expect(root.dataset.visualViewport).toBeUndefined();
    expect(root.styles.get("--dex-viewport-height")).toBeUndefined();

    // Return to scale=1 and dismiss keyboard: clean state, zero residual properties.
    host.state.scale = 1;
    host.state.vvHeight = 1237;
    host.state.offsetTop = 0;
    host.vvEvents.emit("resize");
    host.flushFrames();
    expect(root.dataset.visualViewport).toBeUndefined();
    expect(root.styles.get("--dex-viewport-top")).toBeUndefined();
  } finally {
    stop();
  }

  expect(host.vvEvents.listenerCount("resize")).toBe(0);
  expect(host.winEvents.listenerCount("resize")).toBe(0);
});

test("avoids double compensation when layout viewport already resizes and toggles shortViewport cleanly", () => {
  const host = stubViewportHost({ innerHeight: 844, vvHeight: 844 });
  const root = createRoot(844);
  const stop = applyVisualViewport(root);

  try {
    // Android resizes-content or native WebView resizes layout + visual viewport together to 200px.
    host.state.innerHeight = 200;
    host.state.vvHeight = 200;
    root.clientHeight = 200;
    host.winEvents.emit("resize");
    host.flushFrames();

    expect(root.dataset.visualViewport).toBeUndefined();
    expect(root.styles.get("--dex-viewport-height")).toBeUndefined();
    expect(root.dataset.shortViewport).toBe("true");
    expect(getShortViewport()).toBe(true);

    // Rotating or dismissing restores normal height (>= SHORT_VIEWPORT_HEIGHT).
    host.state.innerHeight = SHORT_VIEWPORT_HEIGHT;
    host.state.vvHeight = SHORT_VIEWPORT_HEIGHT;
    root.clientHeight = SHORT_VIEWPORT_HEIGHT;
    host.winEvents.emit("orientationchange");
    host.flushFrames();

    expect(root.dataset.shortViewport).toBeUndefined();
    expect(getShortViewport()).toBe(false);
  } finally {
    stop();
  }
});
