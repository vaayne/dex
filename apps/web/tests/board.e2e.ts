import { createHmac, randomInt, randomUUID } from "node:crypto";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createAutomation,
  createPluginSource,
  createTask,
  deletePlugin,
  splitTask,
  getBoardAttention,
  getMainSession,
  getTask,
  installPlugin,
  listHeldEvents,
  listPlugins,
  runAutomation,
  sendMessage,
  setPluginEnabled,
  setPluginSourceSecret,
  updateBot,
  updateTask,
} from "../src/api/generated/sdk.gen";

// Tests share a server. Snapshot existing attention before this test adds any work.
async function attentionBaseline(client: ReturnType<typeof createClient>) {
  const [{ data: board }, { data: held }] = await Promise.all([
    getBoardAttention({ client, throwOnError: true }),
    listHeldEvents({ client, throwOnError: true }),
  ]);

  return (
    board.sessions.filter((session) => session.question || session.state === "attention").length +
    board.taskReviews.length +
    (board.taskAttention?.length ?? 0) +
    board.results.length +
    board.automations.filter((automation) => automation.setup).length +
    held.total
  );
}

function boardLabel(count: number) {
  return count === 0 ? "Board" : `Board, ${count} ${count === 1 ? "item needs" : "items need"} attention`;
}

test("preloads Task Detail on hover and keeps Board visible while it loads", async ({
  app,
  browser,
  screen,
}) => {
  // Given a cold Task Detail chunk on a slow connection.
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
    body: { title: "A Task from another Bot", assigneeBotId: bot.id },
    throwOnError: true,
  });

  const editor = browser.tabs().find((tab) => tab.isActive());

  if (!editor) throw new Error("The unfiltered Board tab is not open");
  const observer = await browser.newTab();
  await app.open("/board?bot=default");
  await expect(screen.getByRole("combobox", "Assignee Bot")).toHaveValue("default");
  await expect(screen.getByRole("link", new RegExp(other.title))).toHaveCount(0);

  await editor.activate();
  await screen.getByRole("combobox", "Assignee Bot").selectOption({ value: "default" });
  await screen.getByRole("textbox", "Task title").fill("Plan the next release");
  await screen.getByRole("button", "Add", { exact: true }).tap();
  await observer.activate();

  const added = screen.getByRole("link", /Plan the next release/);
  await expect(added).toBeVisible({ timeout: 4_000 });
  await expect(added).toHaveAttribute("href", /^\/board\/T-\d+$/);
  await expect(screen.getByRole("link", new RegExp(other.title))).toHaveCount(0);
  await screen.getByRole("button", "Dex", { exact: true }).tap();
  await expect(browser).toHaveURL("/board");
  await expect(screen.getByRole("link", new RegExp(other.title))).toBeVisible();
});

test("edits a Task and replies with its Assignee from the Task timeline", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: assignee } = await createBot({
    client,
    body: { name: "Task composer Bot", provider: "faux", modelId: "echo", runnerId: "local" },
    throwOnError: true,
  });

  const { data: task } = await createTask({
    client,
    body: { title: "Fix the sign-in flow", assigneeBotId: "default" },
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
  await screen.getByRole("button", "Add note", { exact: true }).tap();
  await expect(screen.getByRole("link", "review notes", { exact: true })).toBeVisible();
  await expect(screen.getByRole("region", "Sessions", { exact: true })).toHaveCount(0);

  const assigneeButton = screen.getByRole("button", "Assignee Bot", { exact: true });
  await assigneeButton.tap();
  await screen.getByRole("button", assignee.name, { exact: true }).tap();
  await expect(assigneeButton).toContainText(assignee.name);

  await screen.getByRole("button", "Reviewer: None", { exact: true }).tap();
  await screen.getByLabel("Reviewer", { exact: true }).selectOption({ value: "owner" });
  await screen.getByRole("button", "Save", { exact: true }).tap();
  await expect(screen.getByRole("button", "Reviewer: Owner", { exact: true })).toBeVisible();

  const status = screen.getByRole("button", "Status", { exact: true });
  await status.tap();
  await screen.getByRole("button", "In Progress", { exact: true }).tap();
  await expect(status).toContainText("In Progress");
  expect(revisions).toHaveLength(3);
  expect(revisions.every((revision) => /^\d+$/.test(revision ?? ""))).toBe(true);
  expect(new Set(revisions).size).toBe(3);

  const prompt = "Confirm the sign-in changes";
  await note.fill(prompt);
  await screen.getByRole("button", `Send to ${assignee.name}`, { exact: true }).tap();
  const delivery = screen.getByRole("link", "Open delivery session", { exact: true });
  const { data: moving } = await getTask({ client, path: { taskKey: task.key }, throwOnError: true });
  const sessionId = moving.task.responsibleSessionId;

  if (!sessionId) throw new Error("Starting the Task must create a delivery Session");
  await expect(browser).toHaveURL(path);
  await expect(delivery).toHaveAttribute("href", `/b/${assignee.id}/s/${sessionId}`);
  await delivery.tap();
  await expect(browser).toHaveURL(`/b/${assignee.id}/s/${sessionId}`);
  const reply = screen.getByRole("article").filter({ hasText: /echo:.*Dex Task:/s });
  await expect(reply.filter({ hasText: prompt }).last()).toContainText(prompt);

  await app.open(path);
  // A streamed reply can appear before recovery settles and records a new Task revision.
  const timeline = screen.getByRole("region", "Timeline", { exact: true });

  const recovery = timeline.getByText(
    "The recovery check did not establish a next step. Owner review is needed.",
    { exact: true },
  );

  await expect(recovery).toHaveCount(1);
  await expect(recovery).toBeVisible();
  await expect(timeline.getByText(prompt)).toBeVisible();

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
  await status.tap();
  await screen.getByRole("button", "In Review", { exact: true }).tap();
  await expect(screen.getByRole("region", "In Review", { exact: true })).toBeVisible();
  await screen.getByRole("button", "Approve", { exact: true }).tap();
  await expect(screen.getByText(/approved/i)).toBeVisible();

  await status.tap();
  await screen.getByRole("button", "In Progress", { exact: true }).tap();
  await screen.getByRole("navigation", "Breadcrumb").getByRole("link", "Board", { exact: true }).tap();
  await expect(screen.getByRole("link", /Fix the sign-in flow/)).toBeVisible();
  // Close the reopened task so its background recovery does not mutate later shared-server tests.
  await updateTask({
    client,
    path: { taskKey: task.key },
    body: { status: "cancelled" },
    throwOnError: true,
  });
});

test("unblocks a subtask by approving its dependency from Board", async ({ app, browser, screen }) => {
  await app.open("/board");

  const origin = new URL(await browser.url());

  if (origin.hostname !== "127.0.0.1") throw new Error("Use the local test server");

  const client = createClient({ baseUrl: origin.origin });

  const baseline = await attentionBaseline(client);

  const { data: reviewerBot } = await createBot({
    client,
    body: { name: "Dependency fixture", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: parent } = await createTask({
    client,
    body: { title: "Release a build", assigneeBotId: "default" },
    throwOnError: true,
  });

  const { data: upstream } = await splitTask({
    client,
    path: { taskKey: parent.key },
    body: {
      title: "Verify the build",
      assigneeBotId: reviewerBot.id,
      status: "in_progress",
      reviewer: "owner",
    },
    throwOnError: true,
  });

  await app.open(`/board/${parent.key}`);
  await screen.getByRole("button", "Subtask", { exact: true }).tap();
  await screen.getByRole("textbox", "Subtask title").fill("Publish the build");
  await screen.getByRole("button", "Add subtask", { exact: true }).tap();
  await screen.getByRole("link", /Publish the build/).tap();
  const publishPath = new URL(await browser.url()).pathname;

  await screen.getByRole("button", "Dependency", { exact: true }).tap();
  await screen.getByLabel("Sibling task").selectOption({ value: upstream.key });
  await screen.getByRole("button", "Add dependency", { exact: true }).tap();
  await expect(screen.getByText("Blocked", { exact: true })).toBeVisible();

  await app.open("/board");
  await expect(screen.getByRole("region", "Blocked", { exact: true })).toHaveCount(0);
  const upNext = screen.getByRole("region", "Up Next", { exact: true });
  await expect(upNext.getByRole("link", /Publish the build.*Blocked/)).toBeVisible();
  // upstream settles in_progress with needs_attention, while blocked Publish stays out of attention.
  await expect(screen.getByRole("link", boardLabel(baseline + 1), { exact: true })).toBeVisible();

  await updateTask({
    client,
    path: { taskKey: upstream.key },
    body: { status: "in_review" },
    throwOnError: true,
  });
  const needsYou = screen.getByRole("main").getByRole("region", "Needs you", { exact: true });
  // The stream refreshes Board after another client requests review.
  await expect(needsYou.getByRole("link", /Verify the build/)).toBeVisible({ timeout: 4000 });
  await expect(screen.getByRole("link", boardLabel(baseline + 1), { exact: true })).toBeVisible();
  const reviewStatus = screen.getByRole("link", `${reviewerBot.name}, Needs attention`, { exact: true });
  await expect(reviewStatus).toBeVisible();
  await needsYou.getByRole("button", "Approve", { exact: true }).tap();
  await expect(needsYou.getByRole("link", /Verify the build/)).toHaveCount(0);
  await expect(screen.getByRole("link", boardLabel(baseline), { exact: true })).toBeVisible();
  await expect(reviewStatus).toHaveCount(0);

  await app.open(publishPath);
  await expect(screen.getByRole("heading", "Publish the build")).toBeVisible();
  await expect(screen.getByText("Blocked", { exact: true })).toHaveCount(0);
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
        taskId: task.key,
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

test("answers questions and resolves automation updates directly from Board", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const origin = new URL(await browser.url());

  if (origin.hostname !== "127.0.0.1") throw new Error("Use the local test server");
  const client = createClient({ baseUrl: origin.origin });
  client.interceptors.error.use(
    (error, response, request) =>
      new Error(`${request.method} ${request.url}: ${response?.status} ${JSON.stringify(error)}`),
  );

  const baseline = await attentionBaseline(client);

  const { data: bot } = await createBot({
    client,
    body: { name: "Board fixture", provider: "faux", modelId: "tool", runnerId: "local" },
    throwOnError: true,
  });

  const { data: unconfigured } = await createBot({
    client,
    body: { name: "Board setup fixture", provider: "", modelId: "", runnerId: "local" },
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
      name: "Board changed fixture",
      enabled: false,
      prompt: 'automation_report {"outcome":"changed","summary":"A new item appeared"}',
    },
    throwOnError: true,
  });

  await createAutomation({
    client,
    path: { botId: unconfigured.id },
    body: { ...routine, name: "Board missing model fixture", enabled: true, prompt: "Check board" },
    throwOnError: true,
  });
  await runAutomation({ client, path: { botId: bot.id, automationId: changed.id }, throwOnError: true });
  const { data: main } = await getMainSession({ client, path: { botId: bot.id }, throwOnError: true });
  await sendMessage({
    client,
    path: { botId: bot.id, sessionId: main.id },
    body: {
      id: randomUUID(),
      text: 'ask_user {"question":"Which color should the bot use?","options":["Blue","Green"]}',
    },
    throwOnError: true,
  });

  await app.open(`/b/${bot.id}`);
  await expect(screen.getByRole("button", "A Blue", { exact: true })).toBeVisible();

  // The stream refreshes Board if the initial response comes before settlement.
  await app.open("/board");

  const update = screen
    .getByRole("region", "Updates", { exact: true })
    .getByRole("button", /^Board changed fixture/);

  await expect(update).toBeVisible({ timeout: 15_000 });
  await expect(screen.getByRole("link", boardLabel(baseline + 3), { exact: true })).toBeVisible();

  // The tool fixture expects a tool call as input. Use echo for the owner's answer.
  await updateBot({
    client,
    path: { botId: bot.id },
    body: { name: bot.name, provider: "faux", modelId: "echo", thinkingLevel: "off", runnerId: "local" },
    throwOnError: true,
  });
  await expect(screen.getByText("Board missing model fixture", { exact: true })).toBeVisible();
  await expect(screen.getByRole("link", "Configure model")).toBeVisible();

  await screen.getByRole("button", "Blue", { exact: true }).tap();
  await expect(screen.getByText("Which color should the bot use?", { exact: true })).toHaveCount(0);
  await expect(screen.getByRole("link", boardLabel(baseline + 2), { exact: true })).toBeVisible();

  const resultRead = async () => {
    const { data } = await getBoardAttention({ client, throwOnError: true });

    return data.results.find((result) => result.automationId === changed.id)?.read;
  };

  expect(await resultRead()).toBe(false);
  await update.tap();
  await expect(screen.getByText("A new item appeared", { exact: true })).toBeVisible();
  await expect.poll(resultRead).toBe(true);
  await screen.getByRole("button", "Done", { exact: true }).tap();
  await expect(screen.getByRole("link", boardLabel(baseline + 1), { exact: true })).toBeVisible();
  await expect(screen.getByText("Board changed fixture", { exact: true })).toHaveCount(0);
});

type LocalWebhookEvent = {
  type: string;
  changeKey: string;
  objects: { type: string; key: string }[];
  title?: string;
  content: string;
};

test("sees Source events on the Task and decides held events on Board", async ({ app, browser, screen }) => {
  await app.open("/board");
  const origin = new URL(await browser.url()).origin;

  if (new URL(origin).hostname !== "127.0.0.1") throw new Error("Use the local test server");
  const client = createClient({ baseUrl: origin });
  const secret = "local browser test webhook secret only";
  const { data: plugins } = await listPlugins({ client, throwOnError: true });

  if (plugins.installed.some((plugin) => plugin.manifest.name === "webhook"))
    throw new Error("Another test left the webhook plugin installed");
  const builtin = plugins.builtins.find((plugin) => plugin.manifest.name === "webhook");

  if (!builtin) throw new Error("The webhook plugin is not offered");
  await installPlugin({
    client,
    body: { builtin: "webhook", digest: builtin.digest, permissions: builtin.permissions },
    throwOnError: true,
  });

  try {
    await setPluginEnabled({
      client,
      path: { name: "webhook" },
      body: { enabled: true },
      throwOnError: true,
    });

    async function source(name: string, taskBotId: string) {
      const { data } = await createPluginSource({
        client,
        path: { name: "webhook" },
        body: { name, enabled: true, config: {}, taskBotId, holdUnmatched: true },
        throwOnError: true,
      });

      await setPluginSourceSecret({
        client,
        path: { name: "webhook", sourceId: data.id, secret: "webhookSecret" },
        body: { value: secret },
        throwOnError: true,
      });

      return data;
    }

    async function deliver(hookPath: string, delivery: string, event: LocalWebhookEvent) {
      const body = JSON.stringify({ ...event, occurredAt: new Date().toISOString() });

      const response = await fetch(`${origin}${hookPath}`, {
        method: "POST",
        headers: {
          "X-Dex-Delivery": delivery,
          "X-Dex-Signature": `sha256=${createHmac("sha256", secret).update(body).digest("hex")}`,
        },
        body,
      });

      if (response.status !== 204) throw new Error(`Local delivery: ${response.status}`);
    }

    // Given a Source that opens Tasks, and a Source that holds its events for the Owner.
    const issues = await source("Board issues", "default");
    const reviews = await source("Board reviews", "");
    const key = String(randomInt(1_000_000, 1_000_000_000));
    const issue = [{ type: "issue", key }];

    // When an issue opens a Task and gets an update.
    const title = `Board issue ${key}`;
    await deliver(issues.hookPath, `issue-${key}`, {
      type: "issue.opened",
      changeKey: `issue:${key}`,
      objects: issue,
      title,
      content: "Review login fix",
    });
    await screen.getByRole("link", new RegExp(title)).tap();
    await expect(screen.getByRole("heading", title)).toBeVisible();
    const taskPath = new URL(await browser.url()).pathname;

    const { data: detail } = await getTask({
      client,
      path: { taskKey: taskPath.slice("/board/".length) },
      throwOnError: true,
    });

    // Then the Task shows the link and the external entries.
    await expect(screen.getByText(`issue ${key} · webhook/${issues.id}`)).toBeVisible();
    await expect(screen.getByText("External", { exact: true }).first()).toBeVisible();
    await deliver(issues.hookPath, `comment-${key}`, {
      type: "issue.commented",
      changeKey: `comment:${key}`,
      objects: issue,
      content: "Update on the same issue",
    });
    await expect(screen.getByText(/Update on the same issue/)).toBeVisible();

    // When two events of unlinked PRs wait on Board, the Owner dismisses one and attaches the other.
    const review = (n: string, text: string) =>
      deliver(reviews.hookPath, `review-${key}-${n}`, {
        type: "review.submitted",
        changeKey: `review:${key}:${n}`,
        objects: [{ type: "pull_request", key: n }],
        content: text,
      });

    await review("43", "Review to dismiss from Board");
    await review("44", "Review to attach from Board");
    await app.open("/board");
    const dismiss = screen.getByRole("listitem").filter({ hasText: "Review to dismiss from Board" });
    const attach = screen.getByRole("listitem").filter({ hasText: "Review to attach from Board" });
    await dismiss.getByRole("button", "Dismiss", { exact: true }).tap();
    await expect(dismiss).toHaveCount(0);
    await attach.getByRole("combobox", "Task", { exact: true }).selectOption({ value: detail.task.id });
    await attach.getByRole("button", "Attach", { exact: true }).tap();
    await expect(attach).toHaveCount(0);

    // Then the Task shows the attached event and its link.
    await app.open(taskPath);
    await expect(screen.getByText(/Review to attach from Board/)).toBeVisible();
    await expect(screen.getByText(`pull_request 44 · webhook/${reviews.id}`)).toBeVisible();
  } finally {
    await deletePlugin({ client, path: { name: "webhook" }, throwOnError: true });
  }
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
    await expect(screen.getByText(title, { exact: true })).toBeVisible();
    await expect(screen.getByText("Loading attention items…")).toBeVisible();
  } finally {
    respond.resolve();
  }
});

test("shows when recovery needs the Owner and resumes in a fresh delivery Session", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Recovery fixture", provider: "faux", modelId: "echo", runnerId: "local" },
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
    const row = needsYou.getByRole("link", new RegExp(`${task.title}.*Needs attention`));
    await expect(row).toBeVisible({ timeout: 15_000 });
    await expect(
      screen.getByRole("region", "In Progress", { exact: true }).getByRole("link", new RegExp(task.title)),
    ).toHaveCount(0);
    await row.click();
    await expect(browser).toHaveURL(`/board/${task.key}`);
    await expect(screen.getByText("Needs attention", { exact: true })).toBeVisible();
    await expect(screen.getByText(/The recovery check did not establish a next step/)).toHaveCount(1);

    await screen.getByRole("button", "Resume delivery", { exact: true }).tap();
    const delivery = screen.getByRole("link", "Delivery session", { exact: true });
    await expect(delivery).not.toHaveAttribute("href", `/b/${bot.id}/s/${task.responsibleSessionId}`);
    const { data: resumed } = await getTask({ client, path, throwOnError: true });
    const replacement = resumed.task.responsibleSessionId;

    expect(replacement).toBeTruthy();
    expect(replacement).not.toBe(task.responsibleSessionId);
    await expect(delivery).toHaveAttribute("href", `/b/${bot.id}/s/${replacement}`);
  } finally {
    await updateTask({ client, path, body: { status: "cancelled" }, throwOnError: true });
  }
});

test("groups Board into Needs you, In Progress, and Up Next with pinned anomalies", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Lane fixture", provider: "faux", modelId: "echo", runnerId: "local" },
    throwOnError: true,
  });

  const { data: parent } = await createTask({
    client,
    body: { title: `Parent ready ${randomUUID()}`, assigneeBotId: bot.id, status: "ready" },
    throwOnError: true,
  });

  const { data: ownerReview } = await splitTask({
    client,
    path: { taskKey: parent.key },
    body: {
      title: `Owner review ${randomUUID()}`,
      assigneeBotId: bot.id,
      status: "in_progress",
      reviewer: "owner",
    },
    throwOnError: true,
  });

  await updateTask({
    client,
    path: { taskKey: ownerReview.key },
    body: { status: "in_review" },
    throwOnError: true,
  });

  const { data: otherReview } = await createTask({
    client,
    body: { title: `Unassigned review ${randomUUID()}`, assigneeBotId: bot.id, status: "in_progress" },
    throwOnError: true,
  });

  await updateTask({
    client,
    path: { taskKey: otherReview.key },
    body: { status: "in_review" },
    throwOnError: true,
  });

  const { data: stoppedInProgress } = await createTask({
    client,
    body: { title: `Stopped active ${randomUUID()}`, assigneeBotId: bot.id, status: "in_progress" },
    throwOnError: true,
  });

  await updateTask({
    client,
    path: { taskKey: stoppedInProgress.key },
    body: { deliveryAction: "stop" },
    throwOnError: true,
  });

  const { data: blockedUpNext } = await splitTask({
    client,
    path: { taskKey: parent.key },
    body: {
      title: `Blocked ready ${randomUUID()}`,
      assigneeBotId: bot.id,
      status: "ready",
      dependsOn: [ownerReview.key],
    },
    throwOnError: true,
  });

  const { data: backlog } = await createTask({
    client,
    body: { title: `Backlog item ${randomUUID()}`, assigneeBotId: bot.id, status: "backlog" },
    throwOnError: true,
  });

  try {
    await app.open(`/board?bot=${bot.id}`);

    const needsYou = screen.getByRole("main").getByRole("region", "Needs you", { exact: true });
    await expect(needsYou.getByRole("link", new RegExp(ownerReview.title))).toBeVisible();
    await expect(needsYou.getByRole("button", "Approve", { exact: true })).toBeVisible();
    await expect(needsYou.getByRole("link", new RegExp(`${otherReview.title}.*In Review`))).toBeVisible();
    await expect(needsYou.getByText("2", { exact: true })).toBeVisible();

    const inProgress = screen.getByRole("region", "In Progress", { exact: true });
    await expect(
      inProgress.getByRole("link", new RegExp(`${stoppedInProgress.title}.*Stopped`)),
    ).toBeVisible();
    await expect(inProgress.getByRole("link", new RegExp(otherReview.title))).toHaveCount(0);

    await expect(screen.getByRole("region", "Blocked", { exact: true })).toHaveCount(0);
    await expect(screen.getByRole("region", "Ready", { exact: true })).toHaveCount(0);
    await expect(screen.getByRole("region", "Later", { exact: true })).toHaveCount(0);

    const upNext = screen.getByRole("region", "Up Next", { exact: true });
    await expect(upNext.getByRole("link", new RegExp(`${blockedUpNext.title}.*Blocked`))).toBeVisible();
    await expect(upNext.getByRole("link", new RegExp(parent.title))).toBeVisible();
    await expect(upNext.getByRole("link", new RegExp(backlog.title))).toBeVisible();

    // Verify blocked item is pinned above normal ready, and ready is above backlog.
    const upNextOrder = await browser.evaluate(
      ({ blockedTitle, readyTitle, backlogTitle }) => {
        const section = document.querySelector('section[aria-label="Up Next"]');

        const links = [...(section?.querySelectorAll("a[data-board-row]") ?? [])].map(
          (el) => el.textContent ?? "",
        );

        return {
          blockedIdx: links.findIndex((text) => text.includes(blockedTitle)),
          readyIdx: links.findIndex((text) => text.includes(readyTitle)),
          backlogIdx: links.findIndex((text) => text.includes(backlogTitle)),
        };
      },
      { blockedTitle: blockedUpNext.title, readyTitle: parent.title, backlogTitle: backlog.title },
    );

    expect(upNextOrder.blockedIdx).toBe(0);
    expect(upNextOrder.readyIdx).toBeGreaterThan(upNextOrder.blockedIdx);
    expect(upNextOrder.backlogIdx).toBeGreaterThan(upNextOrder.readyIdx);

    // One-click open from non-owner in_review row in Needs you.
    await needsYou.getByRole("link", new RegExp(otherReview.title)).click();
    await expect(browser).toHaveURL(`/board/${otherReview.key}`);
    await expect(screen.getByRole("heading", otherReview.title, { exact: true })).toBeVisible();

    // Hides In Progress column when its only task closes.
    await app.open(`/board?bot=${bot.id}`);
    await updateTask({
      client,
      path: { taskKey: stoppedInProgress.key },
      body: { status: "cancelled" },
      throwOnError: true,
    });
    await expect(screen.getByRole("region", "In Progress", { exact: true })).toHaveCount(0);
  } finally {
    await Promise.all([
      updateTask({ client, path: { taskKey: ownerReview.key }, body: { status: "cancelled" } }),
      updateTask({ client, path: { taskKey: otherReview.key }, body: { status: "cancelled" } }),
      updateTask({ client, path: { taskKey: stoppedInProgress.key }, body: { status: "cancelled" } }),
      updateTask({ client, path: { taskKey: blockedUpNext.key }, body: { status: "cancelled" } }),
      updateTask({ client, path: { taskKey: backlog.key }, body: { status: "cancelled" } }),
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
    "Line 5: Preserve mobile 44px touch targets and Teapot Precision tokens across viewports.",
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
