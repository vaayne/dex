import { randomUUID } from "node:crypto";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import { sessionRailWidth } from "../src/lib/session-rail";
import {
  createBot,
  createBotSession,
  getBoardAttention,
  listSessions,
  sendMessage,
  setSessionSettings,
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
    const body = document.querySelector<HTMLElement>(".dex-pane-body")!;
    const sidebar = document.getElementById("desktop-sidebar")!;
    const railBox = railElement.getBoundingClientRect();
    const paneBox = pane.getBoundingClientRect();
    const bodyBox = body.getBoundingClientRect();
    const sidebarBox = sidebar.getBoundingClientRect();

    return {
      railWidth: railBox.width,
      railLeft: railBox.left,
      railRight: railBox.right,
      paneLeft: paneBox.left,
      paneRight: paneBox.right,
      sidebarRight: sidebarBox.right,
      bodyWidth: bodyBox.width,
      bodyLeft: bodyBox.left,
      bodyRight: bodyBox.right,
      titleCount: document.querySelectorAll("#page-title").length,
      titleInButton: Boolean(document.getElementById("page-title")?.closest("button")),
      title: document.getElementById("page-title")?.textContent,
      searchFocused: document.activeElement?.getAttribute("aria-label") === "Search sessions in this Bot",
      overflow: document.documentElement.scrollWidth - window.innerWidth,
    };
  }, railSelector);

  expect(geometry.railWidth).toBe(272);
  expect(geometry.railLeft).toBeGreaterThanOrEqual(geometry.paneLeft);
  expect(geometry.railRight).toBeLessThanOrEqual(geometry.paneRight + 1);
  expect(geometry.railLeft).toBeGreaterThanOrEqual(geometry.bodyRight - 1);
  expect(geometry.bodyLeft).toBeGreaterThanOrEqual(geometry.sidebarRight);
  expect(geometry.bodyWidth).toBeGreaterThanOrEqual(512);
  expect(geometry.titleCount).toBe(1);
  expect(geometry.titleInButton).toBe(false);
  expect(geometry.title).toBe("Main chat");
  expect(geometry.searchFocused).toBe(false);
  expect(geometry.overflow).toBeLessThanOrEqual(0);

  await expect(rail.getByRole("link", { name: "Main chat", exact: true })).toHaveAttribute(
    "aria-current",
    "page",
  );
  await expect(rail.getByRole("button", { name: "New session", exact: true })).toHaveAttribute(
    "data-emphasis",
    "secondary",
  );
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
  await expect(browser.locator("#page-title")).toHaveText("Rail alpha");
  await expect(screen.getByRole("textbox", `Message ${bot.name}`, { exact: true })).toBeFocused();
  await expect(rail.getByRole("searchbox", "Search sessions in this Bot")).not.toBeFocused();

  // The rail returns to Main.
  await rail.getByRole("link", { name: "Return to Main chat", exact: true }).click();
  await expect(browser).toHaveURL(main);
  await expect(rail.getByRole("link", { name: "Main chat", exact: true })).toHaveAttribute(
    "aria-current",
    "page",
  );

  // New creates a Session and stays inside the rail.
  await rail.getByRole("button", { name: "New session", exact: true }).click();
  await expect(browser).toHaveURL(new RegExp(`/b/${bot.id}/s/\\d+$`));
  await expect(rail).toBeVisible();
  await expect(browser.locator("#page-title")).toHaveText("New session");

  // Collapse releases the full column and stays collapsed after reload.
  const widthBefore = (await browser.locator(".dex-pane-body").boundingBox())!.width;
  const collapse = screen.getByRole("button", { name: "Collapse session rail", exact: true });

  await expect(collapse).toHaveAttribute("aria-expanded", "true");
  await collapse.click();
  await expect(rail).toBeHidden();
  await expect
    .poll(async () => (await browser.locator(".dex-pane-body").boundingBox())?.width ?? 0)
    .toBeGreaterThanOrEqual(widthBefore + 270);
  await expect(screen.getByRole("button", { name: "Expand session rail", exact: true })).toHaveAttribute(
    "aria-expanded",
    "false",
  );
  await expect(browser.locator("#page-title")).toBeVisible();
  await expect
    .poll(() => browser.evaluate(() => localStorage.getItem("dex-chat-session-rail")))
    .toBe("collapsed");
  const currentPath = new URL(await browser.url()).pathname;

  await browser.reload();
  await expect(browser).toHaveURL(currentPath);
  await expect(rail).toBeHidden();
  await expect(screen.getByRole("button", { name: "Expand session rail", exact: true })).toBeVisible();
  await screen.getByRole("button", { name: "Expand session rail", exact: true }).click();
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

  // Narrow desktop keeps the original title trigger and opens the dialog; resizing brings the rail back.
  await browser.setViewport({ width: 1024, height: 800 });
  await browser.evaluate(() => {
    localStorage.setItem("dex-sidebar", "open");
    localStorage.setItem("dex-sidebar-width", "260");
  });
  await app.open(main);
  await expect(rail).toBeHidden();

  const narrowTrigger = screen.getByRole("button", {
    name: new RegExp(`^Switch session: ${bot.name}, Main chat$`),
  });

  await expect(narrowTrigger).toBeVisible();
  await narrowTrigger.click();
  const dialog = screen.getByRole("dialog", "Search bots and sessions");

  await expect(dialog).toBeVisible();
  await browser.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  await expect(narrowTrigger).toBeFocused();

  await browser.setViewport({ width: 1280, height: 800 });
  await expect(rail).toBeVisible();
  await expect(screen.getByRole("button", { name: /^Switch session:/ })).toHaveCount(0);

  // Phones keep the original two-line trigger and sheet, without a rail.
  await browser.setViewport({ width: 390, height: 844 });
  await app.open(`/b/${bot.id}/s/${beta.id}`);
  await expect(rail).toBeHidden();

  const phoneTrigger = screen.getByRole("button", {
    name: new RegExp(`^Switch session: ${bot.name}, Rail beta$`),
  });

  await expect(phoneTrigger).toBeVisible();
  await phoneTrigger.click();
  await expect(screen.getByRole("dialog", "Search bots and sessions")).toBeVisible();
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
  await screen.getByRole("button", { name: "More", exact: true }).click();
  await screen.getByRole("menuitem", { name: "Remote desktop: Local", exact: true }).click();
  const desktop = browser.locator('aside[aria-label="Remote desktop of Local"]');

  await expect(desktop).toBeVisible();
  await expect(rail).toBeHidden();
  await expect(screen.getByRole("button", { name: "Collapse session rail", exact: true })).toHaveCount(0);
  await expect(browser.locator("#page-title")).toHaveText("Main chat");
  await screen.getByRole("button", { name: "Close desktop", exact: true }).click();
  await expect(desktop).toHaveCount(0);
  await expect(rail).toBeVisible();
  await expect.poll(async () => (await rail.boundingBox())?.width ?? 0).toBe(sessionRailWidth);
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
    const search = rail.getByRole("searchbox", "Search sessions in this Bot");
    const composer = () => screen.getByRole("textbox", `Message ${bot.name}`, { exact: true });
    const alphaLink = inRail(`a[href="/b/${bot.id}/s/${alpha.id}"]`);
    const betaLink = inRail(`a[href="/b/${bot.id}/s/${beta.id}"]`);
    const unreadLink = inRail(`a[href="/b/${bot.id}/s/${unread.id}"]`);
    const runningLink = inRail(`a[href="/b/${bot.id}/s/${running.id}"]`);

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
    await rail.getByRole("link", { name: "Return to Main chat", exact: true }).click();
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

    // Opening the running Session shows Stop. Rail search Escape must not stop the run.
    await runningLink.click();
    await expect(browser).toHaveURL(`/b/${bot.id}/s/${running.id}`);
    const stop = screen.getByRole("button", { name: "Stop run", exact: true });

    await expect(stop).toBeEnabled({ timeout: 15_000 });
    await search.click();
    await search.fill("Rail work");
    await search.press("Escape");
    await expect(search).toHaveValue("");
    await expect(stop).toBeEnabled();
    await expect(screen.getByText(/^Stop requested\./)).toHaveCount(0);
    await search.press("Escape");
    await expect(search).not.toBeFocused();
    await expect(stop).toBeEnabled();

    // Background run continues after switching back to the drafts.
    await rail.getByRole("link", { name: "Return to Main chat", exact: true }).click();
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

test("the rail scrolls a long list, keeps filter and scroll position, and uses search keyboard state", async ({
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

  for (let index = 0; index < 20; index++) {
    const title = `${prefix} ${index}`;
    // eslint-disable-next-line no-await-in-loop -- each Session must be non-empty before the next create
    const session = await seedSession(client, bot.id, title);

    seeded.push({ id: session.id, title });
  }

  await app.open(`/b/${bot.id}`);
  const rail = browser.locator(railSelector);
  const inRail = (selector: string) => browser.locator(`${railSelector} ${selector}`);
  const search = rail.getByRole("searchbox", "Search sessions in this Bot");
  const scrollerSelector = `${railSelector} [aria-label="Session list"]`;

  const scrollerState = () =>
    browser.evaluate((selector) => {
      const el = document.querySelector<HTMLElement>(selector);

      return el ? { top: el.scrollTop, scrollHeight: el.scrollHeight, clientHeight: el.clientHeight } : null;
    }, scrollerSelector);

  await expect(rail).toBeVisible();
  await expect(inRail('nav[aria-label="Sessions"] a[href*="/s/"]')).toHaveCount(20);
  await expect(search).not.toBeFocused();
  await expect(screen.getByRole("textbox", `Message ${bot.name}`, { exact: true })).toBeFocused();

  // Settle unread state so every row keeps the quiet single-line height.
  const markAll = rail.getByRole("button", /^Mark all read/);

  if ((await markAll.count()) > 0) {
    await markAll.click();
    await expect(markAll).toHaveCount(0, { timeout: 15_000 });
  }

  const dimensions = await scrollerState();

  expect(dimensions).not.toBeNull();
  expect(dimensions!.scrollHeight).toBeGreaterThan(dimensions!.clientHeight);

  // Scroll to the end, open a row, and keep the rail's scroll and filter position.
  await browser.evaluate((selector) => {
    const el = document.querySelector<HTMLElement>(selector);

    if (el) el.scrollTop = el.scrollHeight;
  }, scrollerSelector);
  const before = (await scrollerState())!.top;
  const lastRow = inRail('nav[aria-label="Sessions"] a[href*="/s/"]').last();
  const targetHref = (await lastRow.getAttribute("href"))!;

  await lastRow.click();
  await expect(browser).toHaveURL(targetHref);
  await expect(rail).toBeVisible();
  await expect.poll(async () => Math.abs((await scrollerState())!.top - before)).toBeLessThanOrEqual(2);

  // Search filters in place; keyboard highlight appears on arrow keys and clears on blur.
  const match = seeded[7]!;
  const other = seeded[8]!;

  await search.fill(match.title);
  await expect(rail.getByRole("link", { name: new RegExp(match.title) })).toBeVisible();
  await expect(inRail(`a[href="/b/${bot.id}/s/${other.id}"]`)).toHaveCount(0);
  await search.press("ArrowDown");
  const highlighted = inRail('[data-rail-highlighted="true"]');

  await expect(highlighted).toHaveCount(1);
  await expect(highlighted).toHaveAttribute("data-rail-key", `${bot.id}:${match.id}`);
  await expect(search).toHaveAttribute("aria-activedescendant", `session-rail-option-${bot.id}-${match.id}`);
  await browser.keyboard.press("Tab");
  await expect(search).not.toBeFocused();
  await expect(inRail('[data-rail-highlighted="true"]')).toHaveCount(0);

  // The filtered click preserves the query and switches without closing the rail.
  await inRail(`a[href="/b/${bot.id}/s/${match.id}"]`).click();
  await expect(browser).toHaveURL(`/b/${bot.id}/s/${match.id}`);
  await expect(search).toHaveValue(match.title);
  await expect(rail).toBeVisible();
  await expect(inRail('nav[aria-label="Sessions"] a[href*="/s/"]')).toHaveCount(1);

  // Clear restores the list; Enter on a filtered match opens it.
  await search.click();
  await rail.getByRole("button", { name: "Clear session search", exact: true }).click();
  await expect(search).toHaveValue("");
  await expect(search).toBeFocused();
  await expect(inRail('nav[aria-label="Sessions"] a[href*="/s/"]')).toHaveCount(20);

  await search.fill(seeded[3]!.title);
  await search.press("Enter");
  await expect(browser).toHaveURL(`/b/${bot.id}/s/${seeded[3]!.id}`);
  await expect(rail).toBeVisible();
});
