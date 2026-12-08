import { useLayoutEffect, useRef, useState } from "react";

/** Measure the unclipped content so resize and late-loading images update the preview. */
export function useLineOverflow(lines: number) {
  const ref = useRef<HTMLDivElement>(null);
  const [overflow, setOverflow] = useState(false);

  useLayoutEffect(() => {
    const content = ref.current;

    if (!content) return;

    function measure() {
      if (!content) return;

      const height = Number.parseFloat(getComputedStyle(content).lineHeight) * lines;

      setOverflow(content.getBoundingClientRect().height > height + 0.5);
    }

    measure();
    const observer = new ResizeObserver(measure);

    observer.observe(content);

    return () => observer.disconnect();
  }, [lines]);

  return { ref, overflow };
}
