import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  getTask,
  listTasks,
  setSessionSettings,
  sendMessage,
  createProject,
  updateBot,
  updateProject,
} from "../src/api/generated/sdk.gen";

test("Project Main keeps a draft separate from another Project and Dex", async ({ app, browser, screen }) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  await updateBot({
    client,
    path: { botId: "default" },
    body: { name: "Dex", provider: "faux", modelId: "echo", thinkingLevel: "off" },
    throwOnError: true,
  });
  const projects = screen.getByRole("navigation", "Projects", { exact: true });
  const bots = screen.getByRole("navigation", "Bots", { exact: true });

  async function create(name: string) {
    await projects.getByRole("button", "New project").tap();
    const dialog = screen.getByRole("dialog", "Create project");
    await dialog.getByLabel("Project name").fill(name);
    await dialog.getByRole("button", "Create project").tap();
    await expect(browser).toHaveURL(/\/b\/coordinator\/s\/\d+$/);
    const box = screen.getByRole("textbox", "Message Coordinator");
    await box.fill(name + " message");
    await box.press("Enter");
    await expect(screen.getByText("echo: " + name + " message", { exact: true })).toBeVisible();
    await box.fill(name + " draft");

    return new URL(await browser.url()).pathname;
  }

  const first = await create("Dex");
  await create("Beta");
  await bots.getByRole("link", /^Dex(?:,|$)/).tap();
  const direct = screen.getByRole("textbox", "Message Dex");
  const fork = screen.getByRole("button", "Fork from here", { exact: true });
  const edit = screen.getByRole("button", "Edit in new session", { exact: true });

  await expect(direct).toHaveValue("");
  await direct.fill("Direct chat");
  await direct.press("Enter");
  await expect(screen.getByText("echo: Direct chat", { exact: true })).toBeVisible();
  await expect(fork.first()).toBeVisible();
  await expect(edit.first()).toBeVisible();
  await browser.locator(`#desktop-sidebar nav[aria-label="Projects"] a[href="${first}"]`).tap();
  await expect(screen.getByRole("textbox", "Message Coordinator")).toHaveValue("Dex draft");
  await expect(screen.getByRole("button", "Copy message", { exact: true })).toHaveCount(1);
  await screen.getByText("echo: Dex message", { exact: true }).hover();
  await app.screenshot("project-after");
  await expect(fork.first()).toBeVisible();
  await expect(edit.first()).toBeVisible();
  await expect(screen.getByText("echo: Beta message", { exact: true })).not.toBeVisible();
});

test("the open sidebar receives Project creation and rename from another client", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const projects = screen.getByRole("navigation", "Projects", { exact: true });
  await expect(projects).toBeVisible();
  const name = "Other window " + crypto.randomUUID();
  const { data } = await createProject({ client, body: { name }, throwOnError: true });
  await expect(projects.getByRole("link", name, { exact: true })).toBeVisible();
  await updateProject({
    client,
    path: { projectId: data.id },
    body: { name: name + " renamed" },
    throwOnError: true,
  });
  await expect(projects.getByRole("link", name + " renamed", { exact: true })).toBeVisible();
  await expect(projects.getByRole("link", name, { exact: true })).not.toBeVisible();
});

test("Cherry and Dex track separate Tasks with one Coder", async ({ app, browser, screen }) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: coder } = await createBot({
    client,
    body: { name: "Coder " + crypto.randomUUID().slice(0, 6), provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const title = "Check " + crypto.randomUUID().slice(0, 8);

  async function assign(name: string) {
    const { data: p } = await createProject({ client, body: { name }, throwOnError: true });
    const path = { botId: "coordinator", sessionId: p.mainSessionId };
    await setSessionSettings({
      client,
      path,
      body: { provider: "faux", modelId: "tool", thinkingLevel: "off" },
      throwOnError: true,
    });
    await sendMessage({
      client,
      path,
      body: {
        id: crypto.randomUUID(),
        text: "task_new " + JSON.stringify({ title, status: "in_progress", assigneeBotId: coder.id }),
      },
      throwOnError: true,
    });

    return p;
  }

  const [cherry, dex] = await Promise.all([assign("Cherry"), assign("Dex")]);
  await app.open("/b/" + coder.id);
  const direct = screen.getByRole("textbox", "Message " + coder.name);
  await direct.fill("Direct chat");
  await direct.press("Enter");
  await expect(screen.getByText("Direct chat", { exact: true }).first()).toBeVisible();

  async function approve(p: typeof cherry) {
    await app.open("/b/coordinator/s/" + p.mainSessionId);
    const { data: list } = await listTasks({ client, throwOnError: true });
    const matches = list.tasks.filter((t) => t.title === title && t.projectId === p.id);
    expect(matches).toHaveLength(1);
    const taskKey = matches[0]!.key;
    const card = screen.getByRole("region", "Task " + taskKey + ": " + title, { exact: true });
    await expect(card).toBeVisible();
    const { data: detail } = await getTask({ client, path: { taskKey }, throwOnError: true });
    await sendMessage({
      client,
      path: { botId: coder.id, sessionId: detail.task.responsibleSessionId! },
      body: {
        id: crypto.randomUUID(),
        text:
          "task_update " + JSON.stringify({ id: taskKey, status: "in_review", result: "Verified " + p.name }),
      },
      throwOnError: true,
    });
    await expect(card.getByText("Verified " + p.name, { exact: true })).toBeVisible({ timeout: 15000 });
    await card.getByRole("button", "Approve", { exact: true }).first().click();
    await expect(card.getByText("Done", { exact: true })).toBeVisible();
    await app.screenshot("approved-" + p.name);
  }

  await approve(cherry);
  await approve(dex);
});

test("New session keeps an explicit clear across Bot changes and resets it on reopen", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: project } = await createProject({
    client,
    body: { name: "Session selection" },
    throwOnError: true,
  });

  await app.open(`/b/coordinator/s/${project.mainSessionId}`);
  await expect(browser.locator("#page-title")).toBeVisible();
  await browser.keyboard.press("Meta+n");
  const dialog = screen.getByRole("dialog", "New session");
  const choice = dialog.getByRole("combobox", "Project", { exact: true });
  const bot = dialog.getByRole("combobox", "Session Bot");
  await expect(choice).toHaveValue(project.id);
  await choice.selectOption({ value: "" });
  await bot.selectOption({ value: "default" });
  await expect(choice).toHaveValue("");
  await browser.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  await browser.keyboard.press("Meta+n");
  await expect(choice).toHaveValue(project.id);
  await expect(bot).toHaveValue("coordinator");
});

test("Coordinator settings stay read-only on a direct visit", async ({ app, browser, screen }) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  await createProject({ client, body: { name: "North" }, throwOnError: true });
  await createProject({ client, body: { name: "South" }, throwOnError: true });

  const targets = "**/api/bots/coordinator/notification-targets";
  await browser.route(targets, (route) => route.abort());
  await app.open("/b/coordinator/bot");
  await expect(screen.getByText("All projects share these read-only settings.")).toBeVisible();
  await expect(
    screen.getByText("Manage instructions and memory in your current project.", { exact: false }),
  ).toBeVisible();
  await expect(screen.getByRole("textbox", "Name", { exact: true })).toHaveCount(0);
  await expect(screen.getByRole("link", /^Open (North|South)$/)).toHaveCount(0);
  await expect(browser).toHaveURL("/b/coordinator/bot");
  await expect(screen.getByText("Could not load notification targets")).toBeVisible();
  await expect(screen.getByText("No notification targets")).toHaveCount(0);
  await browser.unroute(targets);
  await screen.getByRole("button", "Try again").click();
  await expect(screen.getByText("No notification targets")).toBeVisible();

  const release = Promise.withResolvers<void>();
  let held = false;
  await browser.route("**/api/bots/coordinator", async (route) => {
    held = true;
    await release.promise;

    return route.continue();
  });

  try {
    await app.open("/b/coordinator/integrations?section=secrets");
    await expect.poll(() => held).toBe(true);
    await expect(screen.getByRole("button", "Add secret")).toHaveCount(0);
  } finally {
    release.resolve();
  }

  await expect(screen.getByText("All projects share these read-only integrations.")).toBeVisible();
  await expect(screen.getByRole("button", "Add secret")).toHaveCount(0);
});
