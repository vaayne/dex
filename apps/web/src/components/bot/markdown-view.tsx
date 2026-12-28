import { Check, Copy, ImageIcon } from "lucide-react";
import {
  createContext,
  Fragment,
  lazy,
  memo,
  Suspense,
  useContext,
  useEffect,
  useMemo,
  useState,
} from "react";
import { useRouter } from "@tanstack/react-router";
import ReactMarkdown, { type Components } from "react-markdown";
import type { ParsedLine } from "sugar-high/core";
import { type ArtifactPreviewRoute, resolveArtifactPreview } from "../../lib/artifact-preview";
import { highlightCode } from "../../lib/code-highlight";
import { markdownOptions } from "../../lib/markdown";
import {
  artifactLinkTarget,
  handoffNativeArtifactLink,
  hasNativeBridge,
  useNativeBackOverlay,
} from "../../lib/native-host";
import { strongText } from "../../lib/strong";
import { cn } from "../../lib/utils";
import { Button, buttonVariants } from "../ui/button";
import { Dialog, DialogClose, DialogContent, DialogTitle, DialogTrigger } from "../ui/dialog";
import { MermaidBlock } from "./mermaid-view";

const LazyGenUIMarkdownBlock = lazy(() =>
  import("./genui-view").then((module) => ({ default: module.GenUIMarkdownBlock })),
);

const MarkdownState = createContext({
  streaming: false,
  clipped: false,
  deferExternalImages: false,
  allowGenUI: false,
  cjk: false,
});

const cjkChar = /[\u1100-\u11ff\u3040-\u30ff\u3400-\u9fff\uac00-\ud7af\uf900-\ufaff]/g;

// Spectrum gives CJK Body/Code a 170% line height (vs 150% generally).
// Dex detects it per message: a CJK-dominant message (at least 30% of its
// non-whitespace characters, minimum 8) gets the CJK rhythm. Mixed or very
// short messages can miss the threshold and keep 150% — a known limit of
// the heuristic, recorded in DESIGN.md.
export function isCjkDominant(text: string): boolean {
  let total = 0;

  for (const char of text) if (!/\s/.test(char)) total++;

  if (total === 0) return false;

  const cjk = text.match(cjkChar)?.length ?? 0;

  return cjk >= 8 && cjk / total >= 0.3;
}

const LinkedImage = createContext(false);

const frameAction =
  "dex-frame-action h-6 rounded-md px-1.5 font-normal text-muted-foreground hover:text-foreground";

function previewHref({ artifactId, version }: ArtifactPreviewRoute) {
  return `/artifacts?artifact=${artifactId}&version=${version}`;
}

const markdown: Components = {
  p: ({ children }) => <p className="my-3.5 first:mt-0 last:mb-0">{children}</p>,
  h1: ({ children }) => (
    <h1 className="mt-8 mb-3 font-display text-2xl leading-dex-display font-dex-display tracking-[-0.025em]">
      {children}
    </h1>
  ),
  h2: ({ children }) => (
    <h2 className="mt-6 mb-2 font-display text-xl leading-snug font-dex-display tracking-[-0.02em]">
      {children}
    </h2>
  ),
  h3: ({ children }) => (
    <h3 className="mt-5 mb-1.5 font-display text-lg leading-snug font-dex-display tracking-[-0.015em]">
      {children}
    </h3>
  ),
  h4: ({ children }) => (
    <h4 className="mt-5 mb-1 font-sans text-dex-prose leading-snug font-semibold tracking-[-0.01em] text-foreground">
      {children}
    </h4>
  ),
  ul: ({ children }) => (
    <ul className="my-3.5 flex list-disc flex-col gap-1.5 pl-5 marker:text-muted-foreground">{children}</ul>
  ),
  ol: ({ children }) => (
    <ol className="my-3.5 flex list-decimal flex-col gap-1.5 pl-5 marker:text-muted-foreground">
      {children}
    </ol>
  ),
  strong: ({ children }) => <strong className="font-semibold text-foreground">{children}</strong>,
  a: function MarkdownLink({ href, children }) {
    const { clipped } = useContext(MarkdownState);
    const router = useRouter({ warn: false });
    const target = href ? artifactLinkTarget(href) : undefined;

    // Native WebViews block raw Artifact documents when they follow the link without a click event.
    const destination = target?.kind === "version" && hasNativeBridge() ? previewHref(target) : href;

    return (
      <a
        href={destination}
        tabIndex={clipped ? -1 : undefined}
        className="font-medium text-sidebar-accent-foreground underline"
        onClick={(event) => {
          if (!href) return;

          const modified = event.metaKey || event.ctrlKey || event.shiftKey || event.altKey;

          // Modified clicks keep their browser meaning; in an embedded native shell the
          // explicit Save handoff below remains the download path.
          if (modified) {
            if (handoffNativeArtifactLink(href)) event.preventDefault();

            return;
          }

          // An Artifact link previews in place whenever its Version is previewable. The
          // decision and the viewer are shared Web behavior, so Web and every embedded
          // native shell (macOS, iOS, iPadOS, Android) act the same. Unpreviewable or
          // unknown targets keep the download behavior below.
          if (target && router && event.button === 0) {
            event.preventDefault();
            void resolveArtifactPreview(target).then((route) => {
              if (route) {
                void router.navigate({ href: previewHref(route) });
              } else if (!handoffNativeArtifactLink(href)) {
                window.location.href = href;
              }
            });

            return;
          }

          if (handoffNativeArtifactLink(href)) {
            event.preventDefault();

            return;
          }

          if (
            !router ||
            event.defaultPrevented ||
            event.button !== 0 ||
            !/^\/(?![/\\]|api\/|mcp\/)/.test(href)
          )
            return;
          event.preventDefault();
          void router.navigate({ href });
        }}
      >
        <LinkedImage.Provider value>{children}</LinkedImage.Provider>
      </a>
    );
  },
  img: function MarkdownImage({ alt, node }) {
    const linked = useContext(LinkedImage);
    const { clipped, deferExternalImages } = useContext(MarkdownState);
    const src = node?.properties.src;

    // Only use the URL that passed ReactMarkdown's transform.
    // eslint-disable-next-line anti-slop/no-runtime-typeof
    if (typeof src !== "string" || !src) return alt;

    const className = "max-h-80 max-w-full rounded-md object-contain";
    const deferred = deferExternalImages && !/^\/(?![/\\\s])/.test(src);

    if (linked)
      return deferred ? (
        `[Image: ${alt || src}]`
      ) : (
        <img src={src} alt={alt} loading="lazy" className={className} />
      );

    return (
      <ImagePreview
        src={src}
        alt={alt ?? ""}
        className={className}
        tabIndex={clipped ? -1 : undefined}
        deferred={deferred}
      />
    );
  },
  blockquote: ({ children }) => (
    <blockquote className="my-4 border-l-2 border-primary/35 pl-4 text-muted-foreground italic">
      {children}
    </blockquote>
  ),
  table: function MarkdownTable({ children }) {
    const { clipped } = useContext(MarkdownState);

    return (
      <div className="my-3 overflow-x-auto rounded-md" tabIndex={clipped ? -1 : undefined}>
        <table className="w-full text-left text-sm break-normal [overflow-wrap:normal]">{children}</table>
      </div>
    );
  },
  th: ({ children }) => (
    <th className="border-b border-border bg-muted px-3 py-1.5 font-medium whitespace-nowrap">{children}</th>
  ),
  td: ({ children }) => <td className="border-b border-border px-3 py-1.5 align-top">{children}</td>,
  pre: function MarkdownPre({ node }) {
    const { streaming, clipped, allowGenUI } = useContext(MarkdownState);
    const code = node?.children[0];

    if (code?.type !== "element" || code.tagName !== "code") return null;

    const classes = code.properties.className;
    const language = Array.isArray(classes) ? String(classes[0]).replace(/^language-/, "") : undefined;
    const text = code.children.map((child) => (child.type === "text" ? child.value : "")).join("");

    // Markdown adds one newline inside <pre><code>. It is not part of the source code.
    const body = text.replace(/\n$/, "");

    if (language === "spec" && allowGenUI) {
      return (
        <Suspense
          fallback={
            <figure className="dex-content-frame my-2.5 max-w-full">
              <pre className="dex-code-pre overflow-x-auto bg-transparent p-3 font-mono text-xs leading-relaxed whitespace-pre text-foreground">
                <code>{body}</code>
              </pre>
            </figure>
          }
        >
          <LazyGenUIMarkdownBlock text={body} streaming={streaming} />
        </Suspense>
      );
    }

    if (language?.toLowerCase() === "mermaid") {
      return <MermaidBlock text={body} streaming={streaming} clipped={clipped} />;
    }

    return <CodeBlock text={body} language={language} />;
  },
  code: ({ children }) => (
    <code className="dex-inline-code inline rounded-md bg-muted px-1.5 py-0.5 font-mono">{children}</code>
  ),
};

function CodeBlock({ text, language }: { text: string; language?: string }) {
  const { clipped, streaming, cjk } = useContext(MarkdownState);
  const [copied, setCopied] = useState(false);
  const [wrap, setWrap] = useState(false);

  const lines = useMemo(
    () => (streaming ? null : highlightCode(text, language)),
    [text, language, streaming],
  );

  const tabIndex = clipped ? -1 : undefined;

  useEffect(() => {
    if (!copied) return;

    const timer = setTimeout(() => setCopied(false), 1500);

    return () => clearTimeout(timer);
  }, [copied]);

  return (
    <figure className="dex-content-frame my-2.5 max-w-full">
      <figcaption className="dex-content-frame-bar flex h-7 items-center justify-between gap-2 border-b border-border/50 pr-1 pl-3 text-xs text-muted-foreground">
        <span className="truncate font-mono text-xs text-muted-foreground">{language || "code"}</span>
        <div className="flex shrink-0 items-center gap-0.5">
          <Button
            type="button"
            variant="ghost"
            size="xs"
            className={cn(frameAction, wrap && "bg-accent/70 text-foreground")}
            tabIndex={tabIndex}
            aria-pressed={wrap}
            onClick={() => setWrap(!wrap)}
          >
            Wrap
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            className={frameAction}
            tabIndex={tabIndex}
            onClick={() =>
              void navigator.clipboard.writeText(text).then(
                () => setCopied(true),
                () => setCopied(false),
              )
            }
          >
            {copied ? <Check /> : <Copy />}
            {copied ? "Copied" : "Copy"}
          </Button>
        </div>
      </figcaption>
      <pre
        className={cn(
          "dex-code-pre overflow-x-auto bg-transparent px-3 py-2.5 font-mono text-xs leading-normal text-foreground",
          cjk && "dex-prose-cjk",
          wrap && "whitespace-pre-wrap [overflow-wrap:anywhere]",
        )}
        tabIndex={tabIndex}
      >
        {lines ? <HighlightedLines lines={lines} /> : <code>{text}</code>}
      </pre>
    </figure>
  );
}

export function HighlightedLines({ lines }: { lines: readonly ParsedLine[] }) {
  return (
    <code className="dex-code-highlight">
      {lines.map((line) => (
        <Fragment key={line.index}>
          {line.index > 0 ? "\n" : null}
          <span data-syntax={line.annotations.join(" ") || undefined}>
            {line.tokens.map((token, index) => (
              // Tokens have no keys in the source and never reorder.
              // oxlint-disable-next-line react/no-array-index-key
              <span key={index} data-token={token.type}>
                {token.value}
              </span>
            ))}
          </span>
        </Fragment>
      ))}
    </code>
  );
}

export function ImagePreview({
  src,
  alt,
  className,
  tabIndex,
  deferred = false,
}: {
  src: string;
  alt: string;
  className: string;
  tabIndex?: number;
  deferred?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const action = deferred ? "Load image" : "Preview image";
  const label = alt ? `${action}: ${alt}` : action;
  useNativeBackOverlay(open, () => setOpen(false));

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger
        type="button"
        aria-label={label}
        tabIndex={tabIndex}
        className={cn(
          "inline-block max-w-full rounded-md align-middle",
          deferred && [buttonVariants({ variant: "secondary", size: "sm" }), "text-muted-foreground"],
        )}
      >
        {deferred ? (
          <>
            <ImageIcon aria-hidden />
            <span className="truncate">{label}</span>
          </>
        ) : (
          <img src={src} alt={alt} loading="lazy" className={className} />
        )}
      </DialogTrigger>
      <DialogContent
        showCloseButton={false}
        className="max-h-[92dvh] gap-3 overflow-auto rounded-xl p-4 shadow-raised sm:max-w-5xl"
      >
        <header className="flex items-center justify-between gap-3">
          <DialogTitle className="min-w-0 text-base leading-snug font-medium [overflow-wrap:anywhere]">
            {alt || "Image preview"}
          </DialogTitle>
          <DialogClose render={<Button variant="ghost" />}>Close</DialogClose>
        </header>
        {!deferred || open ? (
          <img
            src={src}
            alt={alt}
            referrerPolicy={deferred ? "no-referrer" : undefined}
            className="mx-auto max-h-[65dvh] max-w-full object-contain"
          />
        ) : null}
        <footer className="flex flex-wrap justify-end gap-2">
          <a href={src} download className={buttonVariants({ variant: "ghost" })}>
            Download
          </a>
          <a href={src} target="_blank" rel="noreferrer" className={buttonVariants({ variant: "outline" })}>
            Open image
          </a>
        </footer>
      </DialogContent>
    </Dialog>
  );
}

// Unchanged answers do not parse again when the next answer streams.
export const Markdown = memo(function Markdown({
  text,
  streaming = false,
  compact = false,
  clipped = false,
  user = false,
}: {
  text: string;
  streaming?: boolean;
  compact?: boolean;
  clipped?: boolean;
  user?: boolean;
}) {
  const deferExternalImages = user || compact;
  const allowGenUI = !user && !compact;

  const cjk = !compact && isCjkDominant(text);

  const state = useMemo(
    () => ({ streaming, clipped, deferExternalImages, allowGenUI, cjk }),
    [streaming, clipped, deferExternalImages, allowGenUI, cjk],
  );

  return (
    <div
      data-streaming={streaming ? "true" : undefined}
      className={cn(
        "dex-markdown max-w-[var(--dex-chat-prose-max,680px)] text-dex-prose [overflow-wrap:anywhere] [&>*:first-child]:mt-0 [&>*:last-child]:mb-0",
        cjk && "dex-prose-cjk",
        // Chromium can spend hundreds of milliseconds wrapping a long token with kerning.
        text.length >= 1024 && /(?:^|\s)\S{1024}/.test(text) && "[&_p]:[font-kerning:none]",
        user
          ? "text-current [&_strong]:text-current [&_a]:text-current [&_code]:bg-background/60 [&_code]:text-current [&_pre:not(.dex-code-pre)]:bg-background/60 [&_pre]:text-current [&_blockquote]:text-current [&_blockquote]:border-current/40 [&_li]:marker:text-current [&_p]:whitespace-pre-line"
          : compact
            ? "text-muted-foreground [&_p]:my-1.5"
            : "text-foreground",
      )}
    >
      <MarkdownState.Provider value={state}>
        <ReactMarkdown
          {...markdownOptions}
          skipHtml={user ? false : markdownOptions.skipHtml}
          components={markdown}
        >
          {strongText(text)}
        </ReactMarkdown>
      </MarkdownState.Provider>
      {streaming ? <span aria-hidden className="stream-caret is-streaming" /> : null}
    </div>
  );
});
