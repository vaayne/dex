import { useContext, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Check, CodeXml, Copy, Download, Ellipsis, ExternalLink, Eye, Info, Maximize, X } from "lucide-react";
import {
  fetchHtmlArtifact,
  inlineHtmlLimit,
  viewerHtmlLimit,
  wrapHtmlArtifact,
  type PreviewFailure,
} from "../lib/artifact-preview";
import {
  ArtifactPreviewVisibility,
  artifactVersionUrl,
  handoffNativeArtifactLink,
  isNativeWorkspace,
  postNativeHost,
  supportsNativeArtifactViewer,
  supportsNativeHtmlPreview,
  useNativeBackOverlay,
} from "../lib/native-host";
import { cn, newId } from "../lib/utils";
import { Button, buttonVariants } from "./ui/button";
import { Dialog, DialogContent, DialogTitle } from "./ui/dialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "./ui/dropdown-menu";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";

export function ArtifactDownload({ url, name }: { url: string; name: string }) {
  return (
    <a
      href={url}
      download={name}
      aria-label="Download"
      title="Download"
      className={cn(buttonVariants({ variant: "ghost", size: "icon-sm" }), "size-11 shrink-0 sm:size-8")}
      onClick={(event) => {
        if (handoffNativeArtifactLink(url)) event.preventDefault();
      }}
    >
      <Download aria-hidden />
    </a>
  );
}

type Props = {
  url: string;
  name: string;
  size: number;
  kind: "inline" | "viewer";
  standalone?: boolean;
  leading?: ReactNode;
  trailing?: ReactNode;
  menu?: ReactNode;
};

export function HtmlArtifactFrame(props: Props) {
  const visible = useContext(ArtifactPreviewVisibility);

  // Unmount the whole surface, not just the DOM frame: this closes fullscreen,
  // aborts its Source read and disarms the Apple permit.
  return visible ? <HtmlArtifactPreview key={`${props.kind}:${props.url}`} {...props} /> : null;
}

function HtmlArtifactPreview({ url, name, size, kind, standalone, leading, trailing, menu }: Props) {
  const [fullscreen, setFullscreen] = useState(false);
  const [copied, setCopied] = useState(false);
  const toolbarTrigger = useRef<HTMLButtonElement>(null);
  const menuTrigger = useRef<HTMLButtonElement>(null);
  const returnFocus = useRef<HTMLButtonElement | null>(null);
  const scroll = useRef<{ element: HTMLElement; top: number }>(null);
  const inline = kind === "inline";
  const limit = inline ? inlineHtmlLimit : viewerHtmlLimit;
  const match = artifactVersionUrl.exec(url);
  const id = match?.[1] ?? "";
  const version = match?.[2] ?? "";
  const native = isNativeWorkspace();
  const nativeViewer = supportsNativeArtifactViewer();

  const apple = supportsNativeHtmlPreview() && match?.[0] === url;
  const canPreview = !native || apple || nativeViewer;
  const [showSource, setSourceMode] = useState(false);
  const sourceMode = showSource || !canPreview;
  const inlineBody = inline && !fullscreen;
  const appleSrc = apple ? `dex-artifact://${inlineBody ? "inline" : "viewer"}${url}` : undefined;
  const oversize = size > (inlineBody ? inlineHtmlLimit : viewerHtmlLimit);
  const readSource = !native || sourceMode;
  const initialContent = useArtifactContent(url, limit, size <= limit && readSource);

  // A successful inline read already satisfies the viewer cap. Only a larger
  // file needs a new fetch when the Owner explicitly opens fullscreen.
  const needsViewerRead =
    fullscreen &&
    inline &&
    (size > inlineHtmlLimit ||
      (initialContent.data && "code" in initialContent.data && initialContent.data.code === "too_large"));

  const viewerContent = useArtifactContent(
    url,
    viewerHtmlLimit,
    Boolean(needsViewerRead) && !oversize && readSource,
  );

  const content = needsViewerRead ? viewerContent : initialContent;
  const source = content.data && "source" in content.data ? content.data.source : undefined;
  const readFailure = content.data && "code" in content.data ? content.data.code : undefined;
  const failure = oversize ? "too_large" : readSource ? readFailure : undefined;

  const canFullscreen =
    !standalone && Boolean(id && version) && size <= viewerHtmlLimit && (!native || apple);

  function openFullscreen(trigger: HTMLButtonElement | null) {
    returnFocus.current = trigger;
    const element = trigger?.closest<HTMLElement>("[data-transcript-scroll]");
    scroll.current = element ? { element, top: element.scrollTop } : null;
    setFullscreen(true);
  }

  function closeFullscreen() {
    setFullscreen(false);
  }

  useNativeBackOverlay(fullscreen, closeFullscreen);
  useLayoutEffect(() => {
    if (!fullscreen && scroll.current) {
      const { element, top } = scroll.current;
      scroll.current = null;
      element.scrollTop = top;
      returnFocus.current?.focus({ preventScroll: true });
    }
  }, [fullscreen]);

  const openNative = () =>
    postNativeHost({ op: "previewArtifact", artifactId: id, version: Number(version) });

  const tabs = canPreview ? (
    <div role="group" aria-label="HTML view" className="flex shrink-0 items-center rounded-md bg-muted">
      <Button
        aria-label="Preview"
        aria-pressed={!sourceMode}
        variant={!sourceMode ? "secondary" : "ghost"}
        size="sm"
        className="size-11 sm:h-7 sm:w-auto sm:px-2"
        onClick={() => {
          setSourceMode(false);
          setCopied(false);
        }}
      >
        <Eye aria-hidden />
        <span className={cn("hidden", !inline && "lg:inline")}>Preview</span>
      </Button>
      <Button
        aria-label="Source"
        aria-pressed={sourceMode}
        variant={sourceMode ? "secondary" : "ghost"}
        size="sm"
        className="size-11 sm:h-7 sm:w-auto sm:px-2"
        onClick={() => setSourceMode(true)}
      >
        <CodeXml aria-hidden />
        <span className={cn("hidden", !inline && "lg:inline")}>Source</span>
      </Button>
    </div>
  ) : (
    <span
      title="Interactive HTML preview is not available"
      className="inline-flex h-11 items-center gap-1 px-1 text-xs text-muted-foreground sm:h-7"
    >
      <CodeXml className="size-4" aria-hidden /> Source
    </span>
  );

  function copySource() {
    if (source !== undefined)
      void navigator.clipboard?.writeText(source).then(
        () => setCopied(true),
        () => setCopied(false),
      );
  }

  const info = canPreview
    ? "HTML scripts run automatically when a browser preview opens in Chat, Artifacts, or the standalone viewer. Supported Apple frames also run automatically. A separate native viewer opens only on request. The preview document cannot access Dex host bridges or workspace credentials, open pop-ups, navigate to network pages, or make ordinary HTTP requests. The browser engine can still send non-HTTP traffic such as WebRTC UDP. Use Source to read without running the file."
    : "Interactive preview is unavailable on this host. iOS 17.0–18.3 cannot block the preview file picker. Use Source to read without running the file, or use Download or Save.";

  const riskNotice =
    !sourceMode && canPreview && !oversize ? (
      <p className="shrink-0 border-b border-border px-2 py-1 text-xs text-muted-foreground">
        {!native || apple ? "HTML runs automatically. " : "Open preview to run HTML scripts. "}
        Non-HTTP traffic such as WebRTC UDP is not blocked.
      </p>
    ) : null;

  const canStandalone = !standalone && id && version && (!native || nativeViewer);
  const viewerHref = `/artifacts/preview/${id}/${version}`;

  const copy =
    sourceMode && source !== undefined ? (
      <Button
        size="icon-sm"
        variant="ghost"
        className="size-11 shrink-0 sm:size-8"
        aria-label={copied ? "Copied" : "Copy source"}
        title={copied ? "Copied" : "Copy source"}
        onClick={copySource}
      >
        {copied ? <Check aria-hidden /> : <Copy aria-hidden />}
      </Button>
    ) : null;

  const body =
    failure || ((!native || sourceMode) && content.isError) ? (
      <HtmlPreviewFallback
        code={failure ?? "unavailable"}
        inline={inlineBody}
        retry={() => void content.refetch()}
      />
    ) : sourceMode && source !== undefined ? (
      <pre className="h-full overflow-auto p-4 font-mono text-xs leading-relaxed whitespace-pre-wrap [overflow-wrap:anywhere]">
        {source}
      </pre>
    ) : !sourceMode && appleSrc ? (
      <AppleHtmlArtifactFrame key={appleSrc} url={appleSrc} name={name} inline={inlineBody} />
    ) : !sourceMode && !native && source !== undefined ? (
      <iframe
        title={`${name} preview`}
        sandbox="allow-scripts"
        referrerPolicy="no-referrer"
        className="block h-full w-full bg-card"
        srcDoc={wrapHtmlArtifact(source)}
      />
    ) : native && !sourceMode ? (
      <div className="flex h-full flex-col items-center justify-center gap-3 px-4 py-8 text-center text-sm text-muted-foreground">
        {nativeViewer && id && version ? (
          <Button onClick={openNative} className="min-h-11">
            <Eye aria-hidden />
            Open preview
          </Button>
        ) : (
          <p>Interactive preview is not available on this host. View Source or download the file.</p>
        )}
      </div>
    ) : (
      <p role="status" className="px-4 py-8 text-center text-sm text-muted-foreground">
        Loading HTML {sourceMode ? "source" : "preview"}…
      </p>
    );

  return (
    <div className={cn("flex min-h-0 min-w-0 flex-col", !inline && "flex-1")}>
      <div
        className={cn(
          "flex shrink-0 items-center gap-0.5 border-b border-border px-1.5",
          inline ? "min-h-11 sm:min-h-9.5" : "min-h-11 sm:gap-1",
        )}
      >
        {leading}
        <div className="ml-auto flex shrink-0 items-center gap-0.5 sm:gap-1">
          {tabs}
          <span className="hidden sm:contents">{copy}</span>
          <Popover>
            <PopoverTrigger
              render={
                <Button
                  size="icon-sm"
                  variant="ghost"
                  className="hidden sm:inline-flex"
                  aria-label="HTML preview information"
                  title="HTML preview information"
                />
              }
            >
              <Info aria-hidden />
            </PopoverTrigger>
            <PopoverContent className="text-xs" align="end">
              {info}
            </PopoverContent>
          </Popover>
          {canFullscreen ? (
            <Button
              ref={toolbarTrigger}
              size="icon-sm"
              variant="ghost"
              className="hidden sm:inline-flex"
              aria-label="Fullscreen"
              title="Fullscreen"
              onClick={() => openFullscreen(toolbarTrigger.current)}
            >
              <Maximize aria-hidden />
            </Button>
          ) : null}
          {canStandalone ? (
            native ? (
              <Button
                size="icon-sm"
                variant="ghost"
                className="hidden sm:inline-flex"
                aria-label="Open standalone preview"
                title="Open standalone preview"
                onClick={openNative}
              >
                <ExternalLink aria-hidden />
              </Button>
            ) : (
              <Link
                className={cn(buttonVariants({ size: "icon-sm", variant: "ghost" }), "hidden sm:inline-flex")}
                to="/artifacts/preview/$artifactId/$version"
                params={{ artifactId: id, version }}
                target="_blank"
                rel="noopener noreferrer"
                aria-label="Open in new tab"
                title="Open in new tab"
              >
                <ExternalLink aria-hidden />
              </Link>
            )
          ) : null}
          {trailing}
          <DropdownMenu>
            <DropdownMenuTrigger
              render={
                <Button
                  ref={menuTrigger}
                  size="icon-sm"
                  variant="ghost"
                  className={cn("size-11 sm:size-8", !menu && "sm:hidden")}
                  aria-label={inline ? "Artifact actions" : "More actions"}
                  title="More actions"
                />
              }
            >
              <Ellipsis aria-hidden />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              {copy ? (
                <DropdownMenuItem className="sm:hidden" onClick={copySource}>
                  <Copy aria-hidden />
                  Copy source
                </DropdownMenuItem>
              ) : null}
              {canFullscreen ? (
                <DropdownMenuItem className="sm:hidden" onClick={() => openFullscreen(menuTrigger.current)}>
                  <Maximize aria-hidden />
                  Fullscreen
                </DropdownMenuItem>
              ) : null}
              {canStandalone ? (
                native ? (
                  <DropdownMenuItem className="sm:hidden" onClick={openNative}>
                    <ExternalLink aria-hidden />
                    Open standalone preview
                  </DropdownMenuItem>
                ) : (
                  <DropdownMenuItem
                    className="sm:hidden"
                    render={<a href={viewerHref} target="_blank" rel="noopener noreferrer" />}
                  >
                    <ExternalLink aria-hidden />
                    Open in new tab
                  </DropdownMenuItem>
                )
              ) : null}
              {menu}
              <p className="w-56 px-3 py-2 text-xs text-muted-foreground sm:hidden">{info}</p>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>
      {!fullscreen ? riskNotice : null}
      <div
        className={cn(
          "min-h-0 overflow-hidden",
          inline
            ? size <= inlineHtmlLimit && (!native || apple || sourceMode)
              ? "h-80"
              : "min-h-20"
            : "flex-1",
        )}
      >
        {!fullscreen ? body : null}
      </div>
      {fullscreen ? (
        <Dialog
          open
          onOpenChange={(open) => {
            if (!open) closeFullscreen();
          }}
        >
          <DialogContent
            instant
            showCloseButton={false}
            finalFocus={() => returnFocus.current ?? true}
            className="flex h-[96dvh] max-w-[96vw] flex-col gap-0 overflow-hidden rounded-lg p-0 sm:max-w-[96vw]"
          >
            <div className="flex h-11 shrink-0 items-center gap-2 border-b border-border px-2">
              <DialogTitle className="min-w-0 flex-1 truncate text-sm">{name}</DialogTitle>
              {tabs}
              {copy}
              <Button
                autoFocus
                size="icon-sm"
                variant="ghost"
                aria-label="Close fullscreen"
                onClick={closeFullscreen}
              >
                <X aria-hidden />
              </Button>
            </div>
            {riskNotice}
            <div className="min-h-0 flex-1">{body}</div>
          </DialogContent>
        </Dialog>
      ) : null}
    </div>
  );
}

function useArtifactContent(url: string, limit: number, enabled: boolean) {
  return useQuery({
    queryKey: ["artifact-html", url, limit],
    enabled,
    staleTime: Infinity,
    retry: false,
    queryFn: ({ signal }) => fetchHtmlArtifact(url, limit, signal),
  });
}

function HtmlPreviewFallback({
  code,
  inline,
  retry,
}: {
  code: PreviewFailure;
  inline: boolean;
  retry: () => void;
}) {
  return (
    <div
      role="status"
      className="flex h-full flex-col items-center justify-center gap-3 px-4 py-8 text-center text-sm text-muted-foreground"
    >
      <p>
        {code === "too_large"
          ? `This file exceeds the ${inline ? "512 KiB" : "5 MiB"} preview limit.`
          : code === "not_html"
            ? "This file was not served as HTML."
            : "HTML preview unavailable."}
      </p>
      {code === "unavailable" ? (
        <Button variant="secondary" size="sm" onClick={retry}>
          Retry
        </Button>
      ) : null}
    </div>
  );
}

function AppleHtmlArtifactFrame({ url, name, inline }: { url: string; name: string; inline: boolean }) {
  const [attempt, setAttempt] = useState(0);

  return (
    <ApplePreviewAttempt
      key={attempt}
      url={url}
      name={name}
      inline={inline}
      retry={() => setAttempt(attempt + 1)}
    />
  );
}

function ApplePreviewAttempt({
  url,
  name,
  inline,
  retry,
}: {
  url: string;
  name: string;
  inline: boolean;
  retry: () => void;
}) {
  const [state, setState] = useState<{ instance: string } | { code: PreviewFailure }>();

  useLayoutEffect(() => {
    // Use a fresh ID per effect lifecycle, including StrictMode's setup replay.
    // The ID is never in the URL. An old error/armed event cannot affect a retry.
    const instance = newId();
    const release = () => postNativeHost({ op: "disarmArtifactPreview", url, instance });
    const listeners = new AbortController();

    const timeout = window.setTimeout(() => {
      listeners.abort();
      release();
      setState({ code: "unavailable" });
    }, 20_000);

    const receive = (event: Event) => {
      if (!(event instanceof CustomEvent)) return;

      // SAFETY: Only matching load events from the existing main-document
      // bridge are used. The event cannot supply a URL to the iframe.
      const detail = (event as CustomEvent<{ url?: string; instance?: string; code?: PreviewFailure }>)
        .detail;

      if (detail?.url !== url || detail.instance !== instance) return;

      window.clearTimeout(timeout);

      if (event.type === "dex-artifact-preview-armed") setState({ instance });
      else
        setState({
          code: detail.code === "too_large" || detail.code === "not_html" ? detail.code : "unavailable",
        });
    };

    window.addEventListener("dex-artifact-preview-armed", receive, { signal: listeners.signal });
    window.addEventListener("dex-artifact-preview-error", receive, { signal: listeners.signal });
    postNativeHost({ op: "armArtifactPreview", url, instance });

    return () => {
      window.clearTimeout(timeout);
      listeners.abort();
      release();
    };
  }, [url]);

  if (!state)
    return (
      <p role="status" className="px-4 py-8 text-center text-sm text-muted-foreground">
        Loading HTML preview…
      </p>
    );

  if ("code" in state) return <HtmlPreviewFallback code={state.code} inline={inline} retry={retry} />;

  return (
    <iframe
      title={`${name} preview`}
      name={state.instance}
      sandbox="allow-scripts"
      referrerPolicy="no-referrer"
      className="block h-full w-full bg-card"
      src={url}
    />
  );
}
