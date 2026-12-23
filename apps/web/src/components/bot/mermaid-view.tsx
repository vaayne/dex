import { Check, Copy } from "lucide-react";
import { useEffect, useState } from "react";
import { renderMermaid, type MermaidRenderer } from "../../lib/mermaid";
import { cn } from "../../lib/utils";
import { useResolvedDark } from "../theme";
import { Button } from "../ui/button";

const frameAction =
  "dex-frame-action h-6 rounded-md px-1.5 font-normal text-muted-foreground hover:text-foreground";

export type MermaidOutcome =
  | { status: "ready"; text: string; svg: string }
  | { status: "error"; text: string };

export function MermaidBlock({
  text,
  streaming = false,
  clipped = false,
  render = renderMermaid,
  initialOutcome = null,
  initialView = "diagram",
}: {
  text: string;
  streaming?: boolean;
  clipped?: boolean;
  render?: MermaidRenderer;
  initialOutcome?: MermaidOutcome | null;
  initialView?: "diagram" | "code";
}) {
  const dark = useResolvedDark();
  const [view, setView] = useState<"diagram" | "code">(initialView);
  const [copied, setCopied] = useState(false);
  const [wrap, setWrap] = useState(false);
  const [outcome, setOutcome] = useState<MermaidOutcome | null>(initialOutcome);

  useEffect(() => {
    if (!copied) return;

    const timer = setTimeout(() => setCopied(false), 1500);

    return () => clearTimeout(timer);
  }, [copied]);

  useEffect(() => {
    if (streaming) return;

    let cancelled = false;

    void render(text, dark).then((result) => {
      if (cancelled) return;

      if (result.ok) setOutcome({ status: "ready", text, svg: result.svg });
      else setOutcome({ status: "error", text });
    });

    return () => {
      cancelled = true;
    };
  }, [text, streaming, dark, render]);

  const matched = outcome?.text === text ? outcome : null;
  const svg = !streaming && matched?.status === "ready" ? matched.svg : null;
  const failed = !streaming && matched?.status === "error";
  const showingDiagram = svg !== null && view === "diagram";
  const tabIndex = clipped ? -1 : undefined;

  const state = streaming ? "streaming" : failed ? "error" : svg !== null ? view : "rendering";

  return (
    <figure data-mermaid-state={state} className="dex-content-frame my-2.5 max-w-full">
      <figcaption className="dex-content-frame-bar flex h-7 items-center justify-between gap-2 border-b border-border/50 pr-1 pl-3 text-xs text-muted-foreground">
        <span className="flex min-w-0 items-center gap-1.5">
          <span className="truncate font-mono">mermaid</span>
          {failed ? <span className="truncate text-muted-foreground">· Could not render diagram</span> : null}
        </span>
        <div className="flex shrink-0 items-center gap-0.5">
          {svg !== null ? (
            <div role="group" aria-label="Mermaid view" className="flex items-center gap-0.5">
              <Button
                type="button"
                variant="ghost"
                size="xs"
                className={cn(frameAction, view === "diagram" && "bg-accent/70 text-foreground")}
                tabIndex={tabIndex}
                aria-pressed={view === "diagram"}
                onClick={() => setView("diagram")}
              >
                Diagram
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="xs"
                className={cn(frameAction, view === "code" && "bg-accent/70 text-foreground")}
                tabIndex={tabIndex}
                aria-pressed={view === "code"}
                onClick={() => setView("code")}
              >
                Code
              </Button>
            </div>
          ) : null}
          {!showingDiagram ? (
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
          ) : null}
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
      {showingDiagram ? (
        <div
          className="dex-mermaid overflow-x-auto bg-transparent p-4"
          tabIndex={tabIndex}
          // Mermaid sanitizes the SVG output under securityLevel: "strict".
          dangerouslySetInnerHTML={{ __html: svg }}
        />
      ) : (
        <pre
          className={cn(
            "dex-code-pre overflow-x-auto bg-transparent px-3 py-2.5 font-mono text-xs leading-relaxed text-foreground",
            wrap && "whitespace-pre-wrap [overflow-wrap:anywhere]",
          )}
          tabIndex={tabIndex}
        >
          <code>{text}</code>
        </pre>
      )}
    </figure>
  );
}
