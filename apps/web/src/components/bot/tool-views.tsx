import { Check, Square, X } from "lucide-react";
import { useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import type { ToolItem } from "../../api/generated/types.gen";
import { parseAnsi } from "../../lib/ansi";
import { highlightCode } from "../../lib/code-highlight";
import { useLineOverflow } from "../../lib/line-overflow";
import {
  highlightLimit,
  pathExtension,
  planChecklist,
  prettyJSON,
  toolDiff,
  type DiffLine,
} from "../../lib/tool-details";
import { arg, isEditTool, toolKind, toolRunnerId } from "../../lib/tools";
import { cn } from "../../lib/utils";
import { Button } from "../ui/button";
import { HighlightedLines, Markdown } from "./markdown-view";

const preText = "font-mono text-xs leading-relaxed whitespace-pre-wrap [overflow-wrap:anywhere]";
const outputBox = `${preText} max-h-60 overflow-auto rounded-md bg-muted px-3 py-2`;

export function ThoughtDetails({ text, loading }: { text: string; loading?: boolean }) {
  return (
    <div className="mb-1 ml-6 max-h-80 overflow-auto border-l-2 border-border pl-3" aria-busy={loading}>
      <Markdown text={text} compact />
    </div>
  );
}

function TerminalOutput({
  command,
  commandAction,
  output,
  running,
}: {
  command: string;
  commandAction?: ReactNode;
  output: string;
  running: boolean;
}) {
  const pre = useRef<HTMLPreElement>(null);
  const follow = useRef(true);
  const spans = useMemo(() => parseAnsi(output), [output]);

  useLayoutEffect(() => {
    const box = pre.current;

    if (running && output && follow.current && box) box.scrollTop = box.scrollHeight;
  }, [output, running]);

  return (
    <div className="min-w-0 rounded-md bg-muted">
      {command ? (
        <div className="flex items-start justify-between gap-2 border-b border-border py-1.5 pr-1.5 pl-3">
          <p className={cn(preText, "min-w-0 py-0.5 text-muted-foreground")}>$ {command}</p>
          {commandAction ? <div className="shrink-0">{commandAction}</div> : null}
        </div>
      ) : null}
      <pre
        ref={pre}
        className={cn(outputBox, "overscroll-contain text-foreground [overflow-anchor:none]")}
        onScroll={(event) => {
          const box = event.currentTarget;

          follow.current = box.scrollHeight - box.clientHeight - box.scrollTop <= 24;
        }}
      >
        {spans.map((span, index) => (
          // Each span occupies a fixed position in the terminal output.
          // oxlint-disable-next-line react/no-array-index-key
          <span key={index} className={span.className || undefined}>
            {span.text}
          </span>
        ))}
      </pre>
    </div>
  );
}

function DiffOutput({ lines }: { lines: DiffLine[] }) {
  return (
    <pre
      aria-label="Diff"
      className="max-h-80 overflow-auto rounded-md bg-muted py-2 font-mono text-xs leading-relaxed"
    >
      {lines.map(({ kind, text }, index) => (
        // A diff row has no separate identity from its position in the patch.
        <span
          // oxlint-disable-next-line react/no-array-index-key
          key={index}
          className={cn(
            "block min-w-max px-3",
            kind === "add" && "bg-green-tint text-green",
            kind === "remove" && "bg-red-tint text-red",
            kind === "meta" && "text-muted-foreground",
          )}
        >
          {text}
        </span>
      ))}
    </pre>
  );
}

function PlanOutput({ output }: { output: string }) {
  const entries = planChecklist(output);

  if (!entries) return <Markdown text={output} compact />;

  return (
    <ul aria-label="Plan checklist" className="flex flex-col gap-1 text-sm">
      {entries.map(({ text, state, priority }, index) => {
        const Icon = state === "done" ? Check : state === "cancelled" ? X : Square;

        const label = {
          done: "Completed",
          cancelled: "Cancelled",
          running: "In progress",
          pending: "Pending",
        }[state];

        return (
          // Plan entries can repeat the same text and have no IDs.
          // oxlint-disable-next-line react/no-array-index-key
          <li key={index} className="flex min-w-0 items-start gap-2 [overflow-wrap:anywhere]">
            <Icon
              role="img"
              aria-label={label}
              className={cn(
                "mt-0.5 size-4 shrink-0 text-muted-foreground",
                state === "running" && "text-orange",
                state === "done" && "text-green",
              )}
            />
            <span className={cn("min-w-0", state === "done" && "text-muted-foreground line-through")}>
              {text}
              {priority ? (
                <span className="pl-2 text-xs text-muted-foreground">{priority} priority</span>
              ) : null}
            </span>
          </li>
        );
      })}
    </ul>
  );
}

function ExtraArgs({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  const { ref, overflow } = useLineOverflow(3);

  return (
    <div className="px-3 py-2 text-muted-foreground">
      <div className={cn(preText, open ? "max-h-48 overflow-auto" : "max-h-[3lh] overflow-hidden")}>
        <div ref={ref}>
          <pre className={preText}>{text}</pre>
        </div>
      </div>
      {overflow ? (
        <Button
          type="button"
          variant="ghost"
          size="xs"
          className="mt-1 max-sm:min-h-11 pointer-coarse:min-h-11"
          aria-expanded={open}
          onClick={() => setOpen(!open)}
        >
          {open ? "Show less" : "Show more"}
        </Button>
      ) : null}
    </div>
  );
}

function CodeOutput({ text, language }: { text: string; language?: string }) {
  const lines = useMemo(
    () => (text.length <= highlightLimit ? highlightCode(text, language) : null),
    [text, language],
  );

  return (
    <pre
      className={cn("max-h-80 overflow-auto px-3 py-2 font-mono text-xs leading-relaxed", !lines && preText)}
    >
      {lines ? <HighlightedLines lines={lines} /> : text}
    </pre>
  );
}

const codeBox = "min-w-0 rounded-md border border-border bg-muted/40";

const diffKeys = new Set([
  "edits",
  "Edits",
  "ReplacementChunks",
  "oldText",
  "newText",
  "old_string",
  "new_string",
]);

export function ToolDetails({
  tool,
  commandAction,
  notice,
}: {
  tool: ToolItem;
  commandAction?: ReactNode;
  notice?: string;
}) {
  const kind = toolKind(tool);
  const command = arg(tool, "command");
  const path = arg(tool, "path");
  const error = tool.status === "error";
  const running = tool.status === "running";

  const output =
    notice ??
    (tool.output ||
      (running ? "Waiting for tool output…" : error ? "The tool ended without a result." : "No output."));

  const terminal = kind === "execute";
  const edit = isEditTool(tool);
  const diff = !notice && edit ? toolDiff(tool) : null;
  const content = tool.args.content;

  // eslint-disable-next-line anti-slop/no-runtime-typeof -- Tool arguments are untrusted JSON values.
  const text = typeof content === "string" ? content : undefined;
  const written = !notice && kind === "write" && tool.status === "done" ? text : undefined;

  // Antigravity can save a large result on its own machine and return only the file URI.
  const savedFile =
    !notice && !terminal && /^file:\/\/\S+$/.test(tool.output.trim()) ? tool.output.trim() : "";

  const generic = !terminal && !edit && kind !== "read" && kind !== "write" && kind !== "plan";
  const headerAction = terminal && command ? undefined : commandAction;

  const runnerId = toolRunnerId(tool);

  const extra = notice
    ? ""
    : Object.entries(tool.args)
        .flatMap(([key, value]) => {
          if (
            (path && key === "path") ||
            (runnerId && key === "runnerId") ||
            (terminal && command && (key === "command" || key === "description" || key === "timeout")) ||
            (written !== undefined && key === "content") ||
            (diff && diffKeys.has(key))
          )
            return [];

          return [`${key}: ${JSON.stringify(value)}`];
        })
        .join("\n");

  let details: ReactNode;

  if (terminal)
    details = (
      <TerminalOutput command={command} commandAction={commandAction} output={output} running={running} />
    );
  else if (notice) details = <pre className={outputBox}>{notice}</pre>;
  else if (savedFile)
    details = (
      <p className="text-xs text-muted-foreground" title={savedFile}>
        The CLI saved the output to a file on its machine.
      </p>
    );
  else if (diff) details = <DiffOutput lines={diff} />;
  else if (!error && kind === "read" && tool.output) {
    details = (
      <div className={codeBox}>
        <CodeOutput text={output} language={pathExtension(path)} />
      </div>
    );
  } else if (written !== undefined) {
    details = (
      <div className={codeBox}>
        <CodeOutput text={written} language={pathExtension(path)} />
        {tool.output ? (
          <pre
            className={cn(
              preText,
              "max-h-20 overflow-auto border-t border-border px-3 py-2 text-muted-foreground",
            )}
          >
            {tool.output}
          </pre>
        ) : null}
      </div>
    );
  } else if (kind === "plan" && !error && tool.output) {
    details = (
      <div className="max-h-80 overflow-auto border-l-2 border-border pl-3">
        <PlanOutput output={output} />
      </div>
    );
  } else if (generic) {
    const json = prettyJSON(output);

    details = (
      <div className={codeBox}>
        <p className="px-3 pt-2 text-xs font-medium text-foreground [overflow-wrap:anywhere]">{tool.name}</p>
        {extra ? <ExtraArgs text={extra} /> : null}
        <div className="mt-2 border-t border-border">
          <CodeOutput text={json ?? output} language={json === null ? undefined : "json"} />
        </div>
      </div>
    );
  } else details = <pre className={outputBox}>{output}</pre>;

  return (
    <>
      {path || headerAction ? (
        <div className="flex items-start justify-between gap-2">
          {path ? (
            <p className="min-w-0 font-mono text-xs leading-relaxed text-muted-foreground select-all [overflow-wrap:anywhere]">
              {path}
            </p>
          ) : null}
          {headerAction ? <div className="ml-auto shrink-0">{headerAction}</div> : null}
        </div>
      ) : null}
      {details}
      {extra && (!generic || savedFile) ? (
        <div className="rounded-md border border-border">
          <ExtraArgs text={extra} />
        </div>
      ) : null}
    </>
  );
}
