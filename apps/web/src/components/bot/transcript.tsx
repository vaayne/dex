import {
  ArrowRight,
  Brain,
  Check,
  ChevronRight,
  CircleAlert,
  Clock3,
  Copy,
  CornerDownLeft,
  CornerDownRight,
  FilePenLine,
  FilePlus2,
  FileText,
  Folder,
  GitBranch,
  Globe,
  ListChecks,
  Plug,
  Search,
  Server,
  Terminal,
  Trash2,
  Bell,
  Sparkles,
  SquarePen,
  Zap,
} from "lucide-react";
import { useBotId } from "../../lib/bot-scope";
import { playHaptic, useNativeBackOverlay } from "../../lib/native-host";
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type ReactElement,
  type ReactNode,
} from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import type { Attachment, Item, Retry, TimelineNotification, ToolItem } from "../../api/generated/types.gen";
import { getSessionItemOptions } from "../../api/generated/@tanstack/react-query.gen";
import { formatSize, isImage } from "../../lib/attachments";
import {
  blocks,
  describeTool,
  dexTool,
  exploreSummary,
  explorationTargets,
  foldTurns,
  groupActiveTurn,
  groupExploreRuns,
  isParentReport,
  isRedactedThought,
  isVisibleProcessStep,
  seconds,
  toolCommand,
  toolExitCode,
  toolRetryMatches,
  toolRunnerId,
  versionRef,
  type ActiveProcess,
  type Block,
  type ContentBlock,
  type Step,
  type SystemBlock,
  type TimelineEntry,
  type TurnFold as TurnFoldBlock,
} from "../../lib/tools";
import { useLineOverflow } from "../../lib/line-overflow";
import { toolDiff } from "../../lib/tool-details";
import { isQueued, isTurnStart, retryMessage } from "../../lib/session-state";
import { Button } from "../ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import {
  Trace,
  TraceCollapsible,
  TraceCollapsibleContent,
  TraceCollapsibleTrigger,
  TraceDescription,
  TraceIcon,
  TraceLine,
  TraceTitle,
} from "../ui/trace";
import { Spinner } from "../feedback";
import { ChildCard, ResultLine } from "./thread";
import { FailureDetails } from "./failure-details";
import { TaskCard } from "./task-card";
import { VersionCard } from "./version-card";
import { dedupeTaskCards, extractTaskCards, taskCardRef, type TaskCardRef } from "../../lib/task-card";
import {
  childThreads,
  isCompletedResult,
  isFoldedChildReport,
  threadCall,
  type ChildThread,
  type ThreadCall,
} from "../../lib/threads";
import { cn } from "../../lib/utils";
import { ImagePreview, Markdown } from "./markdown-view";
import { ThoughtDetails, ToolDetails } from "./tool-views";

export { Markdown } from "./markdown-view";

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

// The session of the transcript, to load a step that the server truncated.
const TranscriptSession = createContext(0);

// Runner names for the current bot, so runner_* steps show readable Runner labels.
export const TranscriptRunners = createContext<ReadonlyMap<string, string> | undefined>(undefined);

type DisclosureContextValue = {
  choices: ReadonlyMap<string, boolean>;
  choose: (key: string, open: boolean) => void;
  thoughtDurations: ReadonlyMap<string, number>;
};

// Lifted disclosure state and thought timings survive live -> folded transitions without losing choices.
const TranscriptDisclosure = createContext<DisclosureContextValue | undefined>(undefined);

function useThoughtDurationTracker(activeThoughtId: string | undefined, enabled: boolean) {
  const [durations, setDurations] = useState<ReadonlyMap<string, number>>(() => new Map());
  const timer = useRef<{ id: string; startedAt: number } | null>(null);

  useEffect(() => {
    if (!enabled) return;

    const previous = timer.current;

    if (previous && previous.id !== activeThoughtId) {
      const elapsed = Date.now() - previous.startedAt;

      if (elapsed >= 1000) {
        setDurations((current) =>
          current.has(previous.id) ? current : new Map(current).set(previous.id, elapsed),
        );
      }

      timer.current = null;
    }

    if (activeThoughtId && timer.current?.id !== activeThoughtId) {
      timer.current = { id: activeThoughtId, startedAt: Date.now() };
    }
  }, [activeThoughtId, enabled]);

  return durations;
}

function formatRunnerBadge(runnerId: string, runners?: ReadonlyMap<string, string>) {
  const known = runners?.get(runnerId);

  if (known) {
    return { id: runnerId, label: known, title: known === runnerId ? known : `${known} (${runnerId})` };
  }

  if (runnerId === "local") {
    return { id: runnerId, label: "Local", title: "Local (local)" };
  }

  const label = runnerId.length > 12 ? `${runnerId.slice(0, 8)}…` : runnerId;

  return { id: runnerId, label, title: runnerId };
}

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
  const command = toolCommand(tool);

  return (
    <div className="flex min-w-0 flex-col gap-2" aria-busy={loading}>
      <ToolDetails
        tool={tool}
        commandAction={command ? <CopyText text={command} label="Copy command" /> : null}
        notice={
          loading
            ? "Loading the output…"
            : failed
              ? "Could not load the output. Close and open the step to try again."
              : undefined
        }
      />
    </div>
  );
}

const doneToolIcons = new Map(
  Object.entries({
    read: <FileText aria-hidden />,
    edit: <FilePenLine aria-hidden />,
    write: <FilePlus2 aria-hidden />,
    delete: <Trash2 aria-hidden />,
    move: <ArrowRight aria-hidden />,
    search: <Search aria-hidden />,
    list: <Folder aria-hidden />,
    skill: <Zap aria-hidden />,
    execute: <Terminal aria-hidden />,
    fetch: <Globe aria-hidden />,
    web_search: <Globe aria-hidden />,
    think: <Brain aria-hidden />,
    plan: <ListChecks aria-hidden />,
    mcp: <Plug aria-hidden />,
    tool_search: <Search aria-hidden />,
    codemode: <Terminal aria-hidden />,
  }),
);

function ToolStatus({ status, icon, named }: { status: ToolItem["status"]; icon: string; named: boolean }) {
  const label = status === "running" ? "Running" : status === "error" ? "Failed" : "Completed";
  const role = named ? undefined : "img";
  const ariaLabel = named ? undefined : label;

  return (
    <TraceIcon
      role={role}
      aria-label={ariaLabel}
      aria-hidden={named || undefined}
      className={status === "error" ? "text-destructive" : undefined}
    >
      {status === "running" ? (
        <Spinner />
      ) : status === "error" ? (
        <CircleAlert aria-hidden />
      ) : (
        (doneToolIcons.get(icon) ?? <Check aria-hidden />)
      )}
    </TraceIcon>
  );
}

function Thought({ thought: brief }: { thought: Extract<Step, { kind: "thinking" }> }) {
  const { step, loading, failed } = useFull(brief);

  const text = loading
    ? `${brief.text}…`
    : failed
      ? "Could not load the thought. Close and open the step to try again."
      : step.text || "The provider did not share its thought process.";

  return <ThoughtDetails loading={loading} text={text} />;
}

/** A timeline or exploration row. Open it to see the output or thought. */
function StepLine({
  step,
  memory,
  shown,
  activeThought = false,
  thoughtDurationMs,
  dispatch,
  onOpenChange,
}: {
  step: Step;
  memory?: string;
  shown: boolean;
  activeThought?: boolean;
  thoughtDurationMs?: number;
  dispatch?: ThreadCall;
  onOpenChange: (open: boolean) => void;
}) {
  const thought = step.kind === "thinking";
  const runners = useContext(TranscriptRunners);
  const runnerId = thought ? "" : toolRunnerId(step);
  const runner = runnerId ? formatRunnerBadge(runnerId, runners) : undefined;

  const description = thought ? undefined : describeTool(step, memory);

  let verb =
    description?.verb ??
    (activeThought
      ? "Thinking…"
      : thoughtDurationMs && thoughtDurationMs >= 1000
        ? `Thought ${Math.round(thoughtDurationMs / 1000)}s`
        : "Thought");

  if (dispatch) {
    const send = dispatch.kind === "send";

    switch (dispatch.status) {
      case "running":
        verb = send ? "Sending a message" : "Preparing delegation";
        break;
      case "error":
        verb = send ? "Could not send to" : "Delegation not started";
        break;
      case "done":
        verb = send ? "Sent to" : "Delegated";
        break;
    }
  }

  const target = thought ? step.text : (dispatch?.title ?? description?.target ?? "");

  const lineStatus: "running" | "error" | undefined =
    activeThought || (!thought && step.status === "running")
      ? "running"
      : !thought && step.status === "error"
        ? "error"
        : undefined;

  const diff = !thought && !step.truncated ? toolDiff(step) : null;
  const duration = thought ? 0 : (step.durationMs ?? 0);
  const exitCode = thought ? undefined : toolExitCode(step);
  let added = 0;
  let removed = 0;

  for (const row of diff ?? []) {
    if (row.kind === "add") added++;

    if (row.kind === "remove") removed++;
  }

  return (
    <TraceCollapsible data-tool={thought ? undefined : step.id} open={shown} onOpenChange={onOpenChange}>
      <TraceCollapsibleTrigger
        data-reasoning={thought || undefined}
        className={cn(
          "w-full py-1.5",
          thought && "border-l-2 border-l-primary/30",
          lineStatus === "error" && "text-red",
        )}
      >
        <TraceLine status={lineStatus} className={cn("flex-1", thought && "items-start")}>
          {thought ? (
            <TraceIcon className="mt-0.5">
              <Brain aria-hidden />
            </TraceIcon>
          ) : (
            <ToolStatus
              status={step.status}
              icon={description?.icon ?? ""}
              named={description?.statusInVerb ?? false}
            />
          )}
          {thought ? (
            <span className="flex min-w-0 flex-col gap-0.5">
              <TraceTitle className={activeThought ? "dex-shimmer" : undefined}>{verb}</TraceTitle>
              {target ? (
                <span className="line-clamp-2 text-xs leading-relaxed whitespace-pre-wrap text-muted-foreground italic [overflow-wrap:anywhere]">
                  {target}
                </span>
              ) : null}
            </span>
          ) : (
            <>
              <TraceTitle
                className={cn(target && "max-w-1/2 shrink-0", lineStatus === "running" && "dex-shimmer")}
                title={verb}
              >
                {verb}
              </TraceTitle>
              {target ? (
                <TraceDescription
                  className={cn(description?.mono && "font-mono", lineStatus === "error" && "text-red")}
                  title={dispatch?.title ?? description?.title ?? target}
                >
                  {target}
                </TraceDescription>
              ) : null}
            </>
          )}
          {runner || added || removed || exitCode !== undefined || duration >= 1000 ? (
            <span className="ml-auto inline-flex shrink-0 items-center gap-1.5 tabular-nums">
              {runner ? (
                <span
                  data-runner={runner.id}
                  title={runner.title}
                  className="inline-flex max-w-24 shrink-0 items-center gap-1 rounded-md border border-border/60 bg-muted px-1.5 py-0.5 text-xs text-muted-foreground"
                >
                  <Server aria-hidden className="size-3 shrink-0" />
                  <span className="truncate">{runner.label}</span>
                </span>
              ) : null}
              {added || removed ? (
                <span className="flex shrink-0 gap-1 font-mono text-xs tabular-nums">
                  <span className="text-green">+{added}</span>
                  <span className="text-red">-{removed}</span>
                </span>
              ) : null}
              {exitCode !== undefined ? (
                <span
                  className={cn(
                    "shrink-0 rounded-md px-1.5 py-0.5 font-mono text-xs tabular-nums",
                    exitCode === 0 ? "bg-green-tint text-green" : "bg-red-tint text-red",
                  )}
                >
                  exit {exitCode}
                </span>
              ) : null}
              {duration >= 1000 ? (
                <span className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
                  {seconds(duration)}
                </span>
              ) : null}
            </span>
          ) : null}
        </TraceLine>
      </TraceCollapsibleTrigger>
      <TraceCollapsibleContent>
        {thought ? <Thought thought={step} /> : <Output tool={step} />}
      </TraceCollapsibleContent>
    </TraceCollapsible>
  );
}

function ExploreRunLine({
  entry,
  open,
  onOpenChange,
  renderStep,
}: {
  entry: Extract<TimelineEntry, { kind: "explore" }>;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  renderStep: (step: ToolItem) => ReactElement;
}) {
  const { title, running } = exploreSummary(entry.steps);

  return (
    <TraceCollapsible open={open} onOpenChange={onOpenChange}>
      <TraceCollapsibleTrigger className="w-full py-1.5">
        <TraceLine status={running ? "running" : undefined} className="flex-1">
          <TraceIcon>{running ? <Spinner /> : <Search aria-hidden />}</TraceIcon>
          <TraceTitle title={title}>
            {running ? "Exploring" : "Explored"} {entry.steps.length} items
          </TraceTitle>
          <TraceDescription title={title}>{explorationTargets(entry.steps)}</TraceDescription>
        </TraceLine>
      </TraceCollapsibleTrigger>
      <TraceCollapsibleContent>
        <Trace>{entry.steps.map((step) => renderStep(step))}</Trace>
      </TraceCollapsibleContent>
    </TraceCollapsible>
  );
}

function ProcessCard({
  steps,
  active,
  tail = steps.at(-1),
  memory,
  open,
  onOpenChange,
  thoughtDurations,
  children,
}: {
  steps: Step[];
  active: boolean;
  tail?: Item;
  memory?: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  thoughtDurations: ReadonlyMap<string, number>;
  children: ReactNode;
}) {
  const panelId = useId();
  const [mounted, setMounted] = useState(open);

  if (open && !mounted) setMounted(true);

  const failures = steps.filter((step): step is ToolItem => step.kind === "tool" && step.status === "error");

  const unrecovered = failures.filter(
    (failed) =>
      !steps
        .slice(steps.indexOf(failed) + 1)
        .some((step) => step.kind === "tool" && step.status === "done" && toolRetryMatches(failed, step)),
  );

  const latestFailure = unrecovered.at(-1) ?? failures.at(-1);
  const recovered = failures.length - unrecovered.length;

  const runningTool = active && tail?.kind === "tool" && tail.status === "running" ? tail : undefined;
  const thinking = active && tail?.kind === "thinking";
  const running = runningTool ? describeTool(runningTool, memory) : undefined;

  const lastThought =
    !open && active && !running
      ? steps.findLast((step) => step.kind === "thinking" && step.text.trim())
      : undefined;

  const count = `${steps.length} ${steps.length === 1 ? "step" : "steps"}`;

  const totalMs = steps.reduce(
    (sum, step) =>
      sum + (step.kind === "tool" ? (step.durationMs ?? 0) : (thoughtDurations.get(step.id) ?? 0)),
    0,
  );

  const duration = totalMs >= 1000 ? seconds(totalMs) : "";
  const meta = active ? [count, duration].filter(Boolean).join(" · ") : duration;
  const recovery = `${recovered} ${recovered === 1 ? "error" : "errors"} recovered`;

  let title = `Worked · ${count}`;
  let icon = <Check aria-hidden className="size-3.5 shrink-0 text-green" />;

  if (running) {
    title = [running.verb, running.target].filter(Boolean).join(" · ");
    icon = <Spinner />;
  } else if (thinking) {
    title = "Thinking…";
    icon = <span aria-hidden className="dex-pulse-dot size-2 shrink-0 rounded-full bg-primary" />;
  } else if (active) {
    title = "Thinking next step…";
    icon = <Sparkles aria-hidden className="size-3.5 shrink-0 text-primary" />;
  } else if (latestFailure) {
    title = `${unrecovered.length ? `${unrecovered.length} failed` : recovery} · ${count}`;
    icon = <CircleAlert aria-hidden className="size-3.5 shrink-0 text-destructive" />;
  }

  const failure = latestFailure ? describeTool(latestFailure, memory) : undefined;
  const exitCode = latestFailure ? toolExitCode(latestFailure) : undefined;
  const errorLine = latestFailure?.output.trim().split("\n", 1)[0];

  return (
    <div
      data-slot="process-card"
      data-collapsed={!active && !open ? "true" : undefined}
      data-status={unrecovered.length || (!active && latestFailure) ? "error" : undefined}
      className={cn(
        "dex-process-card flex min-w-0 flex-col gap-1 border border-border bg-background",
        !active && !open ? "w-fit max-w-full rounded-xl p-0.5" : "w-full rounded-2xl p-1",
      )}
    >
      <button
        type="button"
        aria-expanded={open}
        aria-controls={panelId}
        className="dex-process-head flex w-full min-w-0 cursor-pointer items-center gap-2 rounded-xl px-2.5 py-1.5 text-left text-sm transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring max-sm:min-h-11 pointer-coarse:min-h-11"
        onClick={() => onOpenChange(!open)}
      >
        {icon}
        <span
          className={cn(
            "min-w-0 flex-1 truncate font-medium",
            active && "dex-shimmer",
            !active && latestFailure && "text-destructive",
          )}
          title={running?.title || title}
        >
          {title}
        </span>
        <span className="inline-flex shrink-0 items-center gap-1.5 font-mono text-xs text-muted-foreground tabular-nums">
          {meta}
          <ChevronRight aria-hidden className="dex-process-chevron size-3.5 shrink-0" />
        </span>
      </button>
      {lastThought?.kind === "thinking" ? (
        <div className="dex-process-whisper relative mx-1.5 mb-1 max-h-14 overflow-hidden rounded-lg border border-border/75 bg-card px-2.5 py-2 text-xs leading-relaxed whitespace-pre-wrap text-muted-foreground italic [overflow-wrap:anywhere]">
          {lastThought.text}
        </div>
      ) : null}
      {!open && failure ? (
        <div
          role="alert"
          className="mx-1 mb-1 min-w-0 rounded-lg border border-destructive/35 bg-red-tint px-2.5 py-2 text-xs text-red"
        >
          <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
            <strong
              className="line-clamp-2 min-w-0 font-medium [overflow-wrap:anywhere]"
              title={failure.title}
            >
              {[failure.verb, failure.target].filter(Boolean).join(" · ")}
            </strong>
            {exitCode !== undefined ? <span className="font-mono tabular-nums">exit {exitCode}</span> : null}
            {!unrecovered.length ? (
              <span className="font-medium">{active ? recovery : "Recovered"}</span>
            ) : null}
          </div>
          {errorLine ? (
            <div className="mt-0.5 line-clamp-2 font-mono [overflow-wrap:anywhere]">{errorLine}</div>
          ) : null}
        </div>
      ) : null}
      <div id={panelId} className="dex-process-collapse" data-open={open} inert={!open}>
        <div className="min-w-0 overflow-hidden">
          {mounted ? (
            <div className="dex-process-timeline flex min-w-0 flex-col gap-1 rounded-xl border border-border bg-card p-2 shadow-inset-card">
              {children}
            </div>
          ) : null}
        </div>
      </div>
    </div>
  );
}

function stepChild(call: ThreadCall | undefined, threads: Map<number, ChildThread>) {
  return call?.status === "done" && call.thread ? threads.get(call.thread.sessionId) : undefined;
}

/** Keep thread cards in order without swapping the trace renderer when a turn finishes. */
export function Steps({
  steps,
  memory,
  active = false,
  silent,
  threads = childThreads(steps),
  taskCards,
  folded = false,
  insideProcess = false,
}: {
  steps: Step[];
  memory?: string;
  active?: boolean;
  insideProcess?: boolean;
  /** Show only the thread cards and deliverables. A folded turn hides the other steps. */
  folded?: boolean;
  /** The label of the folded trace in a silent System Turn. */
  silent?: string;
  threads?: Map<number, ChildThread>;
  /** Per-turn deduplicated TaskCards anchored to this Steps block. Defaults to extracting from steps. */
  taskCards?: TaskCardRef[];
}) {
  const sessionId = useContext(TranscriptSession);
  const parentDisclosure = useContext(TranscriptDisclosure);
  const tail = active ? steps.at(-1) : undefined;

  const localActiveThoughtId = tail?.kind === "thinking" ? tail.id : undefined;

  const [localChoices, setLocalChoices] = useState<ReadonlyMap<string, boolean>>(() => new Map());

  const localChoose = useCallback((key: string, open: boolean) => {
    playHaptic("light");
    setLocalChoices((previous) => new Map(previous).set(key, open));
  }, []);

  const localThoughtDurations = useThoughtDurationTracker(localActiveThoughtId, !parentDisclosure);

  const choices = parentDisclosure?.choices ?? localChoices;
  const choose = parentDisclosure?.choose ?? localChoose;
  const thoughtDurations = parentDisclosure?.thoughtDurations ?? localThoughtDurations;

  const rows: ReactElement[] = [];
  const cards: ReactElement[] = [];
  const standalone = active && !insideProcess && !folded && !silent;
  let run: Step[] = [];

  function line(step: Step, dispatch?: ThreadCall) {
    const key = `step:${step.id}`;
    const isActiveThought = step.kind === "thinking" && step === tail;

    const shown = choices.get(key) ?? false;

    return (
      <StepLine
        key={step.id}
        step={step}
        memory={memory}
        shown={shown}
        activeThought={isActiveThought}
        thoughtDurationMs={step.kind === "thinking" ? thoughtDurations.get(step.id) : undefined}
        dispatch={dispatch}
        onOpenChange={(open) => choose(key, open)}
      />
    );
  }

  function traceEntries(visible: Step[]) {
    return groupExploreRuns(visible).map((entry) => {
      if (entry.kind === "step")
        return line(entry.step, entry.step.kind === "tool" ? threadCall(entry.step) : undefined);

      const key = `explore:${entry.id}`;
      const open = choices.get(key) ?? false;

      return (
        <ExploreRunLine
          key={key}
          entry={entry}
          open={open}
          onOpenChange={(next) => choose(key, next)}
          renderStep={(step) => line(step)}
        />
      );
    });
  }

  function flushRun() {
    const anchor = run[0]?.id;
    const visible = run.filter((step) => step === tail || !isRedactedThought(step));

    run = [];

    if (!anchor || !visible.length || folded) return;

    const trace = (
      <Trace key={anchor} className={insideProcess || standalone ? "gap-1" : undefined}>
        {traceEntries(visible)}
      </Trace>
    );

    rows.push(
      silent ? (
        <SilentTrace key={anchor} label={silent}>
          {trace}
        </SilentTrace>
      ) : (
        trace
      ),
    );
  }

  for (const step of steps) {
    const call = step.kind === "tool" ? threadCall(step) : undefined;

    if (!call) {
      run.push(step);
      continue;
    }

    flushRun();
    const child = stepChild(call, threads);

    if (child) {
      if (!insideProcess && child.anchor === step.id) {
        const card = <ChildCard key={step.id} child={child} />;

        if (standalone) cards.push(card);
        else rows.push(card);
      }
    } else if (!folded) {
      const dispatchRow = line(step, call);

      rows.push(
        silent ? (
          <SilentTrace key={step.id} label={silent}>
            <Trace>{dispatchRow}</Trace>
          </SilentTrace>
        ) : (
          <Trace key={step.id}>{dispatchRow}</Trace>
        ),
      );
    }
  }

  flushRun();

  // The cards are outside SilentTrace and the folded summaries, so deliverables and tasks always show.
  if (!insideProcess) {
    const taskRefs = taskCards ?? extractTaskCards(steps);

    for (const card of taskRefs) {
      cards.push(<TaskCard key={`task-${card.key}`} taskRef={card} />);
    }

    for (const step of steps) {
      const ref = step.kind === "tool" ? versionRef(step) : undefined;

      if (ref)
        cards.push(
          <VersionCard
            key={`artifact-${step.id}`}
            version={ref}
            allowHtmlPreview
            sessionId={sessionId > 0 ? sessionId : undefined}
          />,
        );
    }
  }

  if (standalone && rows.length) {
    const key = `fold-${steps[0].id}`;

    return (
      <div className="flex w-full min-w-0 flex-col gap-2">
        <ProcessCard
          steps={steps.filter((step) => isVisibleProcessStep(step, tail))}
          active
          memory={memory}
          open={choices.get(key) ?? false}
          onOpenChange={(open) => choose(key, open)}
          thoughtDurations={thoughtDurations}
        >
          {rows}
        </ProcessCard>
        {cards}
      </div>
    );
  }

  rows.push(...cards);

  if (folded) return rows;

  return rows.length ? (
    <div className={cn("flex w-full min-w-0 flex-col", silent ? "gap-3" : "gap-2")}>{rows}</div>
  ) : null;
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
          <li key={f.id} className="min-w-0">
            <ImagePreview
              src={`/api/bots/${encodeURIComponent(botId)}/uploads/${f.id}`}
              alt={f.name}
              className="h-28 max-w-[min(240px,100%)] rounded-xl bg-card object-cover"
            />
          </li>
        ) : (
          <li key={f.id} className="min-w-0">
            <a
              href={`/api/bots/${encodeURIComponent(botId)}/uploads/${f.id}`}
              download={f.name}
              className="flex h-10 min-w-0 items-center gap-2 rounded-lg bg-card py-1 pr-2.5 pl-1 text-xs transition-colors hover:bg-accent"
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
  steerNow?: (id: string) => void;
};

function UserText({ text, queued }: { text: string; queued?: boolean }) {
  const answer = splitAnswer(text);
  const [expanded, setExpanded] = useState(false);
  const { ref, overflow } = useLineOverflow(15);
  const id = useId();
  const clipped = overflow && !expanded;

  return (
    <div
      data-user-message
      className={cn(
        "max-w-[min(540px,84%)] rounded-2xl rounded-br-sm border border-border bg-background shadow-inset-card dex-touch:rounded-dex-group dex-touch:text-dex-body px-4 py-2.5 text-sm leading-normal text-foreground [overflow-wrap:anywhere] [&_a]:text-foreground [&_code]:bg-background/60 [&_code]:text-foreground",
        queued && "opacity-70",
      )}
    >
      <div id={id} className={cn(!expanded && "max-h-[15lh] overflow-hidden", clipped && "dex-message-fade")}>
        <div ref={ref} className="flow-root">
          {answer ? <span className="block text-xs text-muted-foreground">{answer.question}</span> : null}
          <Markdown text={answer?.answer ?? text} clipped={clipped} user />
        </div>
      </div>
      {overflow ? (
        <Button
          type="button"
          variant="ghost"
          size="xs"
          className="mt-1 max-sm:min-h-11 pointer-coarse:min-h-11"
          aria-controls={id}
          aria-expanded={expanded}
          onClick={() => setExpanded(!expanded)}
        >
          {expanded ? "Show less" : "Show more"}
        </Button>
      ) : null}
    </div>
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
        <p className="mx-auto max-w-[var(--dex-chat-note-max,560px)] rounded-md bg-muted px-3 py-2 text-xs text-foreground [overflow-wrap:anywhere]">
          {item.text}
        </p>
      </div>
    );

  if (item.boundary === "reset")
    return (
      <div className="flex flex-col gap-1">
        <Divider label="Context cleared" />
        {item.text ? (
          <div className="mx-auto flex max-w-[var(--dex-chat-note-max,560px)] flex-col gap-1 rounded-md bg-muted px-3 py-2 text-xs">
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
          className="mx-auto flex max-w-[var(--dex-chat-note-max,560px)] flex-col gap-1 rounded-md bg-red-tint px-3 py-2 text-xs"
        >
          <span className="font-medium text-red">Could not compact the context</span>
          {item.reason ? <FailureDetails text={item.reason} /> : null}
        </div>
      );
    case undefined:
      return (
        <div className="flex flex-col gap-1">
          <Divider label="Context compacted" />
          {item.text ? (
            <details className="group mx-auto w-full max-w-[var(--dex-chat-card-max,640px)] text-xs">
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
        <div className="group mt-5 flex dex-anim-fade-up flex-col items-end gap-1 pl-10 first:mt-0 sm:pl-24">
          {item.attachments?.length ? (
            <div className={cn("max-w-full", item.queued && "opacity-70")}>
              <Files files={item.attachments} />
            </div>
          ) : null}
          {item.text ? <UserText text={item.text} queued={item.queued} /> : null}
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
                  {!item.steer && queuedActions.steerNow ? (
                    <Button
                      size="xs"
                      variant="secondary"
                      disabled={queuedActions.pending}
                      title="Withdraw and send immediately as a steer"
                      onClick={() => queuedActions.steerNow?.(item.id)}
                    >
                      Send now
                    </Button>
                  ) : null}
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
                "flex min-h-7 items-center gap-0.5 text-xs font-medium text-muted-foreground",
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
                  {item.at ? (
                    <time className="tabular-nums" dateTime={new Date(item.at).toISOString()}>
                      {stamp(item.at)}
                    </time>
                  ) : null}
                </span>
              ) : null}
            </footer>
          ) : null}
        </div>
      );
    }

    case "session_result":
      return <ResultLine item={item} />;
    case "wake": {
      const diagnostic = item.reason && item.status !== "stopped" && item.status !== "exited";

      return (
        <div>
          <SystemMarker>
            <span className="font-semibold text-foreground">{item.title}</span>
            {item.status ? ` · ${item.status.replaceAll("_", " ")}` : null}
            {item.reason && !diagnostic ? `: ${item.reason}` : null}
          </SystemMarker>
          {item.reason && diagnostic ? (
            <div className="pl-6">
              <FailureDetails text={item.reason} />
            </div>
          ) : null}
        </div>
      );
    }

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
          <Markdown text={item.text} streaming={live} />
          {ending ? (
            // With a mouse, the actions show on hover in the 32px gap below the turn, so they
            // take no space. A touch screen has no hover, so there they always show.
            <footer className="mt-1 flex h-7 items-center gap-1.5 text-xs font-medium text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100 focus-within:opacity-100 max-sm:h-11 max-sm:opacity-100 pointer-coarse:h-11 pointer-coarse:opacity-100 sm:pointer-fine:absolute sm:pointer-fine:inset-x-0 sm:pointer-fine:top-full">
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
            "flex max-w-[var(--dex-chat-card-max,640px)] flex-col gap-2 rounded-md dex-touch:rounded-dex-group dex-touch:text-dex-body px-3.5 py-3 text-sm",
            item.aborted ? "bg-muted" : "bg-red-tint",
          )}
        >
          <div className="flex items-center gap-2">
            <span
              aria-hidden
              className={cn(
                "size-1.5 shrink-0 rounded-full",
                item.aborted ? "bg-muted-foreground" : "bg-red-solid",
              )}
            />
            <span className={cn("font-medium", item.aborted ? "text-foreground" : "text-red")}>
              {item.aborted ? "Run stopped" : "The bot could not finish"}
            </span>
          </div>
          {item.reason ? (
            <div className="pl-3.5">
              {item.aborted ? (
                <p className="text-xs text-muted-foreground [overflow-wrap:anywhere]">{item.reason}</p>
              ) : (
                <FailureDetails text={item.reason} />
              )}
            </div>
          ) : null}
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

function canRetryItem(items: Item[], index: number) {
  const item = items[index];

  if (item?.kind === "error" && item.failure) return item.failure !== "nothing_to_answer";

  return retryMessage(items, index) !== undefined;
}

function assignTurnTaskCards(turnBlocks: ContentBlock[], out: Map<string, TaskCardRef[]>) {
  const firstAnchor = new Map<string, string>();
  const allRefs: TaskCardRef[] = [];

  for (const block of turnBlocks) {
    if (block.kind !== "steps") continue;
    out.set(block.key, []);

    for (const step of block.steps) {
      if (step.kind !== "tool") continue;

      const ref = taskCardRef(step);

      if (!ref) continue;

      if (!firstAnchor.has(ref.key)) firstAnchor.set(ref.key, block.key);
      allRefs.push(ref);
    }
  }

  for (const merged of dedupeTaskCards(allRefs)) {
    const anchor = firstAnchor.get(merged.key);

    if (anchor) out.get(anchor)?.push(merged);
  }
}

// A reply becomes narration when another step arrives in the same turn.
function withoutNarration<T extends Block | TurnFoldBlock | ActiveProcess>(grouped: T[]) {
  const visible: T[] = [];
  let followedBySteps = false;

  for (const block of grouped.toReversed()) {
    if (
      block.kind === "system" ||
      (block.kind === "item" && !isQueued(block.item) && isTurnStart(block.item))
    ) {
      followedBySteps = false;
    } else if (block.kind !== "item") {
      followedBySteps = true;
    } else if (block.item.kind === "assistant" && (followedBySteps || !block.item.text.trim())) {
      continue;
    }

    visible.push(block);
  }

  return visible.reverse();
}

function hasMainSystemMarker(item: SystemBlock["item"], child?: ChildThread) {
  switch (item.kind) {
    case "task_wake":
      return true;
    case "wake":
      return !!item.reason?.trim();
    case "session_result":
      return (
        item.status === "failed" ||
        (!!(item.text?.trim() || item.reason?.trim()) && !(child && isFoldedChildReport(item)))
      );
  }
}

export function Transcript({
  sessionId,
  items,
  running,
  hideProcess = false,
  retry,
  canRetry,
  memory,
  queuedActions,
  messageActions,
  notifications,
  runners,
}: {
  sessionId: number;
  notifications?: TimelineNotification[];
  items: Item[];
  running: boolean;
  hideProcess?: boolean;
  retry: (index: number) => void;
  canRetry: boolean;
  memory?: string;
  queuedActions?: QueuedActions;
  messageActions?: MessageActions;
  runners?: ReadonlyMap<string, string>;
}) {
  const parentRunners = useContext(TranscriptRunners);
  const effectiveRunners = runners ?? parentRunners;

  // CLI tool records use Dex's cli: ID prefix. Only native tool calls require a later result.
  const withNativeCalls = new Set(
    items.flatMap((item) =>
      item.kind === "tool" && item.entryId && !item.id.startsWith("cli:") && !item.id.startsWith("acp:")
        ? [item.entryId]
        : [],
    ),
  );

  const threads = childThreads(items);
  let lastActive = items.length - 1;

  while (lastActive >= 0 && isQueued(items[lastActive])) lastActive--;

  const activeItem = running && lastActive >= 0 ? items[lastActive] : undefined;
  const activeThoughtId = activeItem?.kind === "thinking" ? activeItem.id : undefined;

  const [choices, setChoices] = useState<ReadonlyMap<string, boolean>>(() => new Map());

  const choose = useCallback((key: string, open: boolean) => {
    playHaptic("light");
    setChoices((previous) => new Map(previous).set(key, open));
  }, []);

  const thoughtDurations = useThoughtDurationTracker(activeThoughtId, !hideProcess);

  const disclosure = useMemo<DisclosureContextValue>(
    () => ({ choices, choose, thoughtDurations }),
    [choices, choose, thoughtDurations],
  );

  const grouped = groupActiveTurn(foldTurns(blocks(items), running), running);
  const lastLiveBlock = grouped.findLast((block) => block.kind !== "item" || !isQueued(block.item));

  // Deduplicate TaskCards per turn (including multi-Steps unfolded turns and TurnFold blocks).
  const turnTaskCards = new Map<string, TaskCardRef[]>();
  let currentTurn: ContentBlock[] = [];

  const flushTurn = () => {
    if (currentTurn.length) {
      assignTurnTaskCards(currentTurn, turnTaskCards);
      currentTurn = [];
    }
  };

  for (const block of grouped) {
    if (block.kind === "fold" || block.kind === "process") {
      flushTurn();
      assignTurnTaskCards(block.blocks, turnTaskCards);
    } else if (block.kind === "system") {
      flushTurn();
      assignTurnTaskCards(block.blocks, turnTaskCards);
    } else {
      if (block.kind === "item" && isTurnStart(block.item)) flushTurn();
      currentTurn.push(block);
    }
  }

  flushTurn();

  function hasCards(block: Extract<ContentBlock, { kind: "steps" }>) {
    return (
      !!turnTaskCards.get(block.key)?.length ||
      block.steps.some(
        (step) =>
          step.kind === "tool" &&
          (stepChild(threadCall(step), threads)?.anchor === step.id || !!versionRef(step)),
      )
    );
  }

  function renderCards(block: ContentBlock) {
    return block.kind === "steps" ? (
      <Steps
        key={block.key}
        steps={block.steps}
        threads={threads}
        taskCards={turnTaskCards.get(block.key)}
        folded
      />
    ) : null;
  }

  function content(block: ContentBlock, silent?: string, insideProcess = false) {
    const nextItem = block.kind === "item" ? items[block.index + 1] : undefined;

    if (block.kind === "steps") {
      if (hideProcess) return renderCards(block);

      return (
        <Steps
          key={block.key}
          steps={block.steps}
          threads={threads}
          taskCards={turnTaskCards.get(block.key)}
          memory={memory}
          silent={silent}
          active={insideProcess && running && block.last === lastActive}
          insideProcess={insideProcess}
        />
      );
    }

    const row = (
      <TranscriptItem
        key={block.item.id}
        item={block.item}
        live={running && block.index === lastActive}
        retry={() => retry(block.index)}
        canRetry={canRetry && block.item.kind === "error" && canRetryItem(items, block.index)}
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

  function renderProcessTurn(block: TurnFoldBlock | ActiveProcess, spaced = false) {
    const open = choices.get(block.key) ?? turnHasManualOpen(block.blocks, choices);
    const active = block.kind === "process";

    return (
      <div key={block.key} className={cn("flex w-full min-w-0 flex-col gap-2", spaced && "mt-4")}>
        <ProcessCard
          key={block.key}
          steps={block.steps}
          active={active}
          tail={active ? activeItem : undefined}
          memory={memory}
          open={open}
          onOpenChange={(isOpen) => choose(block.key, isOpen)}
          thoughtDurations={thoughtDurations}
        >
          {block.blocks.map((inner) => content(inner, undefined, true))}
        </ProcessCard>
        {block.blocks.map(renderCards)}
      </div>
    );
  }

  // Place notices between turns so they cannot split a tool group or enter a system trace.
  const rows: ReactNode[] = [];
  let next = 0;
  let seenTurnStart = false;
  let prevKind: string | undefined;

  const visible = hideProcess ? withoutNarration(grouped) : grouped;

  visible.forEach((block) => {
    if (block.kind === "fold" || block.kind === "process") {
      if (hideProcess) {
        rows.push(...block.blocks.map(renderCards));

        return;
      }

      rows.push(renderProcessTurn(block, prevKind === "fold" || prevKind === "steps"));

      seenTurnStart = true;
      prevKind = block.kind;

      return;
    }

    const item = block.kind === "steps" ? undefined : block.item;
    const at = item && isQueued(item) ? Infinity : item && "at" in item ? item.at : undefined;

    if (at !== undefined) {
      for (let notice = notifications?.[next]; notice && notice.at < at; notice = notifications?.[++next])
        rows.push(notificationRow(notice));
    }

    let node: ReactNode;

    if (block.kind === "system") {
      const child =
        block.item.kind === "session_result" && block.item.childSessionId
          ? threads.get(block.item.childSessionId)
          : undefined;

      const mainMarker = hideProcess ? hasMainSystemMarker(block.item, child) : undefined;

      const body = hideProcess
        ? withoutNarration(block.blocks).filter((part) =>
            part.kind === "steps"
              ? hasCards(part)
              : part.item.kind === "assistant" || part.item.kind === "error",
          )
        : undefined;

      if (body && !body.length && !mainMarker && child?.anchor !== block.item.id) return;

      node = (
        <SystemSection
          key={block.item.id}
          block={body ? { ...block, blocks: body } : block}
          child={child}
          content={content}
          renderProcessTurn={renderProcessTurn}
          streaming={running && block === lastLiveBlock}
          mainMarker={mainMarker}
        />
      );
    } else {
      node = content(block);
    }

    // Quiet system wakes render nothing (see SystemSection); never wrap or count them.
    const wakeId = item?.id.toLowerCase() ?? "";

    const quietEmpty =
      !hideProcess &&
      block.kind === "system" &&
      !(running && block === lastLiveBlock) &&
      !block.blocks.some((part) => part.kind === "item" && part.item.kind === "error") &&
      item?.kind === "wake" &&
      !item.reason &&
      ((wakeId.startsWith("background:") && item.status === "exited") ||
        (wakeId.startsWith("monitor:") && item.status === "terminal check")) &&
      block.blocks.every(
        (part) => part.kind !== "item" || part.item.kind !== "assistant" || !part.item.text.trim(),
      );

    // Turn starts sit 24px below the previous turn (mt-4 over the shared 8px row gap).
    if (item && isTurnStart(item) && seenTurnStart && node != null && !quietEmpty) {
      rows.push(
        <div key={`turn:${item.id}`} className="mt-4">
          {node}
        </div>,
      );
    } else {
      rows.push(node);
    }

    if (item && isTurnStart(item) && node != null && !quietEmpty) seenTurnStart = true;
    prevKind = block.kind;
  });

  for (const notice of notifications?.slice(next) ?? []) rows.push(notificationRow(notice));

  return (
    <TranscriptSession.Provider value={sessionId}>
      <TranscriptDisclosure.Provider value={disclosure}>
        <TranscriptRunners.Provider value={effectiveRunners}>{rows}</TranscriptRunners.Provider>
      </TranscriptDisclosure.Provider>
    </TranscriptSession.Provider>
  );
}

function turnHasManualOpen(turnBlocks: ContentBlock[], choices: ReadonlyMap<string, boolean>) {
  for (const block of turnBlocks) {
    if (block.kind !== "steps") continue;

    for (const step of block.steps) {
      if (choices.get(`step:${step.id}`) === true || choices.get(`explore:${step.id}`) === true) {
        return true;
      }
    }
  }

  return false;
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

        if (s.status !== "done") return false;

        const name = dexTool(s);

        if (name === "notify_user" || name === "ask_user" || isParentReport(s)) {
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
  renderProcessTurn,
  streaming,
  mainMarker,
}: {
  block: SystemBlock;
  child?: ChildThread;
  content: (b: ContentBlock, silent?: string) => ReactNode;
  renderProcessTurn: (b: TurnFoldBlock | ActiveProcess) => ReactNode;
  streaming: boolean;
  mainMarker?: boolean;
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
  const marker = failed || (mainMarker ?? (!quietWake && !quietResult));

  const body = streaming
    ? block.blocks
    : block.blocks.filter(
        (part) => part.kind !== "item" || part.item.kind !== "assistant" || !!part.item.text.trim(),
      );

  // A trace that was shown live keeps its disclosure controls mounted when the system turn ends.
  const [seenStreaming, setSeenStreaming] = useState(streaming);

  if (streaming && !seenStreaming) setSeenStreaming(true);

  const silent =
    mainMarker === undefined && !streaming && !seenStreaming && isSilentSystemTrace(body)
      ? marker
        ? "Internal trace (silent)"
        : `${item.title} · internal trace`
      : undefined;

  if (!marker && !card && !body.length) return null;

  const label =
    item.kind === "session_result"
      ? `Session result: ${item.title}`
      : item.kind === "wake"
        ? `Wake: ${item.title}`
        : item.title;

  const renderedBody =
    mainMarker !== undefined || silent
      ? body.map((part) => content(part, silent))
      : groupActiveTurn(foldTurns(body, streaming), streaming).map((part) =>
          part.kind === "fold" || part.kind === "process"
            ? renderProcessTurn(part)
            : part.kind === "system"
              ? null
              : content(part),
        );

  return (
    <section aria-label={label} className="mt-5 flex min-w-0 flex-col gap-3 first:mt-0">
      {card}
      {marker ? <TranscriptItem item={item} live={false} retry={() => {}} canRetry={false} /> : null}
      {body.length ? <div className="flex min-w-0 flex-col gap-3">{renderedBody}</div> : null}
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
      className="flex max-w-[var(--dex-chat-card-max,640px)] flex-col gap-1 rounded-md bg-muted px-3.5 py-3"
    >
      <span className="truncate text-sm font-medium text-muted-foreground">
        Provider error · retry {retry.attempt} in {Math.max(0, Math.ceil((retry.at - now) / 1000))} s
      </span>
      {retry.reason ? <FailureDetails text={retry.reason} /> : null}
    </div>
  );
}
