import { useState } from "react";

export const PIN_THRESHOLD = 100;

export interface PinnedScroll {
  readonly pinned: { current: boolean };
  scrollToBottom(el: HTMLElement): void;
  onScroll(el: HTMLElement): boolean;
  pinToBottom(el: HTMLElement | null): void;
}

function createPinnedScroll(): PinnedScroll {
  const pinned = { current: true };
  let lastScrollTop = 0;

  function scrollToBottom(el: HTMLElement) {
    el.scrollTop = el.scrollHeight;
    lastScrollTop = el.scrollTop;
  }

  function onScroll(el: HTMLElement): boolean {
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

  function pinToBottom(el: HTMLElement | null) {
    pinned.current = true;

    if (el) scrollToBottom(el);
  }

  return {
    pinned,
    scrollToBottom,
    onScroll,
    pinToBottom,
  };
}

export function usePinnedScroll(): PinnedScroll {
  const [scroll] = useState(createPinnedScroll);

  return scroll;
}
