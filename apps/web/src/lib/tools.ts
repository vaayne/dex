// Tool arguments arrive as JSON values of any type.
/* eslint-disable anti-slop/no-runtime-typeof */
import type { Item, ToolItem } from "../api/generated/types.gen";
import { isSystemInput, isTurnStart, type SystemInput } from "./session-state";

type ThinkingItem = Extract<Item, { kind: "thinking" }>;

/** A thinking item or a tool call. Consecutive steps of one answer show as one collapsed row. */
export type Step = ThinkingItem | ToolItem;

export type ContentBlock =
  | { kind: "steps"; steps: Step[]; key: string; last: number }
  | { kind: "item"; item: Exclude<Item, Step | SystemInput>; index: number };

export type SystemBlock = { kind: "system"; item: SystemInput; blocks: ContentBlock[] };

type Block = ContentBlock | SystemBlock;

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

// A string argument of a tool call, or an empty string when the call has no such string.
export const arg = (tool: ToolItem, key: string) => {
  const value = tool.args[key];

  return typeof value === "string" ? value : "";
};

export function isParentReport(tool: ToolItem) {
  return tool.name === "session_report";
}

// The memory folder is <data dir>/memory. Without the data dir, no call counts as a memory call.
function inMemory(path: string, memory?: string) {
  return !!memory && (path === memory || path.startsWith(`${memory}/`));
}

function memoryTitle(tool: ToolItem, memory?: string) {
  if (
    tool.name === "memory_search" ||
    (tool.name === "bash" && memory && arg(tool, "command").includes(memory))
  )
    return { active: "Searching memory", done: "Searched memory" };

  if (!tool.name.startsWith("memory_") && !inMemory(arg(tool, "path"), memory)) return;

  switch (tool.name) {
    case "memory_read":
    case "read":
      return { active: "Reading memory", done: "Read memory" };
    case "memory_edit":
    case "edit":
      return { active: "Editing memory", done: "Edited memory" };
    case "memory_write":
    case "write":
      return { active: "Writing memory", done: "Wrote memory" };
  }
}

const taskSteps = new Map([
  ["task_read", { verb: "Read Task", done: "Read Task" }],
  ["task_post", { verb: "Post to Task", done: "Posted to Task" }],
  ["task_review", { verb: "Review Task", done: "Reviewed Task" }],
]);

const toolKinds = new Map([
  ["read", { verb: "Read", active: "Reading a file", done: "Read a file" }],
  ["edit", { verb: "Edit", active: "Editing a file", done: "Edited a file" }],
  ["write", { verb: "Write", active: "Writing a file", done: "Wrote a file" }],
  ["delete", { verb: "Delete", active: "Deleting a file", done: "Deleted a file" }],
  ["move", { verb: "Move", active: "Moving a file", done: "Moved a file" }],
  ["search", { verb: "Search", active: "Searching", done: "Searched" }],
  ["execute", { verb: "Run", active: "Running a command", done: "Ran a command" }],
  ["fetch", { verb: "Fetch", active: "Fetching", done: "Fetched" }],
  ["think", { verb: "Think", active: "Thinking", done: "Thought" }],
  ["plan", { verb: "Plan", active: "Updating the plan", done: "Updated the plan" }],
]);

export function toolKind(tool: ToolItem) {
  return tool.name.startsWith("ACP: ") ? arg(tool, "kind") : tool.name === "bash" ? "execute" : tool.name;
}

// An ACP CLI can use the whole command as the tool title. The server adds the prefix.
// For trace details only, compare that title with the command argument.
function runsCommand(tool: ToolItem) {
  if (tool.name === "bash") return true;
  const start = arg(tool, "command").trim().split("\n", 1)[0].slice(0, 200);

  return tool.name.startsWith("ACP: ") && !!start && !arg(tool, "path") && tool.name.includes(start);
}

// The verb and the main argument of a step row. dex sends only the tool name and its arguments.
export function describeTool(tool: ToolItem, memory?: string) {
  const path = arg(tool, "path");
  const kind = toolKind(tool);
  const acp = tool.name.startsWith("ACP: ") ? toolKinds.get(kind) : undefined;

  if (acp) {
    const line = tool.args.line;
    const location = path && typeof line === "number" ? `${path}:${line}` : path;
    const title = tool.name.slice("ACP: ".length);
    const prefix = `${acp.verb} `;
    const label = title.startsWith(prefix) ? title.slice(prefix.length) : title;

    const target =
      (kind === "execute" && arg(tool, "command")) ||
      location ||
      arg(tool, "query") ||
      arg(tool, "url") ||
      (kind === "plan" || title === kind ? "" : label);

    return { verb: acp.verb, target };
  }

  if (runsCommand(tool)) {
    const command = arg(tool, "command");

    return memory && command.includes(memory)
      ? { verb: "Search memory", target: command.replaceAll(memory, "memory") }
      : { verb: "Run", target: command };
  }

  if (tool.name === "notify_user") {
    return { verb: "Notify user", target: arg(tool, "topicKey") || arg(tool, "content") };
  }

  if (isParentReport(tool)) {
    return { verb: "Report parent", target: arg(tool, "content") };
  }

  if (tool.name === "process_start") {
    return { verb: "Start process", target: arg(tool, "label") || arg(tool, "command") };
  }

  if (tool.name === "process_list") {
    return { verb: "List processes", target: "" };
  }

  if (tool.name === "process_stop") {
    return { verb: "Stop process", target: arg(tool, "id") };
  }

  if (tool.name === "monitor_set") {
    return { verb: "Schedule monitor", target: arg(tool, "at") || arg(tool, "prompt") };
  }

  if (tool.name === "monitor_list") {
    return { verb: "List monitors", target: "" };
  }

  if (tool.name === "monitor_cancel") {
    return { verb: "Cancel monitor", target: arg(tool, "id") };
  }

  const taskStep = taskSteps.get(tool.name);

  if (taskStep) return { verb: taskStep.verb, target: arg(tool, "id") };

  if (path) {
    const verb = tool.name.charAt(0).toUpperCase() + tool.name.slice(1);

    return memory && inMemory(path, memory)
      ? { verb: `${verb} memory`, target: path.slice(memory.length + 1) || "memory" }
      : { verb, target: path };
  }

  return { verb: tool.name, target: JSON.stringify(tool.args) };
}

// Group titles do not include CLI titles or arguments.
const toolTitles = new Map([
  ["notify_user", { active: "Notifying user", done: "Notified user" }],
  ["session_report", { active: "Reporting to parent", done: "Report to parent" }],
  ["process_start", { active: "Starting a process", done: "Started a process" }],
  ["process_list", { active: "Listing processes", done: "Listed processes" }],
  ["process_stop", { active: "Stopping a process", done: "Stopped a process" }],
  ["monitor_set", { active: "Scheduling a monitor", done: "Scheduled a monitor" }],
  ["monitor_list", { active: "Listing monitors", done: "Listed monitors" }],
  ["monitor_cancel", { active: "Canceling a monitor", done: "Canceled a monitor" }],
]);

/**
 * The header of a steps row. active is set while a call runs or the model thinks; done is the
 * summary after the steps end. thinking is true while the last step is a thought that streams.
 */
export function stepTitle(steps: Step[], memory?: string, thinking = false) {
  const tools = steps.filter((step) => step.kind === "tool");
  const running = tools.find((t) => t.status === "running");
  const failed = tools.filter((t) => t.status === "error").length;
  const reports = tools.filter((t) => t.status === "done" && isParentReport(t)).length;
  const n = tools.length;
  let done = "";

  if (reports) {
    done = reports === 1 ? "Reported to parent" : `Reported to parent ${reports} times`;
    const other = n - reports;

    if (other) done += ` · Ran ${other} ${other === 1 ? "tool" : "tools"}`;
  } else if (n === 1)
    done =
      taskSteps.get(tools[0].name)?.done ??
      memoryTitle(tools[0], memory)?.done ??
      (toolKinds.get(toolKind(tools[0])) ?? toolTitles.get(tools[0].name))?.done ??
      "Ran a tool";
  else if (n) done = tools.every((t) => memoryTitle(t, memory)) ? `Used memory ${n} times` : `Ran ${n} tools`;

  if (steps.some((step) => step.kind === "thinking"))
    done = done ? `Thought process · ${done}` : "Thought process";

  return {
    active: running
      ? (taskSteps.get(running.name)?.verb ??
        memoryTitle(running, memory)?.active ??
        (toolKinds.get(toolKind(running)) ?? toolTitles.get(running.name))?.active ??
        "Running a tool")
      : thinking
        ? "Thinking"
        : undefined,
    done: failed ? `${done} · ${failed} failed` : done,
  };
}

export const seconds = (ms: number) => (ms < 1000 ? `${ms} ms` : `${(ms / 1000).toFixed(1)} s`);
