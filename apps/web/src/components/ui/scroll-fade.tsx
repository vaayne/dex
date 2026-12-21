/* oxlint-disable */
import { useLayoutEffect, useState, type RefObject } from "react";
import { cn } from "@/lib/utils";

function ScrollFade({
  scroller,
  className,
}: {
  scroller: RefObject<HTMLDivElement | null>;
  className?: string;
}) {
  const [visible, setVisible] = useState(false);

  useLayoutEffect(() => {
    const element = scroller.current;
    if (!element) return;

    const update = () => setVisible(element.scrollTop > 24);
    update();
    element.addEventListener("scroll", update, { passive: true });

    return () => element.removeEventListener("scroll", update);
  }, [scroller]);

  return (
    <div
      aria-hidden="true"
      data-scroll-fade=""
      data-visible={visible ? "" : undefined}
      className={cn("dex-scroll-fade pointer-events-none absolute inset-x-0 top-0 z-10", className)}
    >
      <div data-scroll-fade-layer="" className="h-8 backdrop-blur-xs" />
      <div data-scroll-fade-layer="" className="h-4 backdrop-blur-sm" />
      <div className="h-8 bg-linear-to-b from-current to-transparent" />
    </div>
  );
}

export { ScrollFade };
