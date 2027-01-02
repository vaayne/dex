import { randomUUID } from "node:crypto";
import { copyFile, mkdir, rm } from "node:fs/promises";
import { join } from "node:path";
import { publishArtifact } from "./fixtures/artifact";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import type { TaskSummary } from "../src/api/generated/types.gen";
import {
  createBot,
  createAutomation,
  createProject,
  createTask,
  deleteArtifact,
  getBoardAttention,
  getMainSession,
  getTask,
  runAutomation,
  sendMessage,
  updateBot,
  updateTask,
} from "../src/api/generated/sdk.gen";

async function sendDeliveryCommand(client: ReturnType<typeof createClient>, task: TaskSummary, text: string) {
  const sessionId = task.responsibleSessionId;

  if (!sessionId) throw new Error("Missing the delivery Session");

  await sendMessage({
    client,
    path: { botId: task.assigneeBotId, sessionId },
    body: { id: randomUUID(), text },
    throwOnError: true,
  });
}

function submitReview(client: ReturnType<typeof createClient>, task: TaskSummary, result: string) {
  return sendDeliveryCommand(
    client,
    task,
    `task_update ${JSON.stringify({ id: task.key, status: "in_review", result })}`,
  );
}

test("preloads Task Detail on hover and keeps Board visible while it loads", async ({
  app,
  browser,
  screen,
}) => {
  // Below the split view breakpoint, Board does not load the selected detail on mount.
  await browser.setViewport({ width: 900, height: 800 });
  const chunk = /\/assets\/task-detail-[^/]+\.js$/;
  const release = Promise.withResolvers<void>();
  await browser.route(chunk, async (route) => {
    await release.promise;
    await route.continue();
  });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: task } = await createTask({
    client,
    body: { title: `Cold detail ${randomUUID()}`, assigneeBotId: "default" },
    throwOnError: true,
  });

  await app.open("/board");
  const link = screen.getByRole("link", new RegExp(task.title));

  try {
    // When the user hovers, the chunk starts downloading before the click.
    await Promise.all([browser.waitForRequest(chunk, { timeout: 5_000 }), link.hover()]);
    await link.click();

    // Then the already loaded Board remains visible until the new page can render.
    await expect(browser).toHaveURL(`/board/${task.key}`);
    await expect(screen.getByRole("heading", "Board", { exact: true })).toBeVisible();
  } finally {
    release.resolve();
  }

  await expect(screen.getByRole("heading", task.title, { exact: true })).toBeVisible();
});

test("quick-adds a Task and shows it live on another Bot-filtered Board", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Filtered Board fixture", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: other } = await createTask({
    client,
    body: { title: `A Task from another Bot ${randomUUID()}`, assigneeBotId: bot.id },
    throwOnError: true,
  });

  const editor = browser.tabs().find((tab) => tab.isActive());

  if (!editor) throw new Error("The unfiltered Board tab is not open");
  const observer = await browser.newTab();
  await app.open("/board?bot=default");
  await expect(screen.getByRole("combobox", "Assignee Bot")).toHaveValue("default");
  await expect(screen.getByRole("link", new RegExp(other.title))).toHaveCount(0);

  await editor.activate();
  const title = `Plan the next release ${randomUUID()}`;
  await screen.getByRole("combobox", "Assignee Bot").selectOption({ value: "default" });
  await screen.getByRole("textbox", "Task title").fill(title);
  await screen.getByRole("button", "Add", { exact: true }).tap();
  await observer.activate();

  const added = screen.getByRole("link", new RegExp(title));
  await expect(added).toBeVisible({ timeout: 4_000 });
  await expect(added).toHaveAttribute("href", /^\/board\/T-\d+$/);
  await expect(screen.getByRole("link", new RegExp(other.title))).toHaveCount(0);
  await screen.getByRole("combobox", "Filter Board by Bot").selectOption({ value: "" });
  await expect(screen.getByRole("link", new RegExp(other.title))).toBeVisible();
});

test("edits a Task and answers a delivery question from its Timeline", async ({ app, browser, screen }) => {
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: assignee } = await createBot({
    client,
    body: {
      name: `Task composer Bot ${randomUUID().slice(0, 8)}`,
      provider: "faux",
      modelId: "tool",
    },
    throwOnError: true,
  });

  const { data: task } = await createTask({
    client,
    body: { title: `Fix the sign-in flow ${randomUUID()}`, assigneeBotId: "default" },
    throwOnError: true,
  });

  const path = `/board/${task.key}`;
  const revisions: (string | undefined)[] = [];
  await browser.route(`**/api/tasks/${task.key}`, async (route) => {
    if (route.request.method === "PATCH") revisions.push(route.request.headers["if-match"]);
    await route.continue();
  });
  await app.open(path);

  const note = screen.getByRole("textbox", "Task note");
  await note.fill("See the [review notes](https://example.test/review).");
  await screen.getByRole("button", "Send", { exact: true }).tap();
  await expect(screen.getByRole("link", "review notes", { exact: true })).toBeVisible();
  await expect(screen.getByRole("region", "Sessions", { exact: true })).toHaveCount(0);

  const assigneeButton = screen.getByRole("button", "Executor Bot", { exact: true });
  await assigneeButton.tap();
  await screen.getByRole("button", assignee.name, { exact: true }).tap();
  await expect(assigneeButton).toContainText(assignee.name);

  const status = screen.getByRole("button", "Status", { exact: true });
  await status.tap();
  await screen.getByRole("button", "In Progress", { exact: true }).tap();
  // The tool fixture can stop before the next render. Check the delivery state.
  await expect(screen.getByRole("link", "Delivery session", { exact: true })).toBeVisible();
  expect((await getTask({ client, path: { taskKey: task.key }, throwOnError: true })).data.task.status).toBe(
    "in_progress",
  );
  expect(revisions).toHaveLength(2);
  expect(revisions.every((revision) => /^\d+$/.test(revision ?? ""))).toBe(true);
  expect(new Set(revisions).size).toBe(2);

  const question = "Which sign-in flow should we check?";
  const answer = "Passkey";
  const prompt = `ask_user ${JSON.stringify({ question, options: [answer, "Password"] })}`;
  await note.fill(prompt);
  await screen.getByRole("button", "Send", { exact: true }).tap();
  const { data: moving } = await getTask({ client, path: { taskKey: task.key }, throwOnError: true });
  const sessionId = moving.task.responsibleSessionId;

  if (!sessionId) throw new Error("Starting the Task must create a delivery Session");
  await expect(browser).toHaveURL(path);
  const delivery = screen.getByRole("link", "Delivery session", { exact: true });
  await expect(delivery).toHaveAttribute("href", `/b/${assignee.id}/s/${sessionId}`);
  await delivery.tap();
  await expect(browser).toHaveURL(`/b/${assignee.id}/s/${sessionId}`);
  await expect(
    screen.getByRole("region", "Question from the bot", { exact: true }).getByText(question, { exact: true }),
  ).toBeVisible({ timeout: 15_000 });

  await app.open(path);
  const timeline = screen.getByRole("region", "Timeline", { exact: true });
  await expect(timeline.getByText(prompt, { exact: true })).toBeVisible();

  const timelineOrder = await browser.evaluate((sentPrompt) => {
    const section = document.querySelector('section[aria-label="Timeline"]');
    const composer = section?.querySelector('textarea[aria-label="Task note"]');
    const list = section?.querySelector("ol");

    const composerBeforeList = Boolean(
      composer && list && (composer.compareDocumentPosition(list) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0,
    );

    const items = [...(list?.querySelectorAll(":scope > li") ?? [])].map((item) => item.textContent ?? "");
    const promptIndex = items.findIndex((text) => text.includes(sentPrompt));
    const noteIndex = items.findIndex((text) => text.includes("review notes"));

    return { composerBeforeList, promptIndex, noteIndex };
  }, prompt);

  expect(timelineOrder.composerBeforeList).toBe(true);
  expect(timelineOrder.promptIndex).toBeGreaterThanOrEqual(0);
  expect(timelineOrder.noteIndex).toBeGreaterThan(timelineOrder.promptIndex);

  const option = screen.getByRole("button", answer, { exact: true });
  await expect(option).toBeVisible();
  await note.fill("Use the existing test account.");
  await timeline.getByRole("button", "Send", { exact: true }).tap();
  await expect(
    timeline.getByRole("listitem").getByText("Use the existing test account.", { exact: true }),
  ).toBeVisible();
  const { data: afterNote } = await getTask({ client, path: { taskKey: task.key }, throwOnError: true });

  expect(afterNote.questions.map(({ text }) => text)).toContain(question);
  await option.tap();
  await expect(option).toHaveCount(0);
  await expect(timeline.getByText(answer, { exact: true })).toBeVisible();

  const result = "Verified sign-in with the test account.";
  await submitReview(client, moving.task, result);
  await expect(status).toContainText("In review", { timeout: 15_000 });
  await expect(screen.getByText(result, { exact: true }).first()).toBeVisible();
  await status.tap();
  await screen.getByRole("button", "Done", { exact: true }).tap();
  await expect(status).toContainText("Done");
  await expect(screen.getByText(/You moved to Done/)).toBeVisible();

  await status.tap();
  await screen.getByRole("button", "In Progress", { exact: true }).tap();
  await screen.getByRole("navigation", "Breadcrumb").getByRole("link", "Board", { exact: true }).tap();
  await expect(screen.getByRole("link", new RegExp(task.title)).first()).toBeVisible();
  // Close the reopened task so its background recovery does not mutate later shared-server tests.
  await updateTask({
    client,
    path: { taskKey: task.key },
    body: { status: "cancelled" },
    throwOnError: true,
  });
});

test("opens a collaborator Session from a Board Task", async ({ app, browser, screen }) => {
  await app.open("/board");

  const origin = new URL(await browser.url());

  if (origin.hostname !== "127.0.0.1") throw new Error("Use the local test server");

  const client = createClient({ baseUrl: origin.origin });

  const { data: owner } = await createBot({
    client,
    body: { name: "Board owner fixture", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: collaborator } = await createBot({
    client,
    body: { name: "Board reviewer fixture", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: task } = await createTask({
    client,
    body: { title: "Ship a shared Task", assigneeBotId: owner.id, status: "in_progress" },
    throwOnError: true,
  });

  const path = { taskKey: task.key };

  await app.open(`/board/${task.key}`);
  await expect(screen.getByRole("heading", task.title)).toBeVisible();

  const delivery = task.responsibleSessionId;

  if (!delivery) throw new Error("Missing the responsible Session");

  async function startChild(title: string, sessionId: number, bot?: string) {
    await sendMessage({
      client,
      path: { botId: owner.id, sessionId },
      body: {
        id: randomUUID(),
        text: `session_new ${JSON.stringify({ title, bot, message: "Check the change", provider: "faux", modelId: "echo" })}`,
      },
      throwOnError: true,
    });
  }

  await startChild("Implement the change", delivery);
  await startChild("Review the change", delivery, collaborator.id);
  const sessions = screen.getByRole("region", "Sessions", { exact: true });
  await expect(sessions.getByText(collaborator.name, { exact: true })).toBeVisible({ timeout: 15_000 });
  await expect(sessions.getByRole("link", "Implement the change", { exact: true })).toBeVisible();
  const { data: detail } = await getTask({ client, path, throwOnError: true });
  const review = detail.sessions.find((session) => session.botId === collaborator.id);

  if (!review) throw new Error("Missing the collaborator Session");
  await screen.getByRole("link", "Review the change", { exact: true }).tap();
  expect(new URL(await browser.url()).pathname).toBe(`/b/${collaborator.id}/s/${review.sessionId}`);
  await updateTask({ client, path, body: { status: "done" }, throwOnError: true });
});

test("uses Board to find questions and handle automation results", async ({ app, browser, screen }) => {
  await app.open("/");
  const origin = new URL(await browser.url());

  if (origin.hostname !== "127.0.0.1") throw new Error("Use the local test server");
  const client = createClient({ baseUrl: origin.origin });
  client.interceptors.error.use(
    (error, response, request) =>
      new Error(`${request.method} ${request.url}: ${response?.status} ${JSON.stringify(error)}`),
  );

  await browser.setViewport({ width: 1440, height: 880 });
  const marker = randomUUID().slice(0, 8);
  const question = `Which color should the bot use for ${marker}?`;
  const setupName = `Board missing model fixture ${marker}`;
  const summary = `A new item appeared for ${marker}`;

  const { data: bot } = await createBot({
    client,
    body: { name: "Board fixture", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: unconfigured } = await createBot({
    client,
    body: { name: "Board setup fixture", provider: "", modelId: "" },
    throwOnError: true,
  });

  const routine = {
    schedule: { kind: "daily", time: "09:00" },
    timeZone: "UTC",
    session: "new",
    notification: { mode: "none" },
  } as const;

  const { data: changed } = await createAutomation({
    client,
    path: { botId: bot.id },
    body: {
      ...routine,
      name: `Board changed fixture ${marker}`,
      enabled: false,
      prompt: `automation_report ${JSON.stringify({ outcome: "changed", summary })}`,
    },
    throwOnError: true,
  });

  await createAutomation({
    client,
    path: { botId: unconfigured.id },
    body: { ...routine, name: setupName, enabled: true, prompt: "Check board" },
    throwOnError: true,
  });
  await runAutomation({ client, path: { botId: bot.id, automationId: changed.id }, throwOnError: true });
  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  await sendMessage({
    client,
    path: { botId: bot.id, sessionId: main.id },
    body: {
      id: randomUUID(),
      text: `ask_user ${JSON.stringify({ question, options: ["Blue", "Green"] })}`,
    },
    throwOnError: true,
  });

  await app.open(`/b/${bot.id}`);
  await expect(screen.getByRole("button", "A Blue", { exact: true })).toBeVisible();

  // The stream refreshes Board if the initial response comes before settlement.
  await app.open("/board");

  const panel = screen.getByRole("main").getByRole("region", "Needs you", { exact: true });
  const updates = screen.getByRole("main").getByRole("region", "Updates", { exact: true });
  const result = updates.getByRole("button", new RegExp(`^${changed.name}`));

  const questionLink = browser.locator(`section[aria-label="Needs you"] a[href="/b/${bot.id}"]`);

  await expect(result).toBeVisible({ timeout: 15_000 });
  await expect(panel.getByText(question, { exact: true })).toBeVisible();
  await expect(questionLink).toHaveAttribute("href", `/b/${bot.id}`);

  const configure = `Configure model for ${setupName}`;
  await panel.getByRole("link", configure, { exact: true }).click();
  await expect(browser).toHaveURL(`/b/${unconfigured.id}/bot`);
  await app.open("/board");

  // The tool fixture expects a tool call as input. Use echo for the owner's answer.
  await updateBot({
    client,
    path: { botId: bot.id },
    body: { name: bot.name, provider: "faux", modelId: "echo", thinkingLevel: "off" },
    throwOnError: true,
  });
  await questionLink.click();
  await screen.getByRole("button", "A Blue", { exact: true }).tap();
  await app.open("/board");
  await expect(panel.getByText(question, { exact: true })).toHaveCount(0);
  await result.tap();
  await expect
    .poll(async () => {
      const { data } = await getBoardAttention({ client, throwOnError: true });

      return data.results.find((item) => item.automationId === changed.id)?.read;
    })
    .toBe(true);
  await expect(result).toBeVisible();
  await updates.getByRole("button", "Done", { exact: true }).tap();
  await expect(result).toHaveCount(0);
});

test("shows tasks while attention is still loading", async ({ app, browser, screen }) => {
  const respond = Promise.withResolvers<void>();
  await browser.route("**/api/board/attention", async (route) => {
    await respond.promise;
    await route.continue();
  });

  try {
    await app.open("/board");
    const client = createClient({ baseUrl: new URL(await browser.url()).origin });
    const title = `Independent task ${randomUUID()}`;

    await createTask({
      client,
      body: { title, status: "ready", assigneeBotId: "default" },
      throwOnError: true,
    });
    await expect(screen.getByRole("link", new RegExp(title))).toBeVisible();
    await expect(screen.getByRole("heading", "Board", { exact: true })).toBeVisible();
  } finally {
    respond.resolve();
  }
});

test("shows when delivery stops without finishing and restarts in the same delivery Session", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 900, height: 800 });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Recovery fixture", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: task } = await createTask({
    client,
    body: { title: `Verify before release ${randomUUID()}`, assigneeBotId: bot.id, status: "in_progress" },
    throwOnError: true,
  });

  const path = { taskKey: task.key };

  try {
    await app.open("/board");
    const needsYou = screen.getByRole("main").getByRole("region", "Needs you", { exact: true });
    const row = needsYou.getByRole("link", new RegExp(task.title));
    await expect(row).toBeVisible({ timeout: 15_000 });
    await expect(
      screen.getByRole("region", "In progress", { exact: true }).getByRole("link", new RegExp(task.title)),
    ).toHaveCount(0);
    await row.click();
    await expect(browser).toHaveURL(`/board/${task.key}`);
    await expect(screen.getByText("Needs attention", { exact: true })).toBeVisible();
    await expect(screen.getByText(/Task delivery stopped without finishing/)).toHaveCount(1);

    await screen.getByRole("button", "Stop delivery", { exact: true }).tap();
    const status = screen.getByRole("button", "Status", { exact: true });
    await expect(status).toContainText("Ready");
    await status.tap();
    await screen.getByRole("button", "In Progress", { exact: true }).tap();
    const delivery = screen.getByRole("link", "Delivery session", { exact: true });
    await expect(delivery).toBeVisible();
    await expect(delivery).toHaveAttribute("href", `/b/${bot.id}/s/${task.responsibleSessionId}`);
    const { data: restarted } = await getTask({ client, path, throwOnError: true });
    expect(restarted.task.responsibleSessionId).toBe(task.responsibleSessionId);
  } finally {
    await updateTask({ client, path, body: { status: "cancelled" }, throwOnError: true });
  }
});

test("groups Board into Needs you, In progress, and Up Next", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 900, height: 800 });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Lane fixture", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: parent } = await createTask({
    client,
    body: { title: `Parent ready ${randomUUID()}`, assigneeBotId: bot.id, status: "ready" },
    throwOnError: true,
  });

  const { data: ownerReview } = await createTask({
    client,
    body: {
      title: `Review one ${randomUUID()}`,
      assigneeBotId: bot.id,
      status: "in_progress",
    },
    throwOnError: true,
  });

  const { data: otherReview } = await createTask({
    client,
    body: { title: `Review two ${randomUUID()}`, assigneeBotId: bot.id, status: "in_progress" },
    throwOnError: true,
  });

  const { data: activeInProgress } = await createTask({
    client,
    body: { title: `Active in progress ${randomUUID()}`, assigneeBotId: bot.id, status: "in_progress" },
    throwOnError: true,
  });

  try {
    await submitReview(client, ownerReview, "Verified the first deliverable.");
    await submitReview(client, otherReview, "Verified the second deliverable.");
    await sendDeliveryCommand(
      client,
      activeInProgress,
      'monitor_create {"command":"tail -f /dev/null","wake":"none"}',
    );
    await expect
      .poll(
        async () => {
          const { data } = await getTask({
            client,
            path: { taskKey: activeInProgress.key },
            throwOnError: true,
          });

          return data.task.workState;
        },
        { timeout: 15_000 },
      )
      .toBe("working");

    await app.open(`/board?bot=${bot.id}`);

    const needsYou = screen.getByRole("main").getByRole("region", "Needs you", { exact: true });
    await expect(needsYou.getByRole("link", new RegExp(ownerReview.title))).toBeVisible();
    await expect(needsYou.getByRole("link", new RegExp(`${otherReview.title}.*In review`))).toBeVisible();
    await expect(needsYou.getByRole("heading", "Needs you 2", { exact: true })).toBeVisible();

    const inProgress = screen.getByRole("region", "In progress", { exact: true });
    await expect(inProgress.getByRole("link", new RegExp(activeInProgress.title))).toBeVisible();
    await expect(inProgress.getByRole("link", new RegExp(otherReview.title))).toHaveCount(0);

    await expect(screen.getByRole("region", "Blocked", { exact: true })).toHaveCount(0);
    await expect(screen.getByRole("region", "Ready", { exact: true })).toHaveCount(0);
    await expect(screen.getByRole("region", "Later", { exact: true })).toHaveCount(0);

    const upNext = screen.getByRole("region", "Up Next", { exact: true });
    await expect(upNext.getByRole("link", new RegExp(parent.title))).toBeVisible();

    // Each review opens its Task and browser Back restores the filtered Board.
    await needsYou.getByRole("link", new RegExp(otherReview.title)).click();
    await expect(browser).toHaveURL(`/board/${otherReview.key}`);
    await expect(screen.getByRole("heading", otherReview.title, { exact: true })).toBeVisible();
    await browser.back();
    await expect(screen.getByRole("combobox", "Filter Board by Bot")).toHaveValue(bot.id);
    await expect(needsYou.getByRole("link", new RegExp(ownerReview.title))).toBeVisible();

    // Stopping an in_progress task returns it to Up Next (ready) without Stopped text,
    // and hides the In Progress column when empty.
    await app.open(`/board?bot=${bot.id}`);
    await updateTask({
      client,
      path: { taskKey: activeInProgress.key },
      body: { deliveryAction: "stop" },
      throwOnError: true,
    });
    await expect(screen.getByRole("region", "In progress", { exact: true })).toHaveCount(0);
    const upNextAfterStop = screen.getByRole("region", "Up Next", { exact: true });
    await expect(upNextAfterStop.getByRole("link", new RegExp(activeInProgress.title))).toBeVisible();
    await expect(upNextAfterStop.getByText(/Stopped/)).toHaveCount(0);
  } finally {
    await Promise.all([
      updateTask({ client, path: { taskKey: ownerReview.key }, body: { status: "cancelled" } }),
      updateTask({ client, path: { taskKey: otherReview.key }, body: { status: "cancelled" } }),
      updateTask({ client, path: { taskKey: activeInProgress.key }, body: { status: "cancelled" } }),
      updateTask({ client, path: { taskKey: parent.key }, body: { status: "cancelled" } }),
    ]);
  }
});

test("collapses a long Task brief by default and expands it on demand", async ({ app, browser, screen }) => {
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const longGoal = [
    "Line 1: Audit every open lane on Board for density and keyboard navigation.",
    "Line 2: Keep Needs You as the single primary focal anchor on the page.",
    "Line 3: Verify Task Detail places the composer directly above a newest-first timeline.",
    "Line 4: Confirm the right context rail only renders when context cards exist.",
    "Line 5: Preserve mobile 44px touch targets and Dex Design System tokens across viewports.",
  ].join("\n");

  const { data: task } = await createTask({
    client,
    body: {
      title: `Long brief ${randomUUID()}`,
      assigneeBotId: "default",
      status: "ready",
      note: longGoal,
    },
    throwOnError: true,
  });

  try {
    await app.open(`/board/${task.key}`);
    const expand = screen.getByRole("button", "Show full brief", { exact: true });
    await expect(expand).toBeVisible();
    await expect(expand).toHaveAttribute("aria-expanded", "false");

    await expand.tap();
    const collapse = screen.getByRole("button", "Collapse brief", { exact: true });
    await expect(collapse).toBeVisible();
    await expect(collapse).toHaveAttribute("aria-expanded", "true");
  } finally {
    await updateTask({ client, path: { taskKey: task.key }, body: { status: "cancelled" } });
  }
});

test("waits for external progress and resumes the original delivery", async ({ app, browser, screen }) => {
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Wait fixture " + randomUUID().slice(0, 8), provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: task } = await createTask({
    client,
    body: { title: `External review ${randomUUID()}`, assigneeBotId: bot.id, status: "in_progress" },
    throwOnError: true,
  });

  try {
    // The Owner can wait for a review and resume the same delivery.
    await app.open(`/board/${task.key}`);
    await screen.getByRole("button", "Add wait").click();
    await browser.locator('input[name="reason"]').fill("Maintainer review");
    await screen.getByRole("button", "Save wait").click();
    await expect(screen.getByRole("button", "Resume")).toBeVisible();
    await app.open("/board");
    const waiting = screen.getByRole("region", "Waiting", { exact: true });
    await expect(waiting.getByRole("link", /Maintainer review/)).toBeVisible();
    await expect(
      screen.getByRole("region", "In progress", { exact: true }).getByRole("link", new RegExp(task.title)),
    ).toHaveCount(0);
    await expect(waiting.getByRole("combobox")).toHaveCount(0);
    await expect(waiting.getByText("Manual")).toHaveCount(0);
    await waiting.getByRole("link", /Maintainer/).click();
    await screen.getByRole("button", "Resume").click();
    await expect(screen.getByRole("button", "Resume")).toHaveCount(0);
    const resumed = await getTask({ client, path: { taskKey: task.key }, throwOnError: true });
    expect(resumed.data.task.responsibleSessionId).toBe(task.responsibleSessionId);
  } finally {
    await updateTask({
      client,
      path: { taskKey: task.key },
      body: { status: "cancelled" },
      throwOnError: true,
    });
  }
});

test("controls a delivery check without resuming the task", async ({ app, browser, screen }) => {
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Check fixture", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: task } = await createTask({
    client,
    body: { title: "Check " + randomUUID(), assigneeBotId: bot.id, status: "in_progress" },
    throwOnError: true,
  });

  try {
    await sendDeliveryCommand(
      client,
      task,
      'monitor_create {"prompt":"Build result","command":"printf pending","wait":true,"paused":true}',
    );
    await app.open(`/board/${task.key}`);
    const more = screen.getByRole("button", "More wait actions");

    await more.click();
    await screen.getByRole("menuitem", "Check daily").click();
    await expect(screen.getByText(/Build result.*Daily.*Next check/).first()).toBeVisible();
    await more.click();
    await screen.getByRole("menuitem", "Turn checks off").click();
    await expect(screen.getByText(/Build result.*Checks off/).first()).toBeVisible();
    await more.click();
    await screen.getByRole("menuitem", "Custom frequency").click();
    await browser.locator('input[name="minutes"]').fill("90");
    await screen.getByRole("button", "Save frequency").click();
    await expect(screen.getByText(/Build result.*90 min.*Next check/).first()).toBeVisible();
    await more.click();
    await screen.getByRole("menuitem", "Check now").click();
    await more.click();
    await screen.getByRole("menuitem", "Stop waiting without resuming").click();
    await expect(more).toHaveCount(0);
  } finally {
    await updateTask({
      client,
      path: { taskKey: task.key },
      body: { status: "cancelled" },
      throwOnError: true,
    });
  }
});

test("reviews items together before sending one request for changes", async ({ app, browser, screen }) => {
  // Given a delivery with two observations.
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Review " + randomUUID().slice(0, 8), provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: task } = await createTask({
    client,
    body: { title: "Review " + randomUUID(), assigneeBotId: bot.id, status: "in_progress" },
    throwOnError: true,
  });

  const path = { taskKey: task.key };
  const data = process.env.DEX_E2E_DATA_DIR || join(process.cwd(), ".e2e", "data");
  const workspace = join(data, "agents", bot.id, "workspace");
  const file = `review-${task.key}.png`;
  let artifactId = "";

  try {
    if (!task.responsibleSessionId) throw new Error("Missing the delivery Session");
    const session = { botId: bot.id, sessionId: task.responsibleSessionId };

    await mkdir(workspace, { recursive: true });
    await copyFile("public/assets/dex-favicon-32.png", join(workspace, file));
    const old = await publishArtifact(client, session, file);

    artifactId = old.id;
    await copyFile("public/assets/dex-touch-180.png", join(workspace, file));
    const current = await publishArtifact(client, session, file, { id: artifactId, version: 2 });
    const images = { afterUrl: current.url, mobileAfterUrl: current.url };

    const review = {
      type: "delivery",
      summary: "Provider settings",
      gap: "No phone test",
      next: "Check the list",
      items: [
        { number: 1, change: "List", sample: "Desktop", after: "Usage", beforeUrl: old.url, ...images },
        { number: 2, change: "Form", sample: "Phone", after: "Name", mobileBeforeUrl: old.url, ...images },
      ],
    };

    await sendDeliveryCommand(
      client,
      task,
      `task_update ${JSON.stringify({ id: task.key, status: "in_review", result: review.summary, review })}`,
    );
    await app.open("/board/" + task.key);
    // The full Review card is immediately visible inline without opening a drawer.
    const reviewCard = screen.getByRole("region", "Review", { exact: true });
    await expect(reviewCard).toBeVisible();
    await expect(reviewCard.getByText(review.summary, { exact: true })).toBeVisible();
    await expect(reviewCard.getByRole("button", "通过", { exact: true })).toBeVisible();
    // When the Owner opens the full-screen review and writes two comments.
    await reviewCard.getByRole("button", "Full screen", { exact: true }).click();
    const dialog = screen.getByRole("dialog", "Review");
    const feedback = dialog.getByRole("textbox", "Feedback");
    const image = browser.locator('[role="dialog"] img');

    // Each device has a baseline for only one item.
    await dialog.getByRole("button", "修改前").click();
    await expect(image).toHaveAttribute("src", old.url);
    await dialog.getByRole("button", "Phone").click();
    await expect(image).toHaveAttribute("src", current.url);
    await feedback.fill("Show limits");
    await dialog.getByRole("button", "Next item").click();
    await dialog.getByRole("button", "Phone").click();
    await dialog.getByRole("button", "修改前").click();
    await expect(image).toHaveAttribute("src", old.url);
    await dialog.getByRole("button", "Desktop").click();
    await expect(image).toHaveAttribute("src", current.url);
    await feedback.fill("Show type");
    await dialog.getByRole("button", "Previous item").click();
    await expect(feedback).toHaveValue("Show limits");
    await expect(dialog.getByRole("button", "通过")).toBeDisabled();
    await dialog.getByRole("button", /请求修改/).click();
    // Then only confirmation sends the batch and returns the task to work.
    const before = await getTask({ client, path, throwOnError: true });
    expect(before.data.task.status).toBe("in_review");
    await dialog.getByRole("button", "发送意见").click();
    await expect(dialog).toHaveCount(0);
    const after = await getTask({ client, path, throwOnError: true });
    expect(after.data.task.status).toBe("in_progress");
    expect(after.data.entries.filter((e) => e.items?.length).map((e) => e.items?.map((i) => i.text))).toEqual(
      [["Show limits", "Show type"]],
    );
  } finally {
    await rm(join(workspace, file), { force: true });

    if (artifactId) await deleteArtifact({ client, path: { artifactId }, throwOnError: true });
    await updateTask({ client, path, body: { status: "cancelled" }, throwOnError: true });
  }
});

test("shows structured Task sections with Sessions above Timeline and Task context in chat", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: `Task layout ${randomUUID().slice(0, 6)}`, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: task } = await createTask({
    client,
    body: {
      title: `Inspect task layout ${randomUUID().slice(0, 6)}`,
      assigneeBotId: bot.id,
      status: "in_progress",
      note: "Ship a clear Task detail layout.",
    },
    throwOnError: true,
  });

  try {
    if (!task.responsibleSessionId) throw new Error("Expected a responsible session");

    // Full Task page shows separate Goal card, Sessions above Timeline, and no Session tab.
    await app.open(`/board/${task.key}`);
    await expect(screen.getByRole("group", "Task view")).toHaveCount(0);
    await expect(screen.getByRole("region", "Goal", { exact: true })).toBeVisible();
    await expect(screen.getByRole("region", "Sessions", { exact: true })).toBeVisible();
    await expect(screen.getByRole("region", "Timeline", { exact: true })).toBeVisible();

    const ordered = await browser.evaluate(() => {
      const sessions = document.querySelector('section[aria-label="Sessions"]');
      const timeline = document.querySelector('section[aria-label="Timeline"]');

      return Boolean(
        sessions && timeline && sessions.compareDocumentPosition(timeline) & Node.DOCUMENT_POSITION_FOLLOWING,
      );
    });

    expect(ordered).toBe(true);

    // Desktop /board navigates directly to full-width /board/$taskKey.
    await app.open(`/board?bot=${bot.id}`);
    await screen.getByRole("link", new RegExp(task.title)).click();
    await expect(browser).toHaveURL(`/board/${task.key}`);
    await expect(screen.getByRole("region", "Goal", { exact: true })).toBeVisible();
    await expect(screen.getByRole("region", "Sessions", { exact: true })).toBeVisible();

    // Clicking the Session link opens the standalone Session view with the inline Task key link in the header.
    await screen.getByRole("link", "Delivery session", { exact: true }).click();
    await expect(browser).toHaveURL(`/b/${bot.id}/s/${task.responsibleSessionId}`);
    await expect(browser.locator("[data-task-context-bar]")).toHaveCount(0);
    const header = browser.locator("header.dex-chat-titlebar");
    await expect(browser.locator("header.dex-chat-titlebar #page-title")).toContainText(task.title);
    const taskLink = header.getByRole("link", `${task.key}: Open Task Timeline`);
    await expect(taskLink).toBeVisible();
    await expect(taskLink).toHaveText(task.key);
    await taskLink.click();
    await expect(browser).toHaveURL(`/board/${task.key}`);
    await expect(screen.getByRole("textbox", "Task note")).toBeVisible();

    // Mobile touch viewport: single-line Chat header keeps the compact Task key link with no second bar.
    await browser.setViewport({ width: 390, height: 844 });
    await app.open(`/b/${bot.id}/s/${task.responsibleSessionId}`);
    await expect(browser.locator("[data-task-context-bar]")).toHaveCount(0);
    const mobileHeader = browser.locator("header.dex-chat-titlebar");
    await expect(mobileHeader).toBeVisible();
    const mobileTaskLink = mobileHeader.getByRole("link", `${task.key}: Open Task Timeline`);
    await expect(mobileTaskLink).toBeVisible();
    await expect(mobileTaskLink).toHaveText(task.key);
    await expect(mobileHeader).not.toContainText(bot.name);
    expect(
      await browser.evaluate(() => document.documentElement.scrollWidth - window.innerWidth),
    ).toBeLessThanOrEqual(0);
    await mobileTaskLink.click();
    await expect(browser).toHaveURL(`/board/${task.key}`);
    await app.open(`/b/${bot.id}/s/${task.responsibleSessionId}`);
    await screen.getByRole("button", "Board", { exact: true }).click();
    await expect(screen.getByTestId("session-rail")).toBeVisible();
    await expect(screen.getByRole("link", `Back to ${bot.name} Main`)).toBeVisible();
  } finally {
    await updateTask({
      client,
      path: { taskKey: task.key },
      body: { status: "cancelled" },
      throwOnError: true,
    });
  }
});

test("Board owner filter keeps executor questions visible under the Task owner on desktop and mobile", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: project } = await createProject({
    client,
    body: { name: `OwnerQ ${randomUUID().slice(0, 6)}` },
    throwOnError: true,
  });

  const { data: executor } = await createBot({
    client,
    body: { name: `Executor ${randomUUID().slice(0, 6)}`, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: task } = await createTask({
    client,
    body: {
      title: `Cross-bot owner question ${randomUUID().slice(0, 6)}`,
      projectId: project.id,
      assigneeBotId: executor.id,
    },
    throwOnError: true,
  });

  const { data: initialAttention } = await getBoardAttention({ client, throwOnError: true });

  await browser.route("**/api/board/attention*", async (route) => {
    await route.fulfill({
      status: 200,
      json: {
        ...initialAttention,
        sessions: [
          ...initialAttention.sessions,
          {
            botId: executor.id,
            id: task.responsibleSessionId ?? 999999,
            title: task.title,
            main: false,
            busy: false,
            state: "attention",
            taskKey: task.key,
            question: { id: "q-owner-filter", text: "Confirm cross-bot question?", options: ["Yes"] },
          },
        ],
      },
    });
  });

  try {
    await browser.setViewport({ width: 1280, height: 800 });
    await app.open("/board?bot=coordinator");
    await expect(screen.getByText("Confirm cross-bot question?")).toBeVisible();

    await app.open(`/board?bot=${executor.id}`);
    await expect(screen.getByText("Confirm cross-bot question?")).toHaveCount(0);

    await app.open(`/board?project=${project.id}`);
    await expect(screen.getByText("Confirm cross-bot question?")).toBeVisible();

    await browser.setViewport({ width: 390, height: 844 });
    await app.open("/board?bot=coordinator");
    await expect(screen.getByText("Confirm cross-bot question?")).toBeVisible();
  } finally {
    await browser.unroute("**/api/board/attention*");
    await updateTask({
      client,
      path: { taskKey: task.key },
      body: { status: "cancelled" },
      throwOnError: true,
    });
  }
});
