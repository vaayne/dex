import { useEffect, useState, type RefObject } from "react";
import { cn } from "@/lib/utils";

export function useScrollFade(
  ref: RefObject<HTMLElement | null>,
  edge: "top" | "bottom" = "top",
  enabled = true,
) {
  const [visible, setVisible] = useState(false);

  useEffect(() => {
    const scroller = ref.current;

    if (!scroller || !enabled) return;

    const update = () =>
      setVisible(
        edge === "top"
          ? scroller.scrollTop > 2
          : scroller.scrollTop + scroller.clientHeight < scroller.scrollHeight - 2,
      );

    scroller.addEventListener("scroll", update, { passive: true });
    const observer = new ResizeObserver(update);
    observer.observe(scroller);
    const content = new MutationObserver(update);

    if (edge === "bottom") {
      if (scroller.firstElementChild) observer.observe(scroller.firstElementChild);
      content.observe(scroller, { childList: true, subtree: true, characterData: true });
    }

    update();

    return () => {
      scroller.removeEventListener("scroll", update);
      observer.disconnect();
      content.disconnect();
    };
  }, [ref, edge, enabled]);

  return visible;
}

/** Place beside the scroller in a positioned .dex-scroll-fade-host. */
export function ScrollFadeOverlay({
  visible,
  surface,
  edge = "top",
}: {
  visible: boolean;
  surface: "sidebar" | "card" | "popover";
  edge?: "top" | "bottom";
}) {
  return (
    <div
      aria-hidden="true"
      data-scroll-fade
      data-visible={visible ? "true" : "false"}
      className={cn(
        "pointer-events-none absolute inset-x-0 z-10 h-6",
        edge === "top" ? "top-0" : "bottom-0",
        `dex-scroll-fade-${surface}`,
      )}
    >
      <div
        data-scroll-fade-layer
        data-visible={visible ? "true" : "false"}
        className={cn("h-full", edge === "top" ? "dex-scroll-fade-mask" : "dex-scroll-fade-mask-bottom")}
      />
    </div>
  );
}
