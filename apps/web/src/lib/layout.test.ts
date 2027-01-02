import { afterEach, expect, test, vi } from "vite-plus/test";
import { applyLayoutMode, DESKTOP_MEDIA_QUERY, getLayoutMode } from "./layout";

function stubViewport(initialWidth: number) {
  let width = initialWidth;
  const listeners = new Set<() => void>();

  const media = {
    get matches() {
      return width >= 1024;
    },
    media: DESKTOP_MEDIA_QUERY,
    addEventListener: (_type: string, listener: () => void) => listeners.add(listener),
    removeEventListener: (_type: string, listener: () => void) => listeners.delete(listener),
  };

  const matchMedia = vi.fn((query: string) => {
    expect(query).toBe(DESKTOP_MEDIA_QUERY);

    return media;
  });

  vi.stubGlobal("matchMedia", matchMedia);

  return {
    resize(nextWidth: number) {
      width = nextWidth;

      for (const listener of listeners) listener();
    },
    listenerCount: () => listeners.size,
  };
}

afterEach(() => vi.unstubAllGlobals());

test("classifies every viewport width into desktop or mobile only", () => {
  const viewport = stubViewport(390);

  const cases: readonly [number, "desktop" | "mobile"][] = [
    [390, "mobile"],
    [512, "mobile"],
    [760, "mobile"],
    [768, "mobile"],
    [800, "mobile"],
    [844, "mobile"],
    [1023, "mobile"],
    [1024, "desktop"],
    [1180, "desktop"],
    [1440, "desktop"],
  ];

  for (const [width, expected] of cases) {
    viewport.resize(width);
    expect(getLayoutMode(), `width ${width}`).toBe(expected);
  }
});

test("applyLayoutMode syncs dataset.layout on init and media changes, then cleans up", () => {
  const viewport = stubViewport(1023);
  const dataset: DOMStringMap = {};
  const root = { dataset };
  // SAFETY: applyLayoutMode only reads and mutates `root.dataset.layout`.
  const stop = applyLayoutMode(root as HTMLElement);

  expect(root.dataset.layout).toBe("mobile");
  expect(viewport.listenerCount()).toBe(1);

  viewport.resize(1024);
  expect(root.dataset.layout).toBe("desktop");

  viewport.resize(768);
  expect(root.dataset.layout).toBe("mobile");

  stop();
  expect(viewport.listenerCount()).toBe(0);
});
