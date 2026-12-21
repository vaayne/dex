import { useEffect, useState, type RefObject } from "react";
import { cn } from "@/lib/utils";

export function useScrollFade(ref: RefObject<HTMLElement | null>) {
  const [visible, setVisible] = useState(false);

  useEffect(() => {
    const scroller = ref.current;

    if (!scroller) return;

    const update = () => setVisible(scroller.scrollTop > 2);
    scroller.addEventListener("scroll", update, { passive: true });
    const observer = new ResizeObserver(update);
    observer.observe(scroller);
    update();

    return () => {
      scroller.removeEventListener("scroll", update);
      observer.disconnect();
    };
  }, [ref]);

  return visible;
}

/** Place beside the scroller in a positioned .dex-scroll-fade-host. */
export function ScrollFadeOverlay({ visible, surface }: { visible: boolean; surface: "sidebar" | "card" }) {
  return (
    <div
      aria-hidden="true"
      data-scroll-fade
      data-visible={visible ? "true" : "false"}
      className={cn(
        "pointer-events-none absolute inset-x-0 top-0 z-10 h-6",
        surface === "sidebar" ? "dex-scroll-fade-sidebar" : "dex-scroll-fade-card",
      )}
    >
      <div
        data-scroll-fade-layer
        data-visible={visible ? "true" : "false"}
        className="dex-scroll-fade-mask h-full"
      />
    </div>
  );
}
