import {
  Component,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ErrorInfo,
  type ReactNode,
} from "react";
import { useRouter } from "@tanstack/react-router";
import {
  JSONUIProvider,
  Renderer,
  createStateStore,
  type JSONUIProviderProps,
  type StateModel,
} from "@json-render/react";
import { Check, CodeXml, Copy, Eye } from "lucide-react";
import { z } from "zod";
import { formatReplyPayload, parseGenUISpec, safeGenUIUrl } from "../../lib/genui/parse";
import { handoffNativeArtifactLink, QuickAskHandoffContext } from "../../lib/native-host";
import { cn } from "../../lib/utils";
import { Button } from "../ui/button";
import { Skeleton } from "../ui/skeleton";
import { GenUIActionContext, type GenUIActionContextValue } from "./genui-context";
import { GenUIRuntimeContext, GenUIUnknownElement, genUIRegistry } from "./genui-registry";

export { GenUIActionContext, type GenUIActionContextValue };

const replyParamsSchema = z.object({
  message: z.coerce.string().default(""),
  includeState: z.boolean().nullable().optional(),
});

const copyParamsSchema = z.object({
  text: z.coerce.string().default(""),
});

const openUrlParamsSchema = z.object({
  url: z.coerce.string().default(""),
});

interface BoundaryProps {
  children: ReactNode;
  fallback: ReactNode;
}

interface BoundaryState {
  failed: boolean;
}

class GenUIErrorBoundary extends Component<BoundaryProps, BoundaryState> {
  state: BoundaryState = { failed: false };

  static getDerivedStateFromError(): BoundaryState {
    return { failed: true };
  }

  componentDidCatch(_error: Error, _info: ErrorInfo) {
    // Handled via fallback UI.
  }

  render() {
    if (this.state.failed) return this.props.fallback;

    return this.props.children;
  }
}

/**
 * Render a json-render Spec (JSONL SpecStream patches or a JSON Spec object)
 * inside Dex Design System chrome with streaming support, source toggle, and safe actions.
 */
export function GenUIView({
  text,
  streaming = false,
  interactive = false,
  onReply,
  className,
}: {
  text: string;
  streaming?: boolean;
  interactive?: boolean;
  onReply?: (message: string) => Promise<void> | void;
  className?: string;
}) {
  const router = useRouter({ warn: false });
  const quickAskHandoff = useContext(QuickAskHandoffContext);
  const [view, setView] = useState<"preview" | "source">("preview");
  const [copied, setCopied] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [submitted, setSubmitted] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  const parsed = useMemo(() => parseGenUISpec(text, streaming), [text, streaming]);

  // Keep a stable store so user edits survive streaming updates and re-renders.
  const [store] = useState(() => createStateStore(parsed.spec?.state ?? {}));
  const seededKeysRef = useRef<Set<string>>(new Set(Object.keys(parsed.spec?.state ?? {})));

  useEffect(() => {
    const incoming = parsed.spec?.state;

    if (!incoming) return;

    const updates: StateModel = {};
    let changed = false;

    for (const [key, value] of Object.entries(incoming)) {
      if (!seededKeysRef.current.has(key)) {
        seededKeysRef.current.add(key);
        updates[`/${key}`] = value;
        changed = true;
      }
    }

    if (changed) {
      store.update(updates);
    }
  }, [parsed.spec?.state, store]);

  useEffect(() => {
    if (!copied) return;

    const timer = setTimeout(() => setCopied(false), 1500);

    return () => clearTimeout(timer);
  }, [copied]);

  useEffect(() => {
    if (!notice) return;

    const timer = setTimeout(() => setNotice(null), 2000);

    return () => clearTimeout(timer);
  }, [notice]);

  const submittingRef = useRef(false);
  const submittedRef = useRef(false);

  const handlers: JSONUIProviderProps["handlers"] = useMemo(
    () => ({
      reply: async (rawParams) => {
        setActionError(null);

        if (!interactive || !onReply) {
          setActionError("Reply actions are only available in an active writable chat session.");

          return;
        }

        if (streaming || submittingRef.current || submittedRef.current) return;

        const result = replyParamsSchema.safeParse(rawParams);

        if (!result.success) return;

        const snapshot = store.getSnapshot();
        const payload = formatReplyPayload(result.data.message, snapshot, result.data.includeState);

        if (!payload) return;

        submittingRef.current = true;
        setSubmitting(true);

        try {
          await onReply(payload);
          submittedRef.current = true;
          setSubmitted(true);
        } catch (err) {
          setActionError(err instanceof Error ? err.message : "Could not send reply.");
        } finally {
          submittingRef.current = false;
          setSubmitting(false);
        }
      },

      copy: async (rawParams) => {
        const result = copyParamsSchema.safeParse(rawParams);

        if (!result.success || !result.data.text) return;

        try {
          await navigator.clipboard.writeText(result.data.text);
          setNotice("Copied");
        } catch {
          setActionError("Could not copy to clipboard.");
        }
      },

      open_url: (rawParams) => {
        const result = openUrlParamsSchema.safeParse(rawParams);

        if (!result.success) return;

        const target = safeGenUIUrl(result.data.url);

        if (!target) {
          setActionError("Blocked unsupported link.");

          return;
        }

        if (target.internal) {
          if (quickAskHandoff) {
            if (!quickAskHandoff.openHref(target.href) && !handoffNativeArtifactLink(target.href)) {
              window.open(target.href, "_blank", "noopener,noreferrer");
            }
          } else if (router) {
            void router.navigate({ href: target.href });
          } else {
            window.open(target.href, "_blank", "noopener,noreferrer");
          }
        } else {
          window.open(target.href, "_blank", "noopener,noreferrer");
        }
      },
    }),
    [interactive, onReply, quickAskHandoff, router, store, streaming],
  );

  const runtime = useMemo(
    () => ({
      streaming,
      submitting,
      submitted,
      interactive,
    }),
    [streaming, submitting, submitted, interactive],
  );

  const canRenderSpec = Boolean(parsed.spec && parsed.hasRoot);

  const rootIsCard = Boolean(
    canRenderSpec && parsed.spec && parsed.spec.elements[parsed.spec.root]?.type === "Card",
  );

  const sourceBlock = (
    <pre className="dex-code-pre overflow-x-auto bg-transparent p-3 font-mono text-xs leading-relaxed whitespace-pre text-foreground">
      <code>{text}</code>
    </pre>
  );

  return (
    <section
      aria-label="Interactive UI"
      data-genui-state={streaming ? "streaming" : canRenderSpec ? "ready" : "error"}
      className={cn("dex-content-frame my-2.5 max-w-full", className)}
    >
      <div
        className={cn(
          view === "source"
            ? "p-0"
            : rootIsCard
              ? "p-0 [&>section]:rounded-none [&>section]:border-0 [&>section]:bg-transparent [&>section]:shadow-none"
              : "p-4",
        )}
      >
        {view === "source" ? (
          sourceBlock
        ) : canRenderSpec && parsed.spec ? (
          <GenUIErrorBoundary
            key={text}
            fallback={
              <div className="flex flex-col gap-2">
                <p role="alert" className="text-xs text-red">
                  Could not render this UI block. Showing raw spec instead.
                </p>
                {sourceBlock}
              </div>
            }
          >
            <GenUIRuntimeContext.Provider value={runtime}>
              <JSONUIProvider registry={genUIRegistry} store={store} handlers={handlers}>
                <Renderer
                  spec={parsed.spec}
                  registry={genUIRegistry}
                  loading={streaming}
                  fallback={GenUIUnknownElement}
                />
              </JSONUIProvider>
            </GenUIRuntimeContext.Provider>
          </GenUIErrorBoundary>
        ) : streaming ? (
          <div className="flex flex-col gap-2.5 py-1" aria-busy="true">
            <Skeleton className="h-4 w-36" />
            <Skeleton className="h-10 w-full" />
            <Skeleton className="h-4 w-2/3" />
          </div>
        ) : (
          <div className="flex flex-col gap-2">
            <p role="alert" className="text-xs text-muted-foreground">
              {parsed.error ?? "Could not parse UI spec."} Showing raw spec.
            </p>
            {sourceBlock}
          </div>
        )}
      </div>

      <footer className="dex-content-frame-bar flex min-h-7 flex-wrap items-center justify-between gap-2 border-t border-border/50 py-0.5 pr-1 pl-3 text-xs text-muted-foreground">
        <span className="flex min-w-0 items-center gap-2">
          {streaming ? (
            <span>Streaming UI…</span>
          ) : submitting ? (
            <span>Sending…</span>
          ) : submitted ? (
            <span className="font-medium text-green">Sent</span>
          ) : actionError ? (
            <span role="alert" className="text-red">
              {actionError}
            </span>
          ) : notice ? (
            <span className="text-foreground">{notice}</span>
          ) : (
            <span className="font-mono">ui</span>
          )}
        </span>

        <div className="flex shrink-0 items-center gap-0.5">
          {canRenderSpec ? (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              className="dex-frame-action h-6 rounded-md px-1.5 font-normal text-muted-foreground hover:text-foreground"
              aria-label={view === "preview" ? "View spec" : "View preview"}
              onClick={() => setView((current) => (current === "preview" ? "source" : "preview"))}
            >
              {view === "preview" ? (
                <>
                  <CodeXml aria-hidden className="size-3.5" />
                  <span>Spec</span>
                </>
              ) : (
                <>
                  <Eye aria-hidden className="size-3.5" />
                  <span>Preview</span>
                </>
              )}
            </Button>
          ) : null}
          <Button
            type="button"
            variant="ghost"
            size="xs"
            className="dex-frame-action h-6 rounded-md px-1.5 font-normal text-muted-foreground hover:text-foreground"
            aria-label="Copy spec"
            onClick={() => {
              void navigator.clipboard
                ?.writeText(text)
                .then(() => setCopied(true))
                .catch(() => {});
            }}
          >
            {copied ? (
              <Check aria-hidden className="size-3.5 text-green" />
            ) : (
              <Copy aria-hidden className="size-3.5" />
            )}
            <span>{copied ? "Copied" : "Copy"}</span>
          </Button>
        </div>
      </footer>
    </section>
  );
}

/** Markdown fenced ```spec renderer bound to the active chat session context. */
export function GenUIMarkdownBlock({ text, streaming }: { text: string; streaming: boolean }) {
  const actionContext = useContext(GenUIActionContext);

  return (
    <GenUIView
      text={text}
      streaming={streaming}
      interactive={actionContext.interactive}
      onReply={actionContext.onReply}
    />
  );
}
