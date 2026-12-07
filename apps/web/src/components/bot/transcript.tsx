import {
  ArrowRight,
  Brain,
  Check,
  ChevronRight,
  CircleAlert,
  Clock3,
  CodeXml,
  Copy,
  CornerDownLeft,
  CornerDownRight,
  FilePenLine,
  FilePlus2,
  FileText,
  GitBranch,
  Globe,
  ListChecks,
  Search,
  Terminal,
  Trash2,
  Bell,
  SquarePen,
} from "lucide-react";
import { useBotId } from "../../lib/bot-scope";
import { useNativeBackOverlay } from "../../lib/native-host";
import { createContext, memo, useContext, useEffect, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import ReactMarkdown, { type Components } from "react-markdown";
import type { Attachment, Item, Retry, TimelineNotification, ToolItem } from "../../api/generated/types.gen";
import { getSessionItemOptions } from "../../api/generated/@tanstack/react-query.gen";
import { formatSize, isImage } from "../../lib/attachments";
import {
  arg,
  blocks,
  describeTool,
  isParentReport,
  seconds,
  stepTitle,
  toolKind,
  type ContentBlock,
  type Step,
  type SystemBlock,
} from "../../lib/tools";
import { markdownOptions } from "../../lib/markdown";
import { strongText } from "../../lib/strong";
import { isQueued, isTurnStart, retryAcpMessage, retryMessage } from "../../lib/session-state";
import { Button } from "../ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import { Spinner } from "../feedback";
import { ChildCard, DispatchLine, ResultLine } from "./thread";
import {
  childThreads,
  isCompletedResult,
  isFoldedChildReport,
  threadCall,
  type ChildThread,
  type ThreadCall,
} from "../../lib/threads";
import { cn } from "../../lib/utils";

const markdown: Components = {
  p: ({ children }) => <p className="my-3.5 first:mt-0 last:mb-0">{children}</p>,
  h1: ({ children }) => (
    <h3 className="mt-6 mb-2 text-xl leading-snug font-semibold text-foreground first:mt-0">{children}</h3>
  ),
  h2: ({ children }) => (
    <h3 className="mt-6 mb-2 text-lg leading-snug font-semibold text-foreground first:mt-0">{children}</h3>
  ),
  h3: ({ children }) => (
    <h4 className="mt-5 mb-1.5 text-base leading-snug font-semibold text-foreground first:mt-0">
      {children}
    </h4>
  ),
  ul: ({ children }) => (
    <ul className="my-3 flex list-disc flex-col gap-1.5 pl-5 marker:text-muted-foreground">{children}</ul>
  ),
  ol: ({ children }) => (
    <ol className="my-3 flex list-decimal flex-col gap-1.5 pl-5 marker:text-muted-foreground">{children}</ol>
  ),
  strong: ({ children }) => <strong className="font-semibold text-foreground">{children}</strong>,
  a: ({ href, children }) => (
    <a href={href} className="font-medium text-primary underline">
      {children}
    </a>
  ),
  blockquote: ({ children }) => (
    <blockquote className="my-3 border-l-2 border-ring pl-3 text-muted-foreground">{children}</blockquote>
  ),
  table: ({ children }) => (
    <div className="my-3 overflow-x-auto rounded-md shadow-card">
      <table className="w-full text-left text-sm leading-normal">{children}</table>
    </div>
  ),
  th: ({ children }) => (
    <th className="border-b border-border bg-muted px-3 py-1.5 font-medium">{children}</th>
  ),
  td: ({ children }) => <td className="border-b border-border px-3 py-1.5 align-top">{children}</td>,
  pre: ({ children }) => <div className="my-3">{children}</div>,
  // Fenced code gets a code block. Inline code is a chip.
  code: ({ className, children }) => {
    const text = String(children).replace(/\n$/, "");

    return className || text.includes("\n") ? (
      <CodeBlock language={className?.replace("language-", "")} text={text} />
    ) : (
      <code className="inline rounded-md bg-muted px-1.5 py-0.5 font-mono text-sm">{children}</code>
    );
  },
};

/** A fenced code block: the language, a Copy button, and a line-numbered listing. */
function CodeBlock({ language, text }: { language?: string; text: string }) {
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (!copied) return;

    const timer = setTimeout(() => setCopied(false), 1500);

    return () => clearTimeout(timer);
  }, [copied]);

  return (
    <figure className="my-2 max-w-full overflow-hidden rounded-md bg-muted shadow-card">
      <figcaption className="flex min-h-8 items-center justify-between gap-2 border-b border-border pr-1 pl-3 text-xs text-muted-foreground">
        <span className="flex items-center gap-1.5">
          <CodeXml className="size-3.5" />
          {language || "Code"}
        </span>
        <Button
          type="button"
          variant="ghost"
          size="xs"
          className="max-sm:min-h-11 pointer-coarse:min-h-11"
          onClick={() => void navigator.clipboard.writeText(text).then(() => setCopied(true))}
        >
          {copied ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}
          {copied ? "Copied" : "Copy"}
        </Button>
      </figcaption>
      <pre className="overflow-auto py-2 font-mono text-xs leading-relaxed text-foreground">
        <code className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)]">
          {text.split("\n").map((line, index) => (
            // Lines have no identity of their own; the listing never reorders them.
            // oxlint-disable-next-line react/no-array-index-key
            <span key={index} className="contents">
              <span aria-hidden className="pr-3 pl-3 text-right text-muted-foreground select-none">
                {index + 1}
              </span>
              <span className="min-w-0 pr-3 whitespace-pre-wrap [overflow-wrap:anywhere]">{line || " "}</span>
            </span>
          ))}
        </code>
      </pre>
    </figure>
  );
}

const today = new Intl.DateTimeFormat("en-GB", { hour: "2-digit", minute: "2-digit" });

const earlier = new Intl.DateTimeFormat("en-GB", {
  weekday: "short",
  day: "numeric",
  month: "short",
  hour: "2-digit",
  minute: "2-digit",
});

// The UI text is English, so the time format is too: "08:30" today, else "Thu 15 Oct, 08:30".
function stamp(at: number) {
  return new Date(at).toDateString() === new Date().toDateString() ? today.format(at) : earlier.format(at);
}

function entryName(origin?: string) {
  switch (origin?.split(":", 1)[0]) {
    case "telegram":
      return "Telegram";
    case "wechat":
      return "WeChat";
    case "feishu":
      return "Feishu";
    default:
      return undefined;
  }
}

function Trace({ children }: { children: ReactNode }) {
  return (
    <div className="relative mt-1 ml-[5px] animate-[fade-in_200ms_ease-out_both] pl-4">
      <span aria-hidden className="absolute top-0 bottom-1 left-[3px] w-px bg-border" />
      <div className="flex flex-col gap-1 py-1">{children}</div>
    </div>
  );
}

// Tool output stays plain text, including the reason returned by a failed call.
const outputBox =
  "overflow-auto rounded-md bg-muted px-3 py-2 font-mono text-xs leading-relaxed whitespace-pre-wrap [overflow-wrap:anywhere]";

// The session of the transcript, to load a step that the server truncated.
const TranscriptSession = createContext(0);

/**
 * The server leaves out a long tool output or thought until its step opens. A committed item does
 * not change, so its full form loads once.
 */
function useFull<T extends Step>(step: T) {
  const botId = useBotId();
  const sessionId = useContext(TranscriptSession);

  const enabled = !!step.truncated && !!step.entryId && sessionId > 0;

  const full = useQuery({
    ...getSessionItemOptions({
      path: { botId, sessionId, itemId: step.id },
      query: { entry: step.entryId ?? 0 },
    }),
    enabled,
    staleTime: Infinity,
  });

  // SAFETY: the item has the ID of the step and the same kind, so it is the full form of the step.
  const data = full.data?.kind === step.kind ? (full.data as T) : undefined;

  return { step: data ?? step, loading: enabled && !data && !full.isError, failed: full.isError };
}

function Output({ tool: brief }: { tool: ToolItem }) {
  const { step: tool, loading, failed } = useFull(brief);
  // The command or the path is the target of the row. The other arguments show here.
  const acp = tool.name.startsWith("ACP: ");

  const extra = Object.entries(tool.args).filter(
    ([key]) => key !== "command" && key !== "path" && (!acp || (key !== "kind" && key !== "line")),
  );

  const command = arg(tool, "command");

  return (
    <div className="mb-1 flex min-w-0 flex-col gap-2 pl-2 sm:pl-6" aria-busy={loading}>
      {command ? (
        <div className="flex justify-end">
          <CopyText text={command} label="Copy command" />
        </div>
      ) : null}
      {extra.length ? (
        <pre className={cn(outputBox, "max-h-48 text-muted-foreground")}>
          {extra.map(([key, value]) => `${key}: ${JSON.stringify(value)}`).join("\n")}
        </pre>
      ) : null}
      <pre className={cn(outputBox, "max-h-60 text-foreground")}>
        {loading
          ? "Loading the output…"
          : failed
            ? "Could not load the output. Close and open the step to try again."
            : tool.output ||
              (tool.status === "running"
                ? "Waiting for tool output…"
                : tool.status === "error"
                  ? "The tool ended without a result."
                  : "No output.")}
      </pre>
    </div>
  );
}

const doneIconProps = {
  role: "img",
  "aria-label": "Completed",
  strokeWidth: 2.5,
  className: "size-3.5 shrink-0 text-muted-foreground",
};

const doneToolIcons = new Map(
  Object.entries({
    read: <FileText {...doneIconProps} />,
    edit: <FilePenLine {...doneIconProps} />,
    write: <FilePlus2 {...doneIconProps} />,
    delete: <Trash2 {...doneIconProps} />,
    move: <ArrowRight {...doneIconProps} />,
    search: <Search {...doneIconProps} />,
    execute: <Terminal {...doneIconProps} />,
    fetch: <Globe {...doneIconProps} />,
    think: <Brain {...doneIconProps} />,
    plan: <ListChecks {...doneIconProps} />,
  }),
);

function ToolStatus({ tool }: { tool: ToolItem }) {
  const { status } = tool;

  if (status === "running")
    return (
      <span role="img" aria-label="Running" className="flex size-3.5 shrink-0 items-center justify-center">
        <Spinner />
      </span>
    );

  if (status === "error")
    return <CircleAlert role="img" aria-label="Failed" className="size-3.5 shrink-0 text-red" />;

  return doneToolIcons.get(toolKind(tool)) ?? <Check {...doneIconProps} />;
}

function Thought({ thought: brief }: { thought: Step }) {
  const { step, loading, failed } = useFull(brief);

  return (
    <p className="mb-1 ml-6 animate-[fade-up_240ms_var(--ease-out-strong)_both] text-sm leading-relaxed whitespace-pre-wrap text-muted-foreground [overflow-wrap:anywhere]">
      {loading
        ? `${brief.kind === "thinking" ? brief.text : ""}…`
        : failed
          ? "Could not load the thought. Close and open the step to try again."
          : (step.kind === "thinking" && step.text) || "The provider did not share its thought process."}
    </p>
  );
}

/** A line in the trace of a steps row. A click shows the output or the thought below it. */
function StepLine({
  step,
  memory,
  shown,
  onToggle,
}: {
  step: Step;
  memory?: string;
  shown: boolean;
  onToggle: () => void;
}) {
  const thought = step.kind === "thinking";

  const { verb, target } = thought
    ? { verb: "Thought", target: step.text.split("\n", 1)[0] || "Not shared by the provider" }
    : describeTool(step, memory);

  return (
    <div data-tool={thought ? undefined : step.id}>
      <button
        type="button"
        aria-expanded={shown}
        onClick={onToggle}
        className={cn(
          "flex min-h-8 w-full min-w-0 items-center gap-2 rounded-md px-2 py-1 text-left transition-colors max-sm:min-h-11 pointer-coarse:min-h-11",
          shown ? "bg-muted" : "hover:bg-accent",
        )}
      >
        {thought ? (
          <span aria-hidden className="mx-[4px] size-1.5 shrink-0 rounded-full bg-ring" />
        ) : (
          <ToolStatus tool={step} />
        )}
        <span className="max-w-1/2 shrink-0 text-xs font-medium text-foreground [overflow-wrap:anywhere]">
          {verb}
        </span>
        <span
          className={cn(
            "min-w-0 flex-1 text-xs text-muted-foreground",
            !thought && "font-mono",
            thought ? "truncate" : "whitespace-pre-wrap [overflow-wrap:anywhere]",
          )}
          title={target}
        >
          {target}
        </span>
        {!thought && step.durationMs !== undefined ? (
          <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
            {seconds(step.durationMs)}
          </span>
        ) : null}
      </button>
      {shown && thought ? <Thought thought={step} /> : null}
      {shown && !thought ? <Output tool={step} /> : null}
    </div>
  );
}

/**
 * The thoughts and tool calls between two answers. Each session call shows as a thread card or
 * line in its place in the order. The steps between cards fold into collapsed rows.
 */
export function Steps({
  steps,
  memory,
  thinking = false,
  silent,
  threads = childThreads(steps),
}: {
  steps: Step[];
  memory?: string;
  thinking?: boolean;
  /** The label of the folded trace in a silent System Turn. */
  silent?: string;
  threads?: Map<number, ChildThread>;
}) {
  const parts: ({ id: string; call: ThreadCall; child?: ChildThread } | { rest: Step[] })[] = [];

  for (const step of steps) {
    const last = parts.at(-1);
    const call = step.kind === "tool" ? threadCall(step) : undefined;

    if (call) {
      const child = call.status === "done" && call.thread ? threads.get(call.thread.sessionId) : undefined;

      if (!child || child.anchor === step.id) parts.push({ id: step.id, call, child });
    } else if (last && "rest" in last) last.rest.push(step);
    else parts.push({ rest: [step] });
  }

  if (!parts.length) return null;

  return (
    <div className={cn("flex w-full flex-col", silent && "gap-3")}>
      {parts.map((part, i) => {
        if (!("rest" in part) && part.child) return <ChildCard key={part.id} child={part.child} />;

        const id = "rest" in part ? part.rest[0].id : part.id;

        const row =
          "rest" in part ? (
            <ToolCallBlock
              key={id}
              steps={part.rest}
              memory={memory}
              thinking={thinking && i === parts.length - 1}
            />
          ) : (
            <DispatchLine key={id} call={part.call} />
          );

        return silent ? (
          <SilentTrace key={id} label={silent}>
            {row}
          </SilentTrace>
        ) : (
          row
        );
      })}
    </div>
  );
}

/**
 * Consecutive thoughts and tool calls, as one collapsed row. The row opens by itself
 * only when a call failed. thinking is true while the last step is a thought that streams.
 */
function ToolCallBlock({
  steps,
  memory,
  thinking = false,
}: {
  steps: Step[];
  memory?: string;
  thinking?: boolean;
}) {
  const failed = steps.find((step) => step.kind === "tool" && step.status === "error");
  const failedId = failed?.id;
  const [open, setOpen] = useState<boolean | null>(null);
  // Until the user picks a line, the first failed call shows its output. A call can fail after
  // the row first shows, so this is not an initial state.
  const [picked, setPicked] = useState<string | null>();
  const selected = picked === undefined ? (failedId ?? null) : picked;
  const expanded = open ?? !!failedId;
  const title = stepTitle(steps, memory, thinking);
  const hasTools = steps.some((step) => step.kind === "tool");
  const complete = hasTools && !failed && !title.active;

  return (
    <div className="flex w-full min-w-0 flex-col">
      <button
        type="button"
        aria-expanded={expanded}
        onClick={() => setOpen(!expanded)}
        className={cn(
          "flex w-fit max-w-full min-h-8 items-center gap-2 rounded-md px-2 py-1 text-left text-sm hover:bg-accent max-sm:min-h-11 pointer-coarse:min-h-11",
          expanded ? "bg-muted text-foreground" : "text-muted-foreground",
        )}
      >
        {title.active ? (
          <Spinner />
        ) : failed ? (
          <CircleAlert aria-hidden className="size-4 shrink-0 text-red" />
        ) : complete ? (
          <Check aria-hidden className="size-4 shrink-0" />
        ) : null}
        <span className="min-w-0 [overflow-wrap:anywhere]">
          <span className={failed ? "font-medium text-red" : "font-medium"}>
            {complete ? "Completed · " : null}
            {title.active ?? title.done}
            {title.active && failed ? " · Earlier step failed" : null}
          </span>
          {!expanded && failed ? (
            <span className="block text-xs text-foreground">Open the trace for details.</span>
          ) : null}
        </span>
        <ChevronRight
          aria-hidden
          className={cn("size-3.5 shrink-0 motion-safe:transition-transform", expanded && "rotate-90")}
        />
      </button>
      {expanded ? (
        <Trace>
          {steps.map((step) => (
            <StepLine
              key={step.id}
              step={step}
              memory={memory}
              shown={selected === step.id}
              onToggle={() => setPicked(selected === step.id ? null : step.id)}
            />
          ))}
        </Trace>
      ) : null}
    </div>
  );
}

// With other runners, Fork from here asks where the new session runs.
function ForkAction({ actions, entryId }: { actions: MessageActions; entryId: number }) {
  const targets = actions.forkTargets ?? [];
  const [open, setOpen] = useState(false);
  useNativeBackOverlay(targets.length > 0 && open, () => setOpen(false));

  if (targets.length === 0)
    return (
      <MessageAction
        label="Fork from here"
        disabled={actions.pending}
        onClick={() => actions.fork(entryId, false)}
      >
        <GitBranch size={14} aria-hidden />
      </MessageAction>
    );

  return (
    <DropdownMenu open={open} onOpenChange={setOpen}>
      <DropdownMenuTrigger
        aria-label="Fork from here"
        title="Fork from here"
        disabled={actions.pending}
        className="grid size-7 shrink-0 place-items-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground disabled:pointer-events-none disabled:opacity-50"
      >
        <GitBranch size={14} aria-hidden />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start">
        <DropdownMenuItem onClick={() => actions.fork(entryId, false)}>Fork on this Runner</DropdownMenuItem>
        {targets.map((env) => (
          <DropdownMenuItem
            key={env.id}
            disabled={env.status !== "available"}
            onClick={() => actions.fork(entryId, false, undefined, env.id)}
          >
            Fork to {env.name}
            {env.status === "available" ? "" : ` (${env.status})`}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function MessageAction({
  label,
  disabled,
  onClick,
  children,
}: {
  label: string;
  disabled?: boolean;
  onClick: () => void;
  children: ReactNode;
}) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      disabled={disabled}
      onClick={onClick}
      className="grid size-7 shrink-0 place-items-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground disabled:pointer-events-none disabled:opacity-50 max-sm:size-11 pointer-coarse:size-11"
    >
      {children}
    </button>
  );
}

function CopyText({ text, label }: { text: string; label: string }) {
  const [state, setState] = useState<"idle" | "copied" | "failed">("idle");

  return (
    <MessageAction
      label={state === "copied" ? "Copied" : state === "failed" ? "Copy failed" : label}
      onClick={() => {
        void navigator.clipboard.writeText(text).then(
          () => setState("copied"),
          () => setState("failed"),
        );
      }}
    >
      {state === "copied" ? <Check size={14} aria-hidden /> : <Copy size={14} aria-hidden />}
    </MessageAction>
  );
}

// GET /api/bots/{botId}/uploads/{id} serves an image inline and any other file as a download.
function Files({ files }: { files: Attachment[] }) {
  const botId = useBotId();

  return (
    <ul aria-label="Attached files" className="flex max-w-full flex-wrap justify-end gap-1.5">
      {files.map((f) =>
        isImage(f.mimeType) ? (
          <li key={f.id}>
            <a
              href={`/api/bots/${encodeURIComponent(botId)}/uploads/${f.id}`}
              target="_blank"
              rel="noreferrer"
              title={f.name}
              className="block"
            >
              <img
                src={`/api/bots/${encodeURIComponent(botId)}/uploads/${f.id}`}
                alt={f.name}
                loading="lazy"
                className="h-28 max-w-[min(240px,100%)] rounded-xl bg-card object-cover shadow-card"
              />
            </a>
          </li>
        ) : (
          <li key={f.id} className="min-w-0">
            <a
              href={`/api/bots/${encodeURIComponent(botId)}/uploads/${f.id}`}
              download={f.name}
              className="flex h-10 min-w-0 items-center gap-2 rounded-lg bg-card py-1 pr-2.5 pl-1 text-xs shadow-card transition-colors hover:bg-accent"
            >
              <span className="flex size-8 shrink-0 items-center justify-center rounded-md bg-muted text-muted-foreground">
                <FileText size={15} />
              </span>
              <span className="flex min-w-0 flex-col leading-tight">
                <span className="max-w-48 truncate font-medium text-foreground" title={f.name}>
                  {f.name}
                </span>
                <span className="text-muted-foreground tabular-nums">{formatSize(f.size)}</span>
              </span>
            </a>
          </li>
        ),
      )}
    </ul>
  );
}

const answerPrefix = "Answer to: ";

/**
 * The server wraps an ask_user answer as "Answer to: <question>\n<answer>". The question is one line,
 * so the first line splits it from the answer. Other text returns null and shows as it is.
 */
function splitAnswer(text: string): { question: string; answer: string } | null {
  if (!text.startsWith(answerPrefix)) return null;

  const end = text.indexOf("\n");

  if (end < 0) return null;

  return { question: text.slice(answerPrefix.length, end), answer: text.slice(end + 1) };
}

/** Edit and Remove for messages that wait in the native queue. */
/** Starts a new Session from a message. before ends the copy just before the entry; text prefills the new composer. */
export type MessageActions = {
  pending: boolean;
  /** Environments other than the current one that a fork can move to. */
  forkTargets?: { id: string; name: string; status: string }[];
  fork: (entryId: number, before: boolean, text?: string, runnerId?: string) => void;
};

export type QueuedActions = {
  /** Item IDs that the live stream confirms as queued. A message that is only local cannot be withdrawn yet. */
  ids: ReadonlySet<string>;
  pending: boolean;
  edit: (id: string) => void;
  remove: (id: string) => void;
};

function UserText({ text }: { text: string }) {
  const answer = splitAnswer(text);

  if (!answer) return text;

  return (
    <>
      <span className="block text-xs text-muted-foreground">{answer.question}</span>
      {answer.answer}
    </>
  );
}

function Divider({ label }: { label: string }) {
  return (
    <div role="separator" className="flex items-center gap-3 py-3 text-xs text-muted-foreground">
      <span className="h-px flex-1 bg-border" />
      <span>{label}</span>
      <span className="h-px flex-1 bg-border" />
    </div>
  );
}

function BoundaryItem({ item }: { item: Extract<Item, { kind: "boundary" }> }) {
  if (item.boundary === "runner")
    return (
      <div className="flex flex-col gap-1">
        <Divider label="Runner changed" />
        <p className="mx-auto max-w-[560px] rounded-md bg-muted px-3 py-2 text-xs text-foreground [overflow-wrap:anywhere]">
          {item.text}
        </p>
      </div>
    );

  if (item.boundary === "reset")
    return (
      <div className="flex flex-col gap-1">
        <Divider label="Context cleared" />
        {item.text ? (
          <div className="mx-auto flex max-w-[560px] flex-col gap-1 rounded-md bg-muted px-3 py-2 text-xs">
            <span className="font-medium text-muted-foreground">Carried into the new context</span>
            <p className="whitespace-pre-wrap text-foreground [overflow-wrap:anywhere]">{item.text}</p>
          </div>
        ) : null}
      </div>
    );

  switch (item.status) {
    case "pending":
      return (
        <p
          role="status"
          className="flex items-center justify-center gap-2 py-2 text-xs text-muted-foreground"
        >
          <span aria-hidden className="size-1.5 animate-pulse rounded-full bg-muted-foreground" />
          Compacting context…
        </p>
      );
    case "queued":
      return (
        <p role="status" className="py-2 text-center text-xs text-muted-foreground">
          Summary ready. It replaces the older context before the next model call.
        </p>
      );
    case "nothing":
      return (
        <p role="status" className="py-2 text-center text-xs text-muted-foreground">
          Nothing to compact. The context is still short.
        </p>
      );
    case "failed":
      return (
        <div
          role="alert"
          className="mx-auto flex max-w-[560px] flex-col gap-1 rounded-md bg-red-tint px-3 py-2 text-xs"
        >
          <span className="font-medium text-red">Could not compact the context</span>
          {item.reason ? (
            <p className="text-muted-foreground [overflow-wrap:anywhere]">{item.reason}</p>
          ) : null}
        </div>
      );
    case undefined:
      return (
        <div className="flex flex-col gap-1">
          <Divider label="Context compacted" />
          {item.text ? (
            <details className="group mx-auto w-full max-w-[640px] text-xs">
              <summary className="flex cursor-pointer list-none items-center justify-center gap-1 text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden">
                Show summary
                <ChevronRight
                  aria-hidden
                  className="size-3.5 transition-transform duration-200 group-open:rotate-90"
                />
              </summary>
              <div className="mt-2 rounded-md bg-muted px-3 py-2">
                <Markdown text={item.text} />
              </div>
            </details>
          ) : null}
        </div>
      );
  }
}

function TranscriptItem({
  item,
  live,
  retry,
  canRetry,
  queuedActions,
  actions,
  forkable = false,
  ending = false,
}: {
  item: Exclude<Item, { kind: "tool" | "thinking" }>;
  live: boolean;
  retry: () => void;
  canRetry: boolean;
  queuedActions?: QueuedActions;
  actions?: MessageActions;
  /** The answer waits for no tool result, so a fork can start after it. */
  forkable?: boolean;
  /** The answer ends its turn. Only such an answer has actions, so a turn reads as one unit. */
  ending?: boolean;
}) {
  switch (item.kind) {
    case "boundary":
      return (
        <div className="mt-5 first:mt-0">
          <BoundaryItem item={item} />
        </div>
      );
    case "user": {
      const origin = entryName(item.origin);
      const actionable = !!item.entryId && (!!item.text || !!actions);

      return (
        <div className="group mt-5 flex animate-[fade-up_300ms_var(--ease-out-strong)_both] flex-col items-end gap-1 pl-10 first:mt-0 sm:pl-24">
          {item.attachments?.length ? (
            <div className={cn("max-w-full", item.queued && "opacity-70")}>
              <Files files={item.attachments} />
            </div>
          ) : null}
          {item.text ? (
            <div
              className={cn(
                "max-w-full rounded-3xl bg-muted px-4 py-3 text-base leading-relaxed whitespace-pre-wrap text-foreground [overflow-wrap:anywhere]",
                item.queued && "opacity-70",
              )}
            >
              <UserText text={item.text} />
            </div>
          ) : null}
          {item.queued ? (
            <span className="flex items-center gap-2 text-xs text-muted-foreground">
              <span className="flex items-center gap-1">
                {item.steer ? (
                  <>
                    <CornerDownLeft size={12} /> Steer · joins after the current tool step
                  </>
                ) : (
                  <>
                    <Clock3 size={12} /> Queued · runs after the current reply
                  </>
                )}
              </span>
              {queuedActions?.ids.has(item.id) ? (
                <>
                  <Button
                    size="xs"
                    variant="secondary"
                    disabled={queuedActions.pending}
                    title="Edit moves it back to the box"
                    onClick={() => queuedActions.edit(item.id)}
                  >
                    Edit
                  </Button>
                  <Button
                    size="xs"
                    variant="secondary"
                    disabled={queuedActions.pending}
                    onClick={() => queuedActions.remove(item.id)}
                  >
                    Remove
                  </Button>
                </>
              ) : null}
            </span>
          ) : actionable || origin || item.at ? (
            <footer
              className={cn(
                "flex min-h-7 items-center gap-0.5 text-xs text-muted-foreground",
                actionable && "max-sm:min-h-11 pointer-coarse:min-h-11",
              )}
            >
              {actionable ? (
                <span className="flex opacity-0 transition-opacity group-hover:opacity-100 group-focus-within:opacity-100 max-sm:opacity-100 pointer-coarse:opacity-100">
                  {item.text ? <CopyText text={item.text} label="Copy message" /> : null}
                  {actions ? (
                    <MessageAction
                      label="Edit in new session"
                      disabled={actions.pending}
                      onClick={() => actions.fork(item.entryId!, true, item.text)}
                    >
                      <SquarePen size={14} aria-hidden />
                    </MessageAction>
                  ) : null}
                </span>
              ) : null}
              {origin || item.at ? (
                <span className="px-1.5">
                  {origin ? <span data-origin={item.origin}>{origin}</span> : null}
                  {origin && item.at ? " · " : null}
                  {item.at ? <time dateTime={new Date(item.at).toISOString()}>{stamp(item.at)}</time> : null}
                </span>
              ) : null}
            </footer>
          ) : null}
        </div>
      );
    }

    case "session_result":
      if (!item.alert) return <ResultLine item={item} />;

      return <SystemMarker>Task alert · {item.title}</SystemMarker>;
    case "wake":
      return (
        <SystemMarker>
          <span className="font-semibold text-foreground">{item.title}</span>
          {item.status ? ` · ${item.status.replaceAll("_", " ")}` : null}
          {item.reason ? `: ${item.reason}` : null}
        </SystemMarker>
      );
    case "task_wake":
      return (
        <SystemMarker>
          <Link to="/board" className="font-semibold text-foreground underline-offset-3 hover:underline">
            {item.title}
          </Link>
        </SystemMarker>
      );
    case "assistant":
      if (!live && !item.text.trim()) return null;

      return (
        <article className="group relative min-w-0">
          {live ? (
            <div className="max-w-[680px] text-base leading-[1.75] whitespace-pre-wrap text-foreground [overflow-wrap:anywhere]">
              <span>
                {item.text}
                <span aria-hidden className="stream-caret is-streaming" />
              </span>
            </div>
          ) : (
            <Markdown text={item.text} />
          )}
          {ending ? (
            // With a mouse, the actions show on hover in the 32px gap below the turn, so they
            // take no space. A touch screen has no hover, so there they always show.
            <footer className="mt-1 flex h-7 items-center gap-1.5 text-xs text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100 focus-within:opacity-100 max-sm:h-11 max-sm:opacity-100 pointer-coarse:h-11 pointer-coarse:opacity-100 sm:pointer-fine:absolute sm:pointer-fine:inset-x-0 sm:pointer-fine:top-full">
              {item.model ? (
                // The last segment names the model; the provider path is in the tooltip.
                <span title={item.model} className="min-w-0 truncate">
                  {item.model.split("/").pop()}
                </span>
              ) : null}
              {item.usage ? (
                <span className="shrink-0 tabular-nums">
                  {item.usage.input.toLocaleString()} in · {item.usage.output.toLocaleString()} out
                </span>
              ) : null}
              {live ? null : <CopyText text={item.text} label="Copy answer" />}
              {actions && item.entryId && forkable && !live ? (
                <ForkAction actions={actions} entryId={item.entryId} />
              ) : null}
            </footer>
          ) : null}
        </article>
      );
    case "error":
      // Native continue found nothing to answer: this is a note, not a failure.
      if (item.failure === "nothing_to_answer")
        return (
          <p role="status" className="text-xs text-muted-foreground">
            {item.reason}
          </p>
        );

      return (
        <div
          role={item.aborted ? "status" : "alert"}
          className={cn(
            "flex max-w-[640px] flex-col gap-2 rounded-md px-3.5 py-3 text-sm",
            item.aborted ? "bg-muted shadow-card" : "bg-red-tint",
          )}
        >
          <div className="flex items-center gap-2">
            <span
              aria-hidden
              className={cn(
                "size-1.5 shrink-0 rounded-full",
                item.aborted ? "bg-muted-foreground" : "bg-red",
              )}
            />
            <span className={cn("font-medium", item.aborted ? "text-foreground" : "text-red")}>
              {item.aborted ? "Run stopped" : "The bot could not finish"}
            </span>
          </div>
          <p className="pl-3.5 text-xs text-muted-foreground [overflow-wrap:anywhere]">{item.reason}</p>
          {canRetry ? (
            <div className="pl-3.5">
              <Button size="xs" variant="secondary" onClick={retry}>
                Retry
              </Button>
            </div>
          ) : null}
        </div>
      );
  }
}

function retryable(items: Item[], index: number, acpOnly: boolean, acpRetryBlocked: boolean) {
  const item = items[index];

  if (item?.kind === "error" && item.retryable !== undefined)
    return !acpRetryBlocked && retryAcpMessage(items, index) !== undefined;

  if (acpOnly) return false;

  if (item?.kind === "error" && item.failure) return item.failure !== "nothing_to_answer";

  return retryMessage(items, index) !== undefined;
}

export function Transcript({
  sessionId,
  items,
  running,
  retry,
  canRetry,
  acpOnlyRetry = false,
  acpRetryBlocked = false,
  memory,
  queuedActions,
  messageActions,
  notifications,
}: {
  sessionId: number;
  notifications?: TimelineNotification[];
  items: Item[];
  running: boolean;
  retry: (index: number) => void;
  canRetry: boolean;
  acpOnlyRetry?: boolean;
  acpRetryBlocked?: boolean;
  memory?: string;
  queuedActions?: QueuedActions;
  messageActions?: MessageActions;
}) {
  // CLI tool records use Dex's acp: ID prefix. Only native tool calls require a later result.
  const withNativeCalls = new Set(
    items.flatMap((item) =>
      item.kind === "tool" && item.entryId && !item.id.startsWith("acp:") ? [item.entryId] : [],
    ),
  );

  const threads = childThreads(items);

  function content(block: ContentBlock, silent?: string) {
    const nextItem = block.kind === "item" ? items[block.index + 1] : undefined;

    if (block.kind === "steps")
      return (
        <Steps
          key={block.key}
          steps={block.steps}
          threads={threads}
          memory={memory}
          silent={silent}
          thinking={running && block.last === items.length - 1 && block.steps.at(-1)?.kind === "thinking"}
        />
      );

    const row = (
      <TranscriptItem
        key={block.item.id}
        item={block.item}
        live={running && block.index === items.length - 1}
        retry={() => retry(block.index)}
        canRetry={canRetry && retryable(items, block.index, acpOnlyRetry, acpRetryBlocked)}
        queuedActions={queuedActions}
        actions={messageActions}
        forkable={!!block.item.entryId && !withNativeCalls.has(block.item.entryId)}
        ending={!nextItem || isTurnStart(nextItem)}
      />
    );

    return silent ? (
      <SilentTrace key={block.item.id} label={silent}>
        {row}
      </SilentTrace>
    ) : (
      row
    );
  }

  const grouped = blocks(items);

  // Place notices between turns so they cannot split a tool group or enter a system trace.
  const rows: ReactNode[] = [];
  let next = 0;

  grouped.forEach((block, index) => {
    const item = block.kind === "steps" ? undefined : block.item;
    const at = item && isQueued(item) ? Infinity : item && "at" in item ? item.at : undefined;

    if (at !== undefined) {
      for (let notice = notifications?.[next]; notice && notice.at < at; notice = notifications?.[++next])
        rows.push(notificationRow(notice));
    }

    rows.push(
      block.kind === "system" ? (
        <SystemSection
          key={block.item.id}
          block={block}
          child={
            block.item.kind === "session_result" && block.item.childSessionId
              ? threads.get(block.item.childSessionId)
              : undefined
          }
          content={content}
          streaming={running && index === grouped.length - 1}
        />
      ) : (
        content(block)
      ),
    );
  });

  for (const notice of notifications?.slice(next) ?? []) rows.push(notificationRow(notice));

  return <TranscriptSession.Provider value={sessionId}>{rows}</TranscriptSession.Provider>;
}

function notificationRow(notice: TimelineNotification) {
  const time = new Date(notice.at);

  return (
    <article
      key={`outbox:${notice.id}`}
      aria-label="Notification"
      className="mt-5 min-w-0 space-y-2 rounded-md border border-border bg-muted/30 px-4 py-3 first:mt-0"
    >
      <header className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground">
        <Bell size={14} aria-hidden />
        <span className="font-medium text-foreground">Notification</span>
        <time dateTime={time.toISOString()}>{time.toLocaleString()}</time>
      </header>
      <Markdown text={notice.text} />
    </article>
  );
}

function SystemMarker({ children }: { children: ReactNode }) {
  return (
    <header className="flex min-w-0 items-start gap-2 text-sm leading-5 text-muted-foreground">
      <CornerDownRight size={16} aria-hidden className="mt-0.5 shrink-0" />
      <h3 className="min-w-0 font-normal [overflow-wrap:anywhere]">{children}</h3>
    </header>
  );
}

function isSilentSystemTrace(trace: ContentBlock[]): boolean {
  let hasAssistant = false;

  for (const b of trace) {
    if (b.kind === "item") {
      if (b.item.kind === "error") return false;

      if (b.item.kind === "assistant") hasAssistant = true;
    }

    if (b.kind === "steps") {
      for (const s of b.steps) {
        if (s.kind !== "tool") continue;

        if (s.name === "notify_user" || s.name === "ask_user" || isParentReport(s)) {
          return false;
        }
      }
    }
  }

  return trace.length > 0 && !hasAssistant;
}

function SilentTrace({ label, children }: { label: string; children: ReactNode }) {
  return (
    <details className="min-w-0 rounded-md border border-border/60 bg-muted/40 px-3 py-1.5 text-xs text-muted-foreground">
      <summary className="cursor-pointer font-medium select-none [overflow-wrap:anywhere]">{label}</summary>
      <div className="mt-2 flex min-w-0 flex-col gap-3">{children}</div>
    </details>
  );
}

function SystemSection({
  block,
  child,
  content,
  streaming,
}: {
  block: SystemBlock;
  child?: ChildThread;
  content: (b: ContentBlock, silent?: string) => ReactNode;
  streaming: boolean;
}) {
  const { item } = block;
  const card = child?.anchor === item.id ? <ChildCard child={child} /> : null;

  const wakeId = item.id.toLowerCase();

  const quietWake =
    item.kind === "wake" &&
    !item.reason &&
    ((wakeId.startsWith("monitor:") && item.status === "terminal check") ||
      (wakeId.startsWith("background:") && item.status === "exited"));

  // The child card already shows progress reports and the session that completed.
  const quietResult =
    item.kind === "session_result" && !!child && (isFoldedChildReport(item) || isCompletedResult(item));

  // An error needs the heading that names its source.
  const failed = block.blocks.some((part) => part.kind === "item" && part.item.kind === "error");
  const marker = failed || (!quietWake && !quietResult);

  const body = streaming
    ? block.blocks
    : block.blocks.filter(
        (part) => part.kind !== "item" || part.item.kind !== "assistant" || !!part.item.text.trim(),
      );

  const silent =
    !streaming && isSilentSystemTrace(body)
      ? marker
        ? "Internal trace (silent)"
        : `${item.title} · internal trace`
      : undefined;

  if (!marker && !card && !body.length) return null;

  const label =
    item.kind === "session_result"
      ? `${item.alert ? "Task alert" : "Session result"}: ${item.title}`
      : item.kind === "wake"
        ? `Wake: ${item.title}`
        : item.title;

  return (
    <section aria-label={label} className="mt-5 flex min-w-0 flex-col gap-3 first:mt-0">
      {card}
      {marker ? <TranscriptItem item={item} live={false} retry={() => {}} canRetry={false} /> : null}
      {body.length ? (
        <div className="flex min-w-0 flex-col gap-3">{body.map((part) => content(part, silent))}</div>
      ) : null}
    </section>
  );
}

export function RetryNotice({ retry }: { retry: Retry }) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);

    return () => clearInterval(timer);
  }, []);

  return (
    <div
      role="status"
      className="flex max-w-[640px] flex-col gap-1 rounded-md bg-muted px-3.5 py-3 shadow-card"
    >
      <span className="truncate text-sm font-medium text-muted-foreground">
        Provider error · retry {retry.attempt} in {Math.max(0, Math.ceil((retry.at - now) / 1000))} s
      </span>
      <p className="text-xs text-muted-foreground [overflow-wrap:anywhere]">{retry.reason}</p>
    </div>
  );
}

// Parsing is the main render cost of a long transcript. A keystroke or a streamed token re-renders
// the transcript, so each answer parses again only when its text changes.
export const Markdown = memo(function Markdown({ text }: { text: string }) {
  return (
    <div className="max-w-[680px] text-base leading-[1.75] text-foreground [overflow-wrap:anywhere] [&>*:first-child]:mt-0 [&>*:last-child]:mb-0">
      <ReactMarkdown {...markdownOptions} components={markdown}>
        {strongText(text)}
      </ReactMarkdown>
    </div>
  );
});
