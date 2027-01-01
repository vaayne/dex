import { expect, test } from "vite-plus/test";
import type { TaskEntry, TaskSummary, ToolItem } from "../api/generated/types.gen";
import { extractPrLink, extractTaskCards, summarizeTask, taskCardRef } from "./task-card";

const baseTool: ToolItem = {
  kind: "tool",
  id: "tool-1",
  name: "task_new",
  args: {},
  output: "",
  status: "done",
};

test("taskCardRef triggers for completed task_new and status-changing task_update", () => {
  const created = taskCardRef({
    ...baseTool,
    name: "task_new",
    args: { title: "Ship task card", note: "Initial note", status: "ready" },
    output: JSON.stringify({
      id: "task-1",
      key: "T-44",
      title: "Ship task card",
      status: "ready",
      assigneeBotId: "bot-coder",
      updatedAt: 1700000000000,
    }),
  });

  expect(created).toEqual({
    key: "T-44",
    id: "task-1",
    title: "Ship task card",
    status: "ready",
    assigneeBotId: "bot-coder",
    responsibleSessionId: undefined,
    workState: undefined,
    blocked: undefined,
    goal: undefined,
    acceptanceResult: undefined,
    note: "Initial note",
    updatedAt: 1700000000000,
  });

  const split = taskCardRef({
    ...baseTool,
    name: "task_split",
    args: { parentId: "T-44", title: "Write E2E" },
    output: `{"key":"T-45","title":"Write E2E","status":"in_progress"}`,
  });

  expect(split).toBeUndefined();

  const updated = taskCardRef({
    ...baseTool,
    name: "task_update",
    args: { id: "T-44", status: "in_review", result: "Opened PR #284" },
    output: JSON.stringify({
      key: "T-44",
      status: "in_review",
      acceptanceResult: "Opened PR #284",
    }),
  });

  expect(updated).toMatchObject({
    key: "T-44",
    status: "in_review",
    acceptanceResult: "Opened PR #284",
  });
});

test("taskCardRef ignores non-status task_update, non-done calls, CLI impersonation, and other tools", () => {
  const output = JSON.stringify({ key: "T-44", title: "Renamed", status: "in_progress" });

  // Rename or session-only task_update without status does not trigger
  expect(
    taskCardRef({ ...baseTool, name: "task_update", args: { id: "T-44", title: "Renamed" }, output }),
  ).toBeUndefined();
  expect(
    taskCardRef({ ...baseTool, name: "task_update", args: { id: "T-44", session: "1088" }, output }),
  ).toBeUndefined();

  // Running or failed calls do not trigger
  expect(taskCardRef({ ...baseTool, status: "running", output })).toBeUndefined();
  expect(taskCardRef({ ...baseTool, status: "error", output })).toBeUndefined();

  // CLI tool impersonating a Dex tool name does not trigger
  expect(taskCardRef({ ...baseTool, cliKind: "other", output })).toBeUndefined();

  // Unrelated Dex tools do not trigger
  expect(taskCardRef({ ...baseTool, name: "task_read", output })).toBeUndefined();
  expect(taskCardRef({ ...baseTool, name: "task_post", output })).toBeUndefined();

  // Invalid JSON or missing key
  expect(taskCardRef({ ...baseTool, output: "not json" })).toBeUndefined();
  expect(taskCardRef({ ...baseTool, output: JSON.stringify({ title: "Missing key" }) })).toBeUndefined();
});

test("taskCardRef reads a task created through a codemode result", () => {
  const wrapped: ToolItem = {
    ...baseTool,
    name: "codemode",
    args: { code: 'return await tools.task_new({ title: "Wrapped task" });' },
    output: JSON.stringify({
      result: { id: "task-9", key: "T-99", title: "Wrapped task", status: "ready" },
    }),
  };

  expect(taskCardRef(wrapped)).toMatchObject({ key: "T-99", id: "task-9", title: "Wrapped task" });
  expect(
    taskCardRef({ ...wrapped, output: JSON.stringify({ result: { title: "No key" } }) }),
  ).toBeUndefined();
  expect(taskCardRef({ ...wrapped, status: "error" })).toBeUndefined();
});

test("extractTaskCards deduplicates same key in first-appearance order with latest snapshot", () => {
  const cards = extractTaskCards([
    {
      ...baseTool,
      id: "1",
      name: "task_new",
      args: { title: "First task", note: "Initial brief" },
      output: JSON.stringify({ key: "T-44", title: "First task", status: "ready", assigneeBotId: "coder" }),
    },
    {
      ...baseTool,
      id: "2",
      name: "task_new",
      args: { title: "Second task" },
      output: JSON.stringify({ key: "T-45", title: "Second task", status: "ready" }),
    },
    {
      ...baseTool,
      id: "3",
      name: "task_update",
      args: { id: "T-44", status: "in_progress" },
      output: JSON.stringify({
        key: "T-44",
        title: "First task",
        status: "in_progress",
        responsibleSessionId: 1088,
        workState: "working",
      }),
    },
  ]);

  expect(cards.map((c) => c.key)).toEqual(["T-44", "T-45"]);
  expect(cards[0]).toMatchObject({
    key: "T-44",
    status: "in_progress",
    assigneeBotId: "coder",
    responsibleSessionId: 1088,
    workState: "working",
    note: "Initial brief",
  });
});

test("extractPrLink prefers GitHub PR URL and falls back to PR #NNN mention", () => {
  expect(extractPrLink("Opened https://github.com/vaayne/dex/pull/284 and mentioned PR #100")).toEqual({
    label: "PR #284",
    url: "https://github.com/vaayne/dex/pull/284",
  });

  expect(extractPrLink("See [PR](https://github.com/vaayne/dex/pull/42).")).toEqual({
    label: "PR #42",
    url: "https://github.com/vaayne/dex/pull/42",
  });

  expect(extractPrLink("Tests passing on PR #309")).toEqual({
    label: "PR #309",
  });

  expect(extractPrLink("No pull request here")).toBeUndefined();
});

test("summarizeTask respects priority and extracts PR chip", () => {
  const baseSummary: TaskSummary = {
    id: "task-1",
    key: "T-44",
    number: 44,
    title: "Live Task Card",
    status: "in_progress",
    ownerBotId: "coder",
    assigneeBotId: "coder",
    revision: 1,
    blocked: false,
    blockerCount: 0,
    createdAt: 1,
    updatedAt: 2,
    goal: "Render live task card in chat",
    acceptanceResult: "Ready in https://github.com/vaayne/dex/pull/284",
    workState: "working",
  };

  const latestEntry: TaskEntry = {
    id: 10,
    seq: 5,
    kind: "update",
    actorKind: "bot",
    actorBotId: "coder",
    trust: "agent",
    content: "E2E passed for PR #284",
    createdAt: 3,
  };

  // 1. Latest entry wins
  expect(summarizeTask(baseSummary, { key: "T-44" }, latestEntry)).toEqual({
    text: "E2E passed for PR #284",
    pr: { label: "PR #284" },
  });

  // 2. Blocked / attention reason wins over acceptanceResult/goal
  expect(
    summarizeTask({ ...baseSummary, blocked: true, attentionReason: "waiting_on_input" }, { key: "T-44" }),
  ).toEqual({
    text: "Blocked · waiting on input",
    pr: { label: "PR #284", url: "https://github.com/vaayne/dex/pull/284" },
  });

  // 3. Acceptance result wins over goal
  expect(summarizeTask(baseSummary, { key: "T-44" })).toEqual({
    text: "Ready in https://github.com/vaayne/dex/pull/284",
    pr: { label: "PR #284", url: "https://github.com/vaayne/dex/pull/284" },
  });

  // 4. Goal wins over ref note
  expect(
    summarizeTask({ ...baseSummary, acceptanceResult: undefined }, { key: "T-44", note: "Fallback note" }),
  ).toEqual({
    text: "Render live task card in chat",
  });

  // 5. Ref note wins over status fallback
  expect(summarizeTask(undefined, { key: "T-44", status: "ready", note: "Tracked on request" })).toEqual({
    text: "Tracked on request",
  });

  // 6. Status / workState fallback
  expect(summarizeTask(undefined, { key: "T-44", status: "ready" })).toEqual({
    text: "Ready to start",
  });
  expect(
    summarizeTask(
      { ...baseSummary, goal: undefined, acceptanceResult: undefined, workState: "working" },
      { key: "T-44" },
    ),
  ).toEqual({
    text: "Running",
  });
});
