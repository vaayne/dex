import { createElement, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { createRootRoute, createRouter, createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import { expect, test } from "vite-plus/test";
import type { Session, Item, ToolItem } from "../../api/generated/types.gen";
import { listBotsOptions, listSessionsOptions } from "../../api/generated/@tanstack/react-query.gen";
import { threadCall, threadState } from "../../lib/threads";
import { describeTool } from "../../lib/tools";
import { ThreadContext } from "./thread";
import { Steps, Transcript } from "./transcript";

const bash = (id: string): ToolItem => ({
  kind: "tool",
  id,
  name: "bash",
  args: { command: `echo ${id}` },
  output: id,
  status: "done",
});

const sessionTool = (id: string, name: string, args: ToolItem["args"], output: string): ToolItem => ({
  kind: "tool",
  id,
  name,
  args,
  output,
  status: "done",
});

test("Task tools show their action and Task key in transcript steps", () => {
  for (const [name, verb] of [
    ["task_read", "Read Task"],
    ["task_post", "Posted to Task"],
    ["task_review", "Reviewed Task"],
  ]) {
    const tool = sessionTool("call", name, { id: "T-42" }, "{}");

    expect(describeTool(tool)).toMatchObject({ verb, target: "T-42" });
  }
});

const created = (id: string, child: number, title: string) =>
  sessionTool(
    id,
    "session_new",
    { title, message: "Do it" },
    JSON.stringify({
      id: String(child),
      title,
      botId: "default",
      bot: "Default",
      state: "running",
    }),
  );

const session = (id: number, title: string, busy: boolean): Session => ({
  id,
  channel: "web",
  main: false,
  runnerEditable: false,
  cwd: "",
  title,
  createdAt: 1,
  updatedAt: 2,
  busy,
  settings: {},
  parentId: 1,
});

function seeded(ids = ["default", "coder", "ops"]) {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });

  client.setQueryData(listBotsOptions().queryKey, {
    bots: ids.map((id) => ({
      id,
      name: id,
      provider: "",
      modelId: "",
      thinkingLevel: "off" as const,
      fallbackProvider: "",
      fallbackModelId: "",
      instructions: "",
      workdir: { runnerId: "", path: "" },
    })),
  });

  return client;
}

async function render(children: ReactNode, client = seeded()) {
  const router = createRouter({
    routeTree: createRootRoute({
      component: () =>
        createElement(
          QueryClientProvider,
          { client },
          createElement(
            ThreadContext.Provider,
            { value: { children: { 7: "running" }, connection: "ready" } },
            children,
          ),
        ),
    }),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });

  await router.load();

  return renderToStaticMarkup(createElement(RouterProvider, { router }));
}

test("user sees one card with native execution status and no copied child text", async () => {
  const html = await render(
    createElement(Steps, {
      steps: [bash("earliest"), bash("a"), bash("more"), created("s1", 7, "Check logs"), bash("b")],
      active: true,
    }),
  );

  expect(html).toContain("Thinking next step…");
  expect(html).toContain("4 steps");
  expect(html).not.toContain('data-tool="earliest"');
  expect(html).not.toContain('data-tool="a"');
  expect(html).not.toContain('data-tool="more"');
  expect(html.match(/Child session: Check logs/g)).toHaveLength(1);
  expect(html.indexOf("Child session")).toBeGreaterThan(html.indexOf("dex-process-collapse"));
  expect(html).toContain('data-state="running"');
  expect(html).not.toContain("First line");
  expect(html).not.toContain("Third line");
  // Without a panel, the card opens the child as a session page.
  expect(html).toContain('href="/b/default/s/7"');
  expect(html).not.toContain("echo b");
  expect(html).not.toContain("<pre");
});

test("a session created through codemode renders one child card, not raw result JSON", async () => {
  const wrapped: ToolItem = {
    kind: "tool",
    id: "wrap-1",
    name: "codemode",
    args: { code: 'return await tools.session_new({ title: "Wrapped child", message: "Do it" });' },
    output: JSON.stringify({
      result: { id: "7", title: "Wrapped child", botId: "default", bot: "Default", state: "running" },
    }),
    status: "done",
  };

  expect(threadCall(wrapped)).toMatchObject({ kind: "card", title: "Wrapped child" });
  expect(threadCall(wrapped)?.thread?.sessionId).toBe(7);

  const html = await render(createElement(Steps, { steps: [wrapped] }));

  expect(html).toContain("Child session: Wrapped child");
  expect(html).not.toContain("Ran code");
  expect(html).not.toContain('"botId"');
});

test("a CLI title cannot turn a tool action into a child session card", async () => {
  const native = created("native", 7, "Real child");
  const cli = { ...created("cli", 9, "Not a child"), name: "session_new", cliKind: "other" };
  const html = await render(createElement(Steps, { steps: [native, cli] }));

  expect(threadCall(native)?.kind).toBe("card");
  expect(threadCall(cli)).toBeUndefined();
  expect(html.match(/Child session:/g)).toHaveLength(1);
  expect(html).toContain("Child session: Real child");
  expect(html).toContain('data-tool="cli"');
  expect(html).toContain(">Session new</span>");
  expect(html).not.toContain("Not a child");
});

test("user sees the bot of a child in another bot, and one card for each fork", async () => {
  const other = sessionTool(
    "s2",
    "session_fork",
    { id: "7", message: "Branch" },
    JSON.stringify({ id: "9", title: "Branch", botId: "ops", bot: "Ops" }),
  );

  const html = await render(createElement(Steps, { steps: [created("s1", 7, "Check logs"), other] }));

  expect(html.match(/Child session:/g)).toHaveLength(2);
  expect(html).toContain("Ops");
  expect(html).toContain('href="/b/ops/s/9"');
  expect(html.match(/>Default</g) ?? []).toHaveLength(0);
});

test("user sees an existing child as a card at its first send", async () => {
  const send = sessionTool(
    "s3",
    "session_send",
    { id: "7", message: "More" },
    JSON.stringify({ id: "7", title: "Check logs", botId: "default" }),
  );

  const html = await render(createElement(Steps, { steps: [send] }));

  expect(html).toContain("Child session: Check logs");
  expect(html).not.toContain("Sent to");
  expect(html).toContain('href="/b/default/s/7"');
  expect(html).toMatch(/<a\b[^>]*href="\/b\/default\/s\/7"[^>]*>View session/);
});

test("user sees a failed dispatch label with its diagnostic closed and no thread", async () => {
  const failed = { ...created("s1", 7, "Check logs"), status: "error" as const, output: "no model" };

  const html = await render(createElement(Steps, { steps: [failed] }));

  expect(html).toContain("not started");
  expect(html).toContain('aria-expanded="false"');
  expect(html).toContain('data-status="error"');
  expect(html).not.toContain("no model");
  expect(html).not.toContain("<a ");
});

test("user sees a failed result as one line and no line for a completed child", async () => {
  const client = seeded();

  client.setQueryData(listSessionsOptions({ path: { botId: "default" } }).queryKey, {
    sessions: [{ ...session(7, "Check logs", false), botId: "coder" }, session(8, "Build", false)],
  });

  const items: Item[] = [
    { kind: "session_result", id: "r1", title: "Check logs", childSessionId: 7 },
    { kind: "assistant", id: "a1", text: "Main reply" },
    {
      kind: "session_result",
      id: "r2",
      title: "Build",
      status: "failed",
      reason: "model down",
      childSessionId: 8,
    },
  ];

  const html = await render(
    createElement(Transcript, { sessionId: 1, items, running: false, retry: () => {}, canRetry: false }),
    client,
  );

  expect(html).not.toContain("Check logs</span> completed");
  expect(html).toContain("Build</span> failed");
  expect(html).not.toContain("model down");
  expect(html.match(/View session/g)).toHaveLength(2);
  expect(html).toContain('href="/b/coder/s/7"');
  expect(html).toContain('href="/b/default/s/8"');
  expect(html).not.toContain("<details");
  expect(html).toContain("Main reply");
});

test("thread state is current state, and disconnect makes it unknown", () => {
  expect(threadState("running")).toBe("running");
  expect(threadState("waiting")).toBe("waiting");
  expect(threadState("idle")).toBe("idle");
  expect(threadState("running", false)).toBe("unavailable");
  expect(threadState()).toBe("unavailable");
});

test("user sees preparation before a child exists", async () => {
  const pending = { ...created("pending", 7, "Check logs"), status: "running" as const, output: "" };
  const preparation = await render(createElement(Steps, { steps: [pending] }));
  expect(preparation).toContain("Preparing delegation");
  expect(preparation).not.toContain("starting");
});

const terminalWake = {
  kind: "wake",
  id: "monitor:8ebf655c-36ab-4efe-9910-b21bb56a9952:1",
  title: "Monitor",
  status: "terminal check",
  at: 1000,
} as const;

test("user sees no empty timeline section for a successful terminal Monitor check", async () => {
  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: [terminalWake],
      running: false,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(html).toBe("");
});

test("user sees terminal Monitor output and notifications without the redundant wake heading", async () => {
  const items: Item[] = [
    terminalWake,
    { kind: "assistant", id: "answer", text: "The check finished." },
    { ...terminalWake, id: "monitor:trace:1", at: 2000 },
    bash("trace"),
    { ...terminalWake, id: "monitor:changed:1", status: "check changed", at: 3000 },
    { ...terminalWake, id: "monitor:failed:1", reason: "Check failed", at: 4000 },
    { ...terminalWake, id: "process:build:1", title: "Build", at: 5000 },
  ];

  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items,
      notifications: [{ id: "finished", text: "Monitor notification", at: 1500 }],
      running: false,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(html).toContain("The check finished.");
  expect(html).toContain('aria-label="Notification"');
  expect(html).toContain("Monitor notification");
  expect(html).toContain("Monitor · internal trace</summary>");
  expect(html).toContain("Monitor</span> · check changed");
  expect(html).toContain("Monitor</span> · terminal check");
  expect(html).not.toContain("Check failed");
  expect(html).toContain("Build</span> · terminal check");
  expect(html.indexOf("The check finished.")).toBeLessThan(html.indexOf("Monitor notification"));
  expect(html.indexOf("Monitor notification")).toBeLessThan(html.indexOf("Monitor · internal trace"));
  expect(html.match(/Monitor<\/span> · terminal check<\/h3>/g)).toHaveLength(1);
});

const exitedProcessWake = {
  kind: "wake",
  id: "background:p1:end",
  title: "Browser visual baseline",
  status: "exited",
  at: 1000,
} as const;

test("user sees no empty timeline sections for exited Process wakes", async () => {
  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: [
        exitedProcessWake,
        { ...exitedProcessWake, id: "background:p2:end", title: "Final Chromium suite", at: 2000 },
      ],
      running: false,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(html).toBe("");
});

test("user sees exited Process output without the exited wake heading, while abnormal wakes stay visible", async () => {
  const items: Item[] = [
    exitedProcessWake,
    { kind: "assistant", id: "answer", text: "Baseline captured." },
    { ...exitedProcessWake, id: "background:p2:end", title: "Trace build", at: 2000 },
    bash("trace"),
    {
      ...exitedProcessWake,
      id: "background:p3:end",
      title: "Timed out build",
      status: "timed_out",
      reason: "Time limit",
      at: 3000,
    },
    {
      ...exitedProcessWake,
      id: "background:p4:end",
      title: "Stopped build",
      status: "stopped",
      reason: "Output limit",
      at: 4000,
    },
    {
      ...exitedProcessWake,
      id: "background:p5:end",
      title: "Noticed exit",
      reason: "Extra notice",
      at: 5000,
    },
  ];

  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items,
      notifications: [{ id: "done", text: "Process notification", at: 1500 }],
      running: false,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(html).toContain("Baseline captured.");
  expect(html).toContain('aria-label="Notification"');
  expect(html).toContain("Process notification");
  expect(html).toContain("Trace build · internal trace</summary>");
  expect(html).toContain("Timed out build</span> · timed out");
  expect(html).not.toContain("Time limit");
  expect(html).toContain("Stopped build</span> · stopped: Output limit");
  expect(html).toContain("Noticed exit</span> · exited: Extra notice");
  expect(html).not.toContain("Browser visual baseline</span> · exited");
  expect(html).not.toContain("Trace build</span> · exited");
});

test("user sees a silent Process trace folded under its wake", async () => {
  const items: Item[] = [
    { kind: "wake", id: "r1", title: "Build", status: "timed_out", reason: "Time limit" },
    {
      kind: "tool",
      id: "tool-1",
      name: "bash",
      args: { command: "ls" },
      status: "done",
      output: "notes.txt",
    },
  ];

  const html = await render(
    createElement(Transcript, { sessionId: 1, items, running: false, retry: () => {}, canRetry: false }),
  );

  expect(html).toContain("Build</span> · timed out");
  expect(html).not.toContain("Time limit");
  expect(html).toContain("<details");
  expect(html).toContain("Internal trace (silent)");
  expect(html).not.toContain("View session");
});

test("user sees a silent dispatch between folded tool traces at its original position", async () => {
  const items: Item[] = [
    { kind: "wake", id: "wake", title: "Monitor" },
    bash("before"),
    created("dispatch", 7, "Verify the build"),
    { ...bash("after"), name: "tool_search", args: { query: "notes" } },
    { kind: "session_result", id: "report", title: "Verify the build", childSessionId: 7, status: "done" },
  ];

  const html = await render(
    createElement(Transcript, { sessionId: 1, items, running: false, retry: () => {}, canRetry: false }),
  );

  const card = html.indexOf('aria-label="Child session: Verify the build"');

  expect(html).toMatch(
    /<details[^>]*>(?:(?!<\/details>).)*data-tool="before"(?:(?!<\/details>).)*<\/details>/,
  );
  expect(html.indexOf("</details>")).toBeLessThan(card);
  expect(card).toBeLessThan(html.lastIndexOf("<details"));
  expect(html).not.toContain("Verify the build</span> completed");
  expect(html.match(/View session/g)).toHaveLength(1);
  expect(html).toContain(">echo before</span>");
  expect(html).not.toContain("<pre");
});

test("user sees the source of a completed result on its silent trace and above its error", async () => {
  const result = (id: string): Item => ({
    kind: "session_result",
    id,
    title: "Check logs",
    childSessionId: 7,
    status: "done",
  });

  const transcript = (...items: Item[]) =>
    render(
      createElement(Transcript, { sessionId: 1, items, running: false, retry: () => {}, canRetry: false }),
    );

  const [silent, failed] = await Promise.all([
    transcript(created("s1", 7, "Check logs"), result("r1"), bash("verify"), {
      kind: "assistant",
      id: "blank",
      text: " \n",
    }),
    transcript(created("s1", 7, "Check logs"), result("r1"), {
      kind: "error",
      id: "e1",
      reason: "The provider failed",
    }),
  ]);

  expect(silent).toContain("Check logs · internal trace</summary>");
  expect(silent).not.toContain("Check logs</span> completed");
  expect(failed).toContain("Check logs</span> completed");
  expect(failed).toContain("The bot could not finish");
  expect(failed).not.toContain("The provider failed");
});

test("user can open the Board from a Task wake", async () => {
  const items: Item[] = [{ kind: "task_wake", id: "board", title: "Task wake" }];

  const html = await render(
    createElement(Transcript, { sessionId: 1, items, running: false, retry: () => {}, canRetry: false }),
  );

  expect(html).toMatch(/<a\b[^>]*href="\/board"[^>]*>Task wake<\/a>/);
  expect(html).not.toContain("View session");
});

test("user sees a child report to its parent as a step, never as a thread line", async () => {
  const report = (id: string, args: ToolItem["args"], status: ToolItem["status"] = "done"): ToolItem => ({
    kind: "tool",
    id,
    name: "session_report",
    args,
    status,
    output: "Reported to parent: report:bot/1",
  });

  const mark = (id: string): Item => ({
    kind: "wake",
    id: `${id}-mark`,
    title: "Monitor",
  });

  const renderTranscript = (running: boolean, ...tools: ToolItem[]) =>
    render(
      createElement(Transcript, {
        sessionId: 2,
        items: [mark(tools[0].id), ...tools],
        running,
        retry: () => {},
        canRetry: false,
      }),
    );

  const transcript = (...tools: ToolItem[]) => renderTranscript(false, ...tools);

  const final = report("final", { content: "Checks pass" });
  const milestone = report("milestone", { content: "Half done", final: false });

  const [finalHtml, milestoneHtml, liveGroupedHtml, foldedGroupedHtml] = await Promise.all([
    transcript(final),
    transcript(milestone),
    renderTranscript(true, milestone, final),
    transcript(milestone, final),
  ]);

  expect(liveGroupedHtml).toContain("Thinking next step…");
  expect(liveGroupedHtml).toContain("2 steps");
  expect(liveGroupedHtml).not.toContain("Half done");
  expect(liveGroupedHtml).not.toContain("Checks pass");
  expect(foldedGroupedHtml).not.toContain("Sent to");
  expect(foldedGroupedHtml).not.toContain("Internal trace (silent)");

  for (const html of [finalHtml, milestoneHtml]) {
    expect(html).toContain(">Reported to parent</span>");
    expect(html).not.toContain("Sent to");
    expect(html).not.toContain("Internal trace (silent)");
  }

  expect(threadCall(final)).toBeUndefined();
  expect(describeTool(milestone)).toMatchObject({ verb: "Reported to parent", target: "Half done" });

  // A rejected report does not claim that it reached the parent, and auto-expands its error output.
  const rejected = await transcript({
    ...report("rejected", { content: "Batched" }, "error"),
    output: "Report rejected",
  });

  expect(rejected).toContain(">Failed to report to parent</span>");
  expect(rejected).toContain('aria-expanded="false"');
  expect(rejected).not.toContain("Report rejected");

  // A streaming call without arguments yet is still the report of a child.
  expect(await transcript(report("pending", {}, "running"))).not.toContain("Sent to");

  // A retired tool in history does not render as a session_report.

  // A session_send stays a thread line, even if its arguments are invalid.
  const dispatch = sessionTool(
    "d1",
    "session_send",
    { id: "7", message: "More" },
    JSON.stringify({ id: "7", title: "Check logs" }),
  );

  const malformed = {
    ...report("d2", { content: "Wrong form" }, "error"),
    name: "session_send",
    output: "content: unknown field",
  };

  const [dispatchHtml, malformedHtml] = await Promise.all([transcript(dispatch), transcript(malformed)]);

  expect(threadCall(dispatch)?.kind).toBe("send");
  expect(threadCall(malformed)?.kind).toBe("send");
  expect(dispatchHtml).not.toContain("Reported to parent");
  expect(malformedHtml).not.toContain("Reported to parent");
  // The first successful send is itself the entry point, even in a silent turn.
  expect(dispatchHtml).not.toContain("Internal trace (silent)");
  expect(malformedHtml).toContain("Could not send to");
  expect(malformedHtml).toContain('aria-expanded="false"');
  expect(malformedHtml).not.toContain("Internal trace (silent)");
});

test("user keeps one child card in the original position while reports accumulate by turn", async () => {
  const title = "Inspect the build";

  const report = (id: string, turn: string, text: string) => ({
    kind: "session_result" as const,
    id,
    title,
    childSessionId: 7,
    childTurnId: turn,
    reportKind: "progress" as const,
    text,
    status: "done",
  });

  const items: Item[] = [
    created("create-7", 7, title),
    report("report:1", "first", "First milestone"),
    { kind: "assistant", id: "assistant", text: "Parent answer remains here." },
    report("report:2", "first", "Second milestone"),
    created("create-8", 8, title),
    { kind: "user", id: "user", text: "Owner message remains here." },
    report("report:3", "second", "Third milestone"),
    report("report:4", "second", "Fourth milestone"),
    {
      kind: "session_result",
      id: "result",
      title,
      childSessionId: 7,
      status: "failed",
      reason: "build failed",
    },
  ];

  const html = await render(
    createElement(Transcript, { sessionId: 1, items, running: false, retry: () => {}, canRetry: false }),
  );

  expect(html).not.toContain("replied");
  expect(html.match(/Child session: Inspect the build/g)).toHaveLength(2);
  expect(html.match(/View session/g)).toHaveLength(2);
  expect(html).toContain("4 progress reports");
  expect(html).toContain("Run 1");
  expect(html).toContain("Run 2");
  expect(html.indexOf("First milestone")).toBeLessThan(html.indexOf("Fourth milestone"));
  expect(html.indexOf("Fourth milestone")).toBeLessThan(html.indexOf("Parent answer remains here."));
  expect(html.indexOf("Parent answer remains here.")).toBeLessThan(
    html.indexOf("Owner message remains here."),
  );
  expect(html.match(/ failed<\/h3>/g)).toHaveLength(1);
  expect(html).not.toContain("build failed");
});

test("user can open a child introduced by a progress report and still sees a later failure", async () => {
  const client = seeded();

  client.setQueryData(listSessionsOptions({ path: { botId: "default" } }).queryKey, {
    sessions: [{ ...session(7, "Publish preview", false), botId: "ops" }],
  });

  const result = {
    kind: "session_result" as const,
    title: "Publish preview",
    childSessionId: 7,
    status: "done",
  };

  const items: Item[] = [
    { ...result, id: "report:old", reportKind: "progress", text: "Older report", childTurnId: "old" },
    { ...result, id: "result:old", childTurnId: "old" },
    { ...result, id: "report:final", reportKind: "final", text: "Preview ready", childTurnId: "new" },
    { ...result, id: "result:new", childTurnId: "new" },
    { kind: "assistant", id: "answer", text: "Please confirm the version to publish." },
    { ...result, id: "err:new", childTurnId: "new", status: "failed", reason: "Publish failed" },
  ];

  const html = await render(
    createElement(Transcript, { sessionId: 1, items, running: false, retry: () => {}, canRetry: false }),
    client,
  );

  expect(html).toContain('href="/b/ops/s/7"');
  expect(html.match(/View session/g)).toHaveLength(1);
  expect(html).toContain("1 progress report");
  expect(html).not.toContain("Publish preview</span> completed");
  expect(html.match(/Preview ready/g)).toHaveLength(1);
  expect(html.indexOf("Preview ready")).toBeLessThan(html.indexOf("Please confirm"));
  expect(html.indexOf("Please confirm")).toBeLessThan(html.indexOf("Publish preview</span> failed"));
  expect(html).toContain("Show error details");
  expect(html).not.toContain("Publish failed");
});

test("user keeps a historical child card without a link after its Bot is deleted", async () => {
  const child = sessionTool(
    "child-call",
    "session_new",
    { title: "Old notes", message: "Read notes" },
    JSON.stringify({ id: "7", title: "Old notes", botId: "removed", bot: "Removed" }),
  );

  const html = await render(createElement(Steps, { steps: [child], active: false }));

  expect(html).toContain("Child session: Old notes");
  expect(html).toContain("Session link unavailable");
  expect(html).not.toContain('href="/b/removed/s/7"');
});

test("child, Task, and Artifact cards stay outside a running or completed process card", async () => {
  const task = { id: "task-138", key: "T-138", title: "Check Process Card", status: "ready" };

  const artifact = {
    name: "Test report",
    url: "/api/artifacts/0197777a-7ac0-7c3e-979b-46c6fe840e17/versions/1",
  };

  const items: Item[] = [
    { kind: "user", id: "request", text: "Run the checks" },
    created("child", 7, "Inspect checks"),
    sessionTool("new-task", "task_new", {}, JSON.stringify(task)),
    { kind: "assistant", id: "narration", text: "The checks are complete." },
    sessionTool(
      "update-task",
      "task_update",
      { status: "done" },
      JSON.stringify({ ...task, status: "done" }),
    ),
    sessionTool("publish", "artifact_publish", { path: "report.md" }, JSON.stringify(artifact)),
  ];

  const states = await Promise.all(
    [true, false].map(async (running) => ({
      running,
      html: await render(
        createElement(Transcript, {
          sessionId: 1,
          items,
          running,
          retry: () => {},
          canRetry: false,
        }),
      ),
    })),
  );

  for (const { running, html } of states) {
    const endOfPanel = html.indexOf("dex-process-collapse");

    expect(html.match(/data-slot="process-card"/g)).toHaveLength(2);
    expect(html).toContain("The checks are complete.");
    expect(html).toContain("Worked · 1 step");
    expect(html).toContain(running ? "Thinking next step…" : "Worked · 2 steps");

    for (const label of [
      'aria-label="Child session: Inspect checks"',
      'aria-label="Task T-138: Check Process Card"',
      'aria-label="Artifact: Test report"',
    ]) {
      expect(html.split(label)).toHaveLength(2);
      expect(html.indexOf(label)).toBeGreaterThan(endOfPanel);
    }
  }
});

async function renderWithThreadContext(
  children: ReactNode,
  threadContext: {
    children?: Record<number, "running" | "idle" | "waiting" | "attention" | "unavailable">;
    connection?: "connecting" | "ready" | "error";
  },
  client = seeded(),
) {
  const router = createRouter({
    routeTree: createRootRoute({
      component: () =>
        createElement(
          QueryClientProvider,
          { client },
          createElement(ThreadContext.Provider, { value: threadContext }, children),
        ),
    }),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });

  await router.load();

  return renderToStaticMarkup(createElement(RouterProvider, { router }));
}

test("child session renders clear fallback states instead of Status unavailable and recovers live status from sessions cache", async () => {
  const childStep = created("child-fallback", 42, "Audit transcript");

  const connectingHtml = await renderWithThreadContext(createElement(Steps, { steps: [childStep] }), {
    children: {},
    connection: "connecting",
  });

  expect(connectingHtml).toContain("Connecting…");
  expect(connectingHtml).not.toContain("Status unavailable");

  const errorHtml = await renderWithThreadContext(createElement(Steps, { steps: [childStep] }), {
    children: {},
    connection: "error",
  });

  expect(errorHtml).toContain("Reconnecting…");
  expect(errorHtml).not.toContain("Status unavailable");

  // When ready without a stream entry, recover running/idle from the owner bot's sessions query.
  const busyClient = seeded();
  busyClient.setQueryData(listSessionsOptions({ path: { botId: "default" } }).queryKey, {
    sessions: [session(42, "Audit transcript", true)],
  });

  const recoveredRunning = await renderWithThreadContext(
    createElement(Steps, { steps: [childStep] }),
    { children: {}, connection: "ready" },
    busyClient,
  );

  expect(recoveredRunning).toContain('data-state="running"');
  expect(recoveredRunning).toContain("Running");
  expect(recoveredRunning).not.toContain("Status unavailable");

  const idleClient = seeded();
  idleClient.setQueryData(listSessionsOptions({ path: { botId: "default" } }).queryKey, {
    sessions: [session(42, "Audit transcript", false)],
  });

  const recoveredIdle = await renderWithThreadContext(
    createElement(Steps, { steps: [childStep] }),
    { children: {}, connection: "ready" },
    idleClient,
  );

  expect(recoveredIdle).toContain('data-state="idle"');
  expect(recoveredIdle).toContain("Idle");
  expect(recoveredIdle).not.toContain("Status unavailable");

  // Historical child absent from both stream and session cache renders quiet Offline, never Status unavailable.
  const offlineHtml = await renderWithThreadContext(createElement(Steps, { steps: [childStep] }), {
    children: {},
    connection: "ready",
  });

  expect(offlineHtml).toContain("Offline");
  expect(offlineHtml).not.toContain("Status unavailable");
});

test("a session send without a result cannot create a child card from its arguments", () => {
  const send = sessionTool("s4", "session_send", { id: "7", message: "More" }, "");

  expect(threadCall(send)?.thread).toBeUndefined();
  expect(
    threadCall({ ...send, name: "codemode", args: { code: 'return tools.session_send({id:"7"})' } })?.thread,
  ).toBeUndefined();
});
