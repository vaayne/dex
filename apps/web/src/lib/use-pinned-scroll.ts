import { useState } from "react";

export const PIN_THRESHOLD = 100;

export interface ScrollContainer {
  clientHeight: number;
  scrollHeight: number;
  scrollTop: number;
}

export interface PinnedScroll {
  readonly pinned: { current: boolean };
  scrollToBottom(el: ScrollContainer): void;
  onScroll(el: ScrollContainer): boolean;
  pinToBottom(el: ScrollContainer | null): void;
  restoreOnVisible(el: ScrollContainer | null): void;
}

export function createPinnedScroll(): PinnedScroll {
  const pinned = { current: true };
  let lastScrollTop = 0;

  function scrollToBottom(el: ScrollContainer) {
    if (el.clientHeight === 0) return;

    el.scrollTop = el.scrollHeight;
    lastScrollTop = el.scrollTop;
  }

  function onScroll(el: ScrollContainer): boolean {
    if (el.clientHeight === 0) return pinned.current;

    const top = el.scrollTop;
    const nearBottom = el.scrollHeight - top - el.clientHeight < PIN_THRESHOLD;
    const movedUp = top < lastScrollTop;

    lastScrollTop = top;

    if (nearBottom) {
      pinned.current = true;
    } else if (pinned.current && movedUp) {
      // Only unpin on upward movement so async height growth does not unpin before ResizeObserver runs.
      pinned.current = false;
    }

    return pinned.current;
  }

  function pinToBottom(el: ScrollContainer | null) {
    pinned.current = true;

    if (el) scrollToBottom(el);
  }

  function restoreOnVisible(el: ScrollContainer | null) {
    if (!el || el.clientHeight === 0) return;

    if (pinned.current) {
      scrollToBottom(el);
    } else {
      el.scrollTop = lastScrollTop;
      lastScrollTop = el.scrollTop;
    }
  }

  return {
    pinned,
    scrollToBottom,
    onScroll,
    pinToBottom,
    restoreOnVisible,
  };
}

export function usePinnedScroll(): PinnedScroll {
  const [scroll] = useState(createPinnedScroll);

  return scroll;
}
