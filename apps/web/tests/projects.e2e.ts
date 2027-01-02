import { chromium } from "playwright-core";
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
    const box = screen.getByRole("textbox", "Message " + name);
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
  await expect(screen.getByRole("textbox", "Message Dex")).toHaveValue("Dex draft");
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

test("Project settings preserve one draft across breakpoints and isolate saves", async ({ app, browser }) => {
  await app.open("/");
  const baseURL = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: baseURL });
  const { data: a } = await createProject({ client, body: { name: "Aurora" }, throwOnError: true });
  const { data: b } = await createProject({ client, body: { name: "Boreal" }, throwOnError: true });
  const engine = await chromium.launch();

  try {
    const page = await engine.newPage({ baseURL, viewport: { width: 390, height: 844 }, hasTouch: true });
    const patches: string[] = [];
    page.on("request", (request) => {
      if (request.method() === "PATCH" && request.url().includes("/api/projects/"))
        patches.push(new URL(request.url()).pathname);
    });
    const chat = "/b/coordinator/s/" + a.mainSessionId;
    await page.goto(chat);
    await page.getByRole("button", { name: /^Show sidebar/ }).click();
    await page.getByRole("link", { name: "Project settings for Aurora" }).click();
    const name = page.getByLabel("Project name", { exact: true });
    const save = page.getByRole("button", { name: "Save changes", exact: true });
    const runner = page.getByLabel("Default Runner");
    const path = page.getByLabel("Working directory");
    await name.fill("North");
    await page.getByLabel("Project instructions").fill("Check the sky");
    expect(await page.getByRole("button", { name: "Channels" }).isDisabled()).toBe(true);
    await page.setViewportSize({ width: 1440, height: 900 });
    const other = page.getByRole("link", { name: "Project settings for Boreal" });
    const prompt = page.waitForEvent("dialog");
    page.once("dialog", (dialog) => dialog.dismiss());
    await other.click();
    expect((await prompt).type()).toBe("confirm");
    expect(await name.inputValue()).toBe("North");
    await page.setViewportSize({ width: 390, height: 844 });
    expect(new URL(page.url()).pathname).toBe("/projects/" + a.id + "/settings");
    await runner.selectOption("local");
    await save.click();
    await page.getByText("Saved", { exact: true }).waitFor();
    expect(patches).toEqual(["/api/projects/" + a.id]);
    await page.reload();
    await name.waitFor();
    expect(await name.inputValue()).toBe("North");
    expect(await runner.inputValue()).toBe("local");
    expect(await page.getByLabel("Project instructions").inputValue()).toBe("Check the sky");
    await path.fill("/missing-" + crypto.randomUUID());
    await save.click();
    await page.getByText("Could not save project").waitFor();
    expect(await path.inputValue()).toMatch(/^\/missing-/);
    await runner.selectOption("");
    expect(await save.isDisabled()).toBe(true);
    await path.fill("");
    await save.click();
    await page.getByText("Saved", { exact: true }).waitFor();
    await page.setViewportSize({ width: 1440, height: 900 });
    await other.click();
    await page.getByRole("heading", { name: b.name, exact: true }).waitFor();
    expect(await name.inputValue()).toBe(b.name);
    await page.goBack();
    await page.getByRole("heading", { name: "North", exact: true }).waitFor();
    expect(await runner.inputValue()).toBe("");
    await page.goto("/projects/missing/settings");
    await page.getByRole("button", { name: "Try again" }).waitFor();
    expect(await name.count()).toBe(0);
    await page.goto("/projects/" + a.id + "/settings");
    await page.getByRole("link", { name: "Back to project chat" }).click();
    await page.waitForURL(chat);
  } finally {
    await engine.close();
  }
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
  await expect(bot).toHaveValue("coordinator");
  await expect(dialog.getByRole("option", "Project default")).toHaveCount(1);
  await choice.selectOption({ value: "" });
  await expect(bot).toHaveValue("");
  await expect(dialog.getByRole("button", "New session")).toBeDisabled();
  await bot.selectOption({ value: "default" });
  await expect(choice).toHaveValue("");
  await browser.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  await browser.keyboard.press("Meta+n");
  await expect(choice).toHaveValue(project.id);
  await expect(bot).toHaveValue("coordinator");
  await browser.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  await browser.keyboard.press("Meta+Shift+b");
  const filter = screen.getByRole("combobox", "Filter by project");
  await expect(filter).toHaveValue(project.id);
  await filter.selectOption({ value: "" });
  await expect(browser).toHaveURL("/board");
  await browser.keyboard.press("Meta+n");
  await expect(choice).toHaveValue("");
});

for (const entry of ["shortcut", "workspace search"]) {
  test(`Board ${entry} waits for the current Session before choosing the Task project`, async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    const client = createClient({ baseUrl: new URL(await browser.url()).origin });
    const { data: project } = await createProject({ client, body: { name: "Alpha" }, throwOnError: true });
    const release = Promise.withResolvers<void>();
    let held = false;
    await browser.route("**/api/bots/coordinator/sessions/" + project.mainSessionId, async (route) => {
      held = true;
      await release.promise;

      return route.continue();
    });

    try {
      await app.open("/b/coordinator/s/" + project.mainSessionId);
      await expect.poll(() => held).toBe(true);

      const links = [
        browser.locator('nav[aria-label="Workspace"] a[aria-label^="Board"]'),
        browser.locator('a[aria-label="Expand Board to full page"]'),
      ];

      await Promise.all(
        links.map(async (link) => {
          await expect(link).toHaveAttribute("aria-disabled", "true");
          expect(await link.getAttribute("href")).toBeNull();
        }),
      );

      await expect(browser.locator("#page-title")).toBeVisible();

      if (entry === "workspace search") {
        await browser.keyboard.press("Meta+k");
        const search = screen.getByRole("combobox", "Search workspace");
        await search.fill("Board");
        await search.press("Enter");
        await expect(search).toBeVisible();
      } else await browser.keyboard.press("Meta+Shift+b");
    } finally {
      release.resolve();
    }

    await expect(screen.getByRole("combobox", "Filter by project")).toHaveValue(project.id);
    await screen.getByRole("button", "New task", { exact: true }).click();
    await expect(
      screen.getByRole("dialog", "New task").getByRole("combobox", "Project", { exact: true }),
    ).toHaveValue(project.id);
  });
}

test("Shared Bot links only open an explicitly identified project", async ({ app, browser, screen }) => {
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const { data: north } = await createProject({ client, body: { name: "North" }, throwOnError: true });
  await createProject({ client, body: { name: "South" }, throwOnError: true });

  async function checkList(path: string) {
    await app.open("/b/coordinator/" + path);
    await expect(browser).toHaveURL("/projects");
    await expect(screen.getByText(/Coordinator/)).toHaveCount(0);
    await expect(screen.getByRole("button", "Add secret")).toHaveCount(0);
  }

  await checkList("bot");
  await checkList("integrations?section=secrets");
  await checkList("bot?project=none");
  await checkList("bot?project=" + north.id + "&project=none");
  await app.open("/b/coordinator/integrations?project=" + north.id);
  await expect(browser).toHaveURL("/projects/" + north.id + "/settings");
  await expect(screen.getByText(/Coordinator/)).toHaveCount(0);
  await app.open("/b/coordinator/skills?project=" + north.id);
  await expect(browser).toHaveURL("/projects/" + north.id + "/settings");
  const { data: ordinary } = await createBot({ client, body: { name: "Coordinator" }, throwOnError: true });
  await app.open("/b/" + ordinary.id + "/bot");
  await expect(screen.getByRole("textbox", "Name", { exact: true })).toBeVisible();
  await app.open("/b/" + ordinary.id);
  await expect(screen.getByRole("textbox", "Message Coordinator")).toBeVisible();
});
