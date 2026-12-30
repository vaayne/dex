import { expect, test } from "vite-plus/test";
import type { Item, TaskEntry, ToolItem } from "../api/generated/types.gen";
import {
  blocks,
  describeTool,
  exploreSummary,
  foldTurns,
  groupActiveTurn,
  groupExploreRuns,
  isEditTool,
  isParentReport,
  stepSummary,
  toolCategory,
  toolExitCode,
  toolKind,
  toolRunnerId,
  toolRetryMatches,
  taskDeliverables,
  versionRef,
  wrappedToolNames,
} from "./tools";

const base: ToolItem = { kind: "tool", id: "t", name: "read", args: {}, output: "Output", status: "done" };

test.each([
  ["bash", "execute"],
  ["runner_bash", "execute"],
  ["read", "read"],
  ["memory_read", "read"],
  ["skill_read", "read"],
  ["runner_read", "read"],
  ["edit", "edit"],
  ["memory_edit", "edit"],
  ["skill_edit", "edit"],
  ["runner_edit", "edit"],
  ["write", "write"],
  ["memory_write", "write"],
  ["skill_write", "write"],
  ["runner_write", "write"],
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
  expect(toolKind({ ...base, name, cliKind: "other" })).toBe(kind);
});

test("only CLI tools use a known CLI kind; Dex tools use their name", () => {
  expect(toolKind({ ...base, name: "read", args: { kind: "edit" } })).toBe("read");
  expect(toolKind({ ...base, name: "Apply patch", cliKind: "edit" })).toBe("edit");
  expect(toolKind({ ...base, name: "bash", cliKind: "other" })).toBe("execute");
  // A CLI that calls a Dex tool sends the same item as a native call.
  const post = { ...base, id: "acp:1:post", name: "task_post", args: { kind: "artifact", id: "T-12" } };
  expect(toolKind(post)).toBe("task_post");
  expect(describeTool(post)).toMatchObject({ verb: "Posted to Task", target: "T-12" });
  expect(describeTool({ ...post, cliKind: "other" })).toMatchObject({ verb: "Task post" });
});

test("a CLI title cannot impersonate a Dex tool", () => {
  const tool: ToolItem = { ...base, name: "ask_user", cliKind: "other", status: "done" };

  expect(describeTool(tool)).toMatchObject({ verb: "Ask user", statusInVerb: false });
  expect(toolCategory(tool)).toBe("tool");
  expect(isParentReport({ ...tool, name: "session_report" })).toBe(false);
  expect(describeTool({ ...tool, cliKind: undefined }).verb).toBe("Asked user");
  expect(describeTool({ ...tool, name: "task_read", cliKind: undefined }).verb).toBe("Read Task");
});

test("native and CLI actions display the same location or query", () => {
  const args = { path: "/workdir/notes.txt", line: 17 };

  expect(describeTool({ ...base, args })).toMatchObject({
    verb: "Read",
    target: "notes.txt:17",
    title: "/workdir/notes.txt:17",
  });
  expect(describeTool({ ...base, name: "Inspect notes", cliKind: "read", args })).toEqual(
    describeTool({ ...base, args }),
  );
  expect(describeTool({ ...base, name: "grep", args: { pattern: "notes" } })).toMatchObject({
    verb: "Searched",
    target: "for notes",
  });
  expect(describeTool({ ...base, name: "Fetch release notes", cliKind: "fetch" })).toMatchObject({
    verb: "Fetched",
    target: "release notes",
  });
});

test("CLI titles are for display only and unknown actions never expose raw arguments", () => {
  const tool = {
    ...base,
    name: "session_report",
    cliKind: "other",
    args: { internal: "private", id: "target" },
  };

  expect(isParentReport(tool)).toBe(false);
  expect(isParentReport({ ...tool, cliKind: undefined })).toBe(true);
  expect(describeTool(tool)).toMatchObject({ verb: "Session report", target: "target" });
  expect(describeTool({ ...tool, args: { internal: "private" } })).toMatchObject({
    verb: "Session report",
    target: "",
  });
  expect(
    describeTool({ ...tool, name: "notify_user", args: { content: "Not a Dex notification" } }),
  ).toMatchObject({ verb: "Notify user", target: "" });
});

test("reads and searches share a category, but shell commands and file mutations do not", () => {
  expect(toolCategory({ ...base, name: "skill_read" })).toBe("exploration");
  expect(toolCategory({ ...base, name: "Find notes", cliKind: "search" })).toBe("exploration");
  expect(toolCategory({ ...base, name: "memory_write" })).toBe("write");
  const shell = { ...base, name: "bash", args: { command: "grep 'CLI: ' /data/memory | head" } };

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

  const list = { ...base, name: "find", args: { pattern: "*.ts", path: "/workdir/web" } };
  const failed: ToolItem = { ...read, status: "error" };
  const web = { ...base, name: "web_search", args: { query: "private query" } };

  expect(toolKind(read)).toBe("execute");
  expect(toolCategory({ ...web, cliKind: "search" })).toBe("web_search");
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
    "Exploring 1 file, 1 search, 1 list, ran 1 command, searched web 1 time · 1 failed",
  );
});

test.each([
  ["memory_source_read", { messageId: "m17" }, "Read memory source", "m17"],
  ["skill_import", { path: "/repo/review" }, "Imported skill", "review"],
  ["automation_report", { outcome: "unchanged" }, "Reported Automation outcome", "unchanged"],
  ["bot_get", { bot: "owner" }, "Read Bot", "owner"],
  [
    "channel_request_change",
    { operation: "disconnect", bot: "owner" },
    "Requested channel change",
    "disconnect",
  ],
  ["ask_user", { question: "Which one?" }, "Asked user", "Which one?"],
  ["tool_search", { query: "gmail" }, "Searched tools", "gmail"],
  ["codemode", { code: "return await tools.runner_list({});" }, "Ran code", "runner_list"],
])("uses the registered arguments of %s", (name, args, verb, target) => {
  expect(describeTool({ ...base, name, args })).toMatchObject({ verb, target });
});

test("runner_* tools reuse native file and command behavior and expose runnerId only for Dex calls", () => {
  const runnerId = "01a1fd71-fd87-707f-8611-e203e595c4ba";
  const read: ToolItem = { ...base, name: "runner_read", args: { runnerId, path: "/repo/main.go" } };
  const write: ToolItem = { ...base, name: "runner_write", args: { runnerId, path: "/repo/out.txt" } };
  const edit: ToolItem = { ...base, name: "runner_edit", args: { runnerId, path: "/repo/main.go" } };
  const bash: ToolItem = { ...base, name: "runner_bash", args: { runnerId, command: "go test ./..." } };

  expect(describeTool(read)).toMatchObject({ verb: "Read", target: "main.go", icon: "read", mono: true });
  expect(describeTool(write)).toMatchObject({ verb: "Wrote", target: "out.txt", icon: "write", mono: true });
  expect(describeTool(edit)).toMatchObject({ verb: "Edited", target: "main.go", icon: "edit", mono: true });
  expect(describeTool(bash)).toMatchObject({
    verb: "Ran",
    target: "go test ./...",
    icon: "execute",
    mono: true,
  });

  expect(isEditTool(edit)).toBe(true);
  expect(isEditTool(read)).toBe(false);
  expect(toolCategory(read)).toBe("exploration");
  expect(toolCategory(write)).toBe("write");
  expect(toolCategory(edit)).toBe("edit");
  expect(toolCategory(bash)).toBe("execute");
  expect(stepSummary([read, write, edit, bash]).text).toBe(
    "Explored 1 file, wrote 1 file, edited 1 file, ran 1 command",
  );

  for (const item of [read, write, edit, bash]) {
    expect(toolRunnerId(item)).toBe(runnerId);
    expect(toolRunnerId({ ...item, cliKind: "other" })).toBe("");
  }

  expect(toolRunnerId({ ...base, name: "bash", args: { runnerId, command: "pwd" } })).toBe("");
});

test("MCP actions have a prominent name and secondary server without guessed tense", () => {
  const mcp = { ...base, name: "mcp__team_docs__search_pages", cliKind: "read", args: { query: "notes" } };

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

  expect(stepSummary(steps)).toMatchObject({
    active: false,
    text: "Explored 1 file, 1 read, 1 search",
  });
  expect(stepSummary([base, { ...base, status: "running" }])).toMatchObject({
    active: true,
    text: "Exploring 2 reads",
  });
  expect(stepSummary([search, search])).toMatchObject({
    active: false,
    text: "Explored 2 searches",
  });
});

test("a closed summary counts fixed categories in first-use order and counts failed changes neutrally", () => {
  const read = { ...base, args: { path: "/private/file" } };
  const edit = { ...base, name: "Private edit", cliKind: "edit", args: { path: "/private/file" } };
  const bash = { ...base, name: "bash", args: { command: "private command" } };
  const process = { ...base, name: "monitor_create", args: { label: "private label" } };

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
    text: "Explored 1 file, 1 search, edited 2 files, ran 2 commands, started 2 monitors, ran 4 tools · 4 failed",
    failedId: "failed-0",
    active: false,
  });
});

const artifactId = "0198a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b";
const versionUrl = `/api/artifacts/${artifactId}/versions/3`;

test("wrappedToolNames reads direct and bracket codemode calls in order", () => {
  const tool: ToolItem = {
    ...base,
    name: "codemode",
    args: {
      code: 'const a = await tools.task_new({ title: "X" }); return await tools["session_new"]({ title: "Y" });',
    },
  };

  expect(wrappedToolNames(tool)).toEqual(["task_new", "session_new"]);
  expect(wrappedToolNames({ ...base, name: "task_new" })).toEqual([]);
  expect(wrappedToolNames({ ...tool, cliKind: "other" })).toEqual([]);
});

test("versionRef reads a Version published through a codemode result", () => {
  const inner = JSON.stringify({ id: artifactId, version: 3, name: "Report", url: versionUrl });

  const tool: ToolItem = {
    ...base,
    name: "codemode",
    args: { code: "return await tools.artifact_publish({ path: 'report.md' });" },
    output: `{"result":${inner}}`,
  };

  expect(versionRef(tool)).toEqual({ id: artifactId, version: 3, url: versionUrl, name: "Report" });
  expect(versionRef({ ...tool, args: { code: "return await tools.runner_list({});" } })).toBeUndefined();
});

test("versionRef reads a published Version from artifact_publish", () => {
  const output = JSON.stringify({ id: artifactId, version: 3, name: "Report", size: 9, url: versionUrl });

  expect(versionRef({ ...base, name: "artifact_publish", output })).toEqual({
    id: artifactId,
    version: 3,
    url: versionUrl,
    name: "Report",
  });
  // CLI may wrap the JSON in a fence.
  expect(
    versionRef({ ...base, name: "artifact_publish", id: "acp:1", output: "```json\n" + output + "\n```" })
      ?.url,
  ).toBe(versionUrl);
});

test("versionRef reads the artifact of a native notify_user call", () => {
  const output = `Queued via Outbox: ${JSON.stringify({ id: 1, artifact: { id: artifactId, version: 3, url: versionUrl, name: "report.pdf" } })}`;
  const tool = { ...base, name: "notify_user", args: { artifactId, version: 3 }, output };

  expect(versionRef(tool)).toEqual({ id: artifactId, version: 3, url: versionUrl, name: "report.pdf" });
  // A CLI calls notify_user through Dex. Only a CLI tool with that title has no Version.
  expect(versionRef({ ...tool, id: "acp:1" })?.url).toBe(versionUrl);
  expect(versionRef({ ...tool, cliKind: "other" })).toBeUndefined();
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

test("groupExploreRuns collapses consecutive non-error exploration runs of 2+ steps only", () => {
  const readA: ToolItem = { ...base, id: "r1", name: "read", args: { path: "/repo/a.ts" } };
  const search: ToolItem = { ...base, id: "s1", name: "grep", args: { query: "foo" } };

  const readErr: ToolItem = {
    ...base,
    id: "r-err",
    name: "read",
    status: "error",
    args: { path: "/repo/b.ts" },
  };

  const singleRead: ToolItem = { ...base, id: "r2", name: "read", args: { path: "/repo/c.ts" } };
  const cmd: ToolItem = { ...base, id: "c1", name: "bash", args: { command: "echo hi" } };

  const entries = groupExploreRuns([readA, search, readErr, singleRead, cmd]);

  expect(entries).toEqual([
    { kind: "explore", id: "r1", steps: [readA, search] },
    { kind: "step", step: readErr },
    { kind: "step", step: singleRead },
    { kind: "step", step: cmd },
  ]);
  expect(exploreSummary([readA, search])).toEqual({ title: "Explored 1 file, 1 search", running: false });
  expect(exploreSummary([readA, { ...search, status: "running" }])).toEqual({
    title: "Exploring 1 file, 1 search",
    running: true,
  });
});

test("foldTurns folds paginated turns without a leading user message and skips single-step turns", () => {
  const cmd1: ToolItem = { ...base, id: "c1", name: "bash", args: { command: "echo 1" } };
  const cmd2: ToolItem = { ...base, id: "c2", name: "bash", args: { command: "echo 2" } };
  const answer = { kind: "assistant" as const, id: "a1", text: "Done." };

  expect(foldTurns(blocks([cmd1, cmd2, answer])).map((b) => b.kind)).toEqual(["fold", "item"]);
  expect(foldTurns(blocks([cmd1, answer])).map((b) => b.kind)).toEqual(["steps", "item"]);
  expect(
    foldTurns(blocks([cmd1, cmd2, { kind: "assistant", id: "empty", text: "  " }]), true).map((b) => b.kind),
  ).toEqual(["steps", "item"]);
  expect(
    foldTurns(
      blocks([
        { kind: "user", id: "u1", text: "first" },
        cmd1,
        cmd2,
        { kind: "user", id: "u2", text: "steer" },
        answer,
      ]),
      false,
    ).map((b) => b.kind),
  ).toEqual(["item", "fold", "item", "item"]);
});

test("foldTurns does not fold the running turn when only a queued user message follows", () => {
  const cmd1: ToolItem = { ...base, id: "c1", name: "bash", args: { command: "echo 1" } };
  const cmd2: ToolItem = { ...base, id: "c2", name: "bash", args: { command: "echo 2" } };

  expect(
    foldTurns(
      blocks([
        { kind: "user", id: "u1", text: "go" },
        cmd1,
        cmd2,
        { kind: "thinking", id: "k1", text: "Still working..." },
        { kind: "user", id: "q1", text: "follow up", queued: true },
      ]),
      true,
    ).map((b) => b.kind),
  ).toEqual(["item", "steps", "item"]);
});

test("CLI shell summaries take priority while the command remains available", () => {
  const cmd = {
    ...base,
    name: "run_command",
    args: { CommandLine: "npm test", toolSummary: "Check tests", description: "Run tests" },
  };

  expect(describeTool({ ...cmd, status: "running" })).toMatchObject({
    verb: "Running",
    target: "Check tests",
    title: "Check tests\nnpm test",
    mono: false,
  });
  expect(describeTool(cmd).verb).toBe("Ran");
  expect(describeTool({ ...cmd, status: "error" }).verb).toBe("Failed to run");
  expect(describeTool({ ...cmd, args: { ...cmd.args, toolSummary: "" } })).toMatchObject({
    target: "npm test",
    title: "Run tests\nnpm test",
    mono: true,
  });
});

test("CLI file actions show the filename and can join shell exploration", () => {
  const read = { ...base, name: "read_file", args: { Path: "/workdir/notes.txt" } };
  const edit = { ...read, name: "edit_file" };
  const write = { ...read, name: "write_file" };
  const command = { ...base, name: "run_command", args: { CommandLine: "cat /workdir/other.txt" } };

  expect(describeTool(read)).toMatchObject({
    verb: "Read",
    target: "notes.txt",
    title: "/workdir/notes.txt",
  });
  expect(describeTool(edit)).toMatchObject({ verb: "Edited", target: "notes.txt" });
  expect(describeTool(write)).toMatchObject({ verb: "Wrote", target: "notes.txt" });
  expect(isEditTool(edit)).toBe(true);
  expect(isEditTool({ ...edit, cliKind: "edit" })).toBe(true);
  expect(describeTool(command)).toMatchObject({ verb: "Read", target: "other.txt" });
  expect(exploreSummary([read, command]).title).toBe("Explored 2 files");
  expect(groupExploreRuns([read, command])).toHaveLength(1);
});

test("MCP wrappers use inner labels and preserve the original kind for details and cards", () => {
  const mcp = { ...base, name: "call_mcp_tool", cliKind: "other" };

  for (const args of [
    { ToolName: "call_tool", Arguments: { name: "task_read", id: "T-137" } },
    {
      toolName: "call_tool",
      serverName: "DEX",
      arguments: { name: "task_read", arguments: { id: "T-137" } },
    },
    { ToolName: "task_read", ServerName: "dex", Arguments: { id: "T-137" } },
  ]) {
    const call = { ...mcp, args };

    expect(describeTool(call)).toMatchObject({ verb: "Read Task", target: "T-137" });
    expect(toolKind(call)).toBe("call_mcp_tool");
  }

  const notes = { ...mcp, args: { ToolName: "task_read", ServerName: "notes", Arguments: { id: "T-137" } } };

  expect(describeTool(notes)).toMatchObject({
    verb: "Task read",
    target: "T-137 · notes",
    icon: "mcp",
    primary: true,
  });
  expect(describeTool({ ...notes, status: "error" }).verb).toBe("Failed Task read");
  expect(describeTool(mcp).verb).toBe("Call mcp tool");
  expect(describeTool({ ...mcp, args: { ToolName: "lookup", Arguments: ["x"] } })).toMatchObject({
    verb: "Lookup",
    target: "",
    icon: "mcp",
  });
  expect(isParentReport({ ...mcp, args: { ToolName: "session_report" } })).toBe(false);
  expect(
    versionRef({
      ...mcp,
      args: { ToolName: "artifact_publish" },
      output: JSON.stringify({ url: versionUrl }),
    }),
  ).toBeUndefined();

  const read = { ...mcp, args: { ToolName: "runner_read", Arguments: { Path: "/repo/file.ts" } } };

  expect(describeTool(read)).toMatchObject({ verb: "Read", target: "file.ts" });
  expect(toolCategory(read)).toBe("exploration");
  expect(toolCategory({ ...read, args: { ...read.args, ServerName: "notes" } })).toBe("tool");
  expect(exploreSummary([read, { ...base, args: { path: "/repo/file.ts" } }]).title).toBe("Explored 1 file");
});

test("tool exit codes require explicit output from a finished command", () => {
  const command = { ...base, name: "run_command" };

  expect(toolExitCode({ ...command, output: "Process exited with code 0" })).toBe(0);
  expect(toolExitCode({ ...command, status: "error", output: "EXIT CODE: 17" })).toBe(17);
  expect(toolExitCode({ ...command, status: "error", output: "exit status 2" })).toBe(2);
  expect(toolExitCode({ ...command, status: "error", output: "failure" })).toBeUndefined();
  expect(toolExitCode({ ...command, status: "running", output: "exit code: 1" })).toBeUndefined();
  expect(toolExitCode({ ...base, output: "exit code: 1" })).toBeUndefined();
});

test("a turn after a context boundary keeps the process key when the reply starts", () => {
  const turn: Item[] = [
    { kind: "boundary", id: "compact", boundary: "compaction" },
    { ...base, id: "first" },
    { ...base, id: "second" },
  ];

  const active = groupActiveTurn(foldTurns(blocks(turn), true), true);
  const completed = foldTurns(blocks([...turn, { kind: "assistant", id: "reply", text: "Done." }]), true);

  expect(active).toMatchObject([
    { kind: "item", item: turn[0] },
    { kind: "process", key: "fold-first" },
  ]);
  expect(completed).toMatchObject([
    { kind: "item", item: turn[0] },
    { kind: "fold", key: "fold-first" },
    { kind: "item", item: { id: "reply" } },
  ]);
});

test("progress text separates single-step cards and keeps their keys after the turn ends", () => {
  const request: Item = { kind: "user", id: "u", text: "Check the build" };
  const progress: Item = { kind: "assistant", id: "progress", text: "Checking..." };
  const next = { ...base, id: "next", status: "running" as const };
  const done = { ...next, status: "done" as const };
  const answer: Item = { kind: "assistant", id: "answer", text: "Build passed." };

  const grouped = (items: Item[], running = true) =>
    groupActiveTurn(foldTurns(blocks(items), running), running);

  expect(grouped([request, base])).toMatchObject([{ kind: "item" }, { kind: "process", key: "fold-u" }]);
  expect(grouped([request, base, progress])).toMatchObject([
    { kind: "item" },
    { kind: "fold", key: "fold-u", steps: [base] },
    { kind: "item", item: progress },
  ]);

  const phases = [
    { kind: "item" },
    { kind: "fold", key: "fold-u", steps: [base], withoutAnswer: false },
    { kind: "item", item: progress },
  ];

  expect(grouped([request, base, progress, next])).toMatchObject([
    ...phases,
    { kind: "process", key: "fold-next", steps: [next] },
  ]);

  for (const running of [true, false]) {
    expect(grouped([request, base, progress, done, answer], running)).toMatchObject([
      ...phases,
      { kind: "fold", key: "fold-next", steps: [done], withoutAnswer: false },
      { kind: "item", item: answer },
    ]);
  }

  expect(grouped([request, base, progress, done], false)).toMatchObject([
    ...phases,
    { kind: "fold", key: "fold-next", steps: [done], withoutAnswer: true },
  ]);
  expect(grouped([request, base, progress], false).map(({ kind }) => kind)).toEqual([
    "item",
    "steps",
    "item",
  ]);
});

test("blank assistant messages do not split work around progress text", () => {
  const next = { ...base, id: "next" };
  const last = { ...base, id: "last" };
  const blank: Item = { kind: "assistant", id: "blank", text: " \n " };
  const progress: Item = { kind: "assistant", id: "progress", text: "Verifying..." };

  expect(foldTurns(blocks([base, blank, next, progress, last]))).toMatchObject([
    { kind: "fold", key: "fold-t", steps: [base, next] },
    { kind: "item", item: progress },
    { kind: "fold", key: "fold-last", steps: [last] },
  ]);
});

test("recovery requires the same Runner and the same tool target", () => {
  const failed = { ...base, status: "error" as const };

  const remote = { ...failed, name: "runner_bash", args: { command: "npm test", runnerId: "netcup" } };

  expect(
    toolRetryMatches(remote, { ...remote, status: "done", args: { ...remote.args, runnerId: "local" } }),
  ).toBe(false);
  expect(toolRetryMatches(remote, { ...remote, status: "done" })).toBe(true);
  expect(
    toolRetryMatches({ ...failed, args: { path: "one", id: "T-1" } }, { ...base, args: { id: "T-1" } }),
  ).toBe(false);
});

test("MCP retries match the same parameters regardless of object key order", () => {
  const call = (args: ToolItem["args"]): ToolItem => ({
    ...base,
    name: "call_mcp_tool",
    args: { ServerName: "notes", ToolName: "get_message", Arguments: args },
  });

  const original = {
    ...call({ messageId: "m1", fields: { body: true, subject: true } }),
    status: "error" as const,
  };

  expect(toolRetryMatches(original, call({ messageId: "m2", fields: { body: true, subject: true } }))).toBe(
    false,
  );
  expect(
    toolRetryMatches(original, call({ fields: { subject: true, body: true }, messageId: "m1", cursor: "" })),
  ).toBe(true);

  const task = { ...base, name: "task_read", args: { id: "T-1" } };

  expect(toolRetryMatches({ ...task, status: "error" }, task)).toBe(true);
});

test.each(["call_mcp_tool", "mcp__filesystem__search_files", "grep", "find"])(
  "%s retries require the same pattern in the same directory",
  (name) => {
    const call = (pattern: string): ToolItem => {
      const args = { path: "/workspace", pattern };

      return {
        ...base,
        name,
        args:
          name === "call_mcp_tool"
            ? { ServerName: "filesystem", ToolName: "search_files", Arguments: args }
            : args,
      };
    };

    const failed = { ...call("*.log"), status: "error" as const };

    expect(toolRetryMatches(failed, call("*.md"))).toBe(false);
    expect(toolRetryMatches(failed, call("*.log"))).toBe(true);
  },
);

test("edit_file retries can change the target text in the same file", () => {
  const edit = { ...base, name: "edit_file", args: { Path: "/workspace/file.ts", Target: "new target" } };
  const failed = { ...edit, status: "error" as const, args: { ...edit.args, Target: "old target" } };

  expect(toolRetryMatches(failed, edit)).toBe(true);
});

test("only the last standalone exit line can describe the tool result", () => {
  const command = { ...base, name: "run_command" };

  expect(
    toolExitCode({
      ...command,
      status: "error",
      output: "Child check exit code: 0\nCommand exited with code 1",
    }),
  ).toBe(1);
  expect(toolExitCode({ ...command, status: "error", output: "exit code: 2\nexit code: 3" })).toBe(3);
  expect(toolExitCode({ ...command, status: "error", output: "Child check exit code: 0" })).toBeUndefined();
  expect(toolExitCode({ ...command, status: "error", output: "exit code: 0" })).toBeUndefined();
  expect(toolExitCode({ ...command, output: "exit code: 1" })).toBeUndefined();
});

test("a CodeMode example or a replacement result cannot publish a Version", () => {
  const output = JSON.stringify({ url: versionUrl });

  for (const code of [
    "// tools.artifact_publish({})\nreturn {}",
    "return tools.artifact_publish({}).then(() => ({}))",
  ]) {
    expect(versionRef({ ...base, name: "codemode", args: { code }, output })).toBeUndefined();
  }
});

test("CodeMode can return the queued attachment as a JSON string", () => {
  const output = JSON.stringify(`Queued via Outbox: ${JSON.stringify({ artifact: { url: versionUrl } })}`);

  expect(
    versionRef({ ...base, name: "codemode", args: { code: "return tools.notify_user({})" }, output })?.url,
  ).toBe(versionUrl);
});
