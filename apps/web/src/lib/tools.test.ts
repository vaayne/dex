import { expect, test } from "vite-plus/test";
import type { TaskEntry, ToolItem } from "../api/generated/types.gen";
import {
  bundleTitle,
  describeTool,
  isParentReport,
  stepSummary,
  toolCategory,
  toolDisplayName,
  toolKind,
  taskDeliverables,
  versionRef,
} from "./tools";

const base: ToolItem = { kind: "tool", id: "t", name: "read", args: {}, output: "Output", status: "done" };

test.each([
  ["bash", "execute"],
  ["read", "read"],
  ["memory_read", "read"],
  ["skill_read", "read"],
  ["edit", "edit"],
  ["memory_edit", "edit"],
  ["skill_edit", "edit"],
  ["write", "write"],
  ["memory_write", "write"],
  ["skill_write", "write"],
  ["grep", "search"],
  ["find", "list"],
  ["ls", "list"],
  ["search_web", "web_search"],
  ["web_search", "web_search"],
  ["memory_search", "search"],
  ["delete", "delete"],
  ["move", "move"],
  ["fetch", "fetch"],
  ["plan", "plan"],
  ["think", "think"],
  ["custom_tool", "custom_tool"],
])("gives %s the same kind (%s) for native and CLI calls", (name, kind) => {
  expect(toolKind({ ...base, name })).toBe(kind);
  expect(toolKind({ ...base, name: `ACP: ${name}`, args: { kind: "other" } })).toBe(kind);
});

test("only ACP records honor known explicit display kinds; real native actions take precedence", () => {
  expect(toolKind({ ...base, name: "read", args: { kind: "edit" } })).toBe("read");
  expect(toolKind({ ...base, id: "acp:42", name: "Apply patch", args: { kind: "edit" } })).toBe("edit");
  expect(toolKind({ ...base, name: "ACP: bash", args: { kind: " " } })).toBe("execute");
  expect(toolKind({ ...base, name: "ACP: bash", args: { kind: "plugin" } })).toBe("execute");
  const post = { ...base, id: "acp:native", name: "task_post", args: { kind: "artifact", id: "T-12" } };
  expect(toolKind(post)).toBe("task_post");
  expect(describeTool(post)).toMatchObject({ verb: "Posted to Task", target: "T-12" });
  expect(describeTool({ ...post, name: "ACP: task_post" })).toMatchObject({ verb: "Task post" });
});

test("an ACP name cannot impersonate a native-only action", () => {
  const tool: ToolItem = { ...base, id: "acp:1:fake", name: "ask_user", status: "done" };

  expect(describeTool(tool)).toMatchObject({ verb: "Ask user", statusInVerb: false });
  expect(toolCategory(tool)).toBe("tool");
  expect(isParentReport({ ...tool, name: "session_report" })).toBe(false);
  expect(describeTool({ ...tool, id: "t1" }).verb).toBe("Asked user");
  expect(describeTool({ ...tool, name: "task_read" }).verb).toBe("Read Task");
});

test("native and CLI actions display the same location or query", () => {
  const args = { path: "/project/notes.txt", line: 17 };

  expect(describeTool({ ...base, args })).toMatchObject({
    verb: "Read",
    target: "notes.txt:17",
    title: "/project/notes.txt:17",
  });
  expect(describeTool({ ...base, name: "ACP: Inspect notes", args: { ...args, kind: "read" } })).toEqual(
    describeTool({ ...base, args }),
  );
  expect(describeTool({ ...base, name: "grep", args: { pattern: "notes" } })).toMatchObject({
    verb: "Searched",
    target: "for notes",
  });
  expect(describeTool({ ...base, name: "ACP: Fetch release notes", args: { kind: "fetch" } })).toMatchObject({
    verb: "Fetched",
    target: "release notes",
  });
});

test("clean names are for display only and unknown actions never expose raw arguments", () => {
  const tool = { ...base, name: "ACP: session_report", args: { internal: "private", id: "target" } };

  expect(toolDisplayName(tool)).toBe("session_report");
  expect(tool.name).toBe("ACP: session_report");
  expect(isParentReport(tool)).toBe(false);
  expect(isParentReport({ ...tool, name: "session_report" })).toBe(true);
  expect(describeTool(tool)).toMatchObject({ verb: "Session report", target: "target" });
  expect(describeTool({ ...tool, args: { internal: "private" } })).toMatchObject({
    verb: "Session report",
    target: "",
  });
  expect(
    describeTool({ ...tool, name: "ACP: notify_user", args: { content: "Not a Dex notification" } }),
  ).toMatchObject({ verb: "Notify user", target: "" });
});

test("reads and searches share a category, but shell commands and file mutations do not", () => {
  expect(toolCategory({ ...base, name: "skill_read" })).toBe("exploration");
  expect(toolCategory({ ...base, name: "ACP: Find notes", args: { kind: "search" } })).toBe("exploration");
  expect(toolCategory({ ...base, name: "memory_write" })).toBe("write");
  const shell = { ...base, name: "bash", args: { command: "grep 'ACP: ' /data/memory | head" } };

  expect(toolCategory(shell)).toBe("execute");
  expect(describeTool(shell, "/data/memory")).toMatchObject({ verb: "Ran", target: shell.args.command });
});

test("shell exploration changes the presentation, not the true kind or the failure label", () => {
  const read = { ...base, name: "bash", args: { command: "cat -n /repo/demo/SKILL.md" } };

  const search = {
    ...base,
    name: "bash",
    status: "running" as const,
    args: { command: "rg -n 'next item' /repo/src" },
  };

  const list = { ...base, name: "find", args: { pattern: "*.ts", path: "/project/web" } };
  const failed: ToolItem = { ...read, status: "error" };
  const web = { ...base, name: "web_search", args: { query: "private query" } };

  expect(toolKind(read)).toBe("execute");
  expect(toolCategory({ ...web, name: "ACP: web_search", args: { ...web.args, kind: "search" } })).toBe(
    "web_search",
  );
  expect(describeTool(read)).toMatchObject({ verb: "Read", target: "demo/SKILL.md", icon: "skill" });
  expect(describeTool(search)).toMatchObject({
    verb: "Searching",
    target: "for next item in src",
    icon: "search",
    statusInVerb: true,
  });
  expect(describeTool(list)).toMatchObject({ verb: "Listed", target: "matching *.ts in web", icon: "list" });
  expect(describeTool(failed)).toMatchObject({ verb: "Failed to run", target: read.args.command });
  expect(stepSummary([read, search, list, failed, web]).text).toBe(
    "Explored 1 file, 1 search, 1 list, ran 1 command, searched web 1 time · 1 failed",
  );
});

test.each([
  ["memory_source_read", { messageId: "m17" }, "Read memory source", "m17"],
  ["skill_import", { path: "/repo/review" }, "Imported skill", "review"],
  ["automation_report", { outcome: "unchanged" }, "Reported Automation outcome", "unchanged"],
  ["bot_get", { bot: "owner" }, "Read Bot", "owner"],
  ["task_split", { title: "Break down work", parentId: "T-37" }, "Split Task", "Break down work"],
  ["task_split", { parentId: "T-37" }, "Split Task", "T-37"],
  [
    "channel_request_change",
    { operation: "disconnect", bot: "owner" },
    "Requested channel change",
    "disconnect",
  ],
  ["ask_user", { question: "Which one?" }, "Asked user", "Which one?"],
])("uses the registered arguments of %s", (name, args, verb, target) => {
  expect(describeTool({ ...base, name, args })).toMatchObject({ verb, target });
});

test("MCP actions have a prominent name and secondary server without guessed tense", () => {
  const mcp = { ...base, name: "ACP: mcp__team_docs__search_pages", args: { kind: "read", query: "notes" } };

  expect(describeTool(mcp)).toMatchObject({
    verb: "Search pages",
    target: "notes · team_docs",
    icon: "mcp",
    primary: true,
  });
  expect(describeTool({ ...mcp, status: "error" })).toMatchObject({
    verb: "Failed Search pages",
    statusInVerb: true,
  });
  expect(describeTool({ ...base, name: "plugin_sync_data" }).verb).toBe("Plugin sync data");
});

test("exploration counts unique files, pathless reads, and searches without showing their values", () => {
  const read = { ...base, args: { path: "/private/file" } };
  const search = { ...base, name: "memory_search", args: { query: "private query" } };
  const steps: ToolItem[] = [read, { ...read, args: { ...read.args, line: 4 } }, base, search];

  expect(bundleTitle("exploration", steps)).toEqual({
    active: false,
    text: "Explored 1 file, 1 read, 1 search",
  });
  expect(bundleTitle("exploration", [base, { ...base, status: "running" }])).toEqual({
    active: true,
    text: "Exploring 2 reads",
  });
  expect(bundleTitle("exploration", [search, search])).toEqual({
    active: false,
    text: "Explored 2 searches",
  });
});

test("a homogeneous command bundle shows progress while one of its tools runs", () => {
  const bash = { ...base, name: "bash", args: { command: "private command" } };

  expect(bundleTitle("execute", [bash, { ...bash, status: "running" }, bash])).toEqual({
    active: true,
    text: "Running 3 commands",
  });
  expect(bundleTitle("execute", [bash, bash])).toEqual({ active: false, text: "Ran 2 commands" });
});

test("a closed summary counts fixed categories in first-use order and counts failed changes neutrally", () => {
  const read = { ...base, args: { path: "/private/file" } };
  const edit = { ...base, name: "ACP: Private edit", args: { kind: "edit", path: "/private/file" } };
  const bash = { ...base, name: "bash", args: { command: "private command" } };
  const process = { ...base, name: "process_start", args: { label: "private label" } };

  const failed = ["edit", "write", "delete", "move"].map((name, i): ToolItem => ({
    ...base,
    id: `failed-${i}`,
    name,
    status: "error",
  }));

  expect(
    stepSummary([
      { kind: "thinking", id: "empty", text: " " },
      read,
      edit,
      bash,
      read,
      process,
      { ...base, name: "grep", args: { query: "private query" } },
      ...failed,
      process,
      bash,
      edit,
    ]),
  ).toEqual({
    text: "Explored 1 file, 1 search, edited 2 files, ran 2 commands, started 2 processes, ran 4 tools · 4 failed",
    failedId: "failed-0",
  });
});

const artifactId = "0198a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b";
const versionUrl = `/api/artifacts/${artifactId}/versions/3`;

test("versionRef reads a published Version from artifact_publish", () => {
  const output = JSON.stringify({ id: artifactId, version: 3, name: "Report", size: 9, url: versionUrl });

  expect(versionRef({ ...base, name: "artifact_publish", output })).toEqual({
    id: artifactId,
    version: 3,
    url: versionUrl,
    name: "Report",
  });
  // ACP may wrap the JSON in a fence.
  expect(
    versionRef({ ...base, name: "artifact_publish", id: "acp:1", output: "```json\n" + output + "\n```" })
      ?.url,
  ).toBe(versionUrl);
});

test("versionRef reads the artifact of a native notify_user call", () => {
  const output = `Queued via Outbox: ${JSON.stringify({ id: 1, artifact: { id: artifactId, version: 3, url: versionUrl } })}`;
  const tool = { ...base, name: "notify_user", args: { path: "out/report.pdf" }, output };

  expect(versionRef(tool)).toEqual({ id: artifactId, version: 3, url: versionUrl, name: "report.pdf" });
  expect(versionRef({ ...tool, id: "acp:1" })).toBeUndefined();
  expect(versionRef({ ...tool, output: 'Queued via Outbox: {"id":1}' })).toBeUndefined();
});

test.each([
  ["malformed output", "not json {"],
  [
    "a foreign URL",
    JSON.stringify({ name: "x", url: "https://example.com/api/artifacts/" + artifactId + "/versions/1" }),
  ],
  ["a legacy URL", JSON.stringify({ name: "x", url: "/api/bots/default/artifacts/x.txt" })],
])("versionRef ignores %s", (_, output) => {
  expect(versionRef({ ...base, name: "artifact_publish", output })).toBeUndefined();
});

test("versionRef ignores a call that is not done", () => {
  const output = JSON.stringify({ name: "x", url: versionUrl });

  expect(versionRef({ ...base, name: "artifact_publish", output, status: "error" })).toBeUndefined();
});

const otherId = "0198a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5c";

const entry = (seq: number, kind: TaskEntry["kind"], content: string): TaskEntry => ({
  id: seq,
  seq,
  kind,
  tag: "",
  actorKind: "bot",
  actorBotId: "default",
  trust: "agent",
  content,
  createdAt: seq,
});

test("taskDeliverables is empty without artifact entries", () => {
  expect(taskDeliverables([])).toEqual([]);
  expect(taskDeliverables([entry(1, "note", versionUrl)])).toEqual([]);
});

test("taskDeliverables keeps the highest Version of one Artifact", () => {
  const entries = [
    entry(1, "artifact", `/api/artifacts/${artifactId}/versions/2`),
    entry(2, "artifact", `/api/artifacts/${artifactId}/versions/10`),
    entry(3, "artifact", `/api/artifacts/${artifactId}/versions/3`),
  ];

  expect(taskDeliverables(entries)).toEqual([
    { id: artifactId, version: 10, url: `/api/artifacts/${artifactId}/versions/10`, name: "Artifact" },
  ]);
});

test("taskDeliverables lists the Artifact of the newest entry first", () => {
  const entries = [
    entry(1, "artifact", versionUrl),
    entry(2, "artifact", `Done: /api/artifacts/${otherId}/versions/1`),
  ];

  expect(taskDeliverables(entries).map((item) => item.id)).toEqual([otherId, artifactId]);
});

test("taskDeliverables reads the Markdown link form", () => {
  const found = taskDeliverables([entry(1, "artifact", `[report](/api/artifacts/${artifactId}/versions/2)`)]);

  expect(found.map((item) => [item.id, item.version])).toEqual([[artifactId, 2]]);
});

test("taskDeliverables ignores foreign and legacy URLs", () => {
  const content = `https://example.com${versionUrl} /api/bots/default/artifacts/x.txt`;

  expect(taskDeliverables([entry(1, "artifact", content)])).toEqual([]);
});
