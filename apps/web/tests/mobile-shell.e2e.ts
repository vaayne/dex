import { randomUUID } from "node:crypto";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createBotSession,
  createProject,
  createTask,
  listSessions,
  listTasks,
  sendMessage,
} from "../src/api/generated/sdk.gen";

const phone = { width: 390, height: 844 };

test("TestUser can scan tasks and quick-add for the filtered Bot on phone Web", async ({
  app,
  browser,
  screen,
}) => {
  // Given five ready tasks for one Bot.
  await browser.setViewport(phone);
  await app.open("/bots");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Scan " + randomUUID().slice(0, 8), provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  await Promise.all(
    Array.from({ length: 5 }, (_, index) =>
      createTask({
        client,
        body: { title: "Scan row " + index, status: "ready", assigneeBotId: bot.id },
        throwOnError: true,
      }),
    ),
  );

  // When the user opens the filtered Board at the top.
  await app.open("/board?bot=" + bot.id);
  await expect(browser.locator("[data-board-row]")).toHaveCount(5);

  // Then four tasks fit above the fold and Queue takes focus to Up Next.
  const positions = await browser.evaluate(() =>
    Array.from(document.querySelectorAll("[data-board-row]"), (row) => {
      const { top, bottom } = row.getBoundingClientRect();

      return { top, bottom };
    }),
  );

  expect(positions[0]!.top).toBeLessThanOrEqual(280);
  expect(positions[3]!.bottom).toBeLessThanOrEqual(phone.height);
  await screen.getByRole("button", /Queue.*5 up next/).click();
  await expect(screen.getByRole("region", "Up Next")).toBeFocused();

  // N opens the same form as the touch trigger, with the current Bot.
  await browser.keyboard.press("n");
  const title = screen.getByRole("textbox", "Task title");
  await expect(title).toBeFocused();
  await expect(screen.getByRole("combobox", "Assignee Bot")).toHaveValue(bot.id);
  await title.fill("Added from phone");
  await title.press("Enter");
  await expect(screen.getByRole("button", "New task")).toBeFocused();
  await expect(browser.locator("[data-board-row]")).toHaveCount(6);
  expect(await browser.evaluate(() => document.documentElement.scrollWidth)).toBe(phone.width);
});

test("TestUser keeps the Board task draft and assignee across rotation", async ({ app, browser, screen }) => {
  // Given an inline draft assigned to a different Bot in the current project.
  const landscape = { width: 844, height: 390 };
  await browser.setViewport(landscape);
  await app.open("/bots");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const name = "Rotate " + randomUUID().slice(0, 8);
  const { data: project } = await createProject({ client, body: { name }, throwOnError: true });

  const { data: bot } = await createBot({
    client,
    body: { name, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  await app.open("/board?project=" + project.id + "&bot=default");
  const title = screen.getByRole("textbox", "Task title");
  const assignee = screen.getByRole("combobox", "Assignee Bot");
  await expect(assignee).toHaveValue("default");
  await title.fill(name);
  await assignee.selectOption({ value: bot.id });

  // When the inline form gives way to the phone toolbar and comes back.
  await browser.setViewport(phone);
  await expect(title).toHaveCount(0);
  await browser.setViewport(landscape);
  await expect(title).toHaveValue(name);
  await expect(assignee).toHaveValue(bot.id);

  // Then an open phone form also keeps its edits when the toolbar moves.
  await browser.setViewport(phone);
  await expect(title).toHaveCount(0);
  const add = screen.getByRole("button", "New task");
  await add.click();
  const dialog = screen.getByRole("dialog", "New task");
  const draft = dialog.getByRole("textbox", "Task title");
  await draft.fill(name + " edited");
  await browser.setViewport(landscape);
  await expect(browser.locator('input[aria-label="Task title"]')).toHaveCount(1);
  await expect(draft).toHaveValue(name + " edited");
  await expect(dialog.getByRole("combobox", "Assignee Bot")).toHaveValue(bot.id);
  await draft.press("Enter");
  await expect(add).toBeFocused();
  const { data } = await listTasks({ client, query: { projectId: project.id }, throwOnError: true });
  expect(data.tasks.map((task) => [task.title, task.assigneeBotId])).toEqual([[name + " edited", bot.id]]);
});

test("narrow Web opens Workspace pages and Board attention from the drawer", async ({
  app,
  browser,
  screen,
}) => {
  // Given a phone workspace with a long Board and an item to review.
  await browser.setViewport(phone);
  await app.open("/bots");
  await expect(screen.getByRole("navigation", "Primary navigation")).toHaveCount(0);
  const homeWorkspace = screen.getByRole("navigation", "Workspace");
  const toggle = screen.getByRole("button", /^Show sidebar/);
  await expect(toggle).toBeVisible();
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Mobile Board fixture", provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const tasks = await Promise.all(
    Array.from({ length: 18 }, (_, index) =>
      createTask({
        client,
        body: { title: `Mobile Board row ${index}`, status: "ready", assigneeBotId: bot.id },
        throwOnError: true,
      }),
    ),
  );

  const { data: review } = await createTask({
    client,
    body: { title: "Mobile Board review", status: "in_progress", assigneeBotId: bot.id },
    throwOnError: true,
  });

  await sendMessage({
    client,
    path: { botId: bot.id, sessionId: review.responsibleSessionId! },
    body: {
      id: randomUUID(),
      text: `task_update ${JSON.stringify({ id: review.key, status: "in_review", result: "Ready for review" })}`,
    },
    throwOnError: true,
  });

  // Open each destination from the same navigation drawer.
  /* eslint-disable no-await-in-loop -- Each navigation shares one page. */
  for (const [label, path] of [
    ["Board", "/board"],
    ["Artifacts", "/artifacts"],
    ["Automations", "/automations"],
    ["Integrations", "/integrations"],
  ]) {
    await toggle.click();
    const link = homeWorkspace.getByRole("link", new RegExp(`^${label}(?:,|$)`));
    expect((await link.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await link.click();
    await expect(browser).toHaveURL(path!);
    await expect(screen.getByRole("navigation", "Primary navigation")).toHaveCount(0);
    expect(await browser.evaluate(() => document.documentElement.scrollWidth)).toBe(phone.width);
    await expect(homeWorkspace).toHaveCount(0);
  }
  /* eslint-enable no-await-in-loop */

  await toggle.click();
  await homeWorkspace.getByRole("link", /^Board,/).click();
  await expect(browser).toHaveURL("/board");
  await app.open(`/board?bot=${bot.id}`);

  const links = browser.locator(
    `main :is(${tasks.map(({ data }) => `a[href="/board/${data.key}"]`).join(",")})`,
  );

  await expect(links).toHaveCount(tasks.length);
  const last = links.last();
  const target = await last.getAttribute("href");

  await browser.evaluate((href) => {
    document.querySelector<HTMLElement>(`main a[href="${href}"]`)?.scrollIntoView({ block: "center" });
  }, target);

  await last.click();
  await expect(browser).toHaveURL(target!);
  await screen.getByRole("navigation", "Breadcrumb").getByRole("link", "Board").click();
  await expect(browser).toHaveURL("/board");

  // Phone Chat keeps only the single More menu.
  await app.open(`/b/${bot.id}`);
  const more = screen.getByRole("button", "More", { exact: true });
  await expect(more).toBeVisible();
  await expect(screen.getByRole("button", { name: /^Board(?: |$)/ })).toHaveCount(0);
  const moreBox = (await more.boundingBox())!;
  expect(moreBox.width).toBeGreaterThanOrEqual(44);
  expect(moreBox.height).toBeGreaterThanOrEqual(44);
  await more.click();
  await expect(screen.getByRole("menuitem", /^Board(?: |$)/)).toBeVisible();
  await expect(screen.getByRole("menuitem", "Bot settings")).toBeVisible();
  await expect(screen.getByRole("menuitem", "Bot settings")).toHaveText("Settings");
  await expect(screen.getByRole("menuitem", "Artifacts")).toBeVisible();
  await expect(screen.getByRole("menuitem", "Remote desktop")).toBeVisible();
  await expect(screen.getByRole("menuitem", "Remote desktop")).toHaveText("Desktop");
  await expect(screen.getByRole("menuitem", "New session")).toHaveCount(0);
  await expect(screen.getByRole("menuitem", "Automations")).toHaveCount(0);
  await expect(screen.getByRole("menuitem", "Main chat")).toHaveCount(0);

  await browser.evaluate(async () => {
    const menu = document.querySelector<HTMLElement>('[role="menu"]');
    const popup = menu?.closest<HTMLElement>('[data-slot="dropdown-menu-content"]') ?? menu;

    if (popup) {
      await Promise.allSettled(popup.getAnimations({ subtree: true }).map((animation) => animation.finished));
    }
  });

  const menuItemHeights = await browser.evaluate(() =>
    Array.from(document.querySelectorAll<HTMLElement>('[role="menuitem"]')).map(
      (item) => item.getBoundingClientRect().height,
    ),
  );

  expect(menuItemHeights.length).toBe(4);

  for (const height of menuItemHeights) expect(height).toBeGreaterThanOrEqual(44);

  await screen.getByRole("menuitem", "Bot settings").click();
  await expect(browser).toHaveURL(`/b/${bot.id}/bot`);
  await expect(screen.getByRole("link", /Automations/)).toBeVisible();
  await browser.evaluate(() => history.back());
  await expect(browser).toHaveURL(`/b/${bot.id}`);

  // Phone Chat header stays single-line with non-interactive Bot avatar + name.
  await expect(browser.locator("header.dex-chat-titlebar #page-title")).toHaveText(bot.name);
  await expect(browser.locator("header.dex-chat-titlebar")).not.toContainText("Main chat");
  await expect(screen.getByRole("link", `Bot settings for ${bot.name}`)).toHaveCount(0);
  await browser.locator(".dex-chat-titlebar").getByText(bot.name, { exact: true }).click();
  await expect(browser).toHaveURL(`/b/${bot.id}`);
  await expect(screen.getByRole("navigation", "Primary navigation")).toHaveCount(0);
  await app.open("/bots");

  await expect(browser.locator(`main a[href="/b/${bot.id}/bot"]`)).toBeVisible();
  await toggle.click();
  await expect(homeWorkspace.getByRole("link", /^Board, .+ attention$/)).toBeVisible();

  await browser.setViewport({ width: 1440, height: 900 });
  await app.open(`/b/${bot.id}`);
  const workspace = screen.getByRole("navigation", "Workspace");
  await expect(workspace.getByRole("link", "Board", { exact: true })).toBeVisible();
  await expect(
    browser
      .locator("#chat-session-rail h2")
      .filter({ hasText: /^Needs you/ })
      .first(),
  ).toBeVisible();
  await screen.getByRole("button", "Collapse Board").click();
  await expect(workspace.getByRole("link", /^Board, .+ attention$/)).toBeVisible();

  await browser.setViewport({ width: 800, height: 900 });
  await expect(screen.getByRole("button", { name: /^Board \d/ })).toBeVisible();
  await expect(screen.getByRole("button", "Show sidebar", { exact: true })).toBeVisible();
  await app.open("/settings");
  await expect(screen.getByRole("button", "Show sidebar, Board needs attention")).toBeVisible();
});

test("narrow Web search opens another Bot and keeps navigation on detail pages", async ({
  app,
  browser,
  screen,
}) => {
  // Given a title from a Session in another Bot.
  await browser.setViewport(phone);
  await app.open("/bots");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: `Mobile Search Bot ${randomUUID().slice(0, 6)}`, provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const title = `Mobile lighthouse ${randomUUID().slice(0, 8)}`;
  const path = { botId: bot.id };
  const { data: parent } = await createBotSession({ client, path, throwOnError: true });
  await sendMessage({
    client,
    path: { ...path, sessionId: parent.id },
    body: {
      id: randomUUID(),
      text: `session_new ${JSON.stringify({ title, message: "Ready", provider: "faux", modelId: "echo" })}`,
    },
    throwOnError: true,
  });
  let childId: number | undefined;
  await expect
    .poll(
      async () => {
        const { data } = await listSessions({ client, path, throwOnError: true });
        childId = data.sessions.find(
          (session) => session.parentId === parent.id && session.title === title,
        )?.id;

        return childId !== undefined;
      },
      { timeout: 15_000 },
    )
    .toBe(true);

  // Phone workspace search opens the target Bot, and the child Session stays clean without tabs or a Board drawer.
  await app.open("/bots");
  await screen.getByRole("button", "Search workspace").click();
  const searchDialog = screen.getByRole("dialog", "Search workspace");
  await browser.locator("[cmdk-input]").fill(bot.name);
  await searchDialog.getByRole("option", bot.name, { exact: true }).click();
  await expect(browser).toHaveURL(`/b/${bot.id}`);
  await app.open(`/b/${bot.id}/s/${childId}`);
  await expect(screen.getByRole("navigation", "Primary navigation")).toHaveCount(0);
  const heading = browser.locator("#page-title");
  await expect(heading).toHaveText(title);
  await heading.click();
  await expect(screen.getByRole("button", { name: /^Board(?: |$)/ })).toHaveCount(0);
  expect(await browser.evaluate(() => document.documentElement.scrollWidth)).toBe(phone.width);
  await screen.getByRole("button", "More", { exact: true }).click();
  await screen.getByRole("menuitem", /^Board(?: |$)/).click();
  await screen.getByRole("dialog", "Board").getByRole("link", `Back to ${bot.name} Main`).click();
  await expect(browser).toHaveURL(`/b/${bot.id}`);

  // Deep links keep the sidebar entry instead of a native Back link.
  /* eslint-disable no-await-in-loop -- Each navigation shares one page. */
  for (const url of [
    "/b/default",
    "/board",
    "/artifacts",
    "/automations",
    "/integrations",
    "/settings",
    "/settings/general",
    "/b/default/bot",
    "/artifacts?bot=default",
    "/automations?bot=default",
  ]) {
    await app.open(url);
    await expect(screen.getByRole("button", /^Show sidebar/)).toBeVisible();
    await expect(screen.getByRole("link", "Back to Bots")).toHaveCount(0);
  }
  /* eslint-enable no-await-in-loop */
});

test("phone home closes overlays on native Back without a bottom tab bar", async ({
  app,
  browser,
  screen,
}) => {
  // Given a thin shell on a phone.
  await browser.setViewport(phone);
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", { value: "DexWorkspace/1 DexPlatform/iOS DexShell/2" });
  });
  await app.open("/bots");
  await expect(screen.getByRole("navigation", "Primary navigation")).toHaveCount(0);
  // When a sheet opens, native Back closes it and returns to the phone home screen.
  await screen.getByRole("button", "New bot", { exact: true }).click();
  await expect(screen.getByRole("dialog", "Create bot")).toBeVisible();
  await browser.evaluate(() => window.dispatchEvent(new CustomEvent("dex-native-back")));
  await expect(screen.getByRole("dialog", "Create bot")).toHaveCount(0);
  await expect(screen.getByRole("navigation", "Workspace")).toBeVisible();
});

test("thin shell phone Chat keeps Send above the bottom safe area", async ({ app, browser, screen }) => {
  // Given an active Chat on a phone before the host reports its safe area.
  await browser.setViewport(phone);
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", { value: "DexWorkspace/1 DexPlatform/iOS DexShell/2" });
  });
  await app.open("/bots");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Safe area fixture", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  await app.open(`/b/${bot.id}`);
  const send = screen.getByRole("button", "Send message", { exact: true });
  await screen.getByRole("textbox", `Message ${bot.name}`, { exact: true }).fill("Check the Chat safe area");
  await send.click();
  await expect(browser.locator("[data-user-message]").last()).toContainText("Check the Chat safe area");
  await expect(send).toBeVisible();

  const bottomGap = async () => {
    const box = (await send.boundingBox())!;

    return phone.height - (box.y + box.height);
  };

  const before = await bottomGap();

  // When the host reports a 34px inset, then Send moves above it.
  await browser.evaluate(() =>
    window.dispatchEvent(
      new CustomEvent("dex-native-geometry", {
        detail: { top: 0, right: 0, bottom: 34, left: 0, keyboard: 0 },
      }),
    ),
  );
  await expect.poll(bottomGap).toBeGreaterThanOrEqual(Math.max(34, before + 30));
});

test("phone has native viewport and control selection while Chat text stays selectable", async ({
  app,
  browser,
  screen,
}) => {
  // Given Mobile Web in light appearance.
  await browser.setViewport(phone);
  await browser.emulateMedia({ colorScheme: "light" });
  await app.open("/bots");
  await screen.getByRole("button", /^Show sidebar/).click();
  await expect(screen.getByRole("navigation", "Workspace")).toBeVisible();

  const appearance = () =>
    browser.evaluate(() => {
      const root = getComputedStyle(document.documentElement);
      const select = (selector: string) => getComputedStyle(document.querySelector(selector)!).userSelect;

      return {
        viewport: document.querySelector('meta[name="viewport"]')?.getAttribute("content"),
        color: document.querySelector('meta[name="theme-color"]')?.getAttribute("content"),
        background: root.getPropertyValue("--background").trim(),
        overscroll: root.overscrollBehavior,
        selection: [
          select(".dex-pane-titlebar"),
          select('nav[aria-label="Workspace"]'),
          select(".dex-pane-titlebar button"),
        ],
      };
    });

  const light = await appearance();
  expect(light.viewport).toContain("viewport-fit=cover");
  expect(light.overscroll).toBe("none");
  expect(light.selection).toEqual(["none", "none", "none"]);
  expect(light.color).toBe(light.background);
  await browser.emulateMedia({ colorScheme: "dark" });
  await expect.poll(async () => (await appearance()).color).not.toBe(light.color);
  const dark = await appearance();
  expect(dark.color).toBe(dark.background);

  // When the owner opens Chat, then its input and message text remain selectable.
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: `Selection ${randomUUID().slice(0, 6)}`, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  await app.open(`/b/${bot.id}`);
  const composer = screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });
  await composer.fill("Selectable mobile message with `inline-code`");
  await screen.getByRole("button", "Send message", { exact: true }).click();
  await expect(browser.locator("[data-user-message] code").last()).toHaveText("inline-code");
  expect(
    await browser.evaluate(() =>
      ["[data-user-message] p", "[data-user-message] code", 'main [role="textbox"], main textarea'].map(
        (selector) => getComputedStyle(document.querySelector(selector)!).userSelect,
      ),
    ),
  ).toEqual(["text", "text", "text"]);
});

test("thin macOS shell reserves title bar space, expands narrow rail safely, and handles host shortcuts", async ({
  app,
  browser,
  screen,
}) => {
  // Given macOS with Web-owned navigation on a raised desktop canvas.
  await browser.setViewport({ width: 1440, height: 900 });
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", { value: "DexWorkspace/1 DexPlatform/macOS DexShell/2" });
  });
  await app.open("/b/default");
  await expect(screen.getByRole("textbox", "Message Dex", { exact: true })).toBeVisible();

  const emit = (name: string, detail: string | Record<string, number> | null = null) =>
    browser.evaluate((event) => window.dispatchEvent(new CustomEvent(event.name, { detail: event.detail })), {
      name,
      detail,
    });

  const command = (name: string) => emit("dex-native-command", name);
  const back = () => emit("dex-native-back");

  const rect = (selector: string) =>
    browser.evaluate((sel) => {
      const el = document.querySelector<HTMLElement>(sel);
      const box = el?.getBoundingClientRect();

      return box
        ? {
            x: box.x,
            y: box.y,
            width: box.width,
            height: box.height,
            right: box.right,
            centerY: box.y + box.height / 2,
            radius: el ? parseFloat(getComputedStyle(el).borderRadius) : 0,
          }
        : null;
    }, selector);

  const boxCenterY = (box: { y: number; height: number }) => box.y + box.height / 2;

  const hideSidebar = screen.getByRole("button", "Hide sidebar", { exact: true });
  const searchButton = screen.getByRole("button", "Search workspace", { exact: true });
  const switcherButton = screen.getByRole("button", { name: "Collapse Board", exact: true });

  // When macOS reports host titlebar geometry (both standard 52pt and legacy 48pt),
  // traffic lights, sidebar toggle, and main titlebar share one horizontal centerline,
  // Search sits cleanly below the header, and hidden-sidebar goes full-bleed without corner clash.
  async function assertHostGeometry(hostGeometry: { trafficLightWidth: number; titlebarHeight: number }) {
    const targetCenterY = hostGeometry.titlebarHeight / 2;

    await emit("dex-native-geometry", {
      top: 0,
      right: 0,
      bottom: 0,
      left: 0,
      keyboard: 0,
      ...hostGeometry,
    });

    await expect
      .poll(() => browser.evaluate(() => document.documentElement.dataset.macosTitlebar))
      .toBe("true");

    // Expanded sidebar: toggle and main pane switcher share the traffic light vertical centerline;
    // Search sits directly below the header, clear of traffic lights.
    await expect
      .poll(async () => Math.abs(boxCenterY((await hideSidebar.boundingBox())!) - targetCenterY))
      .toBeLessThanOrEqual(1.5);
    await expect
      .poll(async () => (await searchButton.boundingBox())!.y)
      .toBeGreaterThanOrEqual(hostGeometry.titlebarHeight - 8);
    await expect
      .poll(async () => Math.abs(boxCenterY((await switcherButton.boundingBox())!) - targetCenterY))
      .toBeLessThanOrEqual(1.5);

    const expandedHide = (await hideSidebar.boundingBox())!;
    const expandedSwitcher = (await switcherButton.boundingBox())!;

    expect(expandedHide.x).toBeGreaterThanOrEqual(hostGeometry.trafficLightWidth - 1);
    expect((await rect(".dex-main-pane"))!.radius).toBeGreaterThanOrEqual(20);

    // Home clamps desktop sidebar width to its 180px minimum without entering an icon rail.
    const resizer = screen.getByRole("separator", "Resize sidebar", { exact: true });
    await resizer.focus();
    await resizer.press("Home");
    await expect.poll(async () => (await rect("#desktop-sidebar"))!.width).toBe(180);
    await expect(browser.locator("#desktop-sidebar")).not.toHaveAttribute("data-compact", "");

    // Hide sidebar completely: main canvas goes full-bleed (no rounded corner behind traffic lights),
    // and Show sidebar holds the exact horizontal and vertical anchor of Hide sidebar.
    await command("toggle-sidebar");
    const showSidebar = screen.getByRole("button", /^Show sidebar/);
    await expect(showSidebar).toBeVisible();
    await expect.poll(async () => (await rect(".dex-main-pane"))!.x).toBe(0);
    await expect.poll(async () => (await rect(".dex-main-pane"))!.y).toBe(0);
    await expect.poll(async () => (await rect(".dex-main-pane"))!.radius).toBe(0);
    await expect
      .poll(async () => (await showSidebar.boundingBox())!.x)
      .toBeGreaterThanOrEqual(hostGeometry.trafficLightWidth - 1);

    const hiddenShow = (await showSidebar.boundingBox())!;
    const hiddenSwitcher = (await switcherButton.boundingBox())!;

    expect(Math.abs(hiddenShow.x - expandedHide.x)).toBeLessThanOrEqual(1.5);
    expect(Math.abs(boxCenterY(hiddenShow) - targetCenterY)).toBeLessThanOrEqual(1.5);
    expect(Math.abs(boxCenterY(hiddenSwitcher) - targetCenterY)).toBeLessThanOrEqual(1.5);
    expect(Math.abs(boxCenterY(hiddenSwitcher) - boxCenterY(expandedSwitcher))).toBeLessThanOrEqual(1.5);

    // Restore sidebar before the next geometry check.
    await command("toggle-sidebar");
    await resizer.focus();
    await resizer.press("End");
    await expect.poll(async () => (await rect("#desktop-sidebar"))!.width).toBe(380);
  }

  await assertHostGeometry({ trafficLightWidth: 78, titlebarHeight: 52 });
  await assertHostGeometry({ trafficLightWidth: 80, titlebarHeight: 48 });

  // Fullscreen clears trafficLightWidth/titlebarHeight and keeps sidebar and main headers aligned.
  await emit("dex-native-geometry", {
    top: 0,
    right: 0,
    bottom: 0,
    left: 0,
    keyboard: 0,
  });
  await expect
    .poll(() => browser.evaluate(() => document.documentElement.dataset.macosTitlebar))
    .toBeUndefined();
  await expect
    .poll(async () => {
      const side = await rect("#desktop-sidebar .dex-sidebar-header");
      const pane = await rect(".dex-pane-titlebar");

      return side && pane ? Math.abs(side.centerY - pane.centerY) : Infinity;
    })
    .toBeLessThanOrEqual(1.5);
  expect((await rect(".dex-main-pane"))!.radius).toBeGreaterThanOrEqual(20);

  // When the host sends shortcuts, then Web opens the requested views and handles Back in order.
  await command("board");
  await expect(browser).toHaveURL("/board");
  await command("settings");
  await expect(browser).toHaveURL("/settings/general");
  // Desktop Escape/back must not unexpectedly navigate out of settings when no overlay is open.
  await back();
  await expect(browser).toHaveURL("/settings/general");
  await command("new-session");
  await screen.getByRole("button", "New session", { exact: true }).click();
  await expect(browser).toHaveURL(/\/b\/default\/s\/\d+$/);
  await expect(browser.locator("#page-title")).toBeVisible();
  await command("switcher");
  const boardSearch = screen.getByRole("searchbox", "Search tasks and sessions");
  await expect(boardSearch).toBeFocused();
  await browser.keyboard.press("Meta+j");
  await expect(boardSearch).toBeFocused();
  await expect(screen.getByRole("dialog", "Search workspace")).toBeHidden();
  await command("search");
  const search = screen.getByRole("dialog", "Search workspace");
  await expect(search).toBeVisible();
  await back();
  await expect(search).toBeHidden();
  await expect(browser).toHaveURL(/\/b\/default\/s\/\d+$/);
  await back();
  await expect(browser).toHaveURL(/\/b\/default\/s\/\d+$/);
});

test("thin macOS shell clears the traffic lights and opens navigation in a narrow window", async ({
  app,
  browser,
  screen,
}) => {
  // Given a narrow macOS window without a desktop icon rail.
  await browser.setViewport({ width: 800, height: 800 });
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", { value: "DexWorkspace/1 DexPlatform/macOS DexShell/2" });
  });
  await app.open("/b/default");
  const showSidebar = screen.getByRole("button", /^Show sidebar/);
  await expect(showSidebar).toBeVisible();
  await expect(browser.locator("#desktop-sidebar[data-compact]")).toHaveCount(0);

  // When the host reports its title bar, then Show sidebar clears the traffic lights and drawer controls clear it.
  await browser.evaluate(() =>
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
    ),
  );
  await expect.poll(async () => (await showSidebar.boundingBox())!.x).toBeGreaterThanOrEqual(80);
  await expect
    .poll(() =>
      browser.evaluate(() => {
        const box = document.querySelector<HTMLElement>(".dex-pane-titlebar")!.getBoundingClientRect();

        return Math.abs(box.y + box.height / 2 - 26);
      }),
    )
    .toBeLessThanOrEqual(1.5);

  const toggleSidebar = () =>
    browser.evaluate(() =>
      window.dispatchEvent(new CustomEvent("dex-native-command", { detail: "toggle-sidebar" })),
    );

  const drawer = screen.getByRole("dialog", "Navigation", { exact: true });
  await toggleSidebar();
  await expect(drawer).toBeVisible();
  const close = drawer.getByRole("button", "Close navigation", { exact: true });
  await expect(close).toBeVisible();
  await expect.poll(async () => (await close.boundingBox())!.y).toBeGreaterThanOrEqual(52);
  await toggleSidebar();
  await expect(drawer).toBeHidden();
});

test("desktop and tablet keep their sidebar navigation", async ({ app, browser, screen }) => {
  // Given a desktop workspace, then it has the expanded sidebar and no bottom tabs.
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/bots");
  await expect(screen.getByRole("separator", "Resize sidebar")).toBeVisible();
  await expect(screen.getByRole("navigation", "Primary navigation")).toBeHidden();
  // When the viewport is tablet width, then Show sidebar opens the navigation drawer.
  await browser.setViewport({ width: 768, height: 1024 });
  const rail = screen.getByRole("button", /^Show sidebar/);

  await expect(rail).toBeVisible();
  await rail.click();
  const board = screen.getByRole("navigation", "Workspace").getByRole("link", /^Board/);
  await board.click();
  await expect(browser).toHaveURL("/board");
  await expect(screen.getByRole("navigation", "Primary navigation")).toBeHidden();
});

test("mobile thin shell restores its route, reports Back, and opens a shared draft", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport(phone);
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", {
      value: "DexWorkspace/1 DexPlatform/Android DexShell/2",
    });
    Object.assign(window, {
      __dexHostToken: "mobile-test",
      dexHost: {
        postMessage(_token: string, raw: string) {
          const message = JSON.parse(raw);

          if (message.op === "canGoBack") sessionStorage.setItem("test.can-go-back", raw);
        },
      },
    });
  });

  const backState = () =>
    browser.evaluate(() => JSON.parse(sessionStorage.getItem("test.can-go-back") ?? "null"));

  // Given a fresh workspace, the root opens Bots and offers Back to Android.
  await app.open("/");
  await expect(browser).toHaveURL("/bots");
  await expect.poll(backState).toEqual({ op: "canGoBack", canGoBack: false });

  // When a sheet opens, then Back goes to Web until the sheet closes.
  await screen.getByRole("button", "New bot", { exact: true }).click();
  await expect(screen.getByRole("dialog", "Create bot")).toBeVisible();
  await expect.poll(backState).toEqual({ op: "canGoBack", canGoBack: true });
  const back = () => browser.evaluate(() => window.dispatchEvent(new CustomEvent("dex-native-back")));

  await back();
  await expect.poll(backState).toEqual({ op: "canGoBack", canGoBack: false });

  // A share on Board opens the selected Bot's Main and prefills its draft.
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Share target", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  await screen
    .getByRole("navigation", "Workspace")
    .getByRole("link", /^Board/)
    .click();
  await expect(browser).toHaveURL("/board");
  await browser.evaluate((botId) => {
    window.dispatchEvent(new CustomEvent("dex-native-share", { detail: { botId, text: "Shared notes" } }));
  }, bot.id);
  const target = `/b/${bot.id}`;

  await expect(browser).toHaveURL(target);
  await expect(screen.getByRole("textbox", "Message Share target")).toHaveValue("Shared notes");
  await expect.poll(backState).toEqual({ op: "canGoBack", canGoBack: true });

  await screen.getByRole("button", "More", { exact: true }).click();
  const boardItem = screen.getByRole("menuitem", /^Board(?: |$)/);
  await expect(boardItem).toBeVisible();
  await back();
  await expect(boardItem).toBeHidden();
  await expect(browser).toHaveURL(target);

  // A new document at the workspace root restores the last route.
  await app.open("/");
  await expect(browser).toHaveURL(target);
  await expect.poll(backState).toEqual({ op: "canGoBack", canGoBack: true });
  await back();
  await expect(browser).toHaveURL("/bots");
  await expect.poll(backState).toEqual({ op: "canGoBack", canGoBack: false });
});

test("the narrow iPad sidebar toggle clears the top safe area and opens the unified drawer", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 834, height: 1194 });
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", { value: "DexWorkspace/1 DexPlatform/iOS DexShell/2" });
    const matchMedia = window.matchMedia.bind(window);

    window.matchMedia = (query) => matchMedia(query.replace("(pointer: coarse)", "(min-width: 0px)"));
  });
  await app.open("/b/default");
  await expect(browser.locator('aside[aria-label="Sidebar"]')).toHaveCount(0);
  await browser.evaluate(() => {
    window.dispatchEvent(
      new CustomEvent("dex-native-geometry", {
        detail: { top: 24, right: 0, bottom: 0, left: 0, keyboard: 0 },
      }),
    );
  });
  const toggle = screen.getByRole("button", /^Show sidebar/);

  await expect(toggle).toBeVisible();
  await expect.poll(async () => (await toggle.boundingBox())!.y).toBeGreaterThanOrEqual(24);
  const title = browser.locator("#page-title");
  const box = (await toggle.boundingBox())!;
  const target = (await title.boundingBox())!;

  expect(Math.abs(box.y + box.height / 2 - target.y - target.height / 2)).toBeLessThanOrEqual(1);
  await toggle.click();
  await expect(screen.getByRole("dialog", "Navigation")).toBeVisible();
});

for (const host of ["Web", "macOS"]) {
  test(`${host} keeps one workspace sidebar across the desktop breakpoint`, async ({
    app,
    browser,
    screen,
  }) => {
    // Given a selected Bot in a docked workspace.
    await browser.setViewport({ width: 1120, height: 800 });

    if (host === "macOS") {
      await browser.addInitScript(() => {
        Object.defineProperty(navigator, "userAgent", {
          value: "DexWorkspace/1 DexPlatform/macOS DexShell/2",
        });
      });
    }

    await app.open("/b/default");
    const sidebar = browser.locator(".dex-sidebar");

    const checkNavigation = async () => {
      await expect(sidebar).toHaveCount(1);
      await expect(sidebar.getByRole("navigation", "Projects")).toBeVisible();
      await expect(sidebar.getByRole("navigation", "Bots").getByRole("link", /^Dex(?:,|$)/)).toHaveAttribute(
        "aria-current",
        "page",
      );
      await expect(sidebar.getByRole("button", "Search workspace")).toBeVisible();
      await expect(sidebar.getByRole("navigation", "Settings").getByRole("link", /^Settings/)).toBeVisible();
    };

    await checkNavigation();

    // When the window narrows, the same navigation opens in a drawer.
    await browser.setViewport({ width: 1023, height: 800 });
    await expect(sidebar).toHaveCount(0);
    await screen.getByRole("button", /^Show sidebar/).click();
    await expect(screen.getByRole("dialog", "Navigation")).toBeVisible();
    await checkNavigation();

    // Then the drawer closes and the sidebar docks once at the breakpoint.
    await browser.setViewport({ width: 1024, height: 800 });
    await expect(screen.getByRole("dialog", "Navigation")).toBeHidden();
    await checkNavigation();
  });
}

test("narrow Web opens the shared navigation and keeps page actions", async ({ app, browser, screen }) => {
  // Given a narrow browser on the default chat.
  await browser.setViewport(phone);
  await app.open("/");
  const menu = screen.getByRole("button", /^Show sidebar/);
  await expect(menu).toBeVisible();
  expect((await menu.boundingBox())!.width).toBeGreaterThanOrEqual(44);

  // When the user opens a workspace page from the drawer.
  await menu.click();
  const drawer = screen.getByRole("dialog", "Navigation");
  await drawer.getByRole("link", "Automations", { exact: true }).click();

  // Then the same toolbar can open Settings without a trip through Bots.
  await expect(drawer).toHaveCount(0);
  await expect(browser).toHaveURL("/automations");
  await expect(screen.getByRole("button", "New automation")).toBeVisible();
  await menu.click();
  await drawer
    .getByRole("navigation", "Settings")
    .getByRole("link", /^Settings/)
    .click();
  await expect(browser).toHaveURL("/settings/general");
  await expect(screen.getByRole("navigation", "Settings pages")).toBeVisible();
});

test("Web advertises a root-scoped standalone app on deep links", async ({ app, browser }) => {
  // Given a fresh visit to a workspace route.
  await app.open("/board");

  // When the browser reads the application manifest.
  const manifest = await browser.evaluate(async () => {
    const link = document.querySelector<HTMLLinkElement>('link[rel="manifest"]');

    if (!link) return null;
    const response = await fetch(link.href);

    return { type: response.headers.get("content-type"), data: await response.json() };
  });

  // Then the browser can install the same workspace from any route.
  expect(manifest?.type).toContain("application/manifest+json");
  expect(manifest?.data).toMatchObject({ id: "/", start_url: "/", scope: "/", display: "standalone" });
});
