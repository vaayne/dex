import { useContext, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  Check,
  CodeXml,
  Copy,
  Download,
  Ellipsis,
  ExternalLink,
  Eye,
  Info,
  Maximize,
  RotateCcw,
  X,
} from "lucide-react";
import {
  fetchHtmlArtifact,
  inlineHtmlLimit,
  viewerHtmlLimit,
  htmlArtifactDataUrl,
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
import { cn } from "../lib/utils";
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
  leading?: ReactNode;
  trailing?: ReactNode;
  menu?: ReactNode;
};

export function HtmlArtifactFrame(props: Props) {
  const visible = useContext(ArtifactPreviewVisibility);

  // Unmount the surface to close fullscreen and abort reads for Source or Apple preview.
  return visible ? <HtmlArtifactPreview key={`${props.kind}:${props.url}`} {...props} /> : null;
}

function HtmlArtifactPreview({ url, name, size, kind, leading, trailing, menu }: Props) {
  const [fullscreen, setFullscreen] = useState(false);
  const [copied, setCopied] = useState(false);
  const toolbarTrigger = useRef<HTMLButtonElement>(null);
  const menuTrigger = useRef<HTMLButtonElement>(null);
  const returnFocus = useRef<HTMLButtonElement | null>(null);
  const scroll = useRef<{ element: HTMLElement; top: number }>(null);
  const inline = kind === "inline";
  const match = artifactVersionUrl.exec(url);
  const id = match?.[1] ?? "";
  const version = match?.[2] ?? "";
  const native = isNativeWorkspace();
  const nativeViewer = Boolean(id && version && supportsNativeArtifactViewer());
  const apple = Boolean(match && supportsNativeHtmlPreview());
  const canPreview = Boolean(match && (!native || apple || nativeViewer));
  const [showSource, setSourceMode] = useState(false);
  const sourceMode = showSource || !canPreview;
  const inlineBody = inline && !fullscreen;
  const limit = inlineBody ? inlineHtmlLimit : viewerHtmlLimit;
  const oversize = size > limit;
  const readSource = sourceMode || apple;
  // Web navigates to the HTTP response directly; only Source and Apple need bytes in JS.
  const content = useArtifactContent(url, limit, !oversize && readSource);
  const source = content.data && "source" in content.data ? content.data.source : undefined;

  const dataUrl = useMemo(
    () => (apple && !sourceMode && source !== undefined ? htmlArtifactDataUrl(source) : undefined),
    [apple, sourceMode, source],
  );

  const previewUrl = native ? dataUrl : url;
  const readFailure = content.data && "code" in content.data ? content.data.code : undefined;
  const failure = oversize ? "too_large" : readSource ? readFailure : undefined;
  const canFullscreen = Boolean(match && size <= viewerHtmlLimit && (!native || apple));
  const browserTab = Boolean(match && !native);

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
        title="Preview"
        aria-pressed={!sourceMode}
        variant={!sourceMode ? "secondary" : "ghost"}
        size="icon-sm"
        className="size-11 sm:size-8"
        onClick={() => {
          setSourceMode(false);
          setCopied(false);
        }}
      >
        <Eye aria-hidden />
      </Button>
      <Button
        aria-label="Source"
        title="Source"
        aria-pressed={sourceMode}
        variant={sourceMode ? "secondary" : "ghost"}
        size="icon-sm"
        className="size-11 sm:size-8"
        onClick={() => setSourceMode(true)}
      >
        <CodeXml aria-hidden />
      </Button>
    </div>
  ) : (
    <span
      role="img"
      aria-label="Source"
      title="Source (interactive preview unavailable)"
      className="inline-flex size-11 shrink-0 items-center justify-center text-muted-foreground sm:size-8"
    >
      <CodeXml className="size-4" aria-hidden />
    </span>
  );

  function copySource() {
    if (source !== undefined)
      void navigator.clipboard?.writeText(source).then(
        () => setCopied(true),
        () => setCopied(false),
      );
  }

  const info = !canPreview
    ? "Interactive preview is unavailable on this host. Source shows the HTML without running scripts."
    : nativeViewer && !apple
      ? "Open preview runs this file’s scripts in a separate viewer. Only open HTML from a source you trust. Source shows the HTML without running scripts."
      : native
        ? "The sandboxed preview runs this file’s scripts automatically. It does not guarantee that the file is offline. Source shows the HTML without running scripts."
        : "The sandboxed preview runs this file’s scripts automatically. The server’s policy blocks connections such as fetch and form submissions; it does not guarantee an offline preview. Source shows the HTML without running scripts.";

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
    failure || (readSource && content.isError) ? (
      <HtmlPreviewFallback
        code={failure ?? "unavailable"}
        inline={inlineBody}
        retry={() => void content.refetch()}
      />
    ) : sourceMode && source !== undefined ? (
      <pre className="h-full overflow-auto p-4 font-mono text-xs leading-relaxed whitespace-pre-wrap [overflow-wrap:anywhere]">
        {source}
      </pre>
    ) : !sourceMode && previewUrl ? (
      <iframe
        title={`${name} preview`}
        sandbox="allow-scripts"
        referrerPolicy="no-referrer"
        className="block h-full w-full bg-card"
        src={previewUrl}
      />
    ) : nativeViewer && !apple && !sourceMode ? (
      <div className="flex h-full flex-col items-center justify-center gap-3 px-4 py-8 text-center text-sm text-muted-foreground">
        <Button
          size="icon-sm"
          className="size-11 sm:size-8"
          aria-label="Open preview"
          title="Open preview"
          onClick={openNative}
        >
          <Eye aria-hidden />
        </Button>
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
          {nativeViewer ? (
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
          ) : null}
          {browserTab ? (
            <a
              className={cn(buttonVariants({ size: "icon-sm", variant: "ghost" }), "hidden sm:inline-flex")}
              href={url}
              target="_blank"
              rel="noopener noreferrer"
              aria-label="Open in new tab"
              title="Open in new tab"
            >
              <ExternalLink aria-hidden />
            </a>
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
                  title={inline ? "Artifact actions" : "More actions"}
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
              {nativeViewer ? (
                <DropdownMenuItem className="sm:hidden" onClick={openNative}>
                  <ExternalLink aria-hidden />
                  Open standalone preview
                </DropdownMenuItem>
              ) : null}
              {browserTab ? (
                <DropdownMenuItem
                  className="sm:hidden"
                  render={<a href={url} target="_blank" rel="noopener noreferrer" />}
                >
                  <ExternalLink aria-hidden />
                  Open in new tab
                </DropdownMenuItem>
              ) : null}
              {menu}
              <p className="w-56 px-3 py-2 text-xs text-muted-foreground sm:hidden">{info}</p>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </div>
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
            className="flex h-[calc(100dvh-2rem)] flex-col gap-0 overflow-hidden p-0 sm:max-w-[calc(100%-2rem)]"
          >
            <div className="flex h-11 shrink-0 items-center gap-2 border-b border-border px-2">
              <DialogTitle className="min-w-0 flex-1 truncate text-sm">{name}</DialogTitle>
              {tabs}
              {copy}
              <Button
                autoFocus
                size="icon-sm"
                variant="ghost"
                className="size-11 sm:size-8"
                aria-label="Close fullscreen"
                title="Close fullscreen"
                onClick={closeFullscreen}
              >
                <X aria-hidden />
              </Button>
            </div>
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
        <Button
          variant="secondary"
          size="icon-sm"
          className="size-11 sm:size-8"
          aria-label="Retry"
          title="Retry"
          onClick={retry}
        >
          <RotateCcw aria-hidden />
        </Button>
      ) : null}
    </div>
  );
}
