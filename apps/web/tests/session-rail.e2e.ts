import { randomUUID } from "node:crypto";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import type { MessageInput } from "../src/api/generated/types.gen";
import { sessionRailWidth } from "../src/lib/session-rail";
import {
  createBot,
  createBotSession,
  createTask,
  getBoardAttention,
  getSessionHistory,
  listSessions,
  sendMessage,
  setSessionSettings,
  updateTask,
} from "../src/api/generated/sdk.gen";

const railSelector = "#chat-session-rail";

function createFauxClient(url: string) {
  return createClient({ baseUrl: new URL(url).origin });
}

async function seedBot(client: ReturnType<typeof createFauxClient>, label: string) {
  const { data: bot } = await createBot({
    client,
    body: { name: `${label} ${randomUUID().slice(0, 6)}`, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  return bot;
}

async function seedSession(client: ReturnType<typeof createFauxClient>, botId: string, title: string) {
  const { data: session } = await createBotSession({ client, path: { botId }, throwOnError: true });

  await sendMessage({
    client,
    path: { botId, sessionId: session.id },
    body: { id: randomUUID(), text: title },
    throwOnError: true,
  });

  await expect
    .poll(async () => {
      const { data: list } = await listSessions({ client, path: { botId }, throwOnError: true });

      return list.sessions.find((row) => row.id === session.id)?.title;
    })
    .toBe(title);

  return session;
}

async function sendBash(
  client: ReturnType<typeof createFauxClient>,
  botId: string,
  sessionId: number,
  command: string,
) {
  await setSessionSettings({
    client,
    path: { botId, sessionId },
    body: { provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  await sendMessage({
    client,
    path: { botId, sessionId },
    body: { id: randomUUID(), text: `bash ${JSON.stringify({ command })}` },
    throwOnError: true,
  });
}

test("desktop Chat shows the session rail, collapses, restores the choice, and keeps narrow entry", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const client = createFauxClient(await browser.url());
  const bot = await seedBot(client, "Rail layout");
  const alpha = await seedSession(client, bot.id, "Rail alpha");
  const beta = await seedSession(client, bot.id, "Rail beta");
  const main = `/b/${bot.id}`;

  await app.open(main);
  const composer = screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });
  await expect(composer).toBeVisible();
  await expect(composer).toBeFocused();
  const rail = browser.locator(railSelector);
  const inRail = (selector: string) => browser.locator(`${railSelector} ${selector}`);

  await expect(rail).toBeVisible();
  await expect(screen.getByRole("complementary", "Sidebar")).toBeVisible();
  await expect(screen.getByRole("button", { name: /^Switch session:/ })).toHaveCount(0);

  const geometry = await browser.evaluate((selector) => {
    const railElement = document.querySelector<HTMLElement>(selector)!;
    const pane = document.querySelector<HTMLElement>(".dex-main-pane")!;
    const titlebar = pane.querySelector<HTMLElement>(".dex-pane-titlebar")!;
    const body = document.querySelector<HTMLElement>(".dex-pane-body")!;
    const sidebar = document.getElementById("desktop-sidebar")!;
    const railBox = railElement.getBoundingClientRect();
    const paneBox = pane.getBoundingClientRect();
    const titlebarBox = titlebar.getBoundingClientRect();
    const bodyBox = body.getBoundingClientRect();
    const sidebarBox = sidebar.getBoundingClientRect();

    return {
      railWidth: railBox.width,
      railLeft: railBox.left,
      railRight: railBox.right,
      railTop: railBox.top,
      paneLeft: paneBox.left,
      paneRight: paneBox.right,
      paneTop: paneBox.top,
      titlebarRight: titlebarBox.right,
      sidebarRight: sidebarBox.right,
      bodyWidth: bodyBox.width,
      bodyLeft: bodyBox.left,
      bodyRight: bodyBox.right,
      titleCount: document.querySelectorAll("#page-title").length,
      titleInButton: Boolean(document.getElementById("page-title")?.closest("button")),
      title: document.getElementById("page-title")?.textContent,
      overflow: document.documentElement.scrollWidth - window.innerWidth,
    };
  }, railSelector);

  expect(geometry.railWidth).toBe(sessionRailWidth);
  expect(geometry.railLeft).toBeGreaterThanOrEqual(geometry.paneRight - 1);
  expect(Math.abs(geometry.railTop - geometry.paneTop)).toBeLessThanOrEqual(1);
  expect(geometry.titlebarRight).toBeLessThanOrEqual(geometry.paneRight + 1);
  expect(geometry.titlebarRight).toBeLessThanOrEqual(geometry.railLeft + 1);
  expect(geometry.bodyLeft).toBeGreaterThanOrEqual(geometry.sidebarRight);
  expect(geometry.bodyWidth).toBeGreaterThanOrEqual(512);
  expect(geometry.titleCount).toBe(1);
  expect(geometry.titleInButton).toBe(false);
  expect(geometry.title).toBe("Main chat");
  expect(geometry.overflow).toBeLessThanOrEqual(0);

  // Other browser tests can add five newer rows while this test runs.
  await rail.getByRole("combobox").selectOption({ value: bot.id });
  await expect(inRail('a[href="/b/' + bot.id + '"]')).toHaveCount(0);
  await expect(inRail('[aria-current="page"]')).toHaveCount(0);
  const alphaLink = inRail(`a[href="/b/${bot.id}/s/${alpha.id}"]`);
  const betaLink = inRail(`a[href="/b/${bot.id}/s/${beta.id}"]`);

  await expect(alphaLink).toBeVisible();
  await expect(betaLink).toBeVisible();

  // A single click switches Sessions without opening the modal or closing the rail.
  await alphaLink.click();
  await expect(browser).toHaveURL(`/b/${bot.id}/s/${alpha.id}`);
  await expect(screen.getByTestId("session-switcher")).toHaveCount(0);
  await expect(rail).toBeVisible();
  await expect(alphaLink).toHaveAttribute("aria-current", "page");
  await expect(inRail('[aria-current="page"]')).toHaveCount(1);
  await expect(browser.locator("#page-title")).toHaveText("Rail alpha");
  await expect(screen.getByRole("textbox", `Message ${bot.name}`, { exact: true })).toBeFocused();

  // The sidebar returns to Main.
  await browser.locator(`#desktop-sidebar a[href="${main}"]`).click();
  await expect(browser).toHaveURL(main);
  await expect(inRail('[aria-current="page"]')).toHaveCount(0);

  // New creates a Session and stays inside the rail.
  await rail.getByRole("button", { name: "New task or session" }).click();
  await screen.getByRole("button", { name: "New session · " + bot.name }).click();
  await expect(browser).toHaveURL(new RegExp(`/b/${bot.id}/s/\\d+$`));
  await expect(rail).toBeVisible();
  await expect(browser.locator("#page-title")).toHaveText("New session");

  // Collapse releases the full column and stays collapsed after reload.
  const widthBefore = (await browser.locator(".dex-pane-body").boundingBox())!.width;

  const toggleBoardFromMore = async () => {
    await screen.getByRole("button", { name: "More", exact: true }).click();
    await expect(screen.getByRole("menuitem", { name: /^Sessions$/ })).toHaveCount(0);
    await screen.getByRole("menuitem", { name: /^Board(?: |$)/ }).click();
  };

  await expect(screen.getByRole("button", { name: "Collapse Board", exact: true })).toHaveCount(0);
  await expect(screen.getByRole("button", { name: "Expand Board", exact: true })).toHaveCount(0);
  await toggleBoardFromMore();
  await expect(rail).toBeHidden();
  await expect
    .poll(async () => (await browser.locator(".dex-pane-body").boundingBox())?.width ?? 0)
    .toBeGreaterThanOrEqual(widthBefore + 270);
  await expect(browser.locator("#page-title")).toBeVisible();
  await expect
    .poll(() => browser.evaluate(() => localStorage.getItem("dex-chat-session-rail")))
    .toBe("collapsed");
  const currentPath = new URL(await browser.url()).pathname;

  await browser.reload();
  await expect(browser).toHaveURL(currentPath);
  await expect(rail).toBeHidden();
  await toggleBoardFromMore();
  await expect(rail).toBeVisible();
  await expect.poll(() => browser.evaluate(() => localStorage.getItem("dex-chat-session-rail"))).toBe("open");

  await browser.reload();
  await expect(rail).toBeVisible();
  await expect.poll(async () => (await rail.boundingBox())?.width ?? 0).toBe(sessionRailWidth);

  // The rail fits at the largest left sidebar on 1280 and 1440 while keeping the chat readable.
  /* eslint-disable no-await-in-loop -- each viewport must be applied and measured in order */
  for (const width of [1280, 1440]) {
    await browser.setViewport({ width, height: 900 });
    await browser.evaluate(() => {
      localStorage.setItem("dex-sidebar", "open");
      localStorage.setItem("dex-sidebar-width", "380");
    });
    await app.open(`/b/${bot.id}/s/${alpha.id}`);
    await expect
      .poll(async () => (await browser.locator("#desktop-sidebar").boundingBox())?.width ?? 0)
      .toBe(380);
    await expect(rail).toBeVisible();
    await expect.poll(async () => (await rail.boundingBox())?.width ?? 0).toBe(sessionRailWidth);
    const bodyWidth = (await browser.locator(".dex-pane-body").boundingBox())!.width;

    // 1280 with the 380px sidebar leaves 870px; 1440 leaves 1030px.
    expect(bodyWidth).toBeGreaterThanOrEqual(512);
    expect(
      await browser.evaluate(() => document.documentElement.scrollWidth - window.innerWidth),
    ).toBeLessThanOrEqual(0);
  }
  /* eslint-enable no-await-in-loop */

  // Narrow desktop uses the right Sessions drawer via More -> Board; resizing brings the docked rail back.
  await browser.setViewport({ width: 1024, height: 800 });
  await browser.evaluate(() => {
    localStorage.setItem("dex-sidebar", "open");
    localStorage.setItem("dex-sidebar-width", "260");
  });
  await app.open(main);
  await expect(rail).toBeHidden();
  await expect(screen.getByRole("button", { name: /^Switch session:/ })).toHaveCount(0);
  await expect(screen.getByRole("button", { name: /^Board(?: |$)/ })).toHaveCount(0);

  await toggleBoardFromMore();
  const drawer = screen.getByRole("dialog", "Board");

  await expect(drawer).toBeVisible();
  await rail.getByRole("combobox").selectOption({ value: bot.id });
  await rail.getByRole("button", "Search Board").click();
  await rail.getByRole("searchbox").fill("Rail alpha");
  await expect(alphaLink).toBeVisible();
  await rail.getByRole("button", "New task or session").click();
  await browser.keyboard.press("Meta+Alt+1");
  await expect(browser).toHaveURL(main);
  await browser.keyboard.press("Escape");
  await expect(drawer).toBeVisible();
  await browser.keyboard.press("Meta+Alt+1");
  await expect(browser).toHaveURL(`/b/${bot.id}/s/${alpha.id}`);
  await expect(drawer).toBeHidden();
  await toggleBoardFromMore();
  await expect(drawer).toBeVisible();
  await browser.keyboard.press("Escape");
  await expect(drawer).toBeHidden();

  await browser.setViewport({ width: 1280, height: 800 });
  await expect(rail).toBeVisible();
  await expect(screen.getByRole("button", { name: /^Switch session:/ })).toHaveCount(0);

  // Phone Chat keeps only the More menu, opens Board as a sheet drawer, and reopens after close.
  await browser.setViewport({ width: 390, height: 844 });
  await app.open(`/b/${bot.id}/s/${beta.id}`);
  const phoneTitle = browser.locator("#page-title");
  await expect(phoneTitle).toHaveText("Rail beta");
  await phoneTitle.click();
  await expect(screen.getByRole("button", { name: /^Board(?: |$)/ })).toHaveCount(0);
  await toggleBoardFromMore();
  await expect(drawer).toBeVisible();
  await drawer.getByRole("button", "Close Board", { exact: true }).click();
  await expect(drawer).toBeHidden();
  await toggleBoardFromMore();
  await expect(drawer).toBeVisible();
  await drawer.getByRole("button", "Close Board", { exact: true }).click();
  await expect(drawer).toBeHidden();
  await screen.getByRole("button", "More", { exact: true }).click();
  await screen.getByRole("menuitem", "Main chat").click();
  await expect(browser).toHaveURL(main);
});

test("Work resizes from the left edge and remembers its width independently", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1360, height: 940 });
  await app.open("/b/default");
  const rail = browser.locator(railSelector);
  const handle = rail.getByRole("separator", "Resize Board");
  const left = screen.getByRole("separator", "Resize sidebar", { exact: true });

  const expectWidth = (width: number) =>
    expect.poll(async () => (await rail.boundingBox())?.width).toBe(width);

  await expectWidth(320);
  const box = (await rail.boundingBox())!;

  await browser.mouse.move(box.x, box.y + 100);
  await browser.mouse.down();
  await browser.mouse.move(box.x - 100, box.y + 100);
  await browser.mouse.up();
  await expectWidth(420);
  await expect(handle).toHaveAttribute("aria-valuenow", "420");
  await browser.reload();
  await expectWidth(420);
  await handle.press("ArrowRight");
  await expectWidth(400);
  await handle.press("ArrowLeft");
  await expectWidth(420);
  await handle.press("End");
  await expectWidth(480);

  // The left column can limit the displayed width without replacing the saved choice.
  await browser.setViewport({ width: 1280, height: 900 });
  await left.press("End");
  await expect.poll(async () => (await browser.locator(".dex-main-pane").boundingBox())?.width).toBe(512);
  await left.press("Home");
  await expectWidth(480);
  await handle.press("Home");
  await expectWidth(280);
  await handle.press("Enter");
  await expect(rail).toBeHidden();
  const more = screen.getByRole("button", "More", { exact: true });

  await expect(more).toBeFocused();
  await more.click();
  await screen.getByRole("menuitem", { name: /^Board(?: |$)/ }).click();
  await expectWidth(280);
  await handle.dblclick();
  await expectWidth(320);
  await expect.poll(async () => (await browser.locator("#desktop-sidebar").boundingBox())?.width).toBe(180);
  await browser.setViewport({ width: 800, height: 900 });
  await screen.getByRole("button", "More", { exact: true }).click();
  await screen.getByRole("menuitem", { name: /^Board(?: |$)/ }).click();
  await expect(screen.getByRole("dialog", "Board")).toBeVisible();
  await expect(handle).toHaveCount(0);
});

test("remote desktop temporarily yields the rail and restores it on close", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const client = createFauxClient(await browser.url());
  const bot = await seedBot(client, "Rail desktop");

  await app.open(`/b/${bot.id}`);
  const rail = browser.locator(railSelector);

  await expect(rail).toBeVisible();
  await browser.evaluate(() => {
    window.open = () => null;
  });
  await screen.getByRole("button", { name: "Remote desktop: Local", exact: true }).click();
  const desktop = browser.locator('aside[aria-label="Remote desktop of Local"]');

  await expect(desktop).toBeVisible();
  await expect(rail).toBeHidden();
  await expect(screen.getByRole("button", { name: "Collapse Board", exact: true })).toHaveCount(0);
  await expect(browser.locator("#page-title")).toHaveText("Main chat");
  await screen.getByRole("button", { name: "Close desktop", exact: true }).click();
  await expect(desktop).toHaveCount(0);
  await expect(rail).toBeVisible();
  await expect.poll(async () => (await rail.boundingBox())?.width ?? 0).toBe(sessionRailWidth);

  await browser.setViewport({ width: 800, height: 900 });
  await screen.getByRole("button", { name: "Remote desktop: Local", exact: true }).click();
  await expect(desktop).toBeVisible();
  await screen.getByRole("button", { name: "More", exact: true }).click();
  await screen.getByRole("menuitem", { name: /^Board(?: |$)/ }).click();
  await expect(screen.getByRole("dialog", "Board")).toBeVisible();
  await expect(desktop).toHaveCount(0);
});

test("session rail switches in place with child Sessions, unread and running status, drafts, uploads, and Escape isolation", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const client = createFauxClient(await browser.url());
  const bot = await seedBot(client, "Rail behavior");
  const alpha = await seedSession(client, bot.id, "Rail work alpha");
  const beta = await seedSession(client, bot.id, "Rail work beta");
  const unread = await seedSession(client, bot.id, "Rail unread result");
  const running = await seedSession(client, bot.id, "Rail running task");
  const main = `/b/${bot.id}`;

  // The unread Session finished work and was never opened.
  await setSessionSettings({
    client,
    path: { botId: bot.id, sessionId: unread.id },
    body: { provider: "faux", modelId: "tool" },
    throwOnError: true,
  });
  await sendBash(client, bot.id, unread.id, "echo rail-unread");
  await expect
    .poll(
      async () => {
        const { data } = await getBoardAttention({ client, throwOnError: true });

        return data.sessions.find((row) => row.botId === bot.id && row.id === unread.id)?.state;
      },
      { timeout: 15_000 },
    )
    .toBe("done");

  // The running Session waits on a local gate.
  const gate = await mkdtemp(join(tmpdir(), "dex-rail-running-"));
  const releaseUpload = Promise.withResolvers<void>();
  const uploadPattern = `**/api/bots/${bot.id}/uploads`;

  try {
    await sendBash(
      client,
      bot.id,
      running.id,
      `deadline=$((SECONDS+45)); while test -d '${gate}'; do if (( SECONDS >= deadline )); then exit 1; fi; sleep 0.05; done`,
    );

    // A child belongs to alpha; spawn it through the real tool path.
    await setSessionSettings({
      client,
      path: { botId: bot.id, sessionId: alpha.id },
      body: { provider: "faux", modelId: "spawn" },
      throwOnError: true,
    });
    const childTitle = "Rail child review";

    await sendMessage({
      client,
      path: { botId: bot.id, sessionId: alpha.id },
      body: {
        id: randomUUID(),
        text: JSON.stringify({
          title: childTitle,
          message: "Child ready",
          provider: "faux",
          modelId: "echo",
        }),
      },
      throwOnError: true,
    });
    let childId: number | undefined;

    await expect
      .poll(
        async () => {
          const { data } = await listSessions({ client, path: { botId: bot.id }, throwOnError: true });

          childId = data.sessions.find((row) => row.parentId === alpha.id && row.title === childTitle)?.id;

          return childId ?? 0;
        },
        { timeout: 15_000 },
      )
      .toBeGreaterThan(0);

    const child = { id: childId! };
    const childPath = `/b/${bot.id}/s/${child.id}`;

    await app.open(main);
    const rail = browser.locator(railSelector);
    const inRail = (selector: string) => browser.locator(`${railSelector} ${selector}`);
    const composer = () => screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });
    const alphaLink = inRail(`a[href="/b/${bot.id}/s/${alpha.id}"]`);
    const betaLink = inRail(`a[href="/b/${bot.id}/s/${beta.id}"]`);
    const unreadLink = inRail(`a[href="/b/${bot.id}/s/${unread.id}"]`);
    const runningLink = inRail(`a[href="/b/${bot.id}/s/${running.id}"]`);
    await rail.getByRole("combobox").selectOption({ value: bot.id });

    await expect(rail).toBeVisible();
    await expect(alphaLink).toBeVisible();

    // Main and A/B drafts stay isolated while switching.
    await composer().fill("Draft in Main");
    await alphaLink.click();
    await expect(composer()).toHaveValue("");
    await composer().fill("Draft in alpha");

    // Hold alpha's upload while the user switches away; it must complete in alpha only.
    let heldUpload = false;

    await browser.route(uploadPattern, async (route) => {
      if (heldUpload) {
        await route.continue();

        return;
      }

      heldUpload = true;
      await releaseUpload.promise;
      await route.continue();
    });
    await browser
      .locator('form input[type="file"]')
      .last()
      .setInputFiles({
        name: "alpha-note.txt",
        mimeType: "text/plain",
        buffer: Buffer.from("alpha attachment"),
      });
    await expect(screen.getByRole("button", { name: "Remove alpha-note.txt", exact: true })).toBeVisible();
    await expect(screen.getByText("Uploading…", { exact: true })).toBeVisible();

    await betaLink.click();
    await expect(browser).toHaveURL(`/b/${bot.id}/s/${beta.id}`);
    await expect(composer()).toHaveValue("");
    await expect(screen.getByRole("button", { name: "Remove alpha-note.txt", exact: true })).toHaveCount(0);
    await composer().fill("Draft in beta");
    await browser
      .locator('form input[type="file"]')
      .last()
      .setInputFiles({
        name: "beta-note.txt",
        mimeType: "text/plain",
        buffer: Buffer.from("beta attachment"),
      });
    await expect(screen.getByRole("button", { name: "Remove beta-note.txt", exact: true })).toBeVisible();
    await expect(screen.getByText("Uploading…", { exact: true })).toHaveCount(0);

    // Finish alpha's upload while beta is open; it must land in alpha only.
    releaseUpload.resolve();
    await expect(screen.getByRole("button", { name: "Remove alpha-note.txt", exact: true })).toHaveCount(0);

    // Main kept its original draft and has no Session attachments.
    await browser.locator(`#desktop-sidebar a[href="${main}"]`).click();
    await expect(browser).toHaveURL(main);
    await expect(composer()).toHaveValue("Draft in Main");
    await expect(screen.getByRole("button", { name: /^Remove .*-note\.txt$/ })).toHaveCount(0);

    // Back in alpha, the draft and in-flight attachment are intact.
    await alphaLink.click();
    await expect(composer()).toHaveValue("Draft in alpha");
    await expect(screen.getByRole("button", { name: "Remove alpha-note.txt", exact: true })).toBeVisible();
    await expect(screen.getByRole("button", { name: "Remove beta-note.txt", exact: true })).toHaveCount(0);
    await expect(screen.getByText("Uploading…", { exact: true })).toHaveCount(0);

    // Beta remains isolated with its own attachment.
    await betaLink.click();
    await expect(composer()).toHaveValue("Draft in beta");
    await expect(screen.getByRole("button", { name: "Remove beta-note.txt", exact: true })).toBeVisible();
    await expect(screen.getByRole("button", { name: "Remove alpha-note.txt", exact: true })).toHaveCount(0);

    // Unread and running rows are highlighted; read can change without navigation.
    await expect(unreadLink).toHaveAttribute("aria-label", /Unread/);
    await expect(runningLink).toHaveAttribute("aria-label", /Running/);
    const beforeRead = await browser.url();
    const markRead = rail.getByRole("button", { name: /^Mark Rail unread result as read$/ });

    await markRead.click();
    await expect(markRead).toHaveCount(0, { timeout: 15_000 });
    await expect(unreadLink).not.toHaveAttribute("aria-label", /Unread/);
    expect(await browser.url()).toBe(beforeRead);

    // Child expansion, state preservation, and navigation keep the rail mounted and open.
    const branch = rail.getByRole("button", { name: new RegExp(`Rail work alpha, 1 child session`) });
    const childLink = inRail(`a[href="${childPath}"]`);

    if ((await branch.getAttribute("aria-expanded")) !== "true") await branch.click();
    await expect(branch).toHaveAttribute("aria-expanded", "true");
    await expect(childLink).toBeVisible();
    await alphaLink.click();
    await expect(browser).toHaveURL(`/b/${bot.id}/s/${alpha.id}`);
    await expect(branch).toHaveAttribute("aria-expanded", "true");
    await branch.click();
    await expect(branch).toHaveAttribute("aria-expanded", "false");
    await expect(childLink).toHaveCount(0);
    await branch.click();
    await expect(branch).toHaveAttribute("aria-expanded", "true");
    await childLink.click();
    await expect(browser).toHaveURL(childPath);
    await expect(rail).toBeVisible();
    await expect(inRail(`a[href="${childPath}"]`)).toHaveAttribute("aria-current", "page");

    // Opening the running Session shows Stop.
    await runningLink.click();
    await expect(browser).toHaveURL(`/b/${bot.id}/s/${running.id}`);
    const stop = screen.getByRole("button", { name: "Stop run", exact: true });

    await expect(stop).toBeEnabled({ timeout: 15_000 });

    // Background run continues after switching back to the drafts.
    await browser.locator(`#desktop-sidebar a[href="${main}"]`).click();
    await expect(browser).toHaveURL(main);
    await expect(inRail(`a[href="/b/${bot.id}/s/${running.id}"]`)).toHaveAttribute("aria-label", /Running/);
    await betaLink.click();
    await expect(composer()).toHaveValue("Draft in beta");
  } finally {
    releaseUpload.resolve();
    await browser.unroute(uploadPattern);
    await rm(gate, { recursive: true, force: true });
  }
});

test("the rail scrolls a long list and keeps scroll position across switches", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const client = createFauxClient(await browser.url());
  const bot = await seedBot(client, "Rail long list");
  const prefix = `Long list ${randomUUID().slice(0, 6)}`;
  const seeded: { id: number; title: string }[] = [];

  for (let index = 0; index < 56; index++) {
    const title = `${prefix} ${index < 6 ? "match" : "other"} ${index}`;
    // eslint-disable-next-line no-await-in-loop -- each Session must be non-empty before the next create
    const session = await seedSession(client, bot.id, title);

    seeded.push({ id: session.id, title });
  }

  await app.open(`/b/${bot.id}`);
  const rail = browser.locator(railSelector);
  const inRail = (selector: string) => browser.locator(`${railSelector} ${selector}`);
  const scrollerSelector = `${railSelector} [aria-label="Session list"]`;

  const scrollerState = () =>
    browser.evaluate((selector) => {
      const el = document.querySelector<HTMLElement>(selector);

      return el ? { top: el.scrollTop, scrollHeight: el.scrollHeight, clientHeight: el.clientHeight } : null;
    }, scrollerSelector);

  await expect(rail).toBeVisible();
  await expect(screen.getByRole("textbox", `Message ${bot.name}`, { exact: true })).toBeFocused();
  await rail.getByRole("combobox").selectOption({ value: bot.id });
  await expect(inRail("[data-rail-row]")).toHaveCount(5);
  await rail.getByRole("button", "Search Board").click();
  const search = rail.getByRole("searchbox");
  await search.fill(prefix + " match");
  await expect(inRail("[data-rail-row]")).toHaveCount(6);
  await expect(rail.getByRole("button", /^Show more/)).toHaveCount(0);
  await search.fill("");
  await expect(inRail("[data-rail-row]")).toHaveCount(5);
  await rail.getByRole("button", /^Show more/).click();
  await expect(inRail("[data-rail-row]")).toHaveCount(30);
  await search.fill(prefix + " match");
  await expect(rail.getByRole("button", "Show less")).toHaveCount(0);
  await search.fill("");
  await expect(inRail("[data-rail-row]")).toHaveCount(30);

  // Activity outside the loaded prefix must move into it before the next page.
  const newer = await seedSession(client, bot.id, prefix + " new");
  await expect(inRail(`a[href="/b/${bot.id}/s/${newer.id}"]`)).toBeVisible();
  await rail.getByRole("button", /^Show more/).click();
  await expect(inRail('a[href^="/b/' + bot.id + '/s/"]')).toHaveCount(57);
  await expect(inRail(`a[href="/b/${bot.id}/s/${seeded[0].id}"]`)).toHaveCount(1);
  await rail.getByRole("button", "Show less").click();
  await expect(inRail("[data-rail-row]")).toHaveCount(5);
  await rail.getByRole("button", /^Show more/).click();
  await expect(inRail("[data-rail-row]")).toHaveCount(30);

  // Settle unread state so every row keeps the quiet single-line height.
  const markAll = rail.getByRole("button", /^Mark this page as read/);

  if ((await markAll.count()) > 0) {
    await markAll.click();
    await expect(markAll).toHaveCount(0, { timeout: 15_000 });
  }

  await expect(inRail('section[aria-label="Unread"]')).toHaveCount(0);
  await expect(inRail('section[aria-label="Recent"] [data-rail-row]')).toHaveCount(30);

  const dimensions = await scrollerState();

  expect(dimensions).not.toBeNull();
  expect(dimensions!.scrollHeight).toBeGreaterThan(dimensions!.clientHeight);

  // Scroll to the end, open a row, and keep the rail's scroll position.
  await browser.evaluate((selector) => {
    const el = document.querySelector<HTMLElement>(selector);

    if (el) el.scrollTop = el.scrollHeight;
  }, scrollerSelector);
  const lastRow = inRail('[data-rail-row][href*="/s/"]').last();
  const targetHref = (await lastRow.getAttribute("href"))!;
  const before = (await lastRow.boundingBox())!.y;

  await lastRow.click();
  await expect(browser).toHaveURL(targetHref);
  await expect(rail).toBeVisible();
  // The new Main link adds height above the list. The visible row stays anchored.
  await expect.poll(async () => Math.abs((await lastRow.boundingBox())!.y - before)).toBeLessThanOrEqual(2);
});

test("retries a dropped message across a rail switch with the same ID and clears it after success", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const client = createFauxClient(await browser.url());
  const bot = await seedBot(client, "Rail retry");
  const alpha = await seedSession(client, bot.id, "Retry alpha");
  const beta = await seedSession(client, bot.id, "Retry beta");
  const main = `/b/${bot.id}`;
  const alphaPath = `/b/${bot.id}/s/${alpha.id}`;
  const betaPath = `/b/${bot.id}/s/${beta.id}`;
  const message = "Retry the message after dropping its response";
  const pattern = `**/api/bots/${bot.id}/sessions/${alpha.id}/messages`;
  const sends: MessageInput[] = [];

  const historyItems = async () => {
    const { data } = await getSessionHistory({
      client,
      path: { botId: bot.id, sessionId: alpha.id },
      query: { before: Number.MAX_SAFE_INTEGER },
      throwOnError: true,
    });

    return data.items;
  };

  try {
    await app.open(main);
    await browser.locator(railSelector).getByRole("combobox").selectOption({ value: bot.id });
    const inRail = (selector: string) => browser.locator(`${railSelector} ${selector}`);
    const composer = () => screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });

    await browser.route(pattern, async (route) => {
      if (route.request.method !== "POST") {
        await route.continue();

        return;
      }

      // SAFETY: the composer sends MessageInput JSON to this intercepted route.
      // SAFETY: the composer sends MessageInput JSON to this intercepted route.
      sends.push(JSON.parse(route.request.postData ?? "{}") as MessageInput);

      if (sends.length === 1) {
        await route.fetch();
        await route.abort();

        return;
      }

      await route.continue();
    });

    await inRail(`a[href="${alphaPath}"]`).click();
    await expect(composer()).toBeVisible();
    await composer().fill(message);
    await screen.getByRole("button", { name: "Send message", exact: true }).click();
    await expect(screen.getByText("Could not complete this action", { exact: true })).toBeVisible();
    await expect(composer()).toHaveValue(message);
    await expect
      .poll(async () =>
        (await historyItems())
          .filter((item) => item.kind === "user" && item.text === message)
          .map((item) => item.id),
      )
      .toEqual([sends[0]?.id]);

    // The failed identity follows the draft when the rail switches away and back.
    await inRail(`a[href="${betaPath}"]`).click();
    await expect(browser).toHaveURL(betaPath);
    await inRail(`a[href="${alphaPath}"]`).click();
    await expect(browser).toHaveURL(alphaPath);
    await expect(composer()).toHaveValue(message);
    await screen.getByRole("button", { name: "Send message", exact: true }).click();
    await expect.poll(() => sends.length).toBe(2);
    expect(sends[1]?.id).toBe(sends[0]?.id);
    expect(sends[1]?.attachments ?? []).toEqual(sends[0]?.attachments ?? []);
    await expect(composer()).toHaveValue("");
    await expect
      .poll(
        async () =>
          (await historyItems()).filter((item) => item.kind === "user" && item.text === message).length,
      )
      .toBe(1);
    await expect
      .poll(
        async () =>
          (await historyItems()).filter((item) => item.kind === "assistant" && item.text.includes(message))
            .length,
      )
      .toBe(1);

    // A successful send clears the retry identity, so the same text is a new message.
    await composer().fill(message);
    await screen.getByRole("button", { name: "Send message", exact: true }).click();
    await expect.poll(() => sends.length).toBe(3);
    expect(sends[2]?.id).not.toBe(sends[0]?.id);
    await expect(composer()).toHaveValue("");
  } finally {
    await browser.unroute(pattern);
  }
});

test("keeps a retried attachment draft across a rail switch and uses a new ID after editing", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const client = createFauxClient(await browser.url());
  const bot = await seedBot(client, "Rail retry edit");
  const alpha = await seedSession(client, bot.id, "Retry edit alpha");
  const beta = await seedSession(client, bot.id, "Retry edit beta");
  const main = `/b/${bot.id}`;
  const alphaPath = `/b/${bot.id}/s/${alpha.id}`;
  const betaPath = `/b/${bot.id}/s/${beta.id}`;
  const message = "Retry with the attached note";
  const edited = "Retry with the edited note";
  const pattern = `**/api/bots/${bot.id}/sessions/${alpha.id}/messages`;
  const sends: MessageInput[] = [];

  try {
    await app.open(main);
    await browser.locator(railSelector).getByRole("combobox").selectOption({ value: bot.id });
    const inRail = (selector: string) => browser.locator(`${railSelector} ${selector}`);
    const composer = () => screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });

    await browser.route(pattern, async (route) => {
      if (route.request.method !== "POST") {
        await route.continue();

        return;
      }

      // SAFETY: the composer sends MessageInput JSON to this intercepted route.
      sends.push(JSON.parse(route.request.postData ?? "{}") as MessageInput);

      if (sends.length === 1) {
        await route.fetch();
        await route.abort();

        return;
      }

      await route.continue();
    });

    await inRail(`a[href="${alphaPath}"]`).click();
    await expect(composer()).toBeVisible();
    await browser
      .locator('form input[type="file"]')
      .last()
      .setInputFiles({
        name: "retry-note.txt",
        mimeType: "text/plain",
        buffer: Buffer.from("retry attachment"),
      });
    await expect(screen.getByRole("button", { name: "Remove retry-note.txt", exact: true })).toBeVisible();
    await expect(screen.getByText("Uploading…", { exact: true })).toHaveCount(0);
    await composer().fill(message);
    await screen.getByRole("button", { name: "Send message", exact: true }).click();
    await expect(screen.getByText("Could not complete this action", { exact: true })).toBeVisible();
    await expect(composer()).toHaveValue(message);

    await inRail(`a[href="${betaPath}"]`).click();
    await expect(browser).toHaveURL(betaPath);
    await inRail(`a[href="${alphaPath}"]`).click();
    await expect(browser).toHaveURL(alphaPath);
    await expect(composer()).toHaveValue(message);
    await expect(screen.getByRole("button", { name: "Remove retry-note.txt", exact: true })).toBeVisible();

    await composer().fill(edited);
    await screen.getByRole("button", { name: "Send message", exact: true }).click();
    await expect.poll(() => sends.length).toBe(2);
    expect(sends[1]?.id).not.toBe(sends[0]?.id);
    expect(sends[1]?.text).toBe(edited);
    expect(sends[1]?.attachments).toEqual(sends[0]?.attachments);
    await expect(composer()).toHaveValue("");
    await expect(screen.getByRole("button", { name: "Remove retry-note.txt", exact: true })).toHaveCount(0);
  } finally {
    await browser.unroute(pattern);
  }
});

test("a late send result does not overwrite a newer draft", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const client = createFauxClient(await browser.url());
  const bot = await seedBot(client, "Rail late");
  const alpha = await seedSession(client, bot.id, "Late alpha");
  const beta = await seedSession(client, bot.id, "Late beta");
  const main = `/b/${bot.id}`;
  const alphaPath = `/b/${bot.id}/s/${alpha.id}`;
  const betaPath = `/b/${bot.id}/s/${beta.id}`;
  const pattern = `**/api/bots/${bot.id}/sessions/${alpha.id}/messages`;
  const accepted = Promise.withResolvers<void>();
  const release = Promise.withResolvers<void>();
  const delivered = Promise.withResolvers<void>();
  const sends: MessageInput[] = [];
  const newDraft = "New draft after remount";

  try {
    await app.open(main);
    await browser.locator(railSelector).getByRole("combobox").selectOption({ value: bot.id });
    const inRail = (selector: string) => browser.locator(`${railSelector} ${selector}`);
    const composer = () => screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });

    await browser.route(pattern, async (route) => {
      if (route.request.method !== "POST") {
        await route.continue();

        return;
      }

      // SAFETY: the composer sends MessageInput JSON to this intercepted route.
      sends.push(JSON.parse(route.request.postData ?? "{}") as MessageInput);

      if (sends.length === 1) {
        const response = await route.fetch();
        const body = await response.text();

        accepted.resolve();
        await release.promise;
        await route.fulfill({
          status: response.status,
          headers: { "content-type": "application/json" },
          body,
        });
        delivered.resolve();

        return;
      }

      if (sends.length === 2) {
        await route.fetch();
        await route.abort();

        return;
      }

      await route.continue();
    });

    await inRail(`a[href="${alphaPath}"]`).click();
    await expect(composer()).toBeVisible();
    await composer().fill("Old draft");
    await screen.getByRole("button", { name: "Send message", exact: true }).click();
    await accepted.promise;

    await inRail(`a[href="${betaPath}"]`).click();
    await expect(browser).toHaveURL(betaPath);
    await inRail(`a[href="${alphaPath}"]`).click();
    await expect(browser).toHaveURL(alphaPath);
    await expect(composer()).toHaveValue("");

    // The newer draft also fails; its retry identity must survive the older success.
    await composer().fill(newDraft);
    await screen.getByRole("button", { name: "Send message", exact: true }).click();
    await expect(screen.getByText("Could not complete this action", { exact: true })).toBeVisible();
    await expect(composer()).toHaveValue(newDraft);
    release.resolve();
    await delivered.promise;
    await browser.evaluate(
      () =>
        new Promise<void>((resolve) => {
          requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
        }),
    );
    await expect(composer()).toHaveValue(newDraft);
    await screen.getByRole("button", { name: "Send message", exact: true }).click();
    await expect.poll(() => sends.length).toBe(3);
    expect(sends[2]?.id).toBe(sends[1]?.id);
    expect(sends[2]?.id).not.toBe(sends[0]?.id);
    await expect(composer()).toHaveValue("");
  } finally {
    release.resolve();
    await browser.unroute(pattern);
  }
});

test("a late success keeps a newer failed draft's attachment and retry identity", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const client = createFauxClient(await browser.url());
  const bot = await seedBot(client, "Rail late success");
  const alpha = await seedSession(client, bot.id, "Late success alpha");
  const beta = await seedSession(client, bot.id, "Late success beta");
  const main = `/b/${bot.id}`;
  const alphaPath = `/b/${bot.id}/s/${alpha.id}`;
  const betaPath = `/b/${bot.id}/s/${beta.id}`;
  const firstMessage = "First message with the attached note";
  const nextMessage = "New draft keeping the attached note";
  const pattern = `**/api/bots/${bot.id}/sessions/${alpha.id}/messages`;
  const accepts = Promise.withResolvers<void>();
  const release = Promise.withResolvers<void>();
  const delivered = Promise.withResolvers<void>();
  const sends: MessageInput[] = [];

  try {
    await app.open(main);
    await browser.locator(railSelector).getByRole("combobox").selectOption({ value: bot.id });
    const inRail = (selector: string) => browser.locator(`${railSelector} ${selector}`);
    const composer = () => screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });

    await browser.route(pattern, async (route) => {
      if (route.request.method !== "POST") {
        await route.continue();

        return;
      }

      // SAFETY: the composer sends MessageInput JSON to this intercepted route.
      sends.push(JSON.parse(route.request.postData ?? "{}") as MessageInput);

      if (sends.length === 1) {
        const response = await route.fetch();
        const body = await response.text();

        accepts.resolve();
        await release.promise;
        await route.fulfill({
          status: response.status,
          headers: { "content-type": "application/json" },
          body,
        });
        delivered.resolve();

        return;
      }

      if (sends.length === 2) {
        await route.fetch();
        await route.abort();

        return;
      }

      await route.continue();
    });

    await inRail(`a[href="${alphaPath}"]`).click();
    await expect(composer()).toBeVisible();
    await browser
      .locator('form input[type="file"]')
      .last()
      .setInputFiles({
        name: "late-note.txt",
        mimeType: "text/plain",
        buffer: Buffer.from("late success attachment"),
      });
    const attachment = screen.getByRole("button", { name: "Remove late-note.txt", exact: true });
    await expect(attachment).toBeVisible();
    await expect(screen.getByText("Uploading…", { exact: true })).toHaveCount(0);
    await composer().fill(firstMessage);
    await screen.getByRole("button", { name: "Send message", exact: true }).click();
    await accepts.promise;

    await inRail(`a[href="${betaPath}"]`).click();
    await expect(browser).toHaveURL(betaPath);
    await inRail(`a[href="${alphaPath}"]`).click();
    await expect(browser).toHaveURL(alphaPath);
    await expect(composer()).toHaveValue("");
    await expect(attachment).toBeVisible();

    await composer().fill(nextMessage);
    await screen.getByRole("button", { name: "Send message", exact: true }).click();
    await expect.poll(() => sends.length).toBe(2);
    await expect(screen.getByText("Could not complete this action", { exact: true })).toBeVisible();
    await expect(composer()).toHaveValue(nextMessage);
    await expect(attachment).toBeVisible();

    release.resolve();
    await delivered.promise;
    await browser.evaluate(
      () =>
        new Promise<void>((resolve) => {
          requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
        }),
    );
    const attached = await attachment.isVisible();

    await screen.getByRole("button", { name: "Send message", exact: true }).click();
    await expect.poll(() => sends.length).toBe(3);
    expect({
      attached,
      id: sends[2]?.id,
      attachments: sends[2]?.attachments,
    }).toEqual({
      attached: true,
      id: sends[1]?.id,
      attachments: sends[1]?.attachments,
    });
    expect(sends[1]?.id).not.toBe(sends[0]?.id);
    await expect(composer()).toHaveValue("");
    await expect(attachment).toHaveCount(0);
    await expect
      .poll(async () => {
        const { data } = await getSessionHistory({
          client,
          path: { botId: bot.id, sessionId: alpha.id },
          query: { before: Number.MAX_SAFE_INTEGER },
          throwOnError: true,
        });

        return data.items.filter((item) => item.kind === "user" && item.text === nextMessage).length;
      })
      .toBe(1);
  } finally {
    release.resolve();
    await browser.unroute(pattern);
  }
});

test("a late failure does not restore old text over a newer successful send", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const client = createFauxClient(await browser.url());
  const bot = await seedBot(client, "Rail late failure");
  const alpha = await seedSession(client, bot.id, "Late failure alpha");
  const beta = await seedSession(client, bot.id, "Late failure beta");
  const main = `/b/${bot.id}`;
  const alphaPath = `/b/${bot.id}/s/${alpha.id}`;
  const betaPath = `/b/${bot.id}/s/${beta.id}`;
  const firstMessage = "Old draft from the first send";
  const nextMessage = "Fresh message that succeeds";
  const pattern = `**/api/bots/${bot.id}/sessions/${alpha.id}/messages`;
  const release = Promise.withResolvers<void>();
  const aborted = Promise.withResolvers<void>();
  const sends: MessageInput[] = [];

  try {
    await app.open(main);
    await browser.locator(railSelector).getByRole("combobox").selectOption({ value: bot.id });
    const inRail = (selector: string) => browser.locator(`${railSelector} ${selector}`);
    const composer = () => screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });

    await browser.route(pattern, async (route) => {
      if (route.request.method !== "POST") {
        await route.continue();

        return;
      }

      // SAFETY: the composer sends MessageInput JSON to this intercepted route.
      sends.push(JSON.parse(route.request.postData ?? "{}") as MessageInput);

      if (sends.length === 1) {
        await release.promise;
        await route.abort();
        aborted.resolve();

        return;
      }

      await route.continue();
    });

    await inRail(`a[href="${alphaPath}"]`).click();
    await expect(composer()).toBeVisible();
    await composer().fill(firstMessage);
    await screen.getByRole("button", { name: "Send message", exact: true }).click();
    await expect.poll(() => sends.length).toBe(1);
    await expect(composer()).toHaveValue("");

    await inRail(`a[href="${betaPath}"]`).click();
    await expect(browser).toHaveURL(betaPath);
    await inRail(`a[href="${alphaPath}"]`).click();
    await expect(browser).toHaveURL(alphaPath);
    await expect(composer()).toHaveValue("");

    await composer().fill(nextMessage);
    await screen.getByRole("button", { name: "Send message", exact: true }).click();
    await expect.poll(() => sends.length).toBe(2);
    await expect
      .poll(async () => {
        const { data } = await getSessionHistory({
          client,
          path: { botId: bot.id, sessionId: alpha.id },
          query: { before: Number.MAX_SAFE_INTEGER },
          throwOnError: true,
        });

        return data.items.filter((item) => item.kind === "assistant" && item.text.includes(nextMessage))
          .length;
      })
      .toBe(1);
    await expect(composer()).toHaveValue("");

    release.resolve();
    await aborted.promise;
    await browser.evaluate(
      () =>
        new Promise<void>((resolve) => {
          requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
        }),
    );
    await expect(composer()).toHaveValue("");
  } finally {
    release.resolve();
    await browser.unroute(pattern);
  }
});

test("Work keeps both Bots visible across navigation and excludes Main", async ({ app, browser }) => {
  await browser.setViewport({ width: 1360, height: 940 });
  await app.open("/");
  const client = createFauxClient(await browser.url());
  const a = await seedBot(client, "Planner");
  const b = await seedBot(client, "Coder");
  const tag = randomUUID().slice(0, 8);
  const first = await seedSession(client, a.id, "Plan work " + tag);
  const second = await seedSession(client, b.id, "Implement work " + tag);
  await app.open(`/b/${a.id}`);
  await browser.locator(railSelector).getByRole("button", "Search Board").click();
  await browser.locator(railSelector).getByRole("searchbox").fill(tag);
  const link = (bot: string, id: number) => browser.locator(`${railSelector} a[href="/b/${bot}/s/${id}"]`);
  await expect(link(a.id, first.id)).toBeVisible();
  await expect(link(b.id, second.id)).toBeVisible();
  const rail = browser.locator(railSelector);
  const filter = rail.getByRole("combobox");
  await filter.selectOption({ value: b.id });
  await expect(link(a.id, first.id)).toHaveCount(0);
  await rail.getByRole("button", /^Mark this page as read/).click();
  await expect(link(b.id, second.id)).not.toHaveAttribute("aria-label", /Unread/);
  await filter.selectOption({ value: "" });
  await expect(link(a.id, first.id)).toHaveAttribute("aria-label", /Unread/);
  await rail.getByRole("button", "Pin Implement work " + tag).click();
  await browser.keyboard.press("Meta+Alt+1");
  await expect(browser).toHaveURL(`/b/${b.id}/s/${second.id}`);
  await rail.getByRole("button", "Unpin Implement work " + tag).click();
  await expect(browser).toHaveURL(`/b/${b.id}/s/${second.id}`);
  await link(a.id, first.id).click();
  await expect(browser).toHaveURL(`/b/${a.id}/s/${first.id}`);
  await rail.getByRole("searchbox").fill("");
  await expect(rail.getByRole("combobox")).toHaveValue("");
  await expect(
    browser.locator(`${railSelector} a[href="/b/${a.id}"], ${railSelector} a[href="/b/${b.id}"]`),
  ).toHaveCount(1);
});

test("Board shows one Task after delivery stops and after completion", async ({ app, browser }) => {
  await browser.setViewport({ width: 1360, height: 940 });
  await app.open("/");
  const client = createFauxClient(await browser.url());
  const bot = await seedBot(client, "Delivery");

  const { data: task } = await createTask({
    client,
    body: { title: "Check delivery", assigneeBotId: bot.id, status: "in_progress" },
    throwOnError: true,
  });

  const path = { taskKey: task.key };

  async function checkDelivery() {
    await app.open(`/b/${bot.id}`);
    const rail = browser.locator(railSelector);
    await rail.getByRole("combobox").selectOption({ value: bot.id });
    await rail.getByRole("button", "Search Board").click();
    await rail.getByRole("searchbox").fill(task.key);
    await expect(browser.locator(`${railSelector} [data-rail-key="${task.key}"]`)).toHaveCount(1);
    await expect(browser.locator(`${railSelector} [data-rail-key^="T-"]`)).toHaveCount(1);
    await expect(rail.getByRole("link", { name: new RegExp(`^Open task ${task.key}:`) })).toHaveAttribute(
      "href",
      `/board/${task.key}`,
    );
    const taskToggle = browser.locator(`${railSelector} [data-rail-key="${task.key}"]`);

    if ((await taskToggle.getAttribute("aria-expanded")) !== "true") await taskToggle.click();
    await expect(browser).toHaveURL(`/b/${bot.id}`);
    await expect(inRail(`a[href="/b/${bot.id}/s/${task.responsibleSessionId}"]`)).toBeVisible();
  }

  const inRail = (selector: string) => browser.locator(`${railSelector} ${selector}`);

  await checkDelivery();
  await updateTask({ client, path, body: { deliveryAction: "stop" }, throwOnError: true });
  await checkDelivery();
  await updateTask({ client, path, body: { status: "in_progress" }, throwOnError: true });
  await updateTask({ client, path, body: { status: "done" }, throwOnError: true });
  await checkDelivery();
});

test("phone Chat opens Board from More without duplicate controls and standalone Board shows Sessions and Tasks", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const client = createFauxClient(await browser.url());
  const bot = await seedBot(client, "Mobile Board");
  const standalone = await seedSession(client, bot.id, "Standalone mobile session");

  await setSessionSettings({
    client,
    path: { botId: bot.id, sessionId: standalone.id },
    body: { provider: "faux", modelId: "spawn" },
    throwOnError: true,
  });

  const childTitle = "Mobile child session";

  await sendMessage({
    client,
    path: { botId: bot.id, sessionId: standalone.id },
    body: {
      id: randomUUID(),
      text: JSON.stringify({
        title: childTitle,
        message: "Child ready",
        provider: "faux",
        modelId: "echo",
      }),
    },
    throwOnError: true,
  });

  let childId: number | undefined;

  await expect
    .poll(
      async () => {
        const { data } = await listSessions({ client, path: { botId: bot.id }, throwOnError: true });
        childId = data.sessions.find((row) => row.parentId === standalone.id && row.title === childTitle)?.id;

        return childId ?? 0;
      },
      { timeout: 15_000 },
    )
    .toBeGreaterThan(0);

  const { data: task } = await createTask({
    client,
    body: { title: "Mobile board task " + randomUUID().slice(0, 6), assigneeBotId: bot.id, status: "ready" },
    throwOnError: true,
  });

  try {
    // Assert no duplicate Board / PanelRight controls across desktop, narrow, and phone viewports,
    // and verify the Board menu item exposes accessible open/closed state.
    /* eslint-disable no-await-in-loop -- check each viewport sequentially */
    for (const [viewport, expectedExpanded] of [
      [{ width: 1280, height: 800 }, "true"],
      [{ width: 800, height: 900 }, "false"],
      [{ width: 390, height: 844 }, "false"],
    ] as const) {
      await browser.setViewport(viewport);
      await app.open(`/b/${bot.id}`);
      await expect(screen.getByRole("button", "More", { exact: true })).toHaveCount(1);
      await expect(screen.getByRole("button", { name: "Collapse Board", exact: true })).toHaveCount(0);
      await expect(screen.getByRole("button", { name: "Expand Board", exact: true })).toHaveCount(0);
      await expect(screen.getByRole("button", { name: /^Board(?: |$)/ })).toHaveCount(0);
      await screen.getByRole("button", "More", { exact: true }).click();
      const boardItem = screen.getByRole("menuitem", { name: /^Board(?: |$)/ });
      await expect(boardItem).toHaveCount(1);
      await expect(boardItem).toHaveAttribute("aria-expanded", expectedExpanded);
      await expect(screen.getByRole("menuitem", { name: /^Sessions$/ })).toHaveCount(0);
      await browser.keyboard.press("Escape");
    }
    /* eslint-enable no-await-in-loop */

    // Phone Chat preserves draft, restores focus to More on close, and navigates to Sessions.
    await browser.setViewport({ width: 390, height: 844 });
    await app.open(`/b/${bot.id}`);
    const composer = screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });
    await composer.fill("Keep phone draft intact");

    await screen.getByRole("button", "More", { exact: true }).click();
    await screen.getByRole("menuitem", { name: /^Board(?: |$)/ }).click();
    const drawer = screen.getByRole("dialog", "Board");
    await expect(drawer).toBeVisible();
    expect(
      await browser.evaluate(() => document.documentElement.scrollWidth - window.innerWidth),
    ).toBeLessThanOrEqual(0);

    await drawer.getByRole("combobox", "Filter Board by Bot").selectOption({ value: bot.id });
    await expect(drawer.getByRole("link", new RegExp("Standalone mobile session"))).toBeVisible();
    await expect(drawer.getByRole("link", new RegExp(task.title))).toBeVisible();

    await drawer.getByRole("button", "Close Board", { exact: true }).click();
    await expect(drawer).toBeHidden();
    await expect(screen.getByRole("button", "More", { exact: true })).toBeFocused();
    await expect(composer).toHaveValue("Keep phone draft intact");

    // Reopen Board sheet after close and navigate to the standalone Session.
    await screen.getByRole("button", "More", { exact: true }).click();
    await screen.getByRole("menuitem", { name: /^Board(?: |$)/ }).click();
    await expect(drawer).toBeVisible();
    await drawer.getByRole("link", new RegExp("Standalone mobile session")).click();
    await expect(browser).toHaveURL(`/b/${bot.id}/s/${standalone.id}`);
    await expect(drawer).toBeHidden();

    // Standalone /board page shows both Tasks and standalone Sessions (with expandable children)
    // and does not nest another Board trigger.
    await app.open(`/board?bot=${bot.id}`);
    await expect(screen.getByRole("button", "More", { exact: true })).toHaveCount(0);
    await expect(screen.getByRole("button", { name: /^Board(?: |$)/ })).toHaveCount(0);
    await expect(
      screen.getByRole("region", "Up Next", { exact: true }).getByRole("link", new RegExp(task.title)),
    ).toBeVisible();
    const sessionsRegion = screen.getByRole("region", "Sessions", { exact: true });
    await expect(sessionsRegion.getByRole("link", new RegExp("Standalone mobile session"))).toBeVisible();

    const expandChildren = sessionsRegion.getByRole("button", {
      name: /Standalone mobile session, 1 child session/,
    });

    await expandChildren.click();
    const childLink = sessionsRegion.getByRole("link", new RegExp(childTitle));
    await expect(childLink).toBeVisible();
    expect(
      await browser.evaluate(() => document.documentElement.scrollWidth - window.innerWidth),
    ).toBeLessThanOrEqual(0);
    await childLink.click();
    await expect(browser).toHaveURL(`/b/${bot.id}/s/${childId}`);

    // Regression: when 5 newer Tasks fill mixed Recent on /board, Sessions still exposes
    // Show more (without a misleading mixed count) so older standalone Sessions remain reachable.
    const fillerTasks: string[] = [];

    try {
      /* eslint-disable no-await-in-loop -- create newer tasks after standalone session */
      for (let index = 1; index <= 5; index += 1) {
        const { data: extraTask } = await createTask({
          client,
          body: { title: `Newer filler task ${index}`, assigneeBotId: bot.id, status: "ready" },
          throwOnError: true,
        });

        fillerTasks.push(extraTask.key);
      }
      /* eslint-enable no-await-in-loop */

      await app.open(`/board?bot=${bot.id}`);
      const filledSessions = screen.getByRole("region", "Sessions", { exact: true });
      const showMore = filledSessions.getByRole("button", { name: "Show more", exact: true });
      await expect(showMore).toBeVisible();
      await showMore.click();
      await expect(filledSessions.getByRole("link", new RegExp("Standalone mobile session"))).toBeVisible();
    } finally {
      await Promise.all(
        fillerTasks.map((key) =>
          updateTask({ client, path: { taskKey: key }, body: { status: "cancelled" } }),
        ),
      );
    }
  } finally {
    await updateTask({ client, path: { taskKey: task.key }, body: { status: "cancelled" } });
  }
});

test("phone standalone Board preserves Show more range, scroll position, and search query across browser back", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/");
  const client = createFauxClient(await browser.url());
  const bot = await seedBot(client, "Board Back");
  const tag = randomUUID().slice(0, 6);
  const olderTitle = `Older standalone ${tag}`;
  const olderSession = await seedSession(client, bot.id, olderTitle);
  const createdTasks: string[] = [];

  try {
    /* eslint-disable no-await-in-loop -- create newer tasks after the standalone session */
    for (let index = 1; index <= 8; index += 1) {
      const { data: task } = await createTask({
        client,
        body: { title: `Back filler task ${index} ${tag}`, assigneeBotId: bot.id, status: "ready" },
        throwOnError: true,
      });

      createdTasks.push(task.key);
    }
    /* eslint-enable no-await-in-loop */

    await app.open(`/board?bot=${bot.id}`);
    const botSelect = screen.getByRole("combobox", "Filter Board by Bot", { exact: true });
    await expect(botSelect).toHaveValue(bot.id);

    const sessionsRegion = screen.getByRole("region", "Sessions", { exact: true });
    const showMore = sessionsRegion.getByRole("button", { name: "Show more", exact: true });
    const olderLink = sessionsRegion.getByRole("link", new RegExp(olderTitle));

    await expect(showMore).toBeVisible();
    await expect(olderLink).toHaveCount(0);

    await showMore.click();
    await expect(olderLink).toBeVisible();
    await expect(sessionsRegion.getByRole("button", { name: "Show less", exact: true })).toBeVisible();

    const olderHref = `/b/${bot.id}/s/${olderSession.id}`;

    // Scroll the Board pane to bring the older standalone session into view, then record metrics.
    const before = await browser.evaluate((href) => {
      const scroller = document.querySelector<HTMLElement>(".dex-main-pane .overflow-y-auto");
      const link = document.querySelector<HTMLElement>(`section[aria-label="Sessions"] a[href="${href}"]`);

      if (!scroller || !link) return null;

      link.scrollIntoView({ block: "center" });
      const scrollerRect = scroller.getBoundingClientRect();
      const linkRect = link.getBoundingClientRect();

      return {
        scrollTop: scroller.scrollTop,
        scrollHeight: scroller.scrollHeight,
        clientHeight: scroller.clientHeight,
        rowTop: linkRect.top,
        rowBottom: linkRect.bottom,
        viewportTop: scrollerRect.top,
        viewportBottom: scrollerRect.bottom,
      };
    }, olderHref);

    expect(before).not.toBeNull();
    expect(before!.scrollTop).toBeGreaterThan(0);
    expect(before!.rowTop).toBeGreaterThanOrEqual(before!.viewportTop - 1);
    expect(before!.rowBottom).toBeLessThanOrEqual(before!.viewportBottom + 1);

    // Open the standalone session and navigate back using real browser history.
    await olderLink.click();
    await expect(browser).toHaveURL(olderHref);

    await browser.evaluate(() => history.back());
    await expect(browser).toHaveURL(`/board?bot=${bot.id}`);
    await expect(botSelect).toHaveValue(bot.id);

    // Loaded range must be preserved without clicking Show more again.
    await expect(sessionsRegion.getByRole("button", { name: "Show less", exact: true })).toBeVisible();
    await expect(olderLink).toBeVisible();

    // Real scroll position and row visibility must be restored without manual scrolling.
    const after = await browser.evaluate((href) => {
      const scroller = document.querySelector<HTMLElement>(".dex-main-pane .overflow-y-auto");
      const link = document.querySelector<HTMLElement>(`section[aria-label="Sessions"] a[href="${href}"]`);

      if (!scroller || !link) return null;

      const scrollerRect = scroller.getBoundingClientRect();
      const linkRect = link.getBoundingClientRect();

      return {
        scrollTop: scroller.scrollTop,
        rowTop: linkRect.top,
        rowBottom: linkRect.bottom,
        viewportTop: scrollerRect.top,
        viewportBottom: scrollerRect.bottom,
      };
    }, olderHref);

    expect(after).not.toBeNull();
    expect(after!.scrollTop).toBeGreaterThan(0);
    expect(Math.abs(after!.scrollTop - before!.scrollTop)).toBeLessThanOrEqual(24);
    expect(after!.rowTop).toBeGreaterThanOrEqual(after!.viewportTop - 1);
    expect(after!.rowBottom).toBeLessThanOrEqual(after!.viewportBottom + 1);

    // Returning with an active search query preserves both bot and search query.
    const searchInput = screen.getByRole("searchbox", "Search tasks and sessions", { exact: true });
    await searchInput.fill(olderTitle);
    await expect(browser).toHaveURL(new RegExp(`/board\\?.*bot=${bot.id}.*q=`));
    await expect(olderLink).toBeVisible();
    await expect(screen.getByRole("region", "Up Next", { exact: true })).toHaveCount(0);

    await olderLink.click();
    await expect(browser).toHaveURL(olderHref);

    await browser.evaluate(() => history.back());
    await expect(browser).toHaveURL(new RegExp(`/board\\?.*bot=${bot.id}.*q=`));
    await expect(botSelect).toHaveValue(bot.id);
    await expect(searchInput).toHaveValue(olderTitle);
    await expect(olderLink).toBeVisible();
    await expect(screen.getByRole("region", "Up Next", { exact: true })).toHaveCount(0);
  } finally {
    await Promise.all(
      createdTasks.map((key) =>
        updateTask({ client, path: { taskKey: key }, body: { status: "cancelled" } }),
      ),
    );
  }
});
