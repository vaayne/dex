// Tool arguments arrive as JSON values of any type.
/* eslint-disable anti-slop/no-runtime-typeof */
import type { Item, TaskEntry, ToolItem } from "../api/generated/types.gen";
import { artifactVersionUrl, artifactVersionUrlsIn } from "./native-host";
import { isQueued, isSystemInput, isTurnStart, type SystemInput } from "./session-state";
import { shellExplorationIntent } from "./shell-command";
import { threadCall } from "./threads";

type ThinkingItem = Extract<Item, { kind: "thinking" }>;

/** A thinking item or a tool call in the order it occurred. */
export type Step = ThinkingItem | ToolItem;

export type ContentBlock =
  | { kind: "steps"; steps: Step[]; key: string; last: number }
  | { kind: "item"; item: Exclude<Item, Step | SystemInput>; index: number };

export type SystemBlock = { kind: "system"; item: SystemInput; blocks: ContentBlock[] };

export type Block = ContentBlock | SystemBlock;

// A system input owns the items up to the next turn. Keep indices for Retry and streaming.
export function blocks(items: Item[]): Block[] {
  const out: Block[] = [];
  let system: SystemBlock | undefined;

  items.forEach((item, index) => {
    if (isSystemInput(item)) {
      system = { kind: "system", item, blocks: [] };
      out.push(system);

      return;
    }

    const queued = isQueued(item);

    if (!queued && isTurnStart(item)) system = undefined;
    const target = queued ? out : (system?.blocks ?? out);
    const last = target.at(-1);

    if (item.kind !== "tool" && item.kind !== "thinking") target.push({ kind: "item", item, index });
    else if (last?.kind === "steps") {
      last.steps.push(item);
      last.last = index;
    } else target.push({ kind: "steps", steps: [item], key: item.id, last: index });
  });

  return out;
}

export type TurnFold = {
  kind: "fold";
  key: string;
  blocks: ContentBlock[];
  steps: Step[];
  withoutAnswer?: boolean;
};

export type ActiveProcess = Omit<TurnFold, "kind"> & { kind: "process" };

export type TimelineEntry = { kind: "step"; step: Step } | { kind: "explore"; id: string; steps: ToolItem[] };

export function isChildCardStep(step: Step) {
  return step.kind === "tool" && step.status === "done" && !!threadCall(step)?.thread;
}

export function isVisibleProcessStep(step: Step, tail?: Item) {
  return step.kind === "thinking" ? step === tail || !isRedactedThought(step) : !isChildCardStep(step);
}

function processKey(first: Block, body: ContentBlock[]) {
  const anchor = first.kind === "item" && first.item.kind === "user" ? first : body[0];

  return `fold-${anchor.kind === "steps" ? anchor.key : anchor.item.id}`;
}

function isAssistantText(block: ContentBlock | undefined) {
  return block?.kind === "item" && block.item.kind === "assistant" && !!block.item.text.trim();
}

function visibleProcessSteps(body: ContentBlock[], tail?: Item) {
  return body.flatMap((block) =>
    block.kind === "steps" ? block.steps.filter((step) => isVisibleProcessStep(step, tail)) : [],
  );
}

function splitProcess(first: Block, body: ContentBlock[], running: false): (ContentBlock | TurnFold)[];
function splitProcess(
  first: Block,
  body: ContentBlock[],
  running: true,
): (ContentBlock | TurnFold | ActiveProcess)[];
function splitProcess(first: Block, body: ContentBlock[], running: boolean) {
  const out: (ContentBlock | ActiveProcess | TurnFold)[] = [];
  let key: string | undefined = processKey(first, body);
  let start = 0;

  const flush = (end: number) => {
    const phase = body.slice(start, end);
    const last = phase.at(-1);
    const active = running && end === body.length;
    const tail = active && last?.kind === "steps" ? last.steps.at(-1) : undefined;
    const steps = visibleProcessSteps(phase, tail);
    const firstStep = phase.find((block) => block.kind === "steps");

    if (steps.length && firstStep) {
      const segment = { key: key ?? `fold-${firstStep.key}`, blocks: phase, steps };

      out.push(
        active
          ? { kind: "process", ...segment }
          : { kind: "fold", ...segment, withoutAnswer: end === body.length },
      );
      key = undefined;
    } else out.push(...phase);
  };

  body.forEach((block, index) => {
    if (!isAssistantText(block)) return;

    flush(index);
    out.push(block);
    start = index + 1;
  });
  flush(body.length);

  return out;
}

/** Give the running turn the same key and position as its eventual fold. */
export function groupActiveTurn(grouped: (Block | TurnFold)[], running: boolean) {
  if (!running) return grouped;

  const end = grouped.findLastIndex((block) => block.kind !== "item" || !isQueued(block.item)) + 1;
  let start = end;

  while (start > 0) {
    const prev = grouped[start - 1];

    if (prev.kind === "fold" || prev.kind === "system") break;

    if (prev.kind === "item" && isTurnStart(prev.item)) break;
    start--;
  }

  const body = grouped
    .slice(start, end)
    .filter((block): block is ContentBlock => block.kind === "steps" || block.kind === "item");

  if (!body.length || body.some((block) => block.kind === "item" && block.item.kind !== "assistant"))
    return grouped;

  const previous = grouped[start - 1];
  const first = previous?.kind === "item" && isTurnStart(previous.item) ? previous : body[0];

  return [...grouped.slice(0, start), ...splitProcess(first, body, true), ...grouped.slice(end)];
}

/** Group consecutive non-error read-only exploration runs (>= 2 steps) into a single summary entry. */
export function groupExploreRuns(steps: Step[]): TimelineEntry[] {
  const out: TimelineEntry[] = [];
  let run: ToolItem[] = [];

  const flush = () => {
    if (run.length >= 2) {
      out.push({ kind: "explore", id: run[0].id, steps: run });
    } else if (run.length === 1) {
      out.push({ kind: "step", step: run[0] });
    }

    run = [];
  };

  for (const step of steps) {
    if (step.kind === "tool" && step.status !== "error" && toolCategory(step) === "exploration") {
      run.push(step);
    } else {
      flush();
      out.push({ kind: "step", step });
    }
  }

  flush();

  return out;
}

/**
 * Fold completed work between assistant messages. Without narration, fold two or more
 * visible steps or a single failed tool in a turn without an answer. Session calls with
 * dedicated labels keep their single rows. Pagination can omit the leading user message.
 */
export function foldTurns(grouped: Block[], running = false): (Block | TurnFold)[] {
  const out: (Block | TurnFold)[] = [];
  let start = 0;

  while (start < grouped.length) {
    const first = grouped[start];

    if (first.kind === "system") {
      out.push(first);
      start++;
      continue;
    }

    let end = start + 1;

    while (end < grouped.length) {
      const block = grouped[end];

      if (block.kind === "system" || (block.kind === "item" && isTurnStart(block.item))) break;
      end++;
    }

    const hasTurnStart = first.kind === "item" && isTurnStart(first.item);

    const body = grouped
      .slice(hasTurnStart ? start + 1 : start, end)
      .filter((block): block is ContentBlock => block.kind !== "system");

    const last = body.at(-1);

    const hasFinalAnswer = isAssistantText(last);

    const hasNextTurn = grouped.slice(end).some((block) => block.kind !== "item" || !isQueued(block.item));

    const endedWithoutAnswer = !hasFinalAnswer && (hasNextTurn || !running);

    const middle = hasFinalAnswer ? body.slice(0, -1) : endedWithoutAnswer ? body : [];

    const terminalError =
      endedWithoutAnswer && last?.kind === "item" && last.item.kind === "error" ? last : undefined;

    const work = terminalError ? middle.slice(0, -1) : middle;

    const allFoldable =
      work.length > 0 &&
      work.every((block) =>
        block.kind === "steps"
          ? !block.steps.some((step) => step.kind === "tool" && step.status === "running")
          : block.item.kind === "assistant",
      );

    if (allFoldable && work.some(isAssistantText)) {
      if (hasTurnStart) out.push(first);
      out.push(...splitProcess(first, terminalError ? work : body, false));

      if (terminalError) out.push(terminalError);
      start = end;
      continue;
    }

    const visibleSteps = visibleProcessSteps(middle);

    const singleTerminalFailure =
      endedWithoutAnswer &&
      visibleSteps.length === 1 &&
      visibleSteps[0].kind === "tool" &&
      visibleSteps[0].status === "error" &&
      !isParentReport(visibleSteps[0]) &&
      !threadCall(visibleSteps[0]);

    if (
      (hasFinalAnswer || endedWithoutAnswer) &&
      allFoldable &&
      !terminalError &&
      (visibleSteps.length >= 2 || singleTerminalFailure)
    ) {
      if (hasTurnStart) out.push(first);
      out.push({
        kind: "fold",
        key: processKey(first, middle),
        blocks: middle,
        steps: visibleSteps,
        withoutAnswer: endedWithoutAnswer,
      });

      if (hasFinalAnswer && last) out.push(last);
    } else out.push(...grouped.slice(start, end));

    start = end;
  }

  return out;
}

// A string argument of a tool call, or an empty string when the call has no such string.
export const arg = (tool: ToolItem, key: string) => {
  const value = tool.args[key];

  return typeof value === "string" ? value : "";
};

export const toolCommand = (tool: ToolItem) => arg(tool, "command") || arg(tool, "CommandLine");

export const toolPath = (tool: ToolItem) => arg(tool, "path") || arg(tool, "Path");

/**
 * The Dex tool name of a call, or undefined for a tool that a CLI runs itself. A Dex tool that a
 * CLI calls has the same name and arguments as a native call. A CLI title can imitate a Dex tool
 * name, so every check for a Dex tool uses this.
 */
export function dexTool(tool: ToolItem) {
  return tool.cliKind ? undefined : tool.name;
}

export function isParentReport(tool: ToolItem) {
  return dexTool(tool) === "session_report";
}

const wrappedCallPattern = /\btools(?:\.([A-Za-z_$][\w$]*)|\[\s*["']([^"']+)["']\s*\])\s*\(/g;

/**
 * The Dex tool names a codemode call invokes, in code order. A codemode step is one transcript
 * row for many inner calls, so card extraction reads the inner names from its code and the
 * results from its returned payload instead of treating the raw JSON as the whole story.
 */
export function wrappedToolNames(tool: ToolItem): string[] {
  if (dexTool(tool) !== "codemode") return [];

  return [...arg(tool, "code").matchAll(wrappedCallPattern)].map((match) => match[1] ?? match[2] ?? "");
}

// Keep this in sync with returnedTool in the engine. A mention in a script
// suffices for the step label, but only a direct return identifies a card.
const returnedTool =
  /^\s*return[ \t]+(?:await\s+)?tools(?:\.([a-z_]+)|\[\s*["']([a-z_]+)["']\s*\])\s*\((?:[\w\s.,:{}[\]-]|"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')*\)\s*;?\s*$/;

export function resultTool(tool: ToolItem) {
  const name = dexTool(tool);

  if (name !== "codemode") return name;

  const match = returnedTool.exec(arg(tool, "code"));

  return match?.[1] ?? match?.[2];
}

/**
 * Candidate result objects of a tool output, outermost first: the parsed JSON itself, then the
 * objects nested under the wrapper keys codemode returns (`result`, `task`, `data`, `value`).
 * The output is untrusted, so every candidate is rechecked by its consumer against `T`.
 */
export function resultPayloads<T extends object>(output: string): T[] {
  const start = output.indexOf("{");
  const end = output.lastIndexOf("}");

  if (start < 0 || end <= start) return [];

  let data: unknown;

  try {
    data = JSON.parse(output.slice(start, end + 1));
  } catch {
    return [];
  }

  if (!data || typeof data !== "object" || Array.isArray(data)) return [];

  const payloads: unknown[] = [data];

  for (const [key, nested] of Object.entries(data)) {
    if (
      (key === "result" || key === "task" || key === "data" || key === "value") &&
      nested &&
      typeof nested === "object" &&
      !Array.isArray(nested)
    )
      payloads.push(nested);
  }

  // SAFETY: every entry was verified to be a non-array object above.
  return payloads as T[];
}

const runnerTools = new Set(["runner_read", "runner_write", "runner_edit", "runner_bash"]);

export function toolRunnerId(tool: ToolItem) {
  return runnerTools.has(dexTool(tool) ?? "") ? arg(tool, "runnerId") : "";
}

const kindAliases = new Map([
  ["bash", "execute"],
  ["run_command", "execute"],
  ["read_file", "read"],
  ["edit_file", "edit"],
  ["write_file", "write"],
  ["runner_bash", "execute"],
  ["memory_read", "read"],
  ["skill_read", "read"],
  ["runner_read", "read"],
  ["memory_edit", "edit"],
  ["skill_edit", "edit"],
  ["runner_edit", "edit"],
  ["memory_write", "write"],
  ["skill_write", "write"],
  ["runner_write", "write"],
  ["grep", "search"],
  ["find", "list"],
  ["ls", "list"],
  ["memory_search", "search"],
]);

type Action = [running: string, done: string, infinitive: string, ...targets: string[]];

const toolVerbs = new Map<string, Action>([
  ["read", ["Reading", "Read", "read"]],
  ["edit", ["Editing", "Edited", "edit"]],
  ["write", ["Writing", "Wrote", "write"]],
  ["delete", ["Deleting", "Deleted", "delete"]],
  ["move", ["Moving", "Moved", "move"]],
  ["search", ["Searching", "Searched", "search"]],
  ["list", ["Listing", "Listed", "list"]],
  ["execute", ["Running", "Ran", "run"]],
  ["fetch", ["Fetching", "Fetched", "fetch"]],
  ["web_search", ["Searching web", "Searched web", "search web"]],
  ["think", ["Thinking", "Thought", "think"]],
  ["plan", ["Updating plan", "Updated plan", "update plan"]],
]);

const cliKinds = new Set([
  "read",
  "edit",
  "write",
  "delete",
  "move",
  "search",
  "execute",
  "fetch",
  "think",
  "plan",
]);

/** The actual tool kind. Shell exploration only changes its presentation. */
const mcpName = /^mcp__(.+?)__(.+)$/;

export function toolKind(tool: ToolItem) {
  if (nativeAction(tool)) return tool.name;

  const name = tool.name;
  const lower = name.toLowerCase();

  if (lower === "call_mcp_tool") return lower;

  if (mcpName.test(name)) return name;

  if (lower === "web_search" || lower === "search_web") return "web_search";

  if (tool.cliKind && cliKinds.has(tool.cliKind)) return tool.cliKind;

  return kindAliases.get(lower) ?? (toolVerbs.has(lower) ? lower : name);
}

export function isEditTool(tool: ToolItem) {
  if (tool.name.toLowerCase() === "edit_file") return true;

  const kind = toolKind(tool);

  return tool.cliKind
    ? kind === "edit" || kind === "delete" || kind === "move"
    : tool.name === "edit" ||
        tool.name === "memory_edit" ||
        tool.name === "skill_edit" ||
        tool.name === "runner_edit";
}

export function toolLocation(tool: ToolItem) {
  const path = toolPath(tool);
  const line = tool.args.line;

  return path && typeof line === "number" ? `${path}:${line}` : path;
}

// Targets use the exact argument names in the native tool schemas.
const nativeActions = new Map<string, Action>([
  ["notify_user", ["Notifying user", "Notified user", "notify user", "topicKey", "content"]],
  ["session_report", ["Reporting to parent", "Reported to parent", "report to parent", "content"]],
  ["monitor_create", ["Starting monitor", "Started monitor", "start monitor", "label", "prompt"]],
  ["monitor_list", ["Listing monitors", "Listed monitors", "list monitors"]],
  ["monitor_stop", ["Stopping monitor", "Stopped monitor", "stop monitor", "id"]],
  ["task_read", ["Reading Task", "Read Task", "read Task", "id"]],
  ["task_post", ["Posting to Task", "Posted to Task", "post to Task", "id"]],
  ["task_review", ["Reviewing Task", "Reviewed Task", "review Task", "id"]],
  ["memory_source_read", ["Reading memory source", "Read memory source", "read memory source", "messageId"]],
  ["skill_import", ["Importing skill", "Imported skill", "import skill", "path"]],
  [
    "automation_report",
    ["Reporting Automation outcome", "Reported Automation outcome", "report Automation outcome", "outcome"],
  ],
  ["bot_get", ["Reading Bot", "Read Bot", "read Bot", "bot"]],
  [
    "channel_request_change",
    ["Requesting channel change", "Requested channel change", "request channel change", "operation", "bot"],
  ],
  ["artifact_publish", ["Publishing artifact", "Published artifact", "publish artifact", "path"]],
  ["artifact_list", ["Listing artifacts", "Listed artifacts", "list artifacts"]],
  ["artifact_get", ["Reading artifact", "Read artifact", "read artifact", "id"]],
  ["ask_user", ["Asking user", "Asked user", "ask user", "question"]],
  ["tool_search", ["Searching tools", "Searched tools", "search tools", "query"]],
  ["codemode", ["Running code", "Ran code", "run code"]],
]);

/** A published Artifact Version that a tool call returned. */
export type VersionRef = { id: string; version: number; url: string; name: string };

/**
 * The Version that a finished artifact_publish or notify_user call published, or undefined. The
 * output is JSON, maybe after a prefix, inside a fence, or wrapped by a codemode result, so
 * parse from the first "{" to the last "}" and read the payload each shape names.
 */
export function versionRef(tool: ToolItem): VersionRef | undefined {
  if (tool.status !== "done") return undefined;

  const source = resultTool(tool);
  const publish = source === "artifact_publish";

  if (!publish && source !== "notify_user") return undefined;

  let output = tool.output;

  // The CLI serializes the Outbox text as a JSON string when CodeMode returns it.
  if (!publish && output.startsWith('"Queued via Outbox: ')) {
    try {
      output = JSON.parse(output);
    } catch {
      return undefined;
    }
  }

  // The JSON is untrusted, so every use checks the type at run time. A publish payload names
  // its Version at the top level; a notify payload nests it under `artifact`. Try each
  // candidate payload under both shapes so codemode wrappers resolve the same way.
  for (const data of resultPayloads<{ url?: unknown; name?: unknown; artifact?: unknown }>(output)) {
    const nested = data.artifact;

    // SAFETY: nested was just checked to be a non-array object; its fields stay unknown and
    // are type-checked below before any use.
    const artifact =
      nested && typeof nested === "object" && !Array.isArray(nested)
        ? (nested as { url?: unknown; name?: unknown })
        : undefined;

    const url = publish ? (data.url ?? artifact?.url) : artifact?.url;
    const match = typeof url === "string" ? artifactVersionUrl.exec(url) : null;

    if (!match) continue;

    const name = publish ? (data.name ?? artifact?.name) : artifact?.name;

    return {
      id: match[1]!,
      version: Number(match[2]),
      url: match[0],
      name: typeof name === "string" && name ? name : "Artifact",
    };
  }

  return undefined;
}

/**
 * The deliverables of a Task: the highest Version of each Artifact that an artifact entry names by
 * its Version URL. The newest entry comes first. The name is a placeholder for the caller to fill.
 */
export function taskDeliverables(entries: TaskEntry[]): VersionRef[] {
  const found = new Map<string, VersionRef>();

  for (const entry of [...entries].filter((e) => e.kind === "artifact").sort((a, b) => b.seq - a.seq)) {
    for (const match of entry.content.matchAll(artifactVersionUrlsIn())) {
      const id = match[1]!;
      const version = Number(match[2]);

      if (version > (found.get(id)?.version ?? 0))
        found.set(id, { id, version, url: match[0], name: "Artifact" });
    }
  }

  return [...found.values()];
}

function nativeAction(tool: ToolItem) {
  return nativeActions.get(dexTool(tool) ?? "");
}

export function compactPath(path: string) {
  const parts = path.replace(/[/\\]+$/, "").split(/[/\\]/);
  const name = parts.at(-1) || path;
  const parent = parts.at(-2);

  return /^SKILL\.md(?::\d+)?$/.test(name) && parent ? `${parent}/${name}` : name;
}

function explorationIntent(tool: ToolItem, kind: string) {
  return tool.status !== "error" && kind === "execute" ? shellExplorationIntent(toolCommand(tool)) : null;
}

function actionVerb(tool: ToolItem, action: Action) {
  const [running, done, infinitive] = action;

  return tool.status === "running" ? running : tool.status === "done" ? done : `Failed to ${infinitive}`;
}

type ToolDescription = {
  verb: string;
  target: string;
  title?: string;
  icon: string;
  mono?: boolean;
  primary?: boolean;
  statusInVerb: boolean;
};

function isPlainObject(value: unknown): value is ToolItem["args"] {
  if (!value || typeof value !== "object") return false;

  const prototype: unknown = Object.getPrototypeOf(value);

  return prototype === Object.prototype || prototype === null;
}

// Use a separate item only for labels and exploration. Cards and details use the original call.
function displayCall(tool: ToolItem) {
  if (tool.name.toLowerCase() !== "call_mcp_tool") return { tool };

  const name = arg(tool, "ToolName") || arg(tool, "toolName");

  if (!name.trim()) return { tool };

  const server = arg(tool, "ServerName") || arg(tool, "serverName");
  const rawArgs = tool.args.Arguments ?? tool.args.arguments;
  const args = isPlainObject(rawArgs) ? rawArgs : {};

  if (server && server.toLowerCase() !== "dex") return { tool: { ...tool, name, args }, server };

  const inner = { ...tool, name, args, cliKind: undefined };
  const innerName = arg(inner, "name");

  if (name === "call_tool" && innerName.trim()) {
    inner.name = innerName;

    if (isPlainObject(args.arguments)) inner.args = { ...args, ...args.arguments };
  }

  const kind = toolKind(inner);

  return nativeAction(inner) || toolVerbs.has(kind) ? { tool: inner } : { tool: inner, server };
}

function customToolDescription(
  tool: ToolItem,
  kind: string,
  query: string,
  path: string,
  mcp?: { name: string; server: string },
): ToolDescription {
  const label = capitalize((mcp?.name ?? tool.name).replace(/_+/g, " ")) || "Tool";
  const identifier = arg(tool, "url") || arg(tool, "id");
  const target = query || compactPath(path) || identifier;
  const server = mcp?.server;

  return {
    verb: tool.status === "error" ? `Failed ${label}` : label,
    target: [target, server].filter(Boolean).join(" · "),
    title: [query || path || identifier, server].filter(Boolean).join(" · "),
    icon: mcp ? "mcp" : kind,
    primary: !!mcp,
    statusInVerb: tool.status === "error",
  };
}

function normalizedRetryArgs(args: ToolItem["args"]) {
  return JSON.stringify(args, (_key, input) => {
    const value: unknown = input;

    if (!isPlainObject(value)) return value;

    return Object.fromEntries(
      Object.keys(value)
        .sort()
        .filter((key) => value[key] !== undefined && value[key] !== null && value[key] !== "")
        .map((key) => [key, value[key]]),
    );
  });
}

export function toolRetryMatches(failed: ToolItem, retry: ToolItem) {
  if (toolRunnerId(failed) !== toolRunnerId(retry)) return false;

  const first = displayCall(failed);
  const next = displayCall(retry);
  const kind = toolKind(first.tool);

  if (first.server?.toLowerCase() !== next.server?.toLowerCase() || kind !== toolKind(next.tool))
    return false;

  if (kind === "execute" && first.server === undefined) {
    const command = toolCommand(first.tool);
    const retriedCommand = toolCommand(next.tool);

    if (command.trim() && retriedCommand.trim()) return command === retriedCommand;

    const summary = arg(first.tool, "toolSummary");

    return !!summary.trim() && summary === arg(next.tool, "toolSummary");
  }

  if (first.tool.name.toLowerCase() !== next.tool.name.toLowerCase()) return false;

  const path = toolPath(first.tool);
  const retriedPath = toolPath(next.tool);

  const fileOperation =
    first.server === undefined &&
    (kind === "read" || kind === "edit" || kind === "write" || kind === "delete" || kind === "move");

  if (fileOperation && (path || retriedPath)) return path === retriedPath;

  const args = normalizedRetryArgs(first.tool.args);

  return args !== "{}" && args === normalizedRetryArgs(next.tool.args);
}

export function toolExitCode(tool: ToolItem): number | undefined {
  if (toolKind(tool) !== "execute" || tool.status === "running" || !tool.output) return undefined;

  const match = [
    ...tool.output.matchAll(
      /^[ \t]*(?:(?:Command|Process)[ \t]+)?(?:exited with code|exit code|exit status)[: \t]+(\d+)[ \t]*$/gim,
    ),
  ].at(-1);

  if (!match) return undefined;

  const code = Number(match[1]);

  return (tool.status === "done") === (code === 0) ? code : undefined;
}

/** A short target for the timeline. The full arguments stay in the details. */
export function describeTool(original: ToolItem, memory?: string): ToolDescription {
  const { tool, server } = displayCall(original);

  if (server !== undefined) {
    return customToolDescription(
      tool,
      "mcp",
      arg(tool, "query") || arg(tool, "pattern"),
      toolLocation(tool),
      {
        name: tool.name,
        server,
      },
    );
  }

  // A codemode row names the tools it ran, so the one-line summary carries their context
  // without opening the code or its raw result. (Codemode also has a native action entry;
  // this branch must win because its registered arguments name no target.)
  if (dexTool(original) === "codemode") {
    const target = wrappedToolNames(tool).join(", ");

    return {
      verb: actionVerb(tool, ["Running code", "Ran code", "run code"]),
      target,
      title: target || undefined,
      icon: "codemode",
      statusInVerb: true,
    };
  }

  const native = nativeAction(tool);

  if (native) {
    const target =
      native
        .slice(3)
        .map((key) => arg(tool, key))
        .find(Boolean) ?? "";

    const path = toolPath(tool);
    const file = !!path && target === path;

    return {
      verb: actionVerb(tool, native),
      target: file ? compactPath(path) : target,
      title: target,
      icon: tool.name,
      mono: file,
      statusInVerb: true,
    };
  }

  const realKind = toolKind(tool);
  const summary = arg(tool, "toolSummary");
  const shell = summary ? null : explorationIntent(tool, realKind);
  const kind = shell?.kind ?? realKind;
  const name = tool.name;
  const path = shell?.path ?? toolLocation(tool);
  const query = shell?.kind === "search" ? shell.query : arg(tool, "query") || arg(tool, "pattern");
  const mcp = mcpName.exec(name);
  const action = toolVerbs.get(kind);

  if (mcp || !action) {
    return customToolDescription(tool, kind, query, path, mcp ? { name: mcp[2], server: mcp[1] } : undefined);
  }

  const verb = actionVerb(tool, action);
  const memoryTool = /^memory_(?:read|edit|write|search)$/.test(dexTool(tool) ?? "");
  const inMemory = memory && !!path && (path === memory || path.startsWith(`${memory}/`));
  const actionName = action[2];
  const lower = name.toLowerCase();

  const namedTarget =
    kind !== "plan" && lower !== kind && lower !== actionName && !kindAliases.has(lower)
      ? lower.startsWith(`${actionName} `)
        ? name.slice(actionName.length + 1)
        : name
      : "";

  const icon =
    kind === "read" && (dexTool(tool) === "skill_read" || /(?:^|[/\\])SKILL\.md(?::\d+)?$/.test(path))
      ? "skill"
      : kind;

  let target = path ? compactPath(path) : query || arg(tool, "url") || arg(tool, "id") || namedTarget;
  let title = path || target;
  let mono = !!path;

  if (kind === "search" || kind === "list") {
    const subject = kind === "search" ? (query ? `for ${query}` : "") : query ? `matching ${query}` : "files";
    const prefix = subject ? `${subject} ` : "";

    target = path ? `${prefix}in ${compactPath(path)}` : subject || namedTarget;
    title = path ? `${prefix}in ${path}` : target;
  } else if (kind === "execute") {
    const command = toolCommand(tool);

    if (summary) {
      target = summary;
      title = command ? `${summary}\n${command}` : summary;
      mono = false;
    } else if (command) {
      // "Ran <description>" reads badly, so the row keeps the command and the tooltip adds the description.
      const description = arg(tool, "description");

      target = command;
      title = description ? `${description}\n${command}` : command;
      mono = true;
    }
  }

  return {
    verb: memoryTool || inMemory ? `${verb} memory` : verb,
    target,
    title,
    icon,
    mono,
    statusInVerb: true,
  };
}

export function explorationTargets(tools: ToolItem[]) {
  const paths = new Set<string>();
  let reads = 0;
  let searches = 0;
  let lists = 0;

  for (const original of tools) {
    const { tool, server } = displayCall(original);
    const kind = server === undefined ? toolKind(tool) : "mcp";
    const shell = explorationIntent(tool, kind);
    const display = shell?.kind ?? kind;

    if (display === "search") searches++;
    else if (display === "list") lists++;
    else {
      const path = shell?.path ?? toolPath(tool);

      if (path) paths.add(path);
      else reads++;
    }
  }

  const names = [];

  if (paths.size) names.push(`${paths.size} ${paths.size === 1 ? "file" : "files"}`);

  if (reads) names.push(`${reads} ${reads === 1 ? "read" : "reads"}`);

  if (searches) names.push(`${searches} ${searches === 1 ? "search" : "searches"}`);

  if (lists) names.push(`${lists} ${lists === 1 ? "list" : "lists"}`);

  return names.join(", ");
}

export function exploreSummary(tools: ToolItem[]) {
  const running = tools.some((tool) => tool.status === "running");

  return {
    title: `${running ? "Exploring" : "Explored"} ${explorationTargets(tools)}`,
    running,
  };
}

export function isRedactedThought(step: Step) {
  return step.kind === "thinking" && !step.truncated && !step.text.trim();
}

const summaryActions = new Map([
  ["edit", ["edited", "editing", "file"]],
  ["write", ["wrote", "writing", "file"]],
  ["delete", ["deleted", "deleting", "file"]],
  ["move", ["moved", "moving", "file"]],
  ["execute", ["ran", "running", "command"]],
  ["fetch", ["fetched", "fetching", "result"]],
  ["web_search", ["searched web", "searching web", "time"]],
  ["plan", ["updated", "updating", "plan"]],
  ["monitor_create", ["started", "starting", "monitor", "monitors"]],
]);

export function toolCategory(original: ToolItem) {
  const { tool, server } = displayCall(original);

  if (server !== undefined) return "tool";

  const kind = toolKind(tool);

  if (kind === "read" || kind === "search" || kind === "list" || explorationIntent(tool, kind))
    return "exploration";

  if (isParentReport(original)) return "report";

  return summaryActions.has(kind) && (kind !== "monitor_create" || tool.name === kind) ? kind : "tool";
}

function actionLabel(category: string, count: number, active = false) {
  if (category === "report") {
    const verb = active ? "reporting" : "reported";

    return `${verb} to parent${count === 1 ? "" : ` ${count} times`}`;
  }

  const [done, doing, noun, plural = `${noun}s`] = summaryActions.get(category) ?? ["ran", "running", "tool"];

  return `${active ? doing : done} ${count} ${count === 1 ? noun : plural}`;
}

function capitalize(text: string) {
  return text.charAt(0).toUpperCase() + text.slice(1);
}

/** Summaries show action labels and counts, never output, titles, paths, or arguments. */
export function stepSummary(steps: Step[], thinking = false) {
  const counts = new Map<string, number>();
  const exploration: ToolItem[] = [];
  const running = new Set<string>();
  let thought = false;
  let failures = 0;
  let failedId: string | undefined;

  for (const step of steps) {
    if (step.kind === "thinking") {
      if (!isRedactedThought(step)) thought = true;
      continue;
    }

    let category = toolCategory(step);

    if (step.status === "error") {
      failedId ??= step.id;
      failures++;

      // A nonzero exit still means the command ran. Other failed actions are only attempts.
      if (category !== "execute") category = "tool";
    }

    if (step.status === "running") running.add(category);

    if (category === "exploration") exploration.push(step);

    counts.set(category, (counts.get(category) ?? 0) + 1);
  }

  const labels = Array.from(counts, ([category, count]) =>
    category === "exploration"
      ? `${running.has(category) ? "exploring" : "explored"} ${explorationTargets(exploration)}`
      : actionLabel(category, count, running.has(category)),
  );

  const actions = capitalize(labels.join(", "));
  const thoughtLabel = thinking ? "Thinking" : thought ? "Thought" : "";
  const text = [thoughtLabel, actions].filter(Boolean).join(" · ");

  return {
    text: failures ? `${text} · ${failures} failed` : text,
    failedId,
    active: thinking || running.size > 0,
  };
}

export const seconds = (ms: number) => (ms < 1000 ? `${ms} ms` : `${(ms / 1000).toFixed(1)} s`);
