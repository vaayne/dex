import { useRouterState } from "@tanstack/react-router";
import { useEffect, useEffectEvent, useRef, useState } from "react";
import { artifactVersionUrl, hostPlatform, postNativeHost, type PreviewRect } from "../../lib/native-host";
import type { VersionRef } from "../../lib/tools";

let closeActive: (() => void) | undefined;
let slotSequence = 0;

export function closeAppleHtmlPreview() {
  closeActive?.();
}

function rectOf(element: Element): PreviewRect {
  const { x, y, width, height } = element.getBoundingClientRect();

  return { x, y, width, height };
}

function intersect(a: PreviewRect, b: PreviewRect): PreviewRect {
  const x = Math.max(a.x, b.x);
  const y = Math.max(a.y, b.y);

  return {
    x,
    y,
    width: Math.max(0, Math.min(a.x + a.width, b.x + b.width) - x),
    height: Math.max(0, Math.min(a.y + a.height, b.y + b.height) - y),
  };
}

export function AppleHtmlPreviewSlot({ version, onClose }: { version: VersionRef; onClose: () => void }) {
  const element = useRef<HTMLDivElement>(null);
  const [failed, setFailed] = useState(false);
  const route = useRouterState({ select: (state) => state.location.href });
  const [initialRoute] = useState(route);
  const close = useEffectEvent(onClose);
  const { id, version: number, url } = version;

  useEffect(() => {
    if (route !== initialRoute) close();
  }, [route, initialRoute]);

  useEffect(() => {
    const target = element.current;

    if (
      !target ||
      route !== initialRoute ||
      artifactVersionUrl.exec(url)?.[0] !== url ||
      !Number.isSafeInteger(number)
    )
      return;
    const slot = String(++slotSequence);
    closeActive = reset;
    const ancestors: HTMLElement[] = [];
    const viewport = window.visualViewport;

    for (let parent = target.parentElement; parent; parent = parent.parentElement) ancestors.push(parent);
    let frameRequest = 0;
    let last = "";

    function measure() {
      frameRequest = 0;

      if (!target?.isConnected) return;
      const frame = rectOf(target);
      const ios = hostPlatform() === "ios";

      // UIKit points match these positions only in the unscaled, unshifted visual viewport.
      const aligned =
        !ios || (viewport?.scale === 1 && viewport.offsetLeft === 0 && viewport.offsetTop === 0);

      let clip = intersect(frame, {
        x: 0,
        y: 0,
        width: ios ? (viewport?.width ?? 0) : window.innerWidth,
        height: ios ? (viewport?.height ?? 0) : window.innerHeight,
      });

      for (const parent of ancestors) {
        const style = getComputedStyle(parent);

        if (style.overflowX === "visible" && style.overflowY === "visible") continue;
        const bounds = rectOf(parent);
        clip = intersect(clip, {
          x: bounds.x + parent.clientLeft,
          y: bounds.y + parent.clientTop,
          width: parent.clientWidth,
          height: parent.clientHeight,
        });
      }

      const message = {
        op: "artifactPreview" as const,
        slot,
        artifactId: id,
        version: number,
        frame,
        clip:
          aligned &&
          clip.width > 0 &&
          clip.height > 0 &&
          !target.closest("[inert], [hidden]") &&
          !document.hidden
            ? clip
            : null,
      };

      const signature = JSON.stringify(message);

      if (signature === last) return;
      last = signature;
      postNativeHost(message);
    }

    function schedule() {
      if (!frameRequest) frameRequest = requestAnimationFrame(measure);
    }

    function reset() {
      close();
    }

    function failure(event: Event) {
      if (event instanceof CustomEvent && event.detail === slot) setFailed(true);
    }

    const resize = new ResizeObserver(schedule);
    resize.observe(target);
    ancestors.forEach((parent) => resize.observe(parent));
    const mutations = new MutationObserver(schedule);
    mutations.observe(document.getElementById("main") ?? document.body, {
      subtree: true,
      childList: true,
      characterData: true,
      attributes: true,
    });
    window.addEventListener("scroll", schedule, true);
    window.addEventListener("resize", schedule);
    viewport?.addEventListener("resize", schedule);
    viewport?.addEventListener("scroll", schedule);
    document.addEventListener("visibilitychange", schedule);
    window.addEventListener("dex-native-html-preview-reset", reset);
    window.addEventListener("dex-native-html-preview-failed", failure);
    schedule();

    return () => {
      cancelAnimationFrame(frameRequest);
      resize.disconnect();
      mutations.disconnect();
      window.removeEventListener("scroll", schedule, true);
      window.removeEventListener("resize", schedule);
      viewport?.removeEventListener("resize", schedule);
      viewport?.removeEventListener("scroll", schedule);
      document.removeEventListener("visibilitychange", schedule);
      window.removeEventListener("dex-native-html-preview-reset", reset);
      window.removeEventListener("dex-native-html-preview-failed", failure);
      postNativeHost({ op: "closeArtifactPreview", slot });

      if (closeActive === reset) closeActive = undefined;
    };
  }, [id, number, url, route, initialRoute]);

  return (
    <div
      ref={element}
      role="region"
      aria-label="Native HTML preview"
      className="h-80 w-full rounded-md border border-border bg-card p-2 text-xs text-muted-foreground"
    >
      {failed ? <p role="status">Could not preview this file. Open or download it instead.</p> : null}
    </div>
  );
}
