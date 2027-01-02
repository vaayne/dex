import { useSyncExternalStore } from "react";

/** Single structural breakpoint matching Tailwind `lg:` / `max-lg:` across all platforms. */
export const DESKTOP_MEDIA_QUERY = "(min-width: 64rem)";

export type LayoutMode = "desktop" | "mobile";

export function getLayoutMode(): LayoutMode {
  return globalThis.matchMedia?.(DESKTOP_MEDIA_QUERY).matches ? "desktop" : "mobile";
}

function writeLayoutDataset(mode: LayoutMode, root = globalThis.document?.documentElement) {
  if (root) root.dataset.layout = mode;
}

/** Sync `document.documentElement.dataset.layout` before first paint and on media changes. */
export function applyLayoutMode(root = globalThis.document?.documentElement): () => void {
  const media = globalThis.matchMedia?.(DESKTOP_MEDIA_QUERY);

  const sync = () => {
    const mode: LayoutMode = media?.matches ? "desktop" : "mobile";
    writeLayoutDataset(mode, root);
  };

  sync();

  if (!media) return () => {};

  media.addEventListener("change", sync);

  return () => media.removeEventListener("change", sync);
}

function subscribeLayoutMode(listener: () => void) {
  const media = globalThis.matchMedia?.(DESKTOP_MEDIA_QUERY);

  if (!media) return () => {};

  media.addEventListener("change", listener);

  return () => media.removeEventListener("change", listener);
}

export function useLayoutMode(): LayoutMode {
  return useSyncExternalStore(subscribeLayoutMode, getLayoutMode, getLayoutMode);
}
