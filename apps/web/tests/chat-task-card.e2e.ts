import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { randomUUID } from "node:crypto";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  getMainSession,
  getSessionHistory,
  getTask,
  listTasks,
  sendMessage,
  updateTask,
} from "../src/api/generated/sdk.gen";

test("renders live interactive TaskCard in chat with zero N+1, inline actions, timeline, and mobile ergonomics", async ({
  app,
  screen,
  browser,
}) => {
  await app.open("/");
  const origin = new URL(await browser.url());

  if (origin.hostname !== "127.0.0.1") throw new Error("Use the local test server");

  const client = createClient({ baseUrl: origin.origin });

  const { data: bot } = await createBot({
    client,
    body: {
      name: `TaskCard ${randomUUID().slice(0, 6)}`,
      provider: "faux",
      modelId: "tool",
      runnerId: "local",
    },
    throwOnError: true,
  });

  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  const mainPath = `/b/${bot.id}`;
  const detailRequests: string[] = [];

  await browser.setViewport({ width: 1280, height: 800 });
  await app.open(mainPath);

  await browser.route("**/api/tasks/*", async (route) => {
    if (route.request.method === "GET") {
      const path = new URL(route.request.url).pathname;

      if (/^\/api\/tasks\/T-\d+$/.test(path)) detailRequests.push(path);
    }

    await route.continue();
  });

  // 1. Create a ready task via chat tool call; card auto-promotes with zero detail fetches.
  const initialTitle = `Ship live task card ${randomUUID().slice(0, 6)}`;

  await sendMessage({
    client,
    path: { botId: bot.id, sessionId: main.id },
    body: {
      id: randomUUID(),
      text: `task_new ${JSON.stringify({ title: initialTitle, status: "ready", note: "Initial brief" })}`,
    },
    throwOnError: true,
  });

  let taskKey = "";

  await expect
    .poll(
      async () => {
        const { data: listed } = await listTasks({
          client,
          query: { includeClosed: true },
          throwOnError: true,
        });

        const found = listed.tasks.find((item) => item.title === initialTitle);

        if (found) taskKey = found.key;

        return found?.key;
      },
      { timeout: 15_000 },
    )
    .toBeDefined();

  const card = screen.getByRole("region", `Task ${taskKey}: ${initialTitle}`, { exact: true });

  await expect(card).toBeVisible({ timeout: 15_000 });
  await expect(card.getByText("Ready", { exact: true })).toBeVisible();
  await expect(card.getByText("Initial brief", { exact: true })).toBeVisible();
  await expect(card.getByRole("button", "Start", { exact: true })).toBeVisible();

  // Zero N+1: collapsed card must NOT fetch GET /api/tasks/T-...
  expect(detailRequests).toEqual([]);

  // Non-status task_update (rename) does NOT create a second card; existing card updates live.
  const renamedTitle = `${initialTitle} v2`;

  await sendMessage({
    client,
    path: { botId: bot.id, sessionId: main.id },
    body: {
      id: randomUUID(),
      text: `task_update ${JSON.stringify({ id: taskKey, title: renamedTitle })}`,
    },
    throwOnError: true,
  });

  const renamedCard = screen.getByRole("region", `Task ${taskKey}: ${renamedTitle}`, { exact: true });

  await expect(renamedCard).toBeVisible({ timeout: 15_000 });
  expect(
    await browser.evaluate((key) => document.querySelectorAll(`[data-task-card="${key}"]`).length, taskKey),
  ).toBe(1);
  expect(detailRequests).toEqual([]);

  // 2. Click Start directly on collapsed card -> transitions to in_progress.
  await renamedCard.getByRole("button", "Start", { exact: true }).click();
  await expect(renamedCard.getByRole("button", "Open session", { exact: true })).toBeVisible({
    timeout: 15_000,
  });
  expect(detailRequests).toEqual([]);

  // 3. Expand card -> triggers on-demand GET /api/tasks/T-... and shows timeline + inline composer.
  await renamedCard.getByRole("button", `Expand ${taskKey} details`, { exact: true }).click();
  await expect
    .poll(() => detailRequests.filter((path) => path === `/api/tasks/${taskKey}`).length)
    .toBeGreaterThanOrEqual(1);

  const instruction = "Please verify mobile touch targets";

  await renamedCard.getByRole("textbox", `Instruction for ${taskKey}`, { exact: true }).fill(instruction);
  await renamedCard.getByRole("button", "Send", { exact: true }).click();
  await expect(renamedCard.getByText(instruction, { exact: true }).first()).toBeVisible({ timeout: 15_000 });

  // Verify the instruction was also delivered to the task's responsible session.
  const { data: afterSend } = await getTask({ client, path: { taskKey }, throwOnError: true });

  expect(afterSend.task.responsibleSessionId).toBeDefined();
  const deliverySessionId = afterSend.task.responsibleSessionId!;

  await expect
    .poll(
      async () => {
        const { data: deliverySession } = await getSessionHistory({
          client,
          path: { botId: bot.id, sessionId: deliverySessionId },
          query: { before: Number.MAX_SAFE_INTEGER },
          throwOnError: true,
        });

        return deliverySession.items.some((item) => item.kind === "user" && item.text.includes(instruction));
      },
      { timeout: 15_000 },
    )
    .toBe(true);

  // 4. Collapse card, then move task to in_review with a PR mention.
  // Collapsed card must reflect live listTasks updates immediately without stale detailQuery data or new detail fetches.
  await renamedCard.getByRole("button", `Collapse ${taskKey} details`, { exact: true }).click();
  const detailCountBeforeReview = detailRequests.length;

  await updateTask({
    client,
    path: { taskKey },
    headers: { "If-Match": afterSend.task.revision },
    body: { reviewerKind: "owner" },
    throwOnError: true,
  });

  await sendMessage({
    client,
    path: { botId: bot.id, sessionId: deliverySessionId },
    body: {
      id: randomUUID(),
      taskId: afterSend.task.id,
      text: `task_update ${JSON.stringify({ id: taskKey, status: "in_review", result: "Ready in PR #284" })}`,
    },
    throwOnError: true,
  });

  await expect(renamedCard.getByText("In Review", { exact: true })).toBeVisible({ timeout: 15_000 });
  await expect(renamedCard.getByText("Ready in PR #284", { exact: true })).toBeVisible();
  await expect(renamedCard.getByText("PR #284", { exact: true }).first()).toBeVisible();
  expect(detailRequests.length).toBe(detailCountBeforeReview);

  await renamedCard.getByRole("button", "Approve", { exact: true }).first().click();
  await expect(renamedCard.getByText("Done", { exact: true })).toBeVisible({ timeout: 15_000 });

  await renamedCard.getByRole("button", `Expand ${taskKey} details`, { exact: true }).click();
  await renamedCard.getByRole("button", "Reopen", { exact: true }).click();
  await expect(renamedCard.getByText("Ready", { exact: true })).toBeVisible({ timeout: 15_000 });

  await renamedCard.getByRole("button", "Cancel", { exact: true }).click();
  await expect(renamedCard.getByText("Cancelled", { exact: true })).toBeVisible({ timeout: 15_000 });

  // 5. Open on Board link navigates to /board/$taskKey.
  const boardLink = renamedCard.getByRole("link", "Open on Board", { exact: true });

  await expect(boardLink).toBeVisible();
  await boardLink.click();
  await expect.poll(async () => new URL(await browser.url()).pathname).toBe(`/board/${taskKey}`);

  // 6. Mobile 390px viewport: no horizontal overflow and touch targets >= 44px.
  await browser.setViewport({ width: 390, height: 844 });
  await app.open(mainPath);
  await expect(renamedCard).toBeVisible({ timeout: 15_000 });
  await expect
    .poll(() => browser.evaluate(() => document.documentElement.scrollWidth))
    .toBeLessThanOrEqual(390);

  await renamedCard.getByRole("button", `Expand ${taskKey} details`, { exact: true }).tap();
  await expect(renamedCard.getByRole("button", "Reopen", { exact: true })).toBeVisible();
  await expect
    .poll(() => browser.evaluate(() => document.documentElement.scrollWidth))
    .toBeLessThanOrEqual(390);

  const buttonHeights = await browser.evaluate((key) => {
    const root = document.querySelector(`[data-task-card="${key}"]`);

    if (!root) return [];

    const heights: number[] = [];

    for (const el of root.querySelectorAll("button, a")) {
      const text = el.textContent?.trim() ?? "";

      if (
        text === "Reopen" ||
        text === "Open on Board" ||
        el.getAttribute("aria-label")?.includes("details")
      ) {
        heights.push(Math.round(el.getBoundingClientRect().height));
      }
    }

    return heights;
  }, taskKey);

  expect(buttonHeights.length).toBeGreaterThanOrEqual(3);

  for (const height of buttonHeights) {
    expect(height).toBeGreaterThanOrEqual(44);
  }
});
