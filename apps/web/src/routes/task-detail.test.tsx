import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vite-plus/test";
import { client } from "../api/generated/client.gen";
import type { TaskSummary } from "../api/generated/types.gen";
import { AppProvider } from "../lib/app-state";
import { submitTaskEntry, ThreadComposer } from "./task-detail";

function makeTask(overrides: Partial<TaskSummary>): TaskSummary {
  return {
    id: "task-7",
    key: "T-7",
    number: 7,
    title: "Ship timeline routing",
    status: "in_progress",
    ownerBotId: "coder",
    assigneeBotId: "coder",
    revision: 1,
    blocked: false,
    blockerCount: 0,
    createdAt: 1,
    updatedAt: 2,
    ...overrides,
  };
}

function renderComposer(task: TaskSummary) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });

  return renderToStaticMarkup(
    <QueryClientProvider client={queryClient}>
      <AppProvider>
        <ThreadComposer task={task} assigneeName="Coder" />
      </AppProvider>
    </QueryClientProvider>,
  );
}

test("ThreadComposer renders a single Send button without Note only across task states", () => {
  const cases: TaskSummary[] = [
    makeTask({ status: "ready" }),
    makeTask({ status: "in_progress", responsibleSessionId: 42 }),
    makeTask({ status: "in_review", responsibleSessionId: 42 }),
  ];

  for (const task of cases) {
    const html = renderComposer(task);
    const sendButtons = html.match(/>Send<\/button>/g) ?? [];

    expect(sendButtons).toHaveLength(1);
    expect(html).toContain('aria-label="Attach files"');
    expect(html).toContain('aria-keyshortcuts="Meta+Enter Control+Enter"');
    expect(html).not.toContain("Note only");
    expect(html).not.toContain("Send to ");
    expect(html).not.toContain("Add note");
  }
});

test.each([
  ["a note", "  Use the new endpoint  ", [], { content: "Use the new endpoint" }],
  [
    "a note with files",
    "  See these files  ",
    ["image", "file"],
    { content: "See these files", attachments: ["image", "file"] },
  ],
  ["only a file", "  ", ["file"], { attachments: ["file"] }],
] as const)("posts %s to the Task Timeline", async (_scenario, text, attachments, expected) => {
  let received: { method?: string; url?: string; body: string } | undefined;

  const server = createServer((req, res) => {
    const chunks: Buffer[] = [];
    req.on("data", (chunk: Buffer) => chunks.push(chunk));
    req.on("end", () => {
      received = { method: req.method, url: req.url, body: Buffer.concat(chunks).toString("utf8") };
      res.writeHead(201, { "content-type": "application/json" });
      res.end(
        JSON.stringify({
          id: 1,
          seq: 1,
          kind: "note",
          actorKind: "owner",
          trust: "owner",
          content: "Use the new endpoint",
          createdAt: 100,
        }),
      );
    });
  });

  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", () => resolve()));
  // SAFETY: server.listen(0, "127.0.0.1") always binds an IPv4 TCP socket, so server.address() is AddressInfo.
  const { port } = server.address() as AddressInfo;
  const previousBaseUrl = client.getConfig().baseUrl;

  try {
    client.setConfig({ baseUrl: `http://127.0.0.1:${port}` });
    await submitTaskEntry("T-7", text, [...attachments]);
  } finally {
    client.setConfig({ baseUrl: previousBaseUrl });
    await new Promise<void>((resolve) => server.close(() => resolve()));
  }

  expect(received?.method).toBe("POST");
  expect(received?.url).toBe("/api/tasks/T-7/entries");
  expect(JSON.parse(received?.body ?? "{}")).toEqual(expected);
});
