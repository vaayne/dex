import { useEffect, useEffectEvent, useRef, type RefObject } from "react";
import { hasOpenOverlay, isEditable, isPlainKey } from "./keyboard";

export function useListKeyboard<T extends HTMLElement = HTMLDivElement>({
  enabled = true,
  search,
  onMove,
  onEscape,
}: {
  enabled?: boolean;
  search?: RefObject<HTMLInputElement | null>;
  onMove?: (row: HTMLElement) => void;
  onEscape?: () => boolean;
} = {}) {
  const ref = useRef<T>(null);

  const handleKey = useEffectEvent((event: KeyboardEvent) => {
    const { key, target } = event;

    if (key !== "ArrowDown" && key !== "ArrowUp" && key !== "Escape") return;

    const root = ref.current;

    if (!root || !root.getClientRects().length || root.closest("[inert]")) return;

    if (!(target instanceof HTMLElement) || !isPlainKey(event) || hasOpenOverlay()) return;

    const fromSearch = target === search?.current && key === "ArrowDown";
    const fromPage = target === document.body || target.id === "page-title";

    if (!fromSearch && !fromPage && !root.contains(target)) return;

    if (!fromSearch && isEditable(target)) return;

    const row = root.contains(target) ? target.closest<HTMLElement>("[data-list-row]") : null;

    if (key === "Escape") {
      if (onEscape?.() || row) {
        event.preventDefault();
        row?.blur();
      }

      return;
    }

    if (!row && !fromSearch && target.closest("a[href], button, [tabindex]:not([tabindex='-1'])")) return;

    const rows = [...root.querySelectorAll<HTMLElement>("[data-list-row]")].filter(
      (item) => item.getClientRects().length && !item.matches(":disabled, [aria-disabled='true']"),
    );

    const down = key === "ArrowDown";
    const current = row ? rows.indexOf(row) : -1;
    const index = current < 0 ? (down ? 0 : rows.length - 1) : current + (down ? 1 : -1);
    const next = rows[Math.max(0, Math.min(rows.length - 1, index))];

    if (!next) return;

    // Enter and Tab keep the behavior of the focused link or button.
    event.preventDefault();
    next.focus();

    if (next !== row) onMove?.(next);
  });

  useEffect(() => {
    if (!enabled) return;

    const onKeyDown = (event: KeyboardEvent) => handleKey(event);
    window.addEventListener("keydown", onKeyDown);

    return () => window.removeEventListener("keydown", onKeyDown);
  }, [enabled]);

  return ref;
}
