import { createElement, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { createRootRoute, createRouter, createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import { expect, test } from "vite-plus/test";
import type { Item, TimelineNotification, ToolItem } from "../../api/generated/types.gen";
import { blocks, foldTurns } from "../../lib/tools";
import { ThoughtDetails, ToolDetails } from "./tool-views";
import { Markdown, Steps, Transcript } from "./transcript";

const tool = (id: string, status: ToolItem["status"], output: string): ToolItem => ({
  kind: "tool",
  id,
  name: "bash",
  args: { command: `printf ${output}` },
  output,
  status,
  durationMs: 1200,
});

const ids = (items: Item[]) =>
  blocks(items).map((b) =>
    b.kind === "steps" ? b.steps.map((t) => t.id) : b.kind === "item" ? b.item.id : b.kind,
  );

test("a completed coding turn folds commands and drops redacted thoughts", async () => {
  const calls = Array.from({ length: 30 }, (_, i): Item[] => [
    { kind: "thinking", id: `redacted-${i}`, text: " \n " },
    tool(`command-${i}`, "done", `detail-${i}`),
  ]).flat();

  const answer: Item = { kind: "assistant", id: "answer", text: "Done." };

  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: [...calls, answer],
      running: true,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(html).toContain(">Worked · 30 steps</span>");
  expect(html).toContain('data-slot="process-card"');
  expect(html.match(/aria-expanded="false"/g)).toHaveLength(1);
  expect(html).not.toContain("data-tool");
  expect(html).not.toContain("Not shared by the provider");
  expect(html).not.toContain("detail-0");
});

test("thoughts and actions stand on the timeline in turn order", async () => {
  const first = [
    { kind: "thinking", id: "k1", text: "Look at the files\nthen decide" } as const,
    tool("t1", "done", "one"),
    tool("t2", "done", "two"),
  ];

  const items: Item[] = [
    { kind: "user", id: "u", text: "hi" },
    ...first,
    { kind: "assistant", id: "a", text: "ok" },
    tool("t3", "done", "three"),
  ];

  expect(ids(items)).toEqual(["u", ["k1", "t1", "t2"], "a", ["t3"]]);

  const closed = await render(createElement(Steps, { steps: first }));
  expect(closed).toContain(">Thought</span>");
  expect(closed).toContain('data-tool="t1"');
  expect(closed).toContain('data-tool="t2"');
  expect(closed.match(/aria-expanded="false"/g)).toHaveLength(3);
  expect(closed).not.toContain("<pre");

  const activeThought = await render(createElement(Steps, { steps: [first[0]], active: true }));

  expect(activeThought).toContain(">Thinking…</span>");
  expect(activeThought).toContain('aria-expanded="false"');
  expect(activeThought).toContain("dex-process-whisper");
  expect(activeThought).toContain("Look at the files");
  expect(activeThought).toContain("then decide");

  const running = await render(
    createElement(Steps, { steps: [first[0], tool("t4", "running", "now")], active: true }),
  );

  expect(running.match(/data-slot="process-card"/g)).toHaveLength(1);
  expect(running).toContain(">Running · printf now</span>");
  expect(running).toContain("2 steps");
  expect(running).not.toContain("Look at the files");
  expect(running).not.toContain("<pre");

  const redacted = { kind: "thinking", id: "redacted", text: " " } as const;
  const thinking = await render(createElement(Steps, { steps: [redacted], active: true }));

  expect(thinking).toContain(">Thinking…</span>");
  expect(thinking).not.toContain("dex-process-whisper");
  expect(await render(createElement(Steps, { steps: [redacted] }))).toBe("");

  const truncated = await render(createElement(Steps, { steps: [{ ...redacted, truncated: true }] }));
  expect(truncated).toContain(">Thought<");
});

test("a running turn separates process cards at narration and shows the latest failure", async () => {
  const command = "cd /workspace/dex && printf ready";

  const first = [
    tool("command-1", "done", "first"),
    tool("command-2", "done", "second"),
    tool("command-3", "done", "third"),
  ];

  const failed = {
    ...tool("failed", "error", "diagnostic\nexited with code 1\nprivate stack"),
    args: { command: "exit 1" },
  };

  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: [
        ...first,
        { kind: "assistant", id: "narration", text: "Next, verify the build." },
        tool("command-4", "done", "fourth"),
        failed,
        { ...tool("command-5", "running", ""), args: { command } },
      ],
      running: true,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(html.match(/data-slot="process-card"/g)).toHaveLength(2);
  expect(html).toContain("3 steps");
  expect(html).not.toContain("data-tool");
  expect(html).toContain("Running · cd /workspace/dex &amp;&amp; printf ready");
  expect(html).toContain('data-status="error"');
  expect(html).not.toContain('role="alert"');
  expect(html).toContain("1 failed");
  expect(html).not.toContain("diagnostic");
  expect(html).not.toContain("private stack");
  expect(html).toContain("Next, verify the build.");
  expect(html).not.toContain('aria-expanded="true"');
});

test("queued messages leave the active command rows running", async () => {
  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: [
        tool("command-1", "running", "first"),
        tool("command-2", "running", "second"),
        { kind: "user", id: "queued", text: "Follow up", queued: true },
      ],
      running: true,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(html.match(/data-slot="process-card"/g)).toHaveLength(1);
  expect(html).toContain("Running · printf second");
  expect(html).toContain("2 steps");
  expect(html).not.toContain("printf first");
});

test("a queued message does not end the streaming answer", async () => {
  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: [
        { kind: "assistant", id: "answer", text: "Still answering" },
        { kind: "user", id: "queued", text: "Follow up", queued: true },
      ],
      running: true,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(html).toContain("stream-caret");
  expect(html).not.toContain('aria-label="Copy answer"');
});

test("exploration labels include the number of items and their target summary", async () => {
  const read = {
    ...tool("read", "done", "private-output"),
    name: "read_file",
    args: { Path: "/private/notes.txt" },
  };

  const search = {
    ...tool("search", "done", "private-output"),
    name: "run_command",
    args: { CommandLine: "rg private-query /private" },
  };

  const html = await render(
    createElement(Steps, {
      steps: [read, { kind: "thinking", id: "redacted", text: "" }, search],
    }),
  );

  expect(html).toContain("Explored 2 items");
  expect(html).toContain('title="Explored 1 file, 1 search"');
  expect(html).not.toContain('data-tool="read"');
  expect(html).not.toContain("private-output");

  const gap = await render(
    createElement(Steps, {
      active: true,
      steps: [{ kind: "thinking", id: "plan", text: "Check the notes" }, read, search],
    }),
  );

  expect(gap).toContain("Thinking next step…");
  expect(gap).toContain("dex-process-whisper");
  expect(gap).toContain("Check the notes");
});

test("generic CLI actions use a clean name and keep raw arguments and output closed", async () => {
  const step = {
    ...tool("cli", "done", "private-output"),
    name: "Custom Action",
    cliKind: "other",
    args: { id: "target", private: { note: "private-arg" } },
  };

  const html = await render(createElement(Steps, { steps: [step] }));

  expect(html).toContain(">Custom Action</span>");
  expect(html).toContain(">target</span>");
  expect(html).not.toContain("private-arg");
  expect(html).not.toContain("private-output");
});

test("a failed step in a flat list keeps its output closed", async () => {
  const html = await render(
    createElement(Steps, { steps: [tool("t1", "done", "one"), tool("t2", "error", "boom")] }),
  );

  expect(html.match(/aria-expanded="false"/g)).toHaveLength(2);
  expect(html).toContain('data-tool="t1"');
  expect(html).toContain('data-tool="t2"');
  expect(html).toContain('data-status="error"');
  expect(html).not.toContain(">boom</span></pre>");
  expect(html.match(/<pre\b/g) ?? []).toHaveLength(0);
});

test("user sees which child session returned after a topic change", async () => {
  // Given a result after an unrelated answer, followed by another user message.
  const items: Item[] = [
    { kind: "user", id: "u1", text: "Check the logs in the background" },
    { kind: "assistant", id: "a1", text: "I will report back." },
    { kind: "user", id: "u2", text: "What does HTTP 202 mean?" },
    { kind: "assistant", id: "a2", text: "The server accepted the request." },
    { kind: "session_result", id: "result-1", title: "检查日志写入" },
    { kind: "assistant", id: "a3", text: "The check passed." },
    tool("t1", "done", "verified"),
    { kind: "assistant", id: "a4", text: "The file contains hello-dex." },
    { kind: "user", id: "u3", text: "Thanks" },
  ];

  // When the transcript groups the result, then all its output has one named group.
  const grouped = blocks(items);
  expect(grouped.map((block) => block.kind)).toEqual(["item", "item", "item", "item", "system", "item"]);
  const result = grouped[4];
  expect(result).toMatchObject({
    kind: "system",
    item: { title: "检查日志写入" },
    blocks: [
      { kind: "item", index: 5, item: { id: "a3" } },
      { kind: "steps", steps: [{ id: "t1" }] },
      { kind: "item", index: 7, item: { id: "a4" } },
    ],
  });

  // The title remains visible even when the model's reply does not name the work.
  const html = await render(
    createElement(Transcript, { sessionId: 1, items, running: false, retry: () => {}, canRetry: true }),
  );

  expect(html).toContain("Session result");
  expect(html).toContain("检查日志写入");
  expect(html).not.toContain("result-1");
  expect(html).toContain("检查日志写入</span> completed</h3>");
  expect(html.match(/<h3\b/g)).toHaveLength(1);
});

test("user sees two returned results as separate groups", async () => {
  // Given two results that arrive together.
  const items: Item[] = [
    { kind: "session_result", id: "result-1", title: "Access logs" },
    { kind: "assistant", id: "a1", text: "First report" },
    {
      kind: "session_result",
      id: "result-2",
      title: "Error logs",
      status: "interrupted",
      reason: "Restarted",
    },
    { kind: "error", id: "error-2", reason: "The provider failed" },
  ];

  // When the transcript groups the results, then each keeps only its own output.
  expect(blocks(items)).toMatchObject([
    { kind: "system", item: { title: "Access logs" }, blocks: [{ item: { id: "a1" } }] },
    { kind: "system", item: { title: "Error logs" }, blocks: [{ item: { id: "error-2" }, index: 3 }] },
  ]);

  const html = await render(
    createElement(Transcript, { sessionId: 1, items, running: false, retry: () => {}, canRetry: false }),
  );

  // Each result is one line. A turn that did not finish says why on its line.
  expect(html).toContain("Access logs</span> completed");
  expect(html).toContain("Error logs</span> interrupted: Restarted");
  expect(html).not.toContain("View session");
});

test.each(["", " \n "])("user sees no copy action for an empty reply (%j)", async (text) => {
  // Given a tool-only reply before a session tool call.
  const items: Item[] = [
    { kind: "assistant", id: "empty", text },
    {
      ...tool("dispatch-1", "done", '{"id":"internal-id"}'),
      name: "session_new",
      args: { title: "Check logs", message: "Check the saved logs" },
    },
  ];

  // When the finished reply is shown, then only the tool row has visible content.
  const html = await render(
    createElement(Transcript, { sessionId: 1, items, running: false, retry: () => {}, canRetry: true }),
  );

  expect(html).toContain("Check logs");
  expect(html).not.toContain('aria-label="Copy answer"');
});

test("memory calls read as memory use", async () => {
  const memory = "/data/memory";
  const read: ToolItem = { ...tool("t1", "done", ""), name: "read", args: { path: `${memory}/MEMORY.md` } };
  const html = await render(createElement(Steps, { steps: [read], memory }));

  expect(html).toContain("Read memory");
});

async function render(children: ReactNode) {
  const router = createRouter({
    routeTree: createRootRoute({
      component: () => createElement(QueryClientProvider, { client: new QueryClient() }, children),
    }),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });

  await router.load();

  return renderToStaticMarkup(createElement(RouterProvider, { router }));
}

test("user sees reset handoffs and each compaction outcome", async () => {
  const items: Item[] = [
    { kind: "boundary", id: "e1", boundary: "compaction", text: "the old plan" },
    { kind: "boundary", id: "e2", boundary: "compaction", status: "nothing" },
    { kind: "boundary", id: "e3", boundary: "compaction", status: "failed", reason: "model down" },
    { kind: "boundary", id: "e4", boundary: "reset", at: 1, text: "keep the blue plan" },
    { kind: "boundary", id: "compaction:9", boundary: "compaction", status: "pending" },
    { kind: "boundary", id: "compaction-write:7", boundary: "compaction", status: "queued" },
  ];

  const html = await render(
    createElement(Transcript, { sessionId: 1, items, running: false, retry: () => {}, canRetry: false }),
  );

  // Only a placed summary and a reset divide the transcript.
  expect(html.match(/role="separator"/g)).toHaveLength(2);
  expect(html).toContain("Context compacted");
  expect(html).toContain("the old plan");
  expect(html).toContain("Nothing to compact");
  expect(html).toContain("Could not compact the context");
  expect(html).not.toContain("model down");
  expect(html).toContain("Context cleared");
  expect(html).toContain("keep the blue plan");
  expect(html).toContain("Compacting context");
  expect(html).toContain("Summary ready");
});

test("user sees message actions only where a fork can start", async () => {
  const items: Item[] = [
    { kind: "user", id: "u1", entryId: 1, text: "plan it" },
    { kind: "assistant", id: "a1", entryId: 2, text: "Let me look." },
    { ...tool("t1", "done", "files"), entryId: 2 },
    { kind: "assistant", id: "a2", entryId: 4, text: "Here is the plan." },
    { kind: "user", id: "u2", text: "and then", queued: true },
  ];

  const actions = { pending: false, fork: () => {} };

  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items,
      running: false,
      retry: () => {},
      canRetry: false,
      messageActions: actions,
    }),
  );

  // Only the answer that ends the turn has actions. The answer that called a tool cannot start
  // a fork; the queued message has no entry yet.
  expect(html.match(/aria-label="Fork from here"/g)).toHaveLength(1);
  expect(html.match(/aria-label="Edit in new session"/g)).toHaveLength(1);
  expect(html.match(/aria-label="Copy answer"/g)).toHaveLength(1);
  expect(html.match(/aria-label="Copy message"/g)).toHaveLength(1);

  // A streaming answer has no actions.
  const live = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: [items[0], { kind: "assistant", id: "a3", entryId: 5, text: "Writ" }],
      running: true,
      retry: () => {},
      canRetry: false,
      messageActions: actions,
    }),
  );

  expect(live).not.toContain("Fork from here");
  expect(live).not.toContain("Copy answer");
});

test("user sees an ask_user answer as the muted question above the answer", async () => {
  // Given the wrapper that the server stores for an answer.
  const text = "Answer to: Which branch?\nUse main\nand rebase";

  // Then the bubble shows the question above the answer without the wrapper.
  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: [{ kind: "user", id: "u", text }],
      running: false,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(html).toContain(">Which branch?</span>");
  expect(html).toContain("Use main");
  expect(html).not.toContain("Answer to:");
});

test("user sees bold text next to CJK punctuation as bold", async () => {
  // Given forms that CommonMark leaves as text, and forms it parses.
  const html = await render(
    createElement(Markdown, {
      text: [
        "**限制：**这篇混合",
        "这是**“引号”**结尾和**ok**",
        "plain **bold** and `**code**`",
        "```",
        "**限制：**这篇",
        "```",
      ].join("\n"),
    }),
  );

  // Then each pair shows as bold, and code stays as typed.
  expect(html).toContain(">限制：</strong>这篇混合");
  expect(html).toContain("这是<strong");
  expect(html).toContain(">“引号”</strong>结尾和<strong");
  expect(html).toContain(">ok</strong>");
  expect(html).toContain(">bold</strong>");
  expect(html).toContain("**code**</code>");
  expect(html).toContain(">**限制：**这篇</code>");
  expect(html).not.toContain("\uE000");
});

test("user reads formatted Markdown while an answer streams and highlighted code when it ends", async () => {
  const items: Item[] = [
    {
      kind: "assistant",
      id: "a",
      text: "**限制：**这篇\n\n```js\nconst example = '<img>';",
    },
  ];

  const transcript = (running: boolean) =>
    render(createElement(Transcript, { sessionId: 1, items, running, retry: () => {}, canRetry: false }));

  const live = await transcript(true);
  const done = await transcript(false);

  expect(live).toContain(">限制：</strong>这篇");
  expect(live).toContain("stream-caret");
  expect(live).toContain("const example = &#x27;&lt;img&gt;&#x27;;</code>");
  expect(live).not.toContain('data-token="keyword"');
  expect(done).not.toContain("stream-caret");
  expect(done).toContain('data-token="keyword">const</span>');
  expect(done).not.toContain("<img");
  expect(done).toContain('aria-pressed="false"');
});

test("user text renders Markdown and keeps the long message available to assistive technology", async () => {
  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: [{ kind: "user", id: "u", text: `${"A line of context.\n".repeat(16)}**Last line**` }],
      running: false,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(html).toContain("data-user-message");
  expect(html).toContain("max-h-[15lh]");
  expect(html).toContain(">Last line</strong>");
  expect(html).not.toContain(" inert");
});

test("trace rows show a compact location and the failed output shows the full path", async () => {
  const path = "/home/bot/skills/review/SKILL.md";

  const failed: ToolItem = {
    ...tool("fail", "error", "No matching text"),
    name: "Edit private file",
    cliKind: "edit",
    args: { path, line: 17, oldText: "before", newText: "unapplied" },
    durationMs: 995,
  };

  const success: ToolItem = {
    ...failed,
    id: "success",
    status: "done",
    args: { path: "/private/notes.ts", line: 2, oldText: "before", newText: "applied" },
  };

  const failure = await render(createElement(Steps, { steps: [failed] }));
  const saved = await render(createElement(Steps, { steps: [success] }));
  const details = renderToStaticMarkup(createElement(ToolDetails, { tool: failed }));

  expect(failure).toContain('aria-expanded="false"');
  expect(failure).toContain('data-status="error"');
  expect(failure).toContain("Failed to edit");
  expect(failure).toContain(`title="${path}:17">review/SKILL.md:17</span>`);
  expect(failure).not.toContain("No matching text");
  expect(failure).not.toContain("995 ms");
  expect(saved).toContain('title="/private/notes.ts:2">notes.ts:2</span>');
  expect(saved).toContain('class="text-green">+1</span><span class="text-red">-1</span>');
  expect(details).toContain(`>${path}</p>`);
  expect(details).toContain(">No matching text</pre>");
  expect(details).toContain("border-destructive/40");
  expect(details).not.toContain('aria-label="Diff"');
});

test("opened thought details render Markdown", () => {
  const html = renderToStaticMarkup(
    createElement(ThoughtDetails, { text: "**Check first**\n\n- One\n- Two" }),
  );

  expect(html).toContain(">Check first</strong>");
  expect(html).toContain("<li>Two</li>");
});

test("opened tool details display a checklist, Markdown plan, diff, and ANSI text by type", () => {
  const detail = (name: string, output: string) =>
    renderToStaticMarkup(
      createElement(ToolDetails, {
        tool: { ...tool("t", "done", output), name, args: name === "bash" ? { command: "echo result" } : {} },
      }),
    );

  const checklist = detail(
    "plan",
    "- [x] Read notes\n- [ ] Rewrite (in progress) (high priority)\n- [ ] Skip (cancelled)",
  );

  expect(checklist).toContain('aria-label="Plan checklist"');
  expect(checklist).toContain('line-through">Read notes');
  expect(checklist).toContain('aria-label="In progress"');
  expect(checklist).toContain('aria-label="Cancelled"');
  expect(checklist).toContain(">high priority</span>");
  expect(detail("plan", "## Review\n\n**Next steps**")).toMatch(
    /<h2[^>]*>Review<\/h2>.*>Next steps<\/strong>/s,
  );

  const diff = detail("edit", "@@ -1 +1 @@\n-old\n+new");

  expect(diff).toContain('aria-label="Diff"');
  expect(diff).toContain('bg-red-tint text-red">-old');
  expect(diff).toContain('bg-green-tint text-green">+new');

  const terminal = detail("bash", "\x1b[31m<em>result</em>\x1b[0m");

  expect(terminal).toContain("$ echo result</p>");
  expect(terminal).toContain('class="text-red">&lt;em&gt;result&lt;/em&gt;</span></pre>');
  expect(terminal).not.toContain("\x1b");
});

test("expanded edit arguments omit the path and values already shown as a diff", () => {
  const native: ToolItem = {
    ...tool("edit", "done", ""),
    name: "edit",
    args: {
      kind: "edit",
      path: "/workdir/file",
      line: 17,
      oldText: "before",
      newText: "after",
      note: "reason",
    },
  };

  for (const step of [native, { ...native, name: "Edit a file", cliKind: "edit" }]) {
    const html = renderToStaticMarkup(createElement(ToolDetails, { tool: step }));

    expect(html).toContain("note: &quot;reason&quot;");
    expect(html).toContain("/workdir/file</p>");
    expect(html).toContain('aria-label="Diff"');
    expect(html).not.toMatch(/path:|oldText:|newText:/);
  }
});

test("a shell read has an exploratory title but always opens the original command and terminal output", async () => {
  const output = "@@ -1 +1 @@\n-old\n+new";
  const command = "cat -n /repo/change.diff";
  const step = { ...tool("shell-read", "done", output), args: { command } };
  const row = await render(createElement(Steps, { steps: [step] }));
  const detail = renderToStaticMarkup(createElement(ToolDetails, { tool: step }));

  expect(row).toContain(">Read</span>");
  expect(row).toContain(">change.diff</span>");
  expect(row).not.toContain('class="text-green">+');
  expect(detail).toContain(`$ ${command}</p>`);
  expect(detail).toContain("-old\n+new</span></pre>");
  expect(detail).not.toContain('aria-label="Diff"');
});

test("reads and completed writes highlight file content without rendering it twice", () => {
  const content = "const value = '<script>';";
  const read = { ...tool("read", "done", content), name: "skill_read", args: { path: "/repo/demo/main.ts" } };

  const write = {
    ...tool("write", "done", "Saved 1 file"),
    name: "memory_write",
    args: { path: "/repo/demo/main.ts", content },
  };

  const detail = (item: ToolItem) => renderToStaticMarkup(createElement(ToolDetails, { tool: item }));

  expect(detail(read)).toContain('data-token="keyword">const</span>');
  expect(detail({ ...read, args: { path: "plain.txt" } })).not.toContain("data-token=");
  expect(detail({ ...read, output: content.repeat(5_000) })).not.toContain("data-token=");
  const saved = detail(write);
  expect(saved).toContain('data-token="keyword">const</span>');
  expect(saved).toContain("Saved 1 file</pre>");
  expect(saved).not.toContain("<script>");
  expect(saved).not.toContain("content:");

  for (const status of ["running", "error"] as const) {
    const html = detail({ ...write, status, output: "Diagnostic" });
    expect(html).toContain("Diagnostic</pre>");
    expect(html).not.toContain("data-token=");
  }
});

test("generic details keep all arguments not shown in full and format JSON as text", () => {
  const step = {
    ...tool("custom", "done", '{"file":"<script>"}'),
    name: "plugin_sync_data",
    cliKind: "other",
    args: { kind: "artifact", command: "a literal command", path: "/repo/file", line: 42 },
  };

  const html = renderToStaticMarkup(createElement(ToolDetails, { tool: step }));

  expect(html).toContain("plugin_sync_data</p>");
  expect(html).toContain("kind: &quot;artifact&quot;");
  expect(html).toContain("command: &quot;a literal command&quot;");
  expect(html).toContain("line: 42");
  expect(html).not.toContain("path:");
  expect(html).toContain("dex-code-highlight");
  expect(html).toContain("&lt;script&gt;");
  expect(html).not.toContain("<script>");
});

test("user messages show raw HTML as literal text", async () => {
  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: [{ kind: "user", id: "user", text: "<div>example</div>" }],
      running: false,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(html).toContain("&lt;div&gt;example&lt;/div&gt;");
  expect(html).not.toContain("<div>example</div>");
});

test("user messages and thoughts do not load external images until requested", async () => {
  const text =
    "![tracker](https://example.com/pixel.png)\n\n[![linked tracker](//example.com/linked.png)](/details)";

  const user = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: [{ kind: "user", id: "user", text }],
      running: false,
      retry: () => {},
      canRetry: false,
    }),
  );

  const thought = renderToStaticMarkup(createElement(ThoughtDetails, { text }));

  const plan = renderToStaticMarkup(
    createElement(ToolDetails, {
      tool: { ...tool("plan", "done", text), name: "plan", args: {} },
    }),
  );

  for (const html of [user, thought, plan]) {
    expect(html).not.toContain("<img");
    expect(html).toContain('aria-label="Load image: tracker"');
    expect(html).toMatch(/<a href="\/details"[^>]*>\[Image: linked tracker\]<\/a>/);
  }

  const local = renderToStaticMarkup(
    createElement(Markdown, {
      text: "![Upload](/api/bots/default/uploads/1)",
      user: true,
    }),
  );

  expect(local).toMatch(/<img[^>]*src="\/api\/bots\/default\/uploads\/1"/);
});

test("only unlinked Markdown images get a lightbox button and unsafe image URLs are suppressed", () => {
  const html = renderToStaticMarkup(
    createElement(Markdown, {
      text: "![Standalone](/first.png)\n\n[![Linked](/second.png)](/destination)\n\n![Unsafe](javascript:alert%281%29)",
    }),
  );

  expect(html).toContain('aria-label="Preview image: Standalone"');
  expect(html).toMatch(/<a href="\/destination"[^>]*><img[^>]*alt="Linked"[^>]*\/><\/a>/);
  expect(html).not.toContain("Preview image: Linked");
  expect(html).not.toContain("javascript:");
});

test("user sees where and when a message came in below it", async () => {
  const at = new Date();
  at.setHours(8, 30, 0, 0);

  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: [{ kind: "user", id: "u", origin: "telegram:7", at: at.getTime(), text: "hello" }],
      running: false,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(html).toContain('data-origin="telegram:7">Telegram</span>');
  expect(html).toContain(">08:30</time>");
});

const turn = (n: string, middle: Item[]): Item[] => [
  { kind: "user", id: `u${n}`, text: "go" },
  ...middle,
  { kind: "assistant", id: `a${n}`, text: `Answer ${n}` },
];

const narration: Item = { kind: "assistant", id: "n1", text: "Narration" };
const queued: Item = { kind: "user", id: "q", text: "later", queued: true };

const folds = (items: Item[]) => foldTurns(blocks(items)).flatMap((b) => (b.kind === "fold" ? [b.key] : []));

test("a finished turn folds the work before its answer", () => {
  const work = [tool("c1", "done", "x"), narration, tool("c2", "done", "y")];

  expect(folds(turn("1", work))).toEqual(["fold-u1", "fold-c2"]);
  // One tool step without narration needs no extra layer.
  expect(folds(turn("1", [tool("c1", "done", "x")]))).toEqual([]);
  // Two tool steps before a final answer fold into one TurnFold.
  expect(folds(turn("1", [tool("c1", "done", "x"), tool("c2", "done", "y")]))).toEqual(["fold-u1"]);
  // A running step must not disappear in a historical turn fold.
  expect(folds(turn("1", [tool("c1", "running", "x"), narration]))).toEqual([]);
  // A queued message after a turn does not prevent folding the finished turn before it.
  const items = [...turn("1", work), queued];
  expect(folds(items)).toEqual(["fold-u1", "fold-c2"]);
  expect(folds([...turn("1", work), ...turn("2", [tool("c3", "done", ""), tool("c4", "done", "")])])).toEqual(
    ["fold-u1", "fold-c2", "fold-u2"],
  );
});

test("a historical fold keeps failure status and the final answer visible alongside narration without output", async () => {
  const work = [tool("c1", "done", "x"), narration, { ...tool("c2", "error", "y"), output: "private stack" }];

  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: turn("1", work),
      running: false,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(html).toContain("1 failed");
  expect(html).toContain('data-status="error"');
  expect(html).toContain('aria-expanded="false"');
  expect(html).not.toContain("private stack");
  expect(html).toContain("Answer 1");
  expect(html).toContain("Narration");
  expect(html).not.toContain("data-tool");
});

test.each([
  ["npm test", "npm test", true],
  ["npm test", "npm run lint", false],
  ["npm test", "", true],
])("a failed command %s followed by %s has recovery %s", async (command, retry, recovered) => {
  const call = (id: string, commandLine: string, status: ToolItem["status"]) => ({
    ...tool(id, status, status === "error" ? "test failed\nexit status 1" : ""),
    name: "run_command",
    args: { CommandLine: commandLine, toolSummary: "Check tests" },
  });

  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: turn("1", [call("fail", command, "error"), narration, call("retry", retry, "done")]),
      running: false,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(html).toContain(recovered ? "1 retried" : "1 failed");
  expect(html.includes('data-status="error"')).toBe(!recovered);
  expect(html).not.toContain('role="alert"');
  expect(html).not.toContain("test failed");
  expect(html).not.toContain("exit status 1");
});

test("recovery requires a later successful tool for the same full path", async () => {
  const read = (id: string, path: string, status: ToolItem["status"]) => ({
    ...tool(id, status, status === "error" ? "File missing" : ""),
    name: "read_file",
    args: { Path: path },
  });

  const steps = [
    read("earlier", "/repo/notes.ts", "done"),
    read("failed", "/repo/notes.ts", "error"),
    read("different", "/other/notes.ts", "done"),
    read("retry", "/repo/notes.ts", "done"),
  ];

  const transcript = (length: number) =>
    render(
      createElement(Transcript, {
        sessionId: 1,
        items: turn("1", steps.slice(0, length)),
        running: false,
        retry: () => {},
        canRetry: false,
      }),
    );

  expect(await transcript(3)).toContain("1 failed");
  expect(await transcript(4)).toContain("1 retried");
});

test("a streaming final answer keeps separate summaries when nothing was manually opened", async () => {
  const work = [tool("c1", "done", "x"), narration, tool("c2", "done", "y")];

  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: turn("1", work),
      running: true,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(html.match(/>Worked · 1 step</g)).toHaveLength(2);
  expect(html).toContain('aria-expanded="false"');
  expect(html).toContain("Answer 1");
  expect(html).toContain("Narration");
});

test("ToolDetails renders web_search links safely and file lists as monospace badges", () => {
  const searchHtml = renderToStaticMarkup(
    createElement(ToolDetails, {
      tool: {
        ...tool("ws", "done", JSON.stringify([{ title: "Spec", url: "https://example.com/spec" }])),
        name: "web_search",
        args: { query: "dex spec" },
      },
    }),
  );

  expect(searchHtml).toContain('aria-label="Search results"');
  expect(searchHtml).toContain('href="https://example.com/spec"');
  expect(searchHtml).toContain('rel="noopener noreferrer"');
  expect(searchHtml).toContain(">Spec</span>");
  expect(searchHtml).toContain(">example.com</span>");

  const listHtml = renderToStaticMarkup(
    createElement(ToolDetails, {
      tool: {
        ...tool("ls", "done", "src/a.ts\nsrc/b.ts"),
        name: "find",
        args: { path: "src" },
      },
    }),
  );

  expect(listHtml).toContain('aria-label="File list"');
  expect(listHtml).toContain('data-slot="badge"');
  expect(listHtml).toContain("src/a.ts");
  expect(listHtml).toContain("src/b.ts");
});

test("a final failure exposes Retry but keeps diagnostics behind a closed control", async () => {
  const items: Item[] = [
    {
      kind: "wake",
      id: "wake-timeout",
      title: "Check build",
      status: "timed_out",
      reason: "private process note",
    },
    { kind: "user", id: "u", text: "Continue work" },
    { kind: "assistant", id: "a", text: "The completed part is ready." },
    { kind: "error", id: "e", reason: "private provider stack" },
    { kind: "user", id: "u2", text: "Another request" },
    { kind: "error", id: "stop", aborted: true, reason: "Stopped by request" },
    { kind: "error", id: "nothing", failure: "nothing_to_answer", reason: "Nothing to answer" },
  ];

  const html = await render(
    createElement(Transcript, { sessionId: 1, items, running: false, retry: () => {}, canRetry: true }),
  );

  expect(html).toContain("Check build");
  expect(html).toContain("timed out");
  expect(html).toContain("The bot could not finish");
  expect(html).toContain(">Retry</button>");
  expect(html.match(/Show error details/g)).toHaveLength(2);
  expect(html).not.toContain("private process note");
  expect(html).not.toContain("private provider stack");
  expect(html).toContain("The completed part is ready.");
  expect(html).toContain("Stopped by request");
  expect(html).toContain("Nothing to answer");
});

test("runner_* steps show a Runner badge and hide runnerId in expanded details", async () => {
  const knownId = "0198a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b";
  const unknownUuid = "01a1fd71-fd87-707f-8611-e203e595c4ba";
  const runners = new Map([[knownId, "Mac Studio"]]);

  const readKnown: ToolItem = {
    ...tool("r-read", "done", "const x = 1;"),
    name: "runner_read",
    args: { runnerId: knownId, path: "/repo/app.ts" },
  };

  const editLocal: ToolItem = {
    ...tool("r-edit", "done", ""),
    name: "runner_edit",
    args: { runnerId: "local", path: "/repo/app.ts", oldText: "old", newText: "new" },
  };

  const bashUnknown: ToolItem = {
    ...tool("r-bash", "done", "ok\n"),
    name: "runner_bash",
    args: { runnerId: unknownUuid, command: "echo ok" },
  };

  const writeKnown: ToolItem = {
    ...tool("r-write", "done", "Saved"),
    name: "runner_write",
    args: { runnerId: knownId, path: "/repo/out.ts", content: "const y = 2;" },
  };

  const nativeRead: ToolItem = {
    ...tool("n-read", "done", "const z = 3;"),
    name: "read",
    args: { path: "/repo/local.ts" },
  };

  const renderSingle = (item: ToolItem) =>
    render(
      createElement(Transcript, {
        sessionId: 1,
        items: [item],
        running: false,
        retry: () => {},
        canRetry: false,
        runners,
      }),
    );

  const knownHtml = await renderSingle(readKnown);
  expect(knownHtml).toContain(`data-runner="${knownId}"`);
  expect(knownHtml).toContain(`title="Mac Studio (${knownId})"`);
  expect(knownHtml).toContain(">Mac Studio</span>");

  const localHtml = await renderSingle(editLocal);
  expect(localHtml).toContain('data-runner="local"');
  expect(localHtml).toContain('title="Local (local)"');
  expect(localHtml).toContain(">Local</span>");
  expect(localHtml).toContain('class="text-green">+1</span><span class="text-red">-1</span>');

  const unknownHtml = await renderSingle(bashUnknown);
  expect(unknownHtml).toContain(`data-runner="${unknownUuid}"`);
  expect(unknownHtml).toContain(`title="${unknownUuid}"`);
  expect(unknownHtml).toContain(">01a1fd71…</span>");

  const nativeHtml = await renderSingle(nativeRead);
  expect(nativeHtml).not.toContain("data-runner=");

  for (const item of [readKnown, editLocal, bashUnknown, writeKnown]) {
    const detail = renderToStaticMarkup(createElement(ToolDetails, { tool: item }));
    expect(detail).not.toContain("runnerId:");
  }

  expect(renderToStaticMarkup(createElement(ToolDetails, { tool: readKnown }))).toContain(
    'data-token="keyword">const</span>',
  );
  expect(renderToStaticMarkup(createElement(ToolDetails, { tool: editLocal }))).toContain(
    'aria-label="Diff"',
  );
  expect(renderToStaticMarkup(createElement(ToolDetails, { tool: bashUnknown }))).toContain("$ echo ok</p>");
  expect(renderToStaticMarkup(createElement(ToolDetails, { tool: writeKnown }))).toContain(
    'data-token="keyword">const</span>',
  );
});

test("a system turn with a reply folds its intermediate steps into a single summary", async () => {
  const items: Item[] = [
    { kind: "session_result", id: "result-1", title: "Run checks" },
    { ...tool("s1", "done", "ok"), args: { command: "git status" } },
    { ...tool("s2", "done", "ok"), args: { command: "go test ./..." } },
    { kind: "assistant", id: "a-sys", text: "All checks passed." },
  ];

  const html = await render(
    createElement(Transcript, { sessionId: 1, items, running: false, retry: () => {}, canRetry: false }),
  );

  expect(html).toContain("Worked · 2 steps");
  expect(html).toContain("All checks passed.");
  expect(html).not.toContain('data-tool="s1"');
  expect(html).not.toContain('data-tool="s2"');

  const liveHtml = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: items.slice(0, 3),
      running: true,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(liveHtml).toContain("Thinking next step…");
  expect(liveHtml.match(/data-slot="process-card"/g)).toHaveLength(1);
  expect(liveHtml).not.toContain("data-tool");
});

function renderTranscript(items: Item[], running: boolean, notifications: TimelineNotification[] = []) {
  return render(
    createElement(Transcript, {
      sessionId: 1,
      items,
      running,
      retry: () => {},
      canRetry: false,
      notifications,
    }),
  );
}

test("the transcript folds intermediate work and keeps the final reply outside the process card", async () => {
  const request: Item = { kind: "user", id: "request", text: "Check the build" };
  const progress: Item = { kind: "assistant", id: "progress", text: "Checking build now" };
  const final: Item = { kind: "assistant", id: "final", text: "Build passed" };
  const thought: Item = { kind: "thinking", id: "thought", text: "Check the next step" };
  const work = [request, thought, progress, tool("tool-1", "done", "command detail")];

  const running = await renderTranscript(work, true);
  expect(running.match(/data-slot="process-card"/g)).toHaveLength(2);
  expect(running).toContain("Checking build now");
  expect(running).toContain("Thinking next step…");
  expect(running).not.toContain("Build passed");

  const finished = await renderTranscript([...work, final], false);
  expect(finished.match(/data-slot="process-card"/g)).toHaveLength(2);
  expect(finished).toContain("Worked · 1 step");
  expect(finished).toContain("Checking build now");
  expect(finished).toContain('aria-expanded="false"');
  expect(finished).not.toMatch(/data-tool=|Check the next step|command detail/);
  expect(finished).toContain("Build passed");
});

test("deliverables stay outside the process card and terminal events stay visible", async () => {
  const publish: ToolItem = {
    ...tool("publish", "done", ""),
    name: "artifact_publish",
    output: JSON.stringify({
      name: "Review notes",
      url: "/api/artifacts/0197777a-7ac0-7c3e-979b-46c6fe840e17/versions/1",
    }),
  };

  const task: ToolItem = {
    ...publish,
    id: "task",
    name: "task_new",
    output: '{"key":"T-138","title":"Review Task","status":"ready"}',
  };

  const child: ToolItem = {
    ...publish,
    id: "child",
    name: "session_new",
    output: '{"id":"7","title":"Review child"}',
  };

  const delivery = await renderTranscript(
    [
      { kind: "user", id: "request", text: "Review the build" },
      child,
      task,
      publish,
      { kind: "assistant", id: "final", text: "Review complete" },
    ],
    false,
  );

  expect(delivery.match(/data-slot="process-card"/g)).toHaveLength(1);
  expect(delivery).toContain("Worked · 2 steps");

  // The closed panel has no mounted timeline. Match the end of its card before the delivery rows.
  const card = delivery.match(
    /<div[^>]*data-slot="process-card"[\s\S]*?<div[^>]*class="dex-process-collapse"[^>]*><div[^>]*><\/div><\/div><\/div>/,
  );

  expect(card).not.toBeNull();

  for (const label of [
    'aria-label="Child session: Review child"',
    'aria-label="Task T-138: Review Task"',
    'aria-label="Artifact: Review notes"',
  ]) {
    expect(delivery.split(label)).toHaveLength(2);
    expect(card?.[0]).not.toContain(label);
  }

  const html = await renderTranscript(
    [
      { kind: "error", id: "error", reason: "Build stopped" },
      { kind: "wake", id: "deliverable-wake", title: "System delivery" },
      { ...publish, id: "system-publish", output: publish.output.replace("Review notes", "System notes") },
      { kind: "boundary", id: "compact", boundary: "compaction" },
      { kind: "wake", id: "visible-wake", title: "Visible wake", reason: "Work is ready" },
    ],
    false,
    [{ id: "notice", text: "Delivery notice", at: 1 }],
  );

  for (const label of ['aria-label="Artifact: System notes"', 'aria-label="Notification"'])
    expect(html.split(label)).toHaveLength(2);

  expect(html).toContain("Show error details");
  expect(html).toContain("Context compacted");
  expect(html).toContain("Visible wake");
  expect(html).toContain("Delivery notice");
});

test("a stopped turn uses a compact command failure even for one failed step", async () => {
  const failure = tool("failed", "error", "private stderr\nexit status 9");

  const renderTurn = (items: Item[]) =>
    render(
      createElement(Transcript, { sessionId: 1, items, running: false, retry: () => {}, canRetry: false }),
    );

  const stopped = await renderTurn(turn("1", [tool("first", "done", "ok"), failure]).slice(0, -1));
  expect(stopped).toContain(">Command failed</span>");
  expect(stopped).toContain(">exit 9</span>");
  expect(stopped).not.toContain("private stderr");
  expect(stopped).not.toContain('role="alert"');

  const single = await renderTurn(turn("1", [failure]).slice(0, -1));
  expect(single).toContain('data-slot="process-card"');
  expect(single).toContain(">Command failed</span>");
  expect(single).toContain(">exit 9</span>");
  expect(single).not.toContain('role="alert"');
});

test("a running Process Card keeps one failure chip and one thought preview", async () => {
  const html = await render(
    createElement(Transcript, {
      sessionId: 1,
      items: [
        tool("failed", "error", "private stderr"),
        { kind: "thinking", id: "thought", text: "Check the next step." },
      ],
      running: true,
      retry: () => {},
      canRetry: false,
    }),
  );

  expect(html).toContain("Thinking…");
  expect(html).toContain("1 failed");
  expect(html.match(/dex-process-whisper/g)).toHaveLength(1);
  expect(html).toContain("Check the next step.");
  expect(html).not.toContain("private stderr");
  expect(html).not.toContain('role="alert"');
});

test.each([true, false])("each phase shows its own duration in order (running %s)", async (running) => {
  const work: Item[] = [
    tool("a", "done", ""),
    tool("b", "done", ""),
    narration,
    { ...tool("c", "done", ""), durationMs: 3700 },
    { kind: "assistant", id: "n2", text: "Verifying" },
    { ...tool("d", "done", ""), durationMs: 5100 },
  ];

  const html = await renderTranscript(running ? work : turn("1", work), running);

  expect(html.match(/data-slot="process-card"/g)).toHaveLength(3);

  const panels = Array.from(html.matchAll(/aria-expanded="false" aria-controls="([^"]+)"/g), (m) => m[1]);

  expect(new Set(panels).size).toBe(3);
  expect(html).toMatch(/2\.4 s.*Narration.*3\.7 s.*Verifying.*5\.1 s/s);
});

test("a terminal error remains visible after both progress disclosures", async () => {
  const work = [tool("c1", "done", "x"), narration, tool("c2", "done", "y")];
  const stopped: Item[] = [...work, { kind: "error", id: "e", reason: "Build stopped" }];

  expect(folds(stopped)).toEqual(["fold-c1", "fold-c2"]);

  const html = await renderTranscript(stopped, false);

  expect(html).toMatch(/Worked · 1 step.*Narration.*Worked · 1 step.*Show error details/s);
});

test("a lost CLI result asks for inspection and never offers a retry", async () => {
  const items: Item[] = [
    { kind: "user", id: "u", text: "Run the job" },
    {
      kind: "error",
      id: "e",
      failure: "model_error",
      reason:
        "provider: CLI prompt outcome is unknown. Check the working directory before sending a new message.",
    },
  ];

  const html = await render(
    createElement(Transcript, { sessionId: 1, items, running: false, retry: () => {}, canRetry: true }),
  );

  expect(html).toContain("CLI result unknown. Check the working directory before sending a new message.");
  expect(html).not.toContain(">Retry</button>");
  expect(html).not.toContain("provider:");
});

test("an omitted edit shows only its notice and path in the transcript", async () => {
  const output = "Applied 1 edits to note. Large diff omitted.";

  const step = {
    ...tool("edit", "done", output),
    name: "edit",
    args: { path: "note", edits: [{ oldText: "last", newText: "x".repeat(100_000) }] },
  };

  const details = renderToStaticMarkup(createElement(ToolDetails, { tool: step }));
  const row = await render(createElement(Steps, { steps: [step] }));

  expect(details.length).toBeLessThan(1024);
  expect(details).toContain(output);
  expect(details).not.toMatch(/aria-label="Diff"|newText|oldText/);
  expect(row).not.toMatch(/>\+1<|>-1</);
});
