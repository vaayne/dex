import { createContext, useContext, useLayoutEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Maximize2, Minimize2, MessageSquare, RefreshCw, X, GripVertical, ExternalLink } from "lucide-react";
import { getRunnerDesktopOptions } from "../api/generated/@tanstack/react-query.gen";
import { Button } from "./ui/button";
import { Spinner } from "./feedback";
import {
  isNativeWorkspace,
  isLocalNativeWorkspace,
  hostPlatform,
  postNativeHost,
  useNativeBackOverlay,
} from "../lib/native-host";
import "./runner-desktop.css";

/**
 * Chat integration: BotLayout owns the desktop panel state and provides this
 * toggle; the session composer consumes it (the BotLayout header is hidden in
 * embedded native panes, the composer is not).
 */
export const RunnerDesktopContext = createContext<{
  open: boolean;
  toggle: () => void;
  available: boolean;
} | null>(null);

export function useRunnerDesktopToggle() {
  return useContext(RunnerDesktopContext);
}

type Props = { runnerId: string; runnerName: string; online: boolean; autoOpen?: boolean };

function Viewer({ url }: { url: string }) {
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const node = ref.current!;
    let first = true;
    let frame = 0;

    function measure() {
      const r = node.getBoundingClientRect();

      const w = window.innerWidth,
        h = window.innerHeight;

      if (!r.width || !r.height || !w || !h || document.hidden) {
        postNativeHost({ op: "tailRemote" });
        first = true;

        return;
      }

      postNativeHost({
        op: "tailRemote",
        url: first ? url : undefined,
        x: r.left / w,
        y: r.top / h,
        width: r.width / w,
        height: r.height / h,
      });
      first = false;
    }

    function update() {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(measure);
    }

    const observer = new ResizeObserver(update);
    observer.observe(node);
    observer.observe(document.documentElement);
    window.addEventListener("resize", update);
    document.addEventListener("visibilitychange", update);
    measure();

    return () => {
      observer.disconnect();
      cancelAnimationFrame(frame);
      window.removeEventListener("resize", update);
      document.removeEventListener("visibilitychange", update);
      postNativeHost({ op: "tailRemote" });
    };
  }, [url]);

  return (
    <div
      ref={ref}
      className="flex min-h-0 flex-1 items-center justify-center bg-muted text-sm text-muted-foreground"
    >
      Connecting to TailRemote…
    </div>
  );
}

export function RunnerDesktop({
  runnerId,
  runnerName,
  online,
  autoOpen,
  onClose,
}: Props & { onClose?: () => void }) {
  const [active, setActive] = useState(false);
  const [full, setFull] = useState(false);
  const startY = useRef(0);
  const [sheet, setSheet] = useState(false);
  const [generation, reload] = useState(0);
  const native = isNativeWorkspace();
  const same = hostPlatform() === "macos" && isLocalNativeWorkspace() && runnerId === "local";

  const phone =
    hostPlatform() === "android" || (hostPlatform() === "ios" && Math.min(screen.width, screen.height) < 700);

  const query = useQuery({
    ...getRunnerDesktopOptions({ path: { runnerId } }),
    enabled: online && !same && !active,
    gcTime: 0,
    refetchOnWindowFocus: false,
    refetchOnMount: "always",
  });

  const raw = query.data?.tailRemoteUrl;
  let url: URL | undefined;

  try {
    if (raw) url = new URL(raw);
  } catch {
    url = undefined;
  }

  const valid =
    url &&
    !url.username &&
    !url.password &&
    (url.protocol === "https:" || (native && hostPlatform() !== "android" && url.protocol === "http:")) &&
    ((!url.search && !url.hash) || (native && hostPlatform() !== "android"));

  const close = () => {
    setActive(false);
    setFull(false);
    setSheet(false);
    onClose?.();
  };

  useNativeBackOverlay(!!onClose || active, () => {
    if (sheet) setSheet(false);
    else if (full) setFull(false);
    else close();
  });
  const layout = !onClose ? "full" : phone ? (sheet ? "sheet" : "full") : full ? "full" : "split";

  const body = !online ? (
    <p>{runnerName} is offline. Reconnect the Runner and try again.</p>
  ) : same ? (
    <p>TailRemote cannot show this device’s own desktop. Select a different Runner.</p>
  ) : query.isFetching ? (
    <span className="flex gap-2">
      <Spinner />
      Checking {runnerName}…
    </span>
  ) : query.isError ? (
    <p>Unable to reach {runnerName}.</p>
  ) : valid && url ? (
    <Button
      onClick={() => {
        if (native) setActive(true);
        else window.open(url.href, "_blank", "noopener,noreferrer");
      }}
    >
      {!native && <ExternalLink />}Open TailRemote Viewer
    </Button>
  ) : (
    <>
      <p>
        Start TailRemote on {runnerName} and check its HTTPS address with <code>tailremote status</code>.
      </p>
      <a
        className="underline"
        href="https://github.com/LewisOrton/tailremote#readme"
        target="_blank"
        rel="noreferrer"
      >
        TailRemote setup guide
      </a>
    </>
  );

  if (!onClose && !active && !autoOpen && !online) return null;

  const content =
    active && online && !query.isError && valid && url ? (
      <Viewer key={generation} url={url.href} />
    ) : (
      <div className="flex flex-col items-start gap-3 overflow-auto p-4 text-sm">
        {body}
        {!same && online && !query.isFetching && (
          <Button variant="outline" size="sm" onClick={() => void query.refetch()}>
            Check again
          </Button>
        )}
      </div>
    );

  if (!active && !onClose) return content;

  return (
    <section className="desktop-view" data-layout={layout} data-phone={phone}>
      {layout === "split" && (
        <div
          className="desktop-grip"
          role="separator"
          aria-label="Resize desktop"
          onPointerDown={(e) => e.currentTarget.setPointerCapture(e.pointerId)}
          onPointerMove={(e) => {
            if (!e.currentTarget.hasPointerCapture(e.pointerId)) return;
            const host = e.currentTarget.closest<HTMLElement>(".desktop-host")!;
            const r = host.getBoundingClientRect();
            const row = getComputedStyle(host).flexDirection === "row";
            const share = row ? (r.right - e.clientX) / r.width : (e.clientY - r.top) / r.height;
            host.style.setProperty("--desktop-share", Math.min(0.75, Math.max(0.32, share)) * 100 + "%");
          }}
        >
          <GripVertical size={14} />
        </div>
      )}
      {layout === "sheet" && (
        <button
          className="chat-handle"
          aria-label="Collapse chat"
          onPointerDown={(e) => {
            startY.current = e.clientY;
            e.currentTarget.setPointerCapture(e.pointerId);
          }}
          onPointerUp={(e) => {
            if (e.clientY - startY.current > 24) setSheet(false);
          }}
          onClick={() => setSheet(false)}
        >
          <span />
        </button>
      )}
      <div className="desktop-tools">
        <strong className="min-w-0 flex-1 truncate text-sm">{runnerName}</strong>
        {active && (
          <Button
            variant="ghost"
            size="icon"
            title="Reconnect"
            aria-label="Reconnect"
            onClick={async () => {
              await query.refetch();
              reload((i) => i + 1);
            }}
          >
            <RefreshCw />
          </Button>
        )}
        {onClose &&
          (phone ? (
            <Button
              variant="ghost"
              size="icon"
              title="Chat"
              aria-label="Chat"
              aria-pressed={sheet}
              onClick={() => setSheet(!sheet)}
            >
              <MessageSquare />
            </Button>
          ) : (
            <Button
              variant="ghost"
              size="icon"
              title="Toggle full screen"
              aria-label="Toggle full screen"
              onClick={() => setFull(!full)}
            >
              {full ? <Minimize2 /> : <Maximize2 />}
            </Button>
          ))}
        <Button variant="ghost" size="icon" title="Close desktop" aria-label="Close desktop" onClick={close}>
          <X />
        </Button>
      </div>
      {content}
    </section>
  );
}

export const ChatRunnerDesktop = RunnerDesktop;
