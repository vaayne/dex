import { createElement, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { expect, test } from "vite-plus/test";
import {
  listArtifactVersionsOptions,
  listBotsOptions,
  listTasksOptions,
} from "../../api/generated/@tanstack/react-query.gen";
import type { Item, TaskSummary } from "../../api/generated/types.gen";
import { ArtifactPreviewVisibility } from "../../lib/native-host";
import { TaskCard } from "./task-card";
import { RetryNotice, Transcript } from "./transcript";
import { VersionCard } from "./version-card";

function seededClient(tasks: TaskSummary[] = []) {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });

  client.setQueryData(listBotsOptions().queryKey, {
    bots: [
      {
        id: "default",
        name: "Dex",
        provider: "",
        modelId: "",
        thinkingLevel: "off" as const,
        fallbackProvider: "",
        fallbackModelId: "",
        instructions: "",
        workdir: { runnerId: "", path: "" },
      },
      {
        id: "coder",
        name: "Coder",
        provider: "",
        modelId: "",
        thinkingLevel: "off" as const,
        fallbackProvider: "",
        fallbackModelId: "",
        instructions: "",
        workdir: { runnerId: "", path: "" },
      },
    ],
  });

  client.setQueryData(listTasksOptions({ query: { includeClosed: true, keys: "T-161" } }).queryKey, {
    tasks,
  });

  return client;
}

async function renderNode(children: ReactNode, client = seededClient()) {
  const router = createRouter({
    routeTree: createRootRoute({
      component: () =>
        createElement(
          QueryClientProvider,
          { client },
          createElement(ArtifactPreviewVisibility.Provider, { value: true }, children),
        ),
    }),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });

  await router.load();

  return renderToStaticMarkup(createElement(RouterProvider, { router }));
}

const baseTask = (overrides: Partial<TaskSummary>): TaskSummary => ({
  id: "task-161",
  key: "T-161",
  number: 161,
  title: "Redesign transcript inline surfaces",
  status: "in_progress",
  workState: "working",
  blocked: false,
  blockerCount: 0,
  assigneeBotId: "coder",
  responsibleSessionId: 1731,
  revision: 3,
  createdAt: 1,
  updatedAt: 2,
  ...overrides,
});

test("TaskCard reflects live status transitions on the Editorial Rail with compact actions", async () => {
  const runningHtml = await renderNode(
    createElement(TaskCard, {
      taskRef: { key: "T-161", title: "Snapshot title", status: "ready" },
    }),
    seededClient([baseTask({ status: "in_progress", workState: "working", goal: "See PR #818" })]),
  );

  expect(runningHtml).toContain('data-task-card="T-161"');
  expect(runningHtml).toContain('data-tone="running"');
  expect(runningHtml).toContain("Redesign transcript inline surfaces");
  expect(runningHtml).toContain("Coder");
  expect(runningHtml).toContain("Open session");
  expect(runningHtml).toContain('href="/b/coder/s/1731"');
  expect(runningHtml).toContain("PR #818");

  const reviewHtml = await renderNode(
    createElement(TaskCard, { taskRef: { key: "T-161" } }),
    seededClient([baseTask({ status: "in_review", acceptanceResult: "Ready in PR #818" })]),
  );

  expect(reviewHtml).toContain('data-tone="review"');
  expect(reviewHtml).toContain("In Review");
  expect(reviewHtml).toContain("Approve");

  const attentionHtml = await renderNode(
    createElement(TaskCard, { taskRef: { key: "T-161" } }),
    seededClient([baseTask({ status: "in_progress", workState: "needs_attention" })]),
  );

  expect(attentionHtml).toContain('data-tone="review"');
  expect(attentionHtml).toContain("Needs attention");

  const blockedHtml = await renderNode(
    createElement(TaskCard, { taskRef: { key: "T-161" } }),
    seededClient([baseTask({ status: "in_review", blocked: true })]),
  );

  expect(blockedHtml).toContain('data-tone="blocked"');
  expect(blockedHtml).toContain("Blocked");

  const doneHtml = await renderNode(
    createElement(TaskCard, { taskRef: { key: "T-161" } }),
    seededClient([baseTask({ status: "done" })]),
  );

  expect(doneHtml).toContain('data-tone="done"');
  expect(doneHtml).toContain("Done");
});

test("VersionCard renders file artifacts collapsed on the rail and HTML artifacts expanded by default", async () => {
  const client = seededClient();

  client.setQueryData(listArtifactVersionsOptions({ path: { artifactId: "art-md" } }).queryKey, {
    artifact: {
      id: "art-md",
      name: "audit.md",
      version: 2,
      fileName: "audit.md",
      mimeType: "text/markdown",
      size: 1024,
      url: "/api/artifacts/art-md/versions/2",
      botId: "default",
      sessionId: 1,
      createdAt: "2026-12-23T00:00:00Z",
      modifiedAt: "2026-12-23T00:00:00Z",
    },
    versions: [
      {
        version: 2,
        fileName: "audit.md",
        mimeType: "text/markdown",
        size: 1024,
        url: "/api/artifacts/art-md/versions/2",
        botId: "default",
        sessionId: 1,
        requestId: "req-1",
        sourcePath: "audit.md",
        createdAt: "2026-12-23T00:00:00Z",
      },
    ],
  });

  const htmlArtifactId = "0197777a-7ac0-7c3e-979b-46c6fe840e17";

  client.setQueryData(listArtifactVersionsOptions({ path: { artifactId: htmlArtifactId } }).queryKey, {
    artifact: {
      id: htmlArtifactId,
      name: "mockups.html",
      version: 3,
      fileName: "mockups.html",
      mimeType: "text/html; charset=utf-8",
      size: 2048,
      url: `/api/artifacts/${htmlArtifactId}/versions/3`,
      botId: "default",
      sessionId: 1,
      createdAt: "2026-12-23T00:00:00Z",
      modifiedAt: "2026-12-23T00:00:00Z",
    },
    versions: [
      {
        version: 3,
        fileName: "mockups.html",
        mimeType: "text/html; charset=utf-8",
        size: 2048,
        url: `/api/artifacts/${htmlArtifactId}/versions/3`,
        botId: "default",
        sessionId: 1,
        requestId: "req-2",
        sourcePath: "mockups.html",
        createdAt: "2026-12-23T00:00:00Z",
      },
    ],
  });

  const mdHtml = await renderNode(
    createElement(VersionCard, {
      version: { id: "art-md", version: 2, name: "audit.md", url: "/api/artifacts/art-md/versions/2" },
      allowHtmlPreview: true,
    }),
    client,
  );

  expect(mdHtml).toContain('data-collapsed="true"');
  expect(mdHtml).toContain("audit.md");
  expect(mdHtml).toContain(">Open<");

  const htmlPreview = await renderNode(
    createElement(VersionCard, {
      version: {
        id: htmlArtifactId,
        version: 3,
        name: "mockups.html",
        url: `/api/artifacts/${htmlArtifactId}/versions/3`,
      },
      allowHtmlPreview: true,
    }),
    client,
  );

  expect(htmlPreview).toContain('data-collapsed="false"');
  expect(htmlPreview).toContain("Collapse");
  expect(htmlPreview).toContain('aria-expanded="true"');
  expect(htmlPreview).toContain("<iframe");
});

test("Error, RetryNotice, and Notification render on the unified Editorial Rail", async () => {
  const items: Item[] = [
    { kind: "error", id: "e1", reason: "HTTP 429", aborted: false },
    { kind: "error", id: "e2", reason: "Stopped by owner", aborted: true },
  ];

  const html = await renderNode(
    createElement(
      "div",
      null,
      createElement(Transcript, {
        sessionId: 1,
        items,
        notifications: [{ id: "1", at: Date.now(), text: "Scheduled check passed." }],
        running: false,
        retry: () => {},
        canRetry: true,
      }),
      createElement(RetryNotice, { retry: { attempt: 2, at: Date.now() + 5000, reason: "rate limit" } }),
    ),
  );

  expect(html).toContain('data-tone="error"');
  expect(html).toContain('data-tone="muted"');
  expect(html).toContain('data-tone="notice"');
  expect(html).toContain("The bot could not finish");
  expect(html).toContain("Run stopped");
  expect(html).toContain("Provider error · retry 2");
  expect(html).toContain("Scheduled check passed.");
});
