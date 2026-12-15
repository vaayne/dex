import { expect, test } from "vite-plus/test";
import { createPinnedScroll, PIN_THRESHOLD, type ScrollContainer } from "./use-pinned-scroll";

function makeScroller(initial: { clientHeight: number; scrollHeight: number; scrollTop?: number }) {
  let scrollTop = initial.scrollTop ?? 0;

  const el: ScrollContainer = {
    clientHeight: initial.clientHeight,
    scrollHeight: initial.scrollHeight,
    get scrollTop() {
      return scrollTop;
    },
    set scrollTop(value: number) {
      const max = Math.max(0, el.scrollHeight - el.clientHeight);

      scrollTop = Math.max(0, Math.min(value, max));
    },
  };

  return el;
}

test("stays pinned when scrollHeight grows asynchronously before the queued scroll event fires", () => {
  const scroll = createPinnedScroll();
  const el = makeScroller({ clientHeight: 500, scrollHeight: 1000 });

  scroll.scrollToBottom(el);
  expect(el.scrollTop).toBe(500);
  expect(scroll.pinned.current).toBe(true);

  // Simulate async content expansion (e.g. Mermaid diagram) before the scroll event fires.
  el.scrollHeight = 1600;
  expect(scroll.onScroll(el)).toBe(true);
  expect(scroll.pinned.current).toBe(true);
});

test("unpins when scrolling upward away from the bottom and re-pins when scrolling back", () => {
  const scroll = createPinnedScroll();
  const el = makeScroller({ clientHeight: 500, scrollHeight: 1500 });

  scroll.scrollToBottom(el);
  expect(el.scrollTop).toBe(1000);

  // Scroll upward past PIN_THRESHOLD.
  el.scrollTop = 1000 - PIN_THRESHOLD - 20;
  expect(scroll.onScroll(el)).toBe(false);
  expect(scroll.pinned.current).toBe(false);

  // Additional content growth while unpinned does not re-pin.
  el.scrollHeight = 2000;
  expect(scroll.onScroll(el)).toBe(false);
  expect(scroll.pinned.current).toBe(false);

  // Scrolling back within PIN_THRESHOLD re-pins.
  el.scrollTop = el.scrollHeight - el.clientHeight - (PIN_THRESHOLD - 10);
  expect(scroll.onScroll(el)).toBe(true);
  expect(scroll.pinned.current).toBe(true);
});

test("ignores scroll and scrollToBottom when hidden (clientHeight === 0)", () => {
  const scroll = createPinnedScroll();
  const el = makeScroller({ clientHeight: 500, scrollHeight: 1500 });

  scroll.scrollToBottom(el);
  expect(el.scrollTop).toBe(1000);

  // Element becomes hidden (display: none) and browser resets scrollTop to 0.
  el.clientHeight = 0;
  el.scrollTop = 0;
  expect(scroll.onScroll(el)).toBe(true);
  expect(scroll.pinned.current).toBe(true);

  scroll.scrollToBottom(el);
  expect(el.scrollTop).toBe(0);

  // When visible again, restoreOnVisible snaps back to the bottom.
  el.clientHeight = 500;
  scroll.restoreOnVisible(el);
  expect(el.scrollTop).toBe(1000);
  expect(scroll.pinned.current).toBe(true);
});

test("stays pinned when content shrinks and browser clamps scrollTop", () => {
  const scroll = createPinnedScroll();
  const el = makeScroller({ clientHeight: 500, scrollHeight: 2000 });

  scroll.scrollToBottom(el);
  expect(el.scrollTop).toBe(1500);

  // Content shrinks; browser clamps scrollTop down to the new bottom.
  el.scrollHeight = 1000;
  el.scrollTop = 500;
  expect(scroll.onScroll(el)).toBe(true);
  expect(scroll.pinned.current).toBe(true);
});

test("restoreOnVisible preserves scroll position when unpinned and pinToBottom snaps back", () => {
  const scroll = createPinnedScroll();
  const el = makeScroller({ clientHeight: 500, scrollHeight: 1500 });

  scroll.scrollToBottom(el);
  el.scrollTop = 400;
  expect(scroll.onScroll(el)).toBe(false);

  // Hide and reset scrollTop as the browser does for display: none.
  el.clientHeight = 0;
  el.scrollTop = 0;
  expect(scroll.onScroll(el)).toBe(false);

  // Restore visibility without losing the user's scroll position.
  el.clientHeight = 500;
  scroll.restoreOnVisible(el);
  expect(el.scrollTop).toBe(400);
  expect(scroll.pinned.current).toBe(false);

  // Clicking Jump to latest re-pins and scrolls to the bottom.
  scroll.pinToBottom(el);
  expect(el.scrollTop).toBe(1000);
  expect(scroll.pinned.current).toBe(true);
});
