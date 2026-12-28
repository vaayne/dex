import { useEffect, useRef, type KeyboardEvent, type PointerEvent } from "react";
import { cn } from "../lib/utils";

type Props = {
  side: "left" | "right";
  label: string;
  controls: string;
  width: number;
  min: number;
  max: number;
  defaultWidth: number;
  onCommit: (width: number) => void;
  onCollapse: () => void;
};

export function SidebarResizer({
  side,
  label,
  controls,
  width,
  min,
  max,
  defaultWidth,
  onCommit,
  onCollapse,
}: Props) {
  const cancel = useRef<(() => void) | null>(null);
  const direction = side === "left" ? 1 : -1;
  const clamp = (value: number) => Math.min(max, Math.max(min, value));

  useEffect(() => () => cancel.current?.(), []);

  function startResize(event: PointerEvent<HTMLDivElement>) {
    if (event.button !== 0 || !event.isPrimary || cancel.current) return;
    event.preventDefault();

    const handle = event.currentTarget;
    const panel = handle.parentElement!;
    const { pointerId, clientX } = event;
    const style = document.documentElement.style;
    const { cursor, userSelect } = style;
    let next = width;

    handle.dataset.resizing = "";
    style.cursor = "col-resize";
    style.userSelect = "none";

    // WebKit can lose pointer capture before pointerup. Track the drag on the window.
    function move(e: globalThis.PointerEvent) {
      if (e.pointerId !== pointerId) return;

      next = clamp(Math.round(width + direction * (e.clientX - clientX)));
      panel.style.width = `${next}px`;
      handle.setAttribute("aria-valuenow", String(next));
    }

    function finish(e?: globalThis.PointerEvent) {
      if (e && e.pointerId !== pointerId) return;

      cancel.current = null;
      delete handle.dataset.resizing;
      style.cursor = cursor;
      style.userSelect = userSelect;
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", finish);
      window.removeEventListener("pointercancel", finish);
      window.removeEventListener("blur", abort);

      if (e?.type === "pointerup") {
        if (next !== width) onCommit(next);
      } else {
        panel.style.width = `${width}px`;
        handle.setAttribute("aria-valuenow", String(width));
      }
    }

    const abort = () => finish();
    cancel.current = abort;
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", finish);
    window.addEventListener("pointercancel", finish);
    window.addEventListener("blur", abort);
  }

  function resizeByKey(event: KeyboardEvent<HTMLDivElement>) {
    switch (event.key) {
      case "ArrowLeft":
        onCommit(clamp(width - 20 * direction));
        break;
      case "ArrowRight":
        onCommit(clamp(width + 20 * direction));
        break;
      case "Home":
        onCommit(min);
        break;
      case "End":
        onCommit(max);
        break;
      case "Enter":
        onCollapse();
        break;
      default:
        return;
    }

    event.preventDefault();
  }

  return (
    <div
      role="separator"
      aria-label={label}
      aria-controls={controls}
      aria-orientation="vertical"
      aria-valuemin={min}
      aria-valuemax={max}
      aria-valuenow={width}
      tabIndex={0}
      className={cn(
        "dex-sidebar-resize absolute inset-y-0 z-20 w-3 cursor-col-resize touch-none outline-none before:absolute before:inset-y-0 before:left-1/2 before:w-0.5 before:-translate-x-1/2 hover:before:bg-ring/60 focus-visible:before:bg-ring data-resizing:before:bg-ring",
        side === "left" ? "-right-1.5" : "-left-1.5",
      )}
      onPointerDown={startResize}
      onDoubleClick={() => onCommit(defaultWidth)}
      onKeyDown={resizeByKey}
    />
  );
}
