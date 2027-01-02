import { mkdir, mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { chromium } from "playwright-core";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createBotSession,
  createRunner,
  createTask,
  deleteRunner,
  getBot,
  getProject,
  getSession,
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

test("Project settings preserve drafts, isolate saves, browse workdirs, and propagate location", async ({
  app,
  browser,
}) => {
  await app.open("/");
  const baseURL = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: baseURL });
  const tempRoot = await mkdtemp(join(tmpdir(), "dex-t351-proj-"));
  const subDir = join(tempRoot, "alpha-repo");
  await mkdir(subDir, { recursive: true });

  const { data: atlas } = await createBot({
    client,
    body: { name: "Atlas", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: a } = await createProject({
    client,
    body: { name: "Aurora", icon: "🚀", description: "Initial desc" },
    throwOnError: true,
  });

  const { data: b } = await createProject({
    client,
    body: { name: "Boreal", description: "Boreal desc", instructions: "Boreal instructions" },
    throwOnError: true,
  });

  const { data: offlineRunner } = await createRunner({
    client,
    body: { name: "OfflineBox", kind: "runner" },
    throwOnError: true,
  });

  const { data: sshRunner } = await createRunner({
    client,
    body: { name: "BuildSSH", kind: "ssh", config: { host: "preview.example.test", user: "dev" } },
    throwOnError: true,
  });

  const engine = await chromium.launch();

  try {
    const page = await engine.newPage({ baseURL, viewport: { width: 390, height: 844 }, hasTouch: true });
    const patches: string[] = [];
    const botWrites: string[] = [];
    const recentWorkdirCalls: string[] = [];
    page.on("request", (request) => {
      const url = new URL(request.url());

      if (request.method() === "PATCH" && url.pathname.includes("/api/projects/")) patches.push(url.pathname);

      if (
        ["PUT", "PATCH", "POST", "DELETE"].includes(request.method()) &&
        url.pathname.startsWith("/api/bots/")
      )
        botWrites.push(`${request.method()} ${url.pathname}`);

      if (url.pathname.endsWith("/workdirs")) recentWorkdirCalls.push(url.pathname);
    });

    const chat = "/b/coordinator/s/" + a.mainSessionId;
    await page.goto(chat);
    await page.getByRole("button", { name: /^Show sidebar/ }).click();
    await page.getByRole("link", { name: "Project settings for Aurora", exact: true }).click();
    const settingsPath = "/projects/" + a.id + "/settings";
    await page.waitForURL(settingsPath);
    const name = page.getByLabel("Project name", { exact: true });
    const desc = page.getByLabel("Description", { exact: true });
    const instructions = page.getByLabel("Project instructions", { exact: true });
    const saveDetails = page.getByRole("button", { name: "Save changes", exact: true });
    const saveInstructions = page.getByRole("button", { name: "Save project instructions", exact: true });
    await name.waitFor();

    // No horizontal overflow at 390px and no bottom jump bar links in main.
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
    const main = page.locator("main");
    expect(await main.getByRole("link", { name: "Board", exact: true }).count()).toBe(0);
    expect(await main.getByRole("link", { name: "Automations", exact: true }).count()).toBe(0);
    expect(await main.getByRole("link", { name: "Artifacts", exact: true }).count()).toBe(0);
    expect(await main.getByText(/Coordinator/).count()).toBe(0);

    // Icon picker preserves legacy emoji on Done, replaces with Bloub, persists, and clears.
    const preview = page.getByTestId("avatar-live-preview");
    expect(await preview.locator('[data-project-icon="legacy"]').textContent()).toBe("🚀");
    await page.getByRole("button", { name: "Edit icon", exact: true }).click();
    expect(await page.getByRole("button", { name: "Upload", exact: true }).count()).toBe(0);
    expect(
      await page
        .getByRole("group", { name: /(Plush|Flat) (silhouettes|colors)/ })
        .locator('[aria-pressed="true"]')
        .count(),
    ).toBe(0);
    await page.getByRole("button", { name: "Done", exact: true }).click();
    expect((await getProject({ client, path: { projectId: a.id }, throwOnError: true })).data.icon).toBe(
      "🚀",
    );

    await page.getByRole("button", { name: "Edit icon", exact: true }).click();
    await page.getByRole("button", { name: "Flat", exact: true }).click();
    await page.getByRole("button", { name: "Flat Cloud", exact: true }).click();
    await page.getByRole("button", { name: "Flat color Blue", exact: true }).click();
    await preview.locator('[data-avatar-spec="bloub:flat:cloud:blue"]').waitFor();
    await page.getByRole("button", { name: "Done", exact: true }).click();

    // Draft survives breakpoint resize and blocks leaving for Project B.
    await name.fill("North");
    await desc.fill("North description");
    await instructions.fill("Check the sky");
    await page.setViewportSize({ width: 1440, height: 900 });
    const other = page.getByRole("link", { name: "Project settings for Boreal", exact: true });
    const prompt = page.waitForEvent("dialog");
    page.once("dialog", (dialog) => dialog.dismiss());
    await other.click();
    expect((await prompt).type()).toBe("confirm");
    expect(await name.inputValue()).toBe("North");
    expect(await instructions.inputValue()).toBe("Check the sky");

    // Sidebar Board link still preserves the current Project filter.
    const boardHref = await page
      .locator('#desktop-sidebar nav[aria-label="Workspace"] a[aria-label^="Board"]')
      .getAttribute("href");

    expect(boardHref).toContain(`project=${a.id}`);

    // Save details and instructions independently, keeping isolation to Project A.
    await saveDetails.click();
    await page.getByText("Saved", { exact: true }).waitFor();
    await saveInstructions.click();
    await page.getByText("Project instructions saved.").waitFor();
    await page.setViewportSize({ width: 390, height: 844 });
    expect(new URL(page.url()).pathname).toBe(settingsPath);
    await page.reload();
    await name.waitFor();
    expect(await name.inputValue()).toBe("North");
    expect(await desc.inputValue()).toBe("North description");
    expect(await instructions.inputValue()).toBe("Check the sky");
    await page
      .getByTestId("avatar-live-preview")
      .locator('[data-avatar-spec="bloub:flat:cloud:blue"]')
      .waitFor();

    // Clear Bloub icon back to default folder and verify persistence.
    await page.getByRole("button", { name: "Edit icon", exact: true }).click();
    await page.getByRole("button", { name: "Clear", exact: true }).click();
    await preview.locator('[data-project-icon="default"]').waitFor();
    await page.getByRole("button", { name: "Done", exact: true }).click();
    expect((await getProject({ client, path: { projectId: a.id }, throwOnError: true })).data.icon).toBe("");

    // Mobile Back with an open overlay and unsaved draft closes the overlay without discard prompt and restores focus.
    await desc.fill("Temp unsaved");
    let unexpectedPrompt = false;

    const promptGuard = (d: { dismiss: () => Promise<void> }) => {
      unexpectedPrompt = true;
      void d.dismiss();
    };

    page.on("dialog", promptGuard);
    const compactChoose = page.getByRole("button", { name: "Choose", exact: true });
    await compactChoose.click();
    const sheet = page.getByRole("dialog", { name: "Project location" });
    await sheet.waitFor();
    await page.goBack();
    await sheet.waitFor({ state: "hidden" });
    expect(unexpectedPrompt).toBe(false);
    await expect.poll(() => new URL(page.url()).pathname).toBe(settingsPath);
    expect(await desc.inputValue()).toBe("Temp unsaved");
    await expect.poll(() => compactChoose.evaluate((el) => document.activeElement === el)).toBe(true);

    // Escape also closes the overlay without losing the draft and restores focus.
    await compactChoose.click();
    await sheet.waitFor();
    await page.keyboard.press("Escape");
    await sheet.waitFor({ state: "hidden" });
    expect(unexpectedPrompt).toBe(false);
    expect(await desc.inputValue()).toBe("Temp unsaved");
    await expect.poll(() => compactChoose.evaluate((el) => document.activeElement === el)).toBe(true);
    page.off("dialog", promptGuard);
    await page.getByRole("button", { name: "Discard", exact: true }).first().click();

    // Delayed instructions save: editing back to the prior saved value mid-flight keeps the draft,
    // and a failed retry keeps the draft with an inline error.
    await page.setViewportSize({ width: 1440, height: 900 });
    let releaseFirstPatch: (() => void) | undefined;
    let firstPatchSeen!: () => void;

    const firstPatchStarted = new Promise<void>((resolve) => {
      firstPatchSeen = resolve;
    });

    let interceptStep = 0;
    const patchUrl = "**/api/projects/" + a.id;
    await page.route(patchUrl, async (route) => {
      if (route.request().method() !== "PATCH") {
        await route.continue();

        return;
      }

      interceptStep++;

      if (interceptStep === 1) {
        firstPatchSeen();
        await new Promise<void>((resolve) => {
          releaseFirstPatch = resolve;
        });
        await route.continue();

        return;
      }

      if (interceptStep === 2) {
        await route.fulfill({
          status: 500,
          contentType: "application/json",
          body: JSON.stringify({ error: "injected failure" }),
        });

        return;
      }

      await route.continue();
    });

    await instructions.fill("Check the sky ABC");
    await saveInstructions.click();
    await firstPatchStarted;
    await instructions.fill("Check the sky AB");
    await instructions.fill("Check the sky");
    releaseFirstPatch?.();
    await page
      .getByText("Project instructions saved. Your later edits are still an unsaved draft.")
      .waitFor();
    expect(await instructions.inputValue()).toBe("Check the sky");
    await page.getByText(/Unsaved draft\./).waitFor();
    expect(await saveInstructions.isDisabled()).toBe(false);

    // Next save fails with HTTP 500 and preserves the draft.
    await saveInstructions.click();
    await page.getByText("Instructions not saved. Your draft is kept.").waitFor();
    expect(await instructions.inputValue()).toBe("Check the sky");

    // Retry succeeds after clearing the intercept and persists across reload.
    await page.unroute(patchUrl);
    await saveInstructions.click();
    await page.getByText("Project instructions saved.", { exact: true }).waitFor();
    await page.reload();
    await instructions.waitFor();
    expect(await instructions.inputValue()).toBe("Check the sky");

    // WorkdirDialog: browse real temp dir, reject invalid path keeping draft, prevent stale path on runner switch.
    await page.setViewportSize({ width: 1440, height: 900 });
    const chooseBtn = page.getByRole("button", { name: "Choose", exact: true });
    await chooseBtn.click();
    const dialog = page.getByRole("dialog", { name: "Project location" });
    const runnerSelect = dialog.getByLabel("Runner", { exact: true });
    const pathInput = dialog.getByRole("textbox", { name: "Directory path" });
    const applyBtn = dialog.getByRole("button", { name: "Apply", exact: true });

    // Offline runner is visible and disabled.
    expect(await runnerSelect.locator(`option[value="${offlineRunner.id}"]`).isDisabled()).toBe(true);
    expect(await dialog.getByRole("button", { name: "Recent", exact: true }).count()).toBe(0);

    await runnerSelect.selectOption("local");
    await pathInput.fill(tempRoot);
    await dialog.getByRole("button", { name: "Browse", exact: true }).click();
    await dialog.getByRole("button", { name: "alpha-repo", exact: true }).click();
    expect(await pathInput.inputValue()).toBe(subDir);

    // Switching runner clears path so Local path is never reused on SSH.
    await runnerSelect.selectOption(sshRunner.id);
    expect(await pathInput.inputValue()).toBe("");
    await runnerSelect.selectOption("local");
    expect(await pathInput.inputValue()).toBe(subDir);

    // Invalid path save fails, keeps dialog open and preserves draft.
    const missingPath = "/missing-" + crypto.randomUUID();
    await pathInput.fill(missingPath);
    await applyBtn.click();
    await dialog.getByRole("alert").waitFor();
    expect(await pathInput.inputValue()).toBe(missingPath);

    // Save the real browsed directory.
    await pathInput.fill(subDir);
    await applyBtn.click();
    await dialog.waitFor({ state: "hidden" });
    await page.reload();
    await name.waitFor();
    await page.getByText(`Local · ${subDir}`, { exact: true }).waitFor();

    // Newly created Session and Task inherit the saved Project location.
    const { data: freshSession } = await createBotSession({
      client,
      path: { botId: "coordinator" },
      body: { projectId: a.id },
      throwOnError: true,
    });

    const { data: sessionView } = await getSession({
      client,
      path: { botId: "coordinator", sessionId: freshSession.id },
      throwOnError: true,
    });

    expect(sessionView.projectWorkdir).toEqual({ runnerId: "local", path: subDir });

    const { data: createdTask } = await createTask({
      client,
      body: {
        title: "Verify inherited location",
        status: "in_progress",
        assigneeBotId: atlas.id,
        projectId: a.id,
      },
      throwOnError: true,
    });

    expect(createdTask.responsibleSessionId).toBeTruthy();

    const { data: taskSession } = await getSession({
      client,
      path: { botId: atlas.id, sessionId: createdTask.responsibleSessionId! },
      throwOnError: true,
    });

    expect(taskSession.projectWorkdir).toEqual({ runnerId: "local", path: subDir });

    // Seed offline runner directly on Project A and verify UI shows Offline status and allows clearing.
    await updateProject({
      client,
      path: { projectId: a.id },
      body: { workdir: { runnerId: offlineRunner.id, path: "" } },
      throwOnError: true,
    });
    await page.reload();
    await page.getByText("Offline", { exact: true }).waitFor();
    await page.getByRole("button", { name: "Change", exact: true }).click();
    const offlineDialog = page.getByRole("dialog", { name: "Project location" });
    await offlineDialog.getByRole("alert").waitFor();
    expect(await offlineDialog.getByRole("button", { name: "Apply", exact: true }).isDisabled()).toBe(true);
    await offlineDialog.getByLabel("Runner", { exact: true }).selectOption("");
    expect(await offlineDialog.getByRole("button", { name: "Apply", exact: true }).isDisabled()).toBe(false);
    await offlineDialog.getByRole("button", { name: "Apply", exact: true }).click();
    await offlineDialog.waitFor({ state: "hidden" });
    await page.getByText("No default", { exact: true }).waitFor();

    // Verify Project B and normal Bot Atlas remain completely untouched and zero /workdirs or /api/bots writes ran.
    expect(patches.every((p) => p === "/api/projects/" + a.id)).toBe(true);
    expect(botWrites).toEqual([]);
    expect(recentWorkdirCalls).toEqual([]);
    const borealAfter = (await getProject({ client, path: { projectId: b.id }, throwOnError: true })).data;
    expect(borealAfter.name).toBe("Boreal");
    expect(borealAfter.description).toBe("Boreal desc");
    expect(borealAfter.instructions).toBe("Boreal instructions");
    const atlasAfter = (await getBot({ client, path: { botId: atlas.id }, throwOnError: true })).data;
    expect(atlasAfter.name).toBe("Atlas");

    // Switching projects updates form cleanly, direct visit keeps Back link, missing project shows retry.
    await other.click();
    await page.getByRole("heading", { name: b.name, exact: true }).waitFor();
    expect(await name.inputValue()).toBe(b.name);
    await page.goBack();
    await page.getByRole("heading", { name: "North", exact: true }).waitFor();
    await page.goto("/projects/missing/settings");
    await page.getByRole("button", { name: "Try again" }).waitFor();
    expect(await name.count()).toBe(0);
    await page.goto(settingsPath);
    await page.getByRole("link", { name: "Back to project chat" }).click();
    await page.waitForURL(chat);
  } finally {
    await engine.close();
    await deleteRunner({ client, path: { runnerId: offlineRunner.id } }).catch(() => {});
    await deleteRunner({ client, path: { runnerId: sshRunner.id } }).catch(() => {});
    await rm(tempRoot, { recursive: true, force: true });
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
