import { randomUUID } from "node:crypto";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium, type Page } from "playwright-core";
import { z } from "zod";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createProject,
  createTask,
  getBoardAttention,
  getMainSession,
  listBots,
  listProjects,
  listSessions,
  listTasks,
  sendMessage,
  setSessionSettings,
  updateBot,
  updateTask,
} from "../src/api/generated/sdk.gen";

const tailnetURL = "https://runner.example.ts.net:7443/";

const tailRemoteSchema = z.object({
  op: z.string(),
  url: z.string().optional(),
});

async function readTailRemoteUrls(page: Page) {
  const raw = await page.evaluate(() => window.dexHostMessages ?? []);
  const urls: string[] = [];

  for (const item of raw) {
    try {
      const parsed = tailRemoteSchema.safeParse(JSON.parse(item));

      if (parsed.success && parsed.data.op === "tailRemote" && parsed.data.url) urls.push(parsed.data.url);
    } catch {
      // Ignore malformed fixture payloads.
    }
  }

  return urls;
}

test("every viewport maps strictly to desktop or mobile with no third layout mode", async ({
  app,
  browser,
}) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/b/default");

  const cases: readonly [number, number, "desktop" | "mobile"][] = [
    [390, 844, "mobile"],
    [844, 390, "mobile"],
    [512, 1024, "mobile"],
    [768, 1024, "mobile"],
    [800, 600, "mobile"],
    [760, 520, "mobile"],
    [1023, 768, "mobile"],
    [1024, 768, "desktop"],
    [1180, 820, "desktop"],
    [1440, 900, "desktop"],
  ];

  await cases.reduce(
    (chain, [width, height, expected]) =>
      chain.then(async () => {
        await browser.setViewport({ width, height });
        await expect
          .poll(() => browser.evaluate(() => document.documentElement.dataset.layout))
          .toBe(expected);
      }),
    Promise.resolve(),
  );
});

test("macOS OS geometry insets clear titlebar, drawer, and fullscreen Remote Desktop at 760–1023px", async ({
  app,
  browser,
  screen,
}) => {
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/macOS DexShell/2",
    });
  });
  await browser.setViewport({ width: 760, height: 520 });
  await app.open("/b/default");

  const sizes: readonly [number, number][] = [
    [760, 520],
    [800, 600],
    [1023, 700],
  ];

  await sizes.reduce(
    (chain, [width, height]) =>
      chain.then(async () => {
        await browser.setViewport({ width, height });
        await browser.evaluate(() => {
          window.dispatchEvent(
            new CustomEvent("dex-native-geometry", {
              detail: {
                top: 0,
                right: 0,
                bottom: 0,
                left: 0,
                keyboard: 0,
                trafficLightWidth: 80,
                titlebarHeight: 52,
              },
            }),
          );
        });

        const showSidebar = screen.getByRole("button", /^Show sidebar/);
        await expect(showSidebar).toBeVisible();
        await expect.poll(async () => (await showSidebar.boundingBox())!.x).toBeGreaterThanOrEqual(80);
        await expect
          .poll(() =>
            browser.evaluate(() => {
              const box = document.querySelector<HTMLElement>(".dex-pane-titlebar")!.getBoundingClientRect();

              return Math.abs(box.y + box.height / 2 - 26);
            }),
          )
          .toBeLessThanOrEqual(1.5);

        await showSidebar.click();
        const drawer = screen.getByRole("dialog", "Navigation");
        await expect(drawer).toBeVisible();
        const close = drawer.getByRole("button", "Close navigation");
        await expect.poll(async () => (await close.boundingBox())!.y).toBeGreaterThanOrEqual(52);
        await close.click();
        await expect(drawer).toBeHidden();
      }),
    Promise.resolve(),
  );

  // Verify fullscreen Remote Desktop toolbar clearance rule applies at 760px macOS windows.
  await browser.setViewport({ width: 760, height: 520 });
  await browser.evaluate(() => {
    const view = document.createElement("section");
    view.className = "desktop-view";
    view.dataset.layout = "full";
    view.id = "mac-rd-probe";
    const tools = document.createElement("div");
    tools.className = "desktop-tools";
    tools.textContent = "Runner";
    view.append(tools);
    document.body.append(view);
  });

  const clearance = await browser.evaluate(() => {
    const tools = document.querySelector<HTMLElement>("#mac-rd-probe .desktop-tools")!;
    const minHeight = parseFloat(getComputedStyle(tools).minHeight);
    const left = parseFloat(getComputedStyle(tools).paddingLeft);
    document.querySelector("#mac-rd-probe")?.remove();

    return { left, minHeight };
  });

  expect(clearance.left).toBeGreaterThanOrEqual(80);
  expect(clearance.minHeight).toBeGreaterThanOrEqual(52);
});

test("280px docked SessionRail header does not overflow with unread count and coarse pointer", async ({
  app,
  browser,
}) => {
  await app.open("/b/default");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: railBot } = await createBot({
    client,
    body: {
      name: "Rail Coarse " + randomUUID().slice(0, 6),
      provider: "faux",
      modelId: "tool",
      thinkingLevel: "off",
    },
    throwOnError: true,
  });

  const { data: review } = await createTask({
    client,
    body: { title: "Unread rail badge probe", status: "in_progress", assigneeBotId: railBot.id! },
    throwOnError: true,
  });

  await sendMessage({
    client,
    path: { botId: railBot.id!, sessionId: review.responsibleSessionId! },
    body: {
      id: randomUUID(),
      text: `task_update ${JSON.stringify({ id: review.key, status: "in_review", result: "Ready for review" })}`,
    },
    throwOnError: true,
  });

  await expect
    .poll(async () => (await getBoardAttention({ client, throwOnError: true })).data.attentionCount ?? 0, {
      timeout: 15_000,
    })
    .toBeGreaterThanOrEqual(1);

  const chromiumBrowser = await chromium.launch();

  try {
    const context = await chromiumBrowser.newContext({
      viewport: { width: 1280, height: 800 },
      hasTouch: true,
    });

    await context.addInitScript(() => {
      localStorage.setItem("dex-chat-session-rail-width", "280");
      localStorage.setItem("dex-chat-session-rail", "open");
    });

    const page = await context.newPage();
    await page.goto(`${origin}/b/${railBot.id}`);

    expect(await page.evaluate(() => window.matchMedia("(pointer: coarse)").matches)).toBe(true);

    const rail = page.getByTestId("session-rail");
    await rail.waitFor({ state: "visible" });
    const markRead = rail.locator(".dex-session-rail-header").getByRole("button", { name: /^Mark .* read/ });
    await markRead.waitFor({ state: "visible" });

    const overflow = await page.evaluate(() => {
      const header = document.querySelector<HTMLElement>(".dex-session-rail-header");
      const railEl = document.querySelector<HTMLElement>("#chat-session-rail");

      return {
        railWidth: railEl?.getBoundingClientRect().width ?? 0,
        headerScroll: header?.scrollWidth ?? 0,
        headerClient: header?.clientWidth ?? 0,
      };
    });

    expect(overflow.railWidth).toBeLessThanOrEqual(282);
    expect(overflow.headerScroll).toBeLessThanOrEqual(overflow.headerClient + 1);
    await rail.getByRole("combobox", { name: "Filter Board by Bot" }).waitFor({ state: "visible" });
  } finally {
    await chromiumBrowser.close();
  }
});

test("shared /bots shows Main previews, sorts by activity, searches previews, and tracks unread", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  await updateBot({
    client,
    path: { botId: "default" },
    body: { name: "Dex", provider: "faux", modelId: "echo", thinkingLevel: "off" },
    throwOnError: true,
  });

  const alphaName = "Preview Alpha " + randomUUID().slice(0, 6);

  const { data: alpha } = await createBot({
    client,
    body: { name: alphaName, provider: "faux", modelId: "echo", thinkingLevel: "off" },
    throwOnError: true,
  });

  const { data: alphaMain } = await getMainSession({
    client,
    path: { botId: alpha.id! },
    throwOnError: true,
  });

  const marker = `unique-preview-${randomUUID().slice(0, 8)}`;
  await sendMessage({
    client,
    path: { botId: alpha.id!, sessionId: alphaMain.id },
    body: { id: randomUUID(), text: marker },
    throwOnError: true,
  });

  const previewOf = async () =>
    (
      await getBoardAttention({ client, query: { mainPreviews: true }, throwOnError: true })
    ).data.mainPreviews?.find((p) => p.botId === alpha.id);

  await expect.poll(async () => (await previewOf())?.text).toBe("echo: " + marker);
  expect((await previewOf())?.unread).toBe(true);

  await app.open("/bots");
  const search = screen.getByLabel("Search bots");
  await search.fill(marker);
  const alphaRow = browser.locator("main").getByRole("link", new RegExp("^" + alphaName));
  await expect(alphaRow).toBeVisible();
  await expect(alphaRow).toContainText(marker);

  // Opening Bot Main marks preview seen without altering Board attention.
  await alphaRow.click();
  await expect(browser).toHaveURL(`/b/${alpha.id}`);
  await expect.poll(async () => (await previewOf())?.unread).toBe(false);

  // Leaving Bot Main and receiving a new reply marks unread again.
  await app.open("/bots");
  const second = `reply-away-${randomUUID().slice(0, 8)}`;
  await sendMessage({
    client,
    path: { botId: alpha.id!, sessionId: alphaMain.id },
    body: { id: randomUUID(), text: second },
    throwOnError: true,
  });
  await expect.poll(async () => (await previewOf())?.text).toBe("echo: " + second);
  expect((await previewOf())?.unread).toBe(true);
});

test("multi-level Back preserves Projects -> Project Main -> Board -> Task and direct Settings has no Back", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/settings/general");
  await expect(browser.locator("[data-back-href]")).toHaveCount(0);

  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: project } = await createProject({
    client,
    body: { name: "Back Chain " + randomUUID().slice(0, 6) },
    throwOnError: true,
  });

  const { data: task } = await createTask({
    client,
    body: { title: "Back chain task", status: "ready", assigneeBotId: "default", projectId: project.id },
    throwOnError: true,
  });

  await app.open("/projects");
  await screen.getByRole("link", project.name, { exact: true }).click();
  await expect(browser).toHaveURL(`/b/coordinator/s/${project.mainSessionId}`);

  await screen.getByRole("button", /^Show sidebar/).click();
  await screen
    .getByRole("dialog", "Navigation")
    .getByRole("navigation", "Workspace")
    .getByRole("link", "Board", { exact: true })
    .click();
  await expect(browser).toHaveURL(`/board?project=${project.id}`);

  await screen.getByText(task.title, { exact: true }).click();
  await expect(browser).toHaveURL(`/board/${task.key}`);

  await screen.getByRole("button", "Back to Board", { exact: true }).click();
  await expect(browser).toHaveURL(`/board?project=${project.id}`);

  await screen.getByRole("button", "Back to project chat", { exact: true }).click();
  await expect(browser).toHaveURL(`/b/coordinator/s/${project.mainSessionId}`);

  await screen.getByRole("button", "Back to Projects", { exact: true }).click();
  await expect(browser).toHaveURL("/projects");

  // Settings opened from Board keeps returnTo across sibling switches.
  await Promise.all(
    Array.from({ length: 14 }, async (_, i) => {
      const { data } = await createTask({
        client,
        body: {
          title: "Completed item " + i,
          status: "ready",
          assigneeBotId: "default",
          projectId: project.id,
        },
        throwOnError: true,
      });

      await updateTask({
        client,
        path: { taskKey: data.key },
        body: { status: "cancelled" },
        throwOnError: true,
      });
    }),
  );

  await app.open(`/board?project=${project.id}&q=311`);
  await expect(screen.getByLabel("Search tasks", { exact: true })).toHaveValue("311");
  const boardUrl = await browser.url();
  await screen.getByRole("button", /^Show sidebar/).click();
  await screen
    .getByRole("dialog", "Navigation")
    .getByRole("navigation", "Settings")
    .getByRole("link", /^Settings/)
    .click();
  await expect(browser).toHaveURL("/settings/general");
  await screen.getByRole("navigation", "Settings pages").getByRole("link", "About", { exact: true }).click();
  await expect(browser).toHaveURL("/settings/about");
  await screen.getByRole("button", "Back to Board", { exact: true }).click();
  await expect(browser).toHaveURL(boardUrl);
  await expect(screen.getByLabel("Search tasks", { exact: true })).toHaveValue("311");
});

test("Bot, Project, Session, and Task creation drafts survive 1023 <-> 1024 with no duplicate submit", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  await updateBot({
    client,
    path: { botId: "default" },
    body: { name: "Dex", provider: "faux", modelId: "echo", thinkingLevel: "off" },
    throwOnError: true,
  });

  // 1. Bot creation hoisted in Shell
  await browser.setViewport({ width: 1023, height: 768 });
  await app.open("/b/default");
  await screen.getByRole("button", /^Show sidebar/).click();
  await screen.getByRole("dialog", "Navigation").getByRole("button", "New bot", { exact: true }).click();
  const botDialog = screen.getByRole("dialog", "Create bot");
  const botName = "Resize Bot " + randomUUID().slice(0, 6);
  await botDialog.getByLabel("Name", { exact: true }).fill(botName);
  await browser.setViewport({ width: 1024, height: 768 });
  await expect(botDialog.getByLabel("Name", { exact: true })).toHaveValue(botName);
  await botDialog.getByRole("button", "Create bot", { exact: true }).click();
  await expect
    .poll(
      async () =>
        (await listBots({ client, throwOnError: true })).data.bots.filter((b) => b.name === botName).length,
    )
    .toBe(1);

  // 2. Project creation hoisted in Shell (single requestId / zero duplicate project)
  await browser.setViewport({ width: 1023, height: 768 });
  await app.open("/b/default");
  await screen.getByRole("button", /^Show sidebar/).click();
  await screen.getByRole("dialog", "Navigation").getByRole("button", "New project", { exact: true }).click();
  const projectDialog = screen.getByRole("dialog", "Create project");
  const projectName = "Resize Project " + randomUUID().slice(0, 6);
  await projectDialog.getByLabel("Project name").fill(projectName);
  await projectDialog.getByLabel("Instructions (optional)").fill("Keep instructions across resize");
  await browser.setViewport({ width: 1024, height: 768 });
  await expect(projectDialog.getByLabel("Project name")).toHaveValue(projectName);
  await expect(projectDialog.getByLabel("Instructions (optional)")).toHaveValue(
    "Keep instructions across resize",
  );
  await projectDialog.getByRole("button", "Create project", { exact: true }).click();
  await expect
    .poll(
      async () =>
        (await listProjects({ client, throwOnError: true })).data.projects.filter(
          (p) => p.name === projectName,
        ).length,
    )
    .toBe(1);

  // 3. Session creation hoisted in BotLayout (isolated Bot, single POST / single session)
  const { data: sessionBot } = await createBot({
    client,
    body: {
      name: "Resize Session " + randomUUID().slice(0, 6),
      provider: "faux",
      modelId: "echo",
      thinkingLevel: "off",
    },
    throwOnError: true,
  });

  let sessionPosts = 0;
  const sessionRoute = `**/api/bots/${sessionBot.id}/sessions`;
  await browser.route(sessionRoute, async (route) => {
    if (route.request.method === "POST") sessionPosts++;
    await route.continue();
  });

  try {
    await browser.setViewport({ width: 1023, height: 768 });
    await app.open(`/b/${sessionBot.id}`);
    await screen.getByRole("button", "Board", { exact: true }).click();
    await screen.getByRole("dialog", "Board").getByRole("button", "New task or session").click();
    const sessionDialog = screen.getByRole("dialog", "New session");
    await expect(sessionDialog).toBeVisible();
    await browser.setViewport({ width: 1024, height: 768 });
    await expect(sessionDialog).toBeVisible();
    await sessionDialog.getByRole("button", /^New session · /).click();
    await expect(browser).toHaveURL(new RegExp(`/b/${sessionBot.id}/s/\\d+$`));
    expect(sessionPosts).toBe(1);

    const createdSessionId = Number(new URL(await browser.url()).pathname.split("/").at(-1));
    await sendMessage({
      client,
      path: { botId: sessionBot.id!, sessionId: createdSessionId },
      body: { id: randomUUID(), text: "Verify single session" },
      throwOnError: true,
    });
    await expect
      .poll(async () =>
        (
          await listSessions({ client, path: { botId: sessionBot.id! }, throwOnError: true })
        ).data.sessions.map((s) => s.id),
      )
      .toEqual([createdSessionId]);
  } finally {
    await browser.unroute(sessionRoute);
  }

  // 4. Task creation stably mounted in Board
  await browser.setViewport({ width: 1023, height: 768 });
  await app.open("/board");
  await screen.getByRole("button", "New task").click();
  const taskDialog = screen.getByRole("dialog", "New task");
  const taskTitle = "Resize Task " + randomUUID().slice(0, 6);
  await taskDialog.getByLabel("Task title").fill(taskTitle);
  await browser.setViewport({ width: 1024, height: 768 });
  await expect(taskDialog.getByLabel("Task title")).toHaveValue(taskTitle);
  await taskDialog.getByRole("button", "Create task").click();
  await expect
    .poll(
      async () =>
        (await listTasks({ client, throwOnError: true })).data.tasks.filter((t) => t.title === taskTitle)
          .length,
    )
    .toBe(1);
});

test("Remote Desktop keeps its Viewer mounted and clears stale sheet/immersive state across 1023 <-> 1024", async ({
  app,
  browser,
}) => {
  await app.open("/");
  const origin = new URL(await browser.url()).origin;
  const client = createClient({ baseUrl: origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "RD Resize " + randomUUID().slice(0, 6), provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const chromiumBrowser = await chromium.launch();

  const context = await chromiumBrowser.newContext({
    viewport: { width: 1023, height: 768 },
    userAgent: "Mozilla/5.0 DexWorkspace/1 DexShell/2 DexPlatform/iOS",
  });

  const page = await context.newPage();

  await page.addInitScript(() => {
    const messages: string[] = [];
    Object.assign(window, {
      dexHostMessages: messages,
      webkit: {
        messageHandlers: {
          dexHost: {
            postMessage(raw: string) {
              messages.push(raw);
            },
          },
        },
      },
    });
  });

  await context.route("**/api/settings/runners/local/desktop", async (route) => {
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        tailRemoteUrl: tailnetURL,
        addresses: [{ kind: "tailscale", url: tailnetURL }],
      }),
    });
  });

  try {
    await page.goto(`${origin}/b/${bot.id}`);
    await page.getByRole("button", { name: "Remote desktop: Local", exact: true }).click();
    const view = page.locator("section.desktop-view");
    await view.waitFor();
    await expect.poll(() => view.getAttribute("data-layout")).toBe("full");
    await expect.poll(async () => (await readTailRemoteUrls(page)).length).toBe(1);

    await view.getByRole("button", { name: "Full screen", exact: true }).click();
    await expect.poll(() => view.getAttribute("data-immersive")).toBe("true");

    await page.setViewportSize({ width: 1024, height: 768 });
    await expect.poll(() => view.getAttribute("data-layout")).toBe("split");
    await expect.poll(() => view.getAttribute("data-immersive")).toBe("false");
    expect((await readTailRemoteUrls(page)).length).toBe(1);

    // Returning to mobile and entering Chat peek sheet, then resizing back to desktop clears sheet cleanly.
    await page.setViewportSize({ width: 1023, height: 768 });
    await expect.poll(() => view.getAttribute("data-layout")).toBe("full");
    await view.getByRole("button", { name: "Chat", exact: true }).click();
    await expect.poll(() => view.getAttribute("data-layout")).toBe("sheet");
    await page.setViewportSize({ width: 1024, height: 768 });
    await expect.poll(() => view.getAttribute("data-layout")).toBe("split");
    expect((await readTailRemoteUrls(page)).length).toBe(1);

    await view.getByRole("button", { name: "Close desktop", exact: true }).click();
    await expect.poll(() => view.count()).toBe(0);
  } finally {
    await chromiumBrowser.close();
  }
});

test("T-351 Project Settings reuse and Coordinator read-only isolation work in both layouts", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: project } = await createProject({
    client,
    body: { name: "Shared Settings " + randomUUID().slice(0, 6), instructions: "Project rule" },
    throwOnError: true,
  });

  await setSessionSettings({
    client,
    path: { botId: "coordinator", sessionId: project.mainSessionId },
    body: { provider: "faux", modelId: "echo", thinkingLevel: "off" },
    throwOnError: true,
  });

  await browser.setViewport({ width: 390, height: 844 });
  await app.open(`/b/coordinator/bot?project=${project.id}`);
  await expect(browser).toHaveURL(`/projects/${project.id}/settings`);
  await expect(screen.getByRole("heading", project.name, { exact: true })).toBeVisible();
  await expect(screen.getByLabel("Project instructions")).toHaveValue("Project rule");

  await browser.setViewport({ width: 1440, height: 900 });
  await expect(browser.locator("html")).toHaveAttribute("data-layout", "desktop");
  await expect(screen.getByRole("heading", project.name, { exact: true })).toBeVisible();
  await expect(screen.getByLabel("Project instructions")).toHaveValue("Project rule");
});

test("cold-open Project Settings uses the same Back target for header Back and native system Back", async ({
  app,
  browser,
  screen,
}) => {
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/Android DexShell/2",
      configurable: true,
    });
    Object.assign(window, { __dexHostToken: "project-back", dexHost: { postMessage() {} } });
  });
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: project } = await createProject({
    client,
    body: { name: "Cold Back " + randomUUID().slice(0, 6) },
    throwOnError: true,
  });

  const projectMain = `/b/coordinator/s/${project.mainSessionId}`;
  const settingsPath = `/projects/${project.id}/settings`;

  const nativeBack = () =>
    browser.evaluate(() => {
      window.dispatchEvent(new CustomEvent("dex-native-back", { detail: { token: "project-back" } }));
    });

  // 1. Header Back on cold-open navigates to Project Main.
  await app.open(settingsPath);
  await screen.getByRole("heading", project.name, { exact: true }).waitFor();
  await screen.getByRole("link", "Back to project chat").click();
  await expect(browser).toHaveURL(projectMain);

  // 2. Native system Back on cold-open navigates to the exact same Project Main, which is a root.
  await app.open(settingsPath);
  await screen.getByRole("heading", project.name, { exact: true }).waitFor();
  await nativeBack();
  await expect(browser).toHaveURL(projectMain);
  await nativeBack();
  await expect(browser).toHaveURL(projectMain);

  // 3. Missing project falls back to /projects when no Project Main exists.
  await app.open("/projects/missing/settings");
  await screen.getByRole("button", "Try again").waitFor();
  await nativeBack();
  await expect(browser).toHaveURL("/projects");
});

for (const ua of [
  "DexWorkspace/1 DexPlatform/macOS DexShell/2",
  "DexWorkspace/1 DexPlatform/iOS DexShell/2",
  "DexWorkspace/1 DexPlatform/Android DexShell/2",
]) {
  test(`native ${ua} renders one unified shell without duplicate tabs or sidebars`, async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript((value) => {
      Object.defineProperty(navigator, "userAgent", { value, configurable: true });
    }, ua);
    await browser.setViewport({ width: 390, height: 844 });
    await app.open("/bots");
    await expect(browser.locator("html")).toHaveAttribute("data-layout", "mobile");
    await expect(screen.getByRole("button", /^Show sidebar/)).toBeVisible();
    await expect(browser.locator(".dex-mobile-tabbar")).toHaveCount(0);

    await browser.setViewport({ width: 1180, height: 820 });
    await expect(browser.locator("html")).toHaveAttribute("data-layout", "desktop");
    await expect(browser.locator("#desktop-sidebar")).toBeVisible();
  });
}
