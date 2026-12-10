// Tool arguments arrive as JSON values of any type.
/* eslint-disable anti-slop/no-runtime-typeof */
import type { Item, TaskEntry, ToolItem } from "../api/generated/types.gen";
import { artifactVersionUrl, artifactVersionUrlsIn } from "./native-host";
import { isSystemInput, isTurnStart, type SystemInput } from "./session-state";
import { shellExplorationIntent } from "./shell-command";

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

    if (isTurnStart(item)) system = undefined;
    const target = system?.blocks ?? out;
    const last = target.at(-1);

    if (item.kind !== "tool" && item.kind !== "thinking") target.push({ kind: "item", item, index });
    else if (last?.kind === "steps") {
      last.steps.push(item);
      last.last = index;
    } else target.push({ kind: "steps", steps: [item], key: item.id, last: index });
  });

  return out;
}

export type TurnFold = { kind: "fold"; key: string; blocks: ContentBlock[]; steps: Step[] };

/**
 * In a finished user turn that ends with an answer, the narration and steps before that answer.
 * A turn with an error or other items stays as is, so a failure always shows. The turns in open,
 * by user item ID, also stay as is: the live turn, and a turn that ran while the reader watched.
 */
export function foldTurns(grouped: Block[], open: ReadonlySet<string> = new Set()): (Block | TurnFold)[] {
  const out: (Block | TurnFold)[] = [];
  let start = 0;

  while (start < grouped.length) {
    const first = grouped[start];
    let end = start + 1;

    while (end < grouped.length) {
      const block = grouped[end];

      if (block.kind === "system" || (block.kind === "item" && isTurnStart(block.item))) break;
      end++;
    }

    // The segment ends before a system section, so this only narrows the type.
    const middle = grouped.slice(start + 1, end - 1).filter((block) => block.kind !== "system");
    const last = grouped[end - 1];

    if (
      first.kind === "item" &&
      first.item.kind === "user" &&
      last.kind === "item" &&
      last.item.kind === "assistant" &&
      !open.has(first.item.id) &&
      middle.length >= 2 &&
      middle.every((block) => block.kind === "steps" || block.item.kind === "assistant")
    ) {
      out.push(first, {
        kind: "fold",
        key: `fold-${first.item.id}`,
        blocks: middle,
        steps: middle.flatMap((block) => (block.kind === "steps" ? block.steps : [])),
      });
      out.push(last);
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

const kindAliases = new Map([
  ["bash", "execute"],
  ["memory_read", "read"],
  ["skill_read", "read"],
  ["memory_edit", "edit"],
  ["skill_edit", "edit"],
  ["memory_write", "write"],
  ["skill_write", "write"],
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

const acpKinds = new Set([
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

  if (mcpName.test(name)) return name;

  if (lower === "web_search" || lower === "search_web") return "web_search";

  if (tool.cliKind && acpKinds.has(tool.cliKind)) return tool.cliKind;

  return kindAliases.get(lower) ?? (toolVerbs.has(lower) ? lower : name);
}

export function isEditTool(tool: ToolItem) {
  const kind = toolKind(tool);

  return tool.cliKind
    ? kind === "edit" || kind === "delete" || kind === "move"
    : tool.name === "edit" || tool.name === "memory_edit" || tool.name === "skill_edit";
}

export function toolLocation(tool: ToolItem) {
  const path = arg(tool, "path");
  const line = tool.args.line;

  return path && typeof line === "number" ? `${path}:${line}` : path;
}

// Targets use the exact argument names in the native tool schemas.
const nativeActions = new Map<string, Action>([
  ["notify_user", ["Notifying user", "Notified user", "notify user", "topicKey", "content", "path"]],
  ["session_report", ["Reporting to parent", "Reported to parent", "report to parent", "content"]],
  ["process_start", ["Starting process", "Started process", "start process", "label", "command"]],
  ["process_list", ["Listing processes", "Listed processes", "list processes"]],
  ["process_stop", ["Stopping process", "Stopped process", "stop process", "id"]],
  ["monitor_set", ["Scheduling monitor", "Scheduled monitor", "schedule monitor", "at", "prompt"]],
  ["monitor_list", ["Listing monitors", "Listed monitors", "list monitors"]],
  ["monitor_cancel", ["Canceling monitor", "Canceled monitor", "cancel monitor", "id"]],
  ["task_read", ["Reading Task", "Read Task", "read Task", "id"]],
  ["task_post", ["Posting to Task", "Posted to Task", "post to Task", "id"]],
  ["task_review", ["Reviewing Task", "Reviewed Task", "review Task", "id"]],
  ["task_split", ["Splitting Task", "Split Task", "split Task", "title", "parentId"]],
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
  ["genui_catalog", ["Reading UI catalog", "Read UI catalog", "read UI catalog"]],
  ["ask_user", ["Asking user", "Asked user", "ask user", "question"]],
]);

/** A published Artifact Version that a tool call returned. */
export type VersionRef = { id: string; version: number; url: string; name: string };

/**
 * The Version that a finished artifact_publish or notify_user call published, or undefined. The
 * output is JSON, maybe after a prefix or inside a fence, so parse from the first "{" to the last "}".
 */
export function versionRef(tool: ToolItem): VersionRef | undefined {
  if (tool.status !== "done") return undefined;

  const dex = dexTool(tool);
  const publish = dex === "artifact_publish";

  if (!publish && dex !== "notify_user") return undefined;

  // The JSON is untrusted, so every use checks the type at run time.
  let data: { url?: unknown; name?: unknown; artifact?: { url?: unknown } | null } | null;

  try {
    data = JSON.parse(tool.output.slice(tool.output.indexOf("{"), tool.output.lastIndexOf("}") + 1));
  } catch {
    return undefined;
  }

  const url = publish ? data?.url : data?.artifact?.url;
  const match = typeof url === "string" ? artifactVersionUrl.exec(url) : null;

  if (!match) return undefined;

  const name = publish ? data?.name : compactPath(arg(tool, "path"));

  return {
    id: match[1]!,
    version: Number(match[2]),
    url: match[0],
    name: typeof name === "string" && name ? name : "Artifact",
  };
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
  return tool.status !== "error" && kind === "execute" ? shellExplorationIntent(arg(tool, "command")) : null;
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

/** A short target for the timeline. The full arguments stay in the details. */
export function describeTool(tool: ToolItem, memory?: string): ToolDescription {
  const native = nativeAction(tool);

  if (native) {
    const target =
      native
        .slice(3)
        .map((key) => arg(tool, key))
        .find(Boolean) ?? "";

    const path = arg(tool, "path");
    const file = !!path && target === path;

    return {
      verb: actionVerb(tool, native),
      target: file ? compactPath(path) : target,
      title: target,
      icon: tool.name,
      mono: file || (tool.name === "process_start" && target === arg(tool, "command")),
      statusInVerb: true,
    };
  }

  const realKind = toolKind(tool);
  const shell = explorationIntent(tool, realKind);
  const kind = shell?.kind ?? realKind;
  const name = tool.name;
  const path = shell?.path ?? toolLocation(tool);
  const query = shell?.kind === "search" ? shell.query : arg(tool, "query") || arg(tool, "pattern");
  const mcp = mcpName.exec(name);
  const action = toolVerbs.get(kind);

  if (mcp || !action) {
    const label = capitalize((mcp?.[2] ?? name).replace(/_+/g, " ")) || "Tool";
    const target = query || compactPath(path) || arg(tool, "url") || arg(tool, "id");
    const server = mcp?.[1];

    return {
      verb: tool.status === "error" ? `Failed ${label}` : label,
      target: server ? (target ? `${target} · ${server}` : server) : target,
      title: server
        ? [query || path || arg(tool, "url") || arg(tool, "id"), server].filter(Boolean).join(" · ")
        : query || path || target,
      icon: mcp ? "mcp" : kind,
      primary: !!mcp,
      statusInVerb: tool.status === "error",
    };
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
    const command = arg(tool, "command");

    if (command) {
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

function explorationTargets(tools: ToolItem[]) {
  const paths = new Set<string>();
  let reads = 0;
  let searches = 0;
  let lists = 0;

  for (const tool of tools) {
    const kind = toolKind(tool);
    const shell = explorationIntent(tool, kind);
    const display = shell?.kind ?? kind;

    if (display === "search") searches++;
    else if (display === "list") lists++;
    else {
      const path = shell?.path ?? arg(tool, "path");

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
  ["process_start", ["started", "starting", "process", "processes"]],
]);

export function toolCategory(tool: ToolItem) {
  const kind = toolKind(tool);

  if (kind === "read" || kind === "search" || kind === "list" || explorationIntent(tool, kind))
    return "exploration";

  if (isParentReport(tool)) return "report";

  return summaryActions.has(kind) && (kind !== "process_start" || tool.name === kind) ? kind : "tool";
}

export function toolBundleCategory(tool: ToolItem) {
  const category = toolCategory(tool);

  return category === "edit" || category === "write" || category === "delete" || category === "move"
    ? "file changes"
    : category;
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

export function bundleTitle(category: string, tools: ToolItem[]) {
  const active = tools.some((tool) => tool.status === "running");

  if (category === "exploration")
    return { active, text: `${active ? "Exploring" : "Explored"} ${explorationTargets(tools)}` };

  if (category === "file changes") {
    const changes = new Map<string, number>();

    for (const tool of tools) {
      const kind = toolCategory(tool);

      changes.set(kind, (changes.get(kind) ?? 0) + 1);
    }

    return {
      active,
      text: capitalize(Array.from(changes, ([kind, count]) => actionLabel(kind, count, active)).join(", ")),
    };
  }

  return { active, text: capitalize(actionLabel(category, tools.length, active)) };
}

/** Completed runs show fixed action labels and counts, never titles, paths, or arguments. */
export function stepSummary(steps: Step[]) {
  const counts = new Map<string, number>();
  const exploration: ToolItem[] = [];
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

    if (category === "exploration") exploration.push(step);

    counts.set(category, (counts.get(category) ?? 0) + 1);
  }

  const labels = Array.from(counts, ([category, count]) =>
    category === "exploration" ? `explored ${explorationTargets(exploration)}` : actionLabel(category, count),
  );

  const actions = capitalize(labels.join(", "));
  const text = thought ? (actions ? `Thought · ${actions}` : "Thought") : actions;

  return { text: failures ? `${text} · ${failures} failed` : text, failedId };
}

export const seconds = (ms: number) => (ms < 1000 ? `${ms} ms` : `${(ms / 1000).toFixed(1)} s`);
