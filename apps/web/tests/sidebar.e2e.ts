import { randomUUID } from "node:crypto";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import {
  createBot,
  createBotSession,
  getBoardAttention,
  getSessionHistory,
  listSessions,
  markSessionSeen,
  sendMessage,
  setSessionSettings,
} from "../src/api/generated/sdk.gen";

const separatorSelector = '[aria-label="Resize sidebar"]';

test("narrow Chat opens the shared sidebar from the keyboard", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/b/default");
  const show = screen.getByRole("button", /^Show sidebar/);
  await expect(show).toBeVisible();
  await browser.keyboard.press("Meta+b");
  const drawer = screen.getByRole("dialog", "Navigation");
  await expect(drawer.getByRole("navigation", "Projects")).toBeVisible();
  await drawer.getByRole("button", "Search workspace").click();
  await expect(screen.getByRole("dialog", "Search workspace")).toBeVisible();
  await browser.keyboard.press("Escape");
  await expect(show).toBeFocused();
  await browser.keyboard.press("Enter");
  await drawer
    .getByRole("navigation", "Bots")
    .getByRole("link", /^Dex(?:,|$)/)
    .click();
  await expect(drawer).toHaveCount(0);
  await expect(browser).toHaveURL("/b/default");
});

test("phone Chat keeps minimal More menu for Board, Settings, and Artifacts", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/b/default");
  await expect(screen.getByRole("button", /^Board(?: |$)/)).toHaveCount(0);
  const more = screen.getByRole("button", "More", { exact: true });
  await more.click();
  await screen.getByRole("menuitem", /^Board(?: |$)/).click();
  const drawer = screen.getByRole("dialog", "Board");
  await drawer.getByRole("button", "New task or session").click();
  await screen.getByRole("button", /^New session · /).click();
  await expect(browser).toHaveURL(/\/b\/default\/s\/\d+$/);
  const session = await browser.url();
  await more.click();
  await screen.getByRole("menuitem", "Artifacts").click();
  await expect(browser).toHaveURL(/\/artifacts\?bot=default$/);
  await browser.evaluate(() => history.back());
  await expect(browser).toHaveURL(session);
  await more.click();
  await screen.getByRole("menuitem", "Bot settings").click();
  await expect(browser).toHaveURL("/b/default/bot");
  await browser.evaluate(() => history.back());
  await expect(browser).toHaveURL(session);
});

test("opens shared Artifacts from the Workspace after visiting Bot Artifacts", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/b/default");
  const workspace = screen.getByRole("navigation", "Workspace", { exact: true });
  const links = workspace.getByRole("link");
  await expect(links).toHaveCount(4);
  await expect(links.nth(0)).toContainText("Board");
  await expect(links.nth(1)).toHaveText("Artifacts");
  await expect(links.nth(2)).toHaveText("Automations");
  await expect(links.nth(3)).toHaveText("Integrations");

  const artifacts = workspace.getByRole("link", "Artifacts", { exact: true });
  await artifacts.click();
  await expect(browser).toHaveURL("/artifacts");
  await expect(artifacts).toHaveAttribute("aria-current", "page");
});

test("resizes the desktop sidebar and opens the drawer on narrow desktop", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/b/default");
  const sidebar = screen.getByRole("complementary", "Sidebar");
  const separator = sidebar.getByRole("separator", "Resize sidebar");
  const show = screen.getByRole("button", /^Show sidebar/);

  const expectWidth = (width: number) =>
    expect
      .poll(() =>
        browser.evaluate(() => document.getElementById("desktop-sidebar")?.getBoundingClientRect().width),
      )
      .toBe(width);

  const beginDrag = async () => {
    const { left, x, y } = await browser.evaluate((selector) => {
      const rect = document.querySelector(selector)!.getBoundingClientRect();
      const sidebarLeft = document.getElementById("desktop-sidebar")!.getBoundingClientRect().left;

      return { left: sidebarLeft, x: rect.x + rect.width / 2, y: rect.y + 70 };
    }, separatorSelector);

    await browser.mouse.move(x, y);
    await browser.mouse.down();

    return { left, y };
  };

  const dragTo = async (width: number) => {
    const { left, y } = await beginDrag();
    await browser.mouse.move(left + width, y);
    await browser.mouse.up();
  };

  await expect(separator).toBeVisible();
  await expectWidth(260);
  await dragTo(320);
  await expectWidth(320);
  await app.open("/b/default");
  await expectWidth(320);
  await dragTo(120);
  await expectWidth(180);
  const expand = await beginDrag();
  await browser.mouse.move(expand.left + 210, expand.y);
  await expectWidth(210);
  await expect.poll(() => browser.evaluate(() => localStorage.getItem("dex-sidebar-width"))).toBe("180");
  // WebKit can fire lostpointercapture before pointerup; releasing must still commit the drag.
  await browser.evaluate((selector) => {
    document
      .querySelector(selector)!
      .dispatchEvent(
        new PointerEvent("lostpointercapture", { bubbles: true, pointerId: 1, isPrimary: true }),
      );
  }, separatorSelector);
  await browser.mouse.up();
  await expectWidth(210);

  const cancel = await beginDrag();
  await browser.mouse.move(cancel.left + 430, cancel.y);
  await expectWidth(380);
  await browser.mouse.move(cancel.left + 120, cancel.y);
  await expectWidth(180);
  await browser.evaluate((selector) => {
    document
      .querySelector(selector)!
      .dispatchEvent(new PointerEvent("pointercancel", { bubbles: true, pointerId: 1, isPrimary: true }));
  }, separatorSelector);
  await browser.mouse.up();
  await expectWidth(210);
  await expect.poll(() => browser.evaluate(() => localStorage.getItem("dex-sidebar-width"))).toBe("210");

  await dragTo(139);
  await expectWidth(180);
  await separator.dblclick();
  await expectWidth(260);
  await dragTo(150);
  await expectWidth(180);
  await separator.press("ArrowLeft");
  await expectWidth(180);
  await separator.press("ArrowRight");
  await expectWidth(200);
  await separator.press("End");
  await expectWidth(380);
  await separator.press("Home");
  await expectWidth(180);
  await separator.press("Enter");
  await expect(browser.locator('aside[aria-label="Sidebar"]')).toHaveCount(0);
  await expect(show).toBeVisible();
  await expect
    .poll(() => browser.evaluate(() => document.activeElement?.getAttribute("aria-label")))
    .toMatch(/^Show sidebar/);
  await show.click();
  await expectWidth(180);
  await expect
    .poll(() => browser.evaluate(() => document.activeElement?.getAttribute("aria-label")))
    .toBe("Hide sidebar");
  await dragTo(120);
  await expect
    .poll(() => browser.evaluate(() => document.activeElement?.getAttribute("aria-label")))
    .toBe("Hide sidebar");
  await sidebar.getByRole("button", "Hide sidebar").click();
  await expect(browser.locator('aside[aria-label="Sidebar"]')).toHaveCount(0);
  await expect(show).toBeVisible();
  await show.click();
  await expectWidth(180);
  await dragTo(120);

  await sidebar.getByRole("button", "Search workspace").click();
  const search = screen.getByRole("dialog", "Search workspace");
  await expect(search).toBeVisible();
  await browser.keyboard.press("Escape");
  await sidebar.getByRole("button", "New bot").click();
  await expect(screen.getByRole("dialog", "Create bot")).toBeVisible();
  await browser.keyboard.press("Escape");
  await sidebar.getByRole("link", /^Board(?:,|$)/).click();
  await expect(browser).toHaveURL("/board");
  await sidebar.getByRole("link", "Integrations", { exact: true }).click();
  await expect(browser).toHaveURL("/integrations");
  await sidebar.getByRole("link", /^Settings(?:,|$)/).click();
  await expect(browser).toHaveURL("/settings/general");
  await sidebar.getByRole("link", /^Dex(?:,|$)/).click();
  await expect(browser).toHaveURL("/b/default");

  await app.open("/b/default");
  await expectWidth(180);
  await browser.setViewport({ width: 1023, height: 800 });
  await expect(separator).toBeHidden();
  await expect(browser.locator('aside[aria-label="Sidebar"]')).toHaveCount(0);
  await screen.getByRole("button", /^Show sidebar/).click();
  const drawer = screen.getByRole("dialog", "Navigation");
  await expect(drawer.getByText("Search", { exact: true })).toBeVisible();
  await expect(drawer.getByText("Bots", { exact: true })).toBeVisible();
  await expect(drawer.getByRole("button", "New bot")).toBeVisible();
  await expect(drawer.getByRole("navigation", "Bots").getByRole("link", /^Dex(?:,|$)/)).toBeVisible();
  await expect(drawer.getByText("Integrations", { exact: true })).toBeVisible();
  await expect(drawer.getByRole("separator", "Resize sidebar")).toHaveCount(0);
  await browser.setViewport({ width: 390, height: 800 });
  await expect(drawer).toBeVisible();
  await browser.setViewport({ width: 1024, height: 800 });
  await expect(drawer).toBeHidden();
  await expectWidth(180);
});

test("touch tablet shares desktop layout without a separate pad sidebar or icon rail", async ({
  app,
  browser,
}) => {
  await app.open("/b/default");
  const origin = new URL(await browser.url()).origin;
  const tabletBrowser = await chromium.launch();

  try {
    const tablet = await tabletBrowser.newPage({
      viewport: { width: 768, height: 1024 },
      hasTouch: true,
    });

    await tablet.goto(origin + "/b/default");

    await tablet.getByRole("button", { name: /^Board(?: |$)/ }).tap();
    await tablet.getByRole("combobox", { name: "Filter Board by Bot" }).waitFor();
    await tablet.getByRole("button", { name: "Close Board", exact: true }).tap();

    // Below 1024px, touch tablets share the collapsed desktop shell (0px sidebar) and open the unified drawer.
    expect(await tablet.locator('aside[aria-label="Sidebar"]').count()).toBe(0);
    const show = tablet.getByRole("button", { name: /^Show sidebar/ });
    await show.waitFor({ state: "visible" });
    await show.tap();

    const drawer = tablet.getByRole("dialog", { name: "Navigation" });
    await drawer.waitFor({ state: "visible" });
    const board = drawer.locator('a[href="/board"]');
    await board.waitFor({ state: "visible" });
    expect((await board.boundingBox())!.height).toBeGreaterThanOrEqual(44);

    await drawer.getByRole("link", { name: "Settings", exact: true }).tap();
    await expect.poll(() => tablet.url()).toContain("/settings/general");
  } finally {
    await tabletBrowser.close();
  }
});

test("TestUser keeps the full Board Bot choice separate from desktop Chat", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const prefix = `Board fixture ${randomUUID().slice(0, 8)}`;

  const bots = await Promise.all(
    Array.from({ length: 2 }, (_, index) =>
      createBot({
        client,
        body: { name: `${prefix} ${index}`, provider: "faux", modelId: "echo" },
        throwOnError: true,
      }),
    ),
  );

  const first = bots[0].data;
  const last = bots.at(-1)!.data;
  await app.open(`/b/${first.id}`);
  await expect(screen.getByRole("textbox", `Message ${first.name}`)).toBeVisible();
  await browser.keyboard.press("Meta+j");
  const board = screen.getByTestId("session-rail");
  const filter = board.getByRole("combobox", "Filter Board by Bot");
  await expect(board.getByRole("searchbox")).toBeFocused();
  await expect(filter).toHaveCount(0);
  const expand = board.getByRole("link", "Expand Board to full page");
  await expand.click();
  const choice = screen.getByRole("combobox", "Filter Board by Bot");
  await expect(choice.getByRole("option", new RegExp(prefix))).toHaveCount(2);
  await choice.selectOption({ value: last.id });
  const chat = screen.getByRole("navigation", "Bots").getByRole("link", new RegExp(`^${first.name}`));
  await chat.click();
  await expect(board.getByRole("link", `Open ${last.name} Main`)).toHaveCount(0);
  await board.getByRole("button", "New task or session").click();
  await expect(screen.getByRole("button", `New session · ${first.name}`)).toBeVisible();
  await screen.getByRole("button", "New task", { exact: true }).click();
  await expect(screen.getByRole("combobox", "Assignee Bot")).toHaveValue(first.id);
  await browser.keyboard.press("Escape");
  await browser.keyboard.press("Meta+j");
  const work = /\/api\/work\/sessions\?.*q=/;

  const [visible] = await Promise.all([
    browser.waitForRequest(work),
    board.getByRole("searchbox").fill(prefix),
  ]);

  expect(new URL(visible.url).searchParams.has("botId")).toBe(false);
  await expand.click();
  await expect(choice).toHaveValue(last.id);

  // Use a new query so the closed rail shortcut cannot use cached results.
  await chat.click();
  await screen.getByRole("button", "Collapse Board", { exact: true }).click();
  await screen
    .getByRole("navigation", "Workspace")
    .getByRole("link", /^Board/)
    .click();
  await screen.getByRole("searchbox", "Search tasks").fill(first.name);
  await choice.selectOption({ value: last.id });
  await expect(choice).toHaveValue(last.id);
  await chat.click();
  await expect(screen.getByRole("button", "Expand Board", { exact: true })).toBeVisible();
  const [hidden] = await Promise.all([browser.waitForRequest(work), browser.keyboard.press("Meta+Alt+1")]);
  expect(new URL(hidden.url).searchParams.get("q")).toBe(first.name);
  expect(new URL(hidden.url).searchParams.has("botId")).toBe(false);

  await browser.setViewport({ width: 600, height: 844 });
  expect(await browser.evaluate(() => matchMedia("(pointer: fine)").matches)).toBe(true);
  await browser.keyboard.press("Meta+j");
  await expect(board.getByRole("searchbox")).toBeFocused();

  const [narrow] = await Promise.all([
    browser.waitForRequest(work),
    board.getByRole("searchbox").fill(last.name),
  ]);

  expect(new URL(narrow.url).searchParams.has("botId")).toBe(false);
  await expect(filter).toHaveCount(0);
  await board.getByRole("button", "New task or session").click();
  await expect(screen.getByRole("button", `New session · ${first.name}`)).toBeVisible();

  await browser.setViewport({ width: 390, height: 844 });
  await app.open(`/b/${first.id}`);
  await expect(screen.getByRole("button", /^Board(?: |$)/)).toHaveCount(0);
  await app.open("/board");
  const boardFilter = screen.getByRole("combobox", "Filter Board by Bot");
  await expect(boardFilter).toBeVisible();
  expect((await boardFilter.boundingBox())!.height).toBeGreaterThanOrEqual(44);
});

test("Board shows statuses, marks unread without navigating, and searches", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: {
      name: `${"跨会话工作助手".repeat(4)} ${randomUUID().slice(0, 6)}`,
      provider: "faux",
      modelId: "tool",
    },
    throwOnError: true,
  });

  const sendWork = async (sessionId: number, text: string) => {
    await sendMessage({
      client,
      path: { botId: bot.id, sessionId },
      body: { id: randomUUID(), text },
      throwOnError: true,
    });
  };

  const awaitDone = async (sessionId: number) => {
    await expect
      .poll(
        async () => {
          const { data } = await getBoardAttention({ client, throwOnError: true });

          return data.sessions.find((session) => session.botId === bot.id && session.id === sessionId)?.state;
        },
        { timeout: 15_000 },
      )
      .toBe("done");
  };

  // Recent: opened once (records a visit and seen), then left.
  const { data: recent } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  const recentPath = `/b/${bot.id}/s/${recent.id}`;

  await sendWork(recent.id, 'bash {"command":"echo recent-work"}');
  await awaitDone(recent.id);
  await app.open(recentPath);
  await expect(screen.getByRole("textbox", `Message ${bot.name}`)).toBeVisible();

  // Unread: finished work this browser never opened.
  const { data: unreadSession } = await createBotSession({
    client,
    path: { botId: bot.id },
    throwOnError: true,
  });

  const unreadPath = `/b/${bot.id}/s/${unreadSession.id}`;

  await sendWork(unreadSession.id, 'bash {"command":"echo unread-work"}');
  await awaitDone(unreadSession.id);

  // Running: a gated command that stays busy until cleanup.
  const gate = await mkdtemp(join(tmpdir(), "dex-switcher-groups-"));
  const { data: running } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  const runningPath = `/b/${bot.id}/s/${running.id}`;

  try {
    await sendWork(
      running.id,
      `bash ${JSON.stringify({ command: `deadline=$((SECONDS+45)); while test -d '${gate}'; do if (( SECONDS >= deadline )); then exit 1; fi; sleep 0.05; done` })}`,
    );

    await app.open("/b/default");
    await expect(screen.getByRole("textbox", "Message Dex")).toBeVisible();
    await browser.keyboard.press("Meta+j");
    const board = screen.getByTestId("session-rail");
    await board.getByRole("searchbox").fill(bot.name);
    await expect(board.getByRole("link", `Open ${bot.name} Main`)).toHaveCount(0);

    const runningRow = browser.locator(`#chat-session-rail a[href="${runningPath}"]`);
    const unreadRow = browser.locator(`#chat-session-rail a[href="${unreadPath}"]`);
    const recentRow = browser.locator(`#chat-session-rail a[href="${recentPath}"]`);

    await expect(runningRow).toBeVisible({ timeout: 15_000 });
    await expect(runningRow).toHaveAttribute("aria-label", /Running/);
    await expect(unreadRow).toHaveAttribute("aria-label", /Unread/);
    await expect(recentRow).toBeVisible();
    const urlBefore = await browser.url();

    const singleButton = browser.locator(
      `#chat-session-rail div:has(> a[href="${unreadPath}"]) button[aria-label^="Mark "]`,
    );

    await singleButton.click();
    await expect(singleButton).toHaveCount(0);
    await expect(unreadRow).not.toHaveAttribute("aria-label", /Unread/);
    expect(await browser.url()).toBe(urlBefore);

    const search = board.getByRole("searchbox");
    await search.fill(`Session #${running.id}`);
    await expect(runningRow).toBeVisible();
    await search.fill("no-such-session");
    await expect(board.getByText("No matching items.", { exact: true })).toBeVisible();
    await search.fill(bot.name);
    await expect(runningRow).toBeVisible();
    await sendWork(unreadSession.id, 'bash {"command":"echo another-unread-result"}');
    await awaitDone(unreadSession.id);
    await expect(unreadRow).toHaveAttribute("aria-label", /Unread/);
    const markPage = board.getByRole("button", /Mark this page as read/);
    await markPage.click();
    await expect(markPage).toHaveCount(0);
    await unreadRow.click();
    await board.getByRole("link", `Back to ${bot.name} Main`).click();
    await expect(browser).toHaveURL(`/b/${bot.id}`);
  } finally {
    await rm(gate, { recursive: true, force: true });
  }
});

test("Board keeps the title read-only and supports ⌘[/⌘] cycling and mobile Main return", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const [{ data: botA }, { data: botB }] = await Promise.all([
    createBot({
      client,
      body: { name: `SwitcherA ${randomUUID().slice(0, 6)}`, provider: "faux", modelId: "echo" },
      throwOnError: true,
    }),
    createBot({
      client,
      body: { name: `SwitcherB ${randomUUID().slice(0, 6)}`, provider: "faux", modelId: "echo" },
      throwOnError: true,
    }),
  ]);

  const createSeededSession = async (botId: string, label: string) => {
    const { data: created } = await createBotSession({ client, path: { botId }, throwOnError: true });

    await sendMessage({
      client,
      path: { botId, sessionId: created.id },
      body: { id: randomUUID(), text: label },
      throwOnError: true,
    });

    return created;
  };

  const sessionA = await createSeededSession(botA.id, "Session Alpha");
  const sessionB = await createSeededSession(botA.id, "Session Beta");
  const sessionC = await createSeededSession(botA.id, "Session Gamma");
  const otherSession = await createSeededSession(botB.id, "Other Bot Session");

  const pathA = `/b/${botA.id}/s/${sessionA.id}`;
  const pathB = `/b/${botA.id}/s/${sessionB.id}`;
  const pathC = `/b/${botA.id}/s/${sessionC.id}`;
  const pathOther = `/b/${botB.id}/s/${otherSession.id}`;

  // Visit A, then another Bot's session, then B, then C so recents interleave Bots.
  for (const [path, botName] of [
    [pathA, botA.name],
    [pathOther, botB.name],
    [pathB, botA.name],
    [pathC, botA.name],
  ] as const) {
    // eslint-disable-next-line no-await-in-loop -- visits must record in strict order
    await app.open(path);
    // eslint-disable-next-line no-await-in-loop -- wait for session visit recording
    await expect(screen.getByRole("textbox", `Message ${botName}`)).toBeVisible();
  }

  const board = screen.getByTestId("session-rail");
  await browser.locator("#page-title").click();
  await expect(screen.getByRole("dialog", "Board")).toBeHidden();
  await expect(board).toBeVisible();
  await expect(board.getByRole("searchbox")).toHaveCount(0);
  await browser.keyboard.press("Meta+j");
  await expect(board.getByRole("searchbox")).toBeFocused();
  await board.getByRole("searchbox").fill("Alpha");
  await expect(board.getByRole("button", "Close Board search")).toHaveAttribute(
    "title",
    "Close Board search",
  );
  await board.getByRole("button", "Close Board search").click();
  await expect(board.getByRole("searchbox")).toHaveCount(0);
  await browser.keyboard.press("Meta+j");
  await expect(board.getByRole("searchbox")).toBeFocused();
  await expect(board.getByRole("searchbox")).toHaveValue("");
  await board.getByRole("searchbox").fill("Alpha");
  await browser.keyboard.press("Escape");
  await expect(board.getByRole("searchbox")).toHaveValue("");
  await browser.keyboard.press("Escape");
  await expect(board.getByRole("searchbox")).toHaveCount(0);
  await expect(board.getByRole("link", `Back to ${botA.name} Main`)).toBeVisible();

  // Consecutive Ctrl+[ steps across 3 sessions of the same Bot (C -> B -> A) and Ctrl+] returns to B.
  await browser.keyboard.press("Control+[");
  await expect(browser).toHaveURL(pathB);
  await browser.keyboard.press("Control+[");
  await expect(browser).toHaveURL(pathA);
  await browser.keyboard.press("Control+]");
  await expect(browser).toHaveURL(pathB);

  // Step via shortcut onto Main so the snapshot expects "main", then navigate in-app (no reload)
  // to a newly created session and return to Main to verify the old cycle snapshot is cleared.
  await browser.keyboard.press("Control+[");
  await expect(browser).toHaveURL(pathA);
  await browser.keyboard.press("Control+[");
  await expect(browser).toHaveURL(`/b/${botA.id}`);

  const sessionD = await createSeededSession(botA.id, "Session Delta");
  const pathD = `/b/${botA.id}/s/${sessionD.id}`;

  const railSession = browser.locator(`#chat-session-rail a[href="${pathD}"]`);

  await railSession.waitFor();
  await railSession.click();
  await expect(browser).toHaveURL(pathD);
  await expect(screen.getByRole("textbox", `Message ${botA.name}`)).toBeVisible();

  // Clicking the left Bot avatar/name link returns to Main chat in 1 step and clears the old cycle.
  await board.getByRole("link", `Back to ${botA.name} Main`).click();
  await expect(browser).toHaveURL(`/b/${botA.id}`);
  await browser.keyboard.press("Control+[");
  await expect(browser).toHaveURL(pathD);

  // Mobile Chat returns to Main chat via More -> Board -> Back to Main.
  await browser.setViewport({ width: 390, height: 844 });
  await app.open(pathB);
  await expect(screen.getByRole("textbox", `Message ${botA.name}`)).toBeVisible();
  await screen.getByRole("button", "More", { exact: true }).click();
  await screen.getByRole("menuitem", /^Board(?: |$)/).click();
  await screen.getByRole("dialog", "Board").getByRole("link", `Back to ${botA.name} Main`).click();
  await expect(browser).toHaveURL(`/b/${botA.id}`);
});

test.skip("shows running work in Activity instead of the sidebar and drawer", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: {
      name: `Sidebar ${randomUUID().slice(0, 8)}`,
      provider: "faux",
      modelId: "tool",
    },
    throwOnError: true,
  });

  const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  // A running Session does not add to the Board count that other tests read.
  const gate = await mkdtemp(join(tmpdir(), "dex-sidebar-e2e-"));
  const path = `/b/${bot.id}/s/${session.id}`;
  const row = browser.locator(`#desktop-sidebar a[href="${path}"]`);

  try {
    await sendMessage({
      client,
      path: { botId: bot.id, sessionId: session.id },
      body: {
        id: randomUUID(),
        text: `bash ${JSON.stringify({ command: `deadline=$((SECONDS+45)); while test -d '${gate}'; do if (( SECONDS >= deadline )); then exit 1; fi; sleep 0.05; done` })}`,
      },
      throwOnError: true,
    });

    // Given work on another Bot, its status is in top-bar Activity panel and in the mobile status pill.
    await app.open("/b/default");
    await expect(row).toHaveCount(0);
    const pill = screen.getByRole("button", /^Sessions:.*running/);
    await expect(pill).toBeVisible({ timeout: 15_000 });
    await pill.click();
    await browser.locator(`#activity [aria-label="Running"] a[href="${path}"]`).click();
    await expect(browser).toHaveURL(path);
    await browser.setViewport({ width: 390, height: 844 });
    const header = screen.getByRole("button", /^Sessions:.*running/);
    await expect(header).toBeVisible({ timeout: 15_000 });
    await expect(screen.getByRole("button", /^Show sidebar/)).toBeVisible();

    // A coarse-pointer phone still fits all actions when a draft shows the split run button.
    const phoneBrowser = await chromium.launch();

    try {
      const phone = await phoneBrowser.newPage({
        viewport: { width: 320, height: 760 },
        isMobile: true,
        hasTouch: true,
      });

      await phone.goto(new URL(path, await browser.url()).href);
      const draft = phone.getByRole("textbox", { name: "Add to this run…", exact: true });
      await draft.fill("Follow up");
      expect((await draft.boundingBox())!.width).toBeGreaterThanOrEqual(80);
      await phone.getByRole("button", { name: "Session settings", exact: true }).tap();
      const attach = phone.getByRole("button", { name: "Attach files", exact: true });
      const location = phone.getByRole("button", { name: "Session location", exact: true });
      const send = phone.getByRole("button", { name: "Steer this run", exact: true });
      const menu = phone.getByRole("button", { name: "Choose when to send", exact: true });
      const card = phone.locator("form").filter({ has: draft });

      const [attachBox, locationBox, sendBox, menuBox, cardBox] = await Promise.all([
        attach.boundingBox(),
        location.boundingBox(),
        send.boundingBox(),
        menu.boundingBox(),
        card.boundingBox(),
      ]);

      if (!attachBox || !locationBox || !sendBox || !menuBox || !cardBox)
        throw new Error("Composer actions not visible");
      expect(attachBox.width).toBeGreaterThanOrEqual(44);
      expect(attachBox.height).toBeGreaterThanOrEqual(44);
      expect(locationBox.height).toBeGreaterThanOrEqual(44);
      expect(await phone.evaluate(() => document.documentElement.scrollWidth)).toBe(320);
      expect(attachBox.x + attachBox.width).toBeLessThanOrEqual(sendBox.x);
      expect(menuBox.width).toBeGreaterThanOrEqual(44);
      expect(menuBox.height).toBeGreaterThanOrEqual(44);
      expect(menuBox.x).toBeGreaterThanOrEqual(cardBox.x);
      expect(menuBox.y).toBeGreaterThanOrEqual(cardBox.y);
      expect(menuBox.x + menuBox.width).toBeLessThanOrEqual(cardBox.x + cardBox.width);
      expect(menuBox.y + menuBox.height).toBeLessThanOrEqual(cardBox.y + cardBox.height);
      await menu.tap();
      await phone.getByRole("menuitemradio", { name: /^Queue/ }).waitFor();
      await phone.getByRole("menuitem", { name: /^Stop/ }).waitFor();
      await phone.keyboard.press("Escape");
      await location.click();
      await phone.getByRole("dialog", { name: "Session location", exact: true }).waitFor();
    } finally {
      await phoneBrowser.close();
    }
  } finally {
    await rm(gate, { recursive: true, force: true });
  }

  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/sessions");
  await expect(browser.locator(`main a[href="${path}"]`)).toBeVisible();
});

test.skip("keeps visit order while work finishes in the background and the page reloads", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: `Work ${randomUUID().slice(0, 8)}`, provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const path = { botId: bot.id };
  // Create B first so the newer input in B would change an activity-sorted sidebar.
  const { data: b } = await createBotSession({ client, path, throwOnError: true });

  await sendMessage({
    client,
    path: { ...path, sessionId: b.id },
    body: { id: randomUUID(), text: 'bash {"command":"echo older work"}' },
    throwOnError: true,
  });

  const { data: a } = await createBotSession({ client, path, throwOnError: true });
  const pathA = `/b/${bot.id}/s/${a.id}`;
  const pathB = `/b/${bot.id}/s/${b.id}`;

  const runningRowA = browser.locator(`#activity [aria-label="Running"] a[href="${pathA}"]`);

  const order = () =>
    expect
      .poll(() =>
        browser.evaluate(
          ({ first, second }) =>
            Array.from(document.querySelectorAll('#activity [aria-label="Recent"] a[data-activity-row]'))
              .map((row) => row.getAttribute("href"))
              .filter((href) => href === first || href === second),
          { first: pathA, second: pathB },
        ),
      )
      .toEqual([pathB, pathA]);

  const send = async (text: string) => {
    await screen.getByRole("textbox", `Message ${bot.name}`).fill(text);
    await screen.getByRole("button", "Send message", { exact: true }).click();
  };

  const gate = await mkdtemp(join(tmpdir(), "dex-recent-e2e-"));

  const gatedMessage = (marker: string) =>
    `bash ${JSON.stringify({ command: `deadline=$((SECONDS+45)); while test -d '${gate}'; do if (( SECONDS >= deadline )); then exit 1; fi; sleep 0.05; done; printf %s '${marker}'` })}`;

  const parentMarker = "gated-parent-finished";
  const childTitle = "Background work from A";

  const sessions = async () => {
    const { data } = await listSessions({ client, path, throwOnError: true });

    return {
      parent: data.sessions.find((item) => item.id === a.id),
      child: data.sessions.find((item) => item.parentId === a.id && item.title === childTitle),
    };
  };

  try {
    // The Owner sends in A and switches to B while A still runs.
    await app.open(pathA);
    await send(
      `session_new ${JSON.stringify({ title: childTitle, message: gatedMessage("gated-child-finished"), provider: "faux", modelId: "tool" })}`,
    );
    await expect.poll(async () => (await sessions()).child?.busy, { timeout: 15_000 }).toBe(true);
    await send(gatedMessage(parentMarker));
    await expect(screen.getByRole("button", /^Sessions:.*running/)).toBeVisible({ timeout: 15_000 });
    await screen.getByRole("button", /^Sessions:.*running/).click();
    await expect(runningRowA).toHaveAccessibleName(/Running/, { timeout: 15_000 });
    await browser.keyboard.press("Control+.");
    await app.open(pathB);
    await send('bash {"command":"echo newer work"}');
    await expect(screen.getByText("tool: newer work", { exact: true })).toBeVisible({ timeout: 15_000 });
  } finally {
    await rm(gate, { recursive: true, force: true });
  }

  // A's gated reply and the delivered child result must both be in history before marking it read.
  await expect
    .poll(
      async () => {
        const { data: history } = await getSessionHistory({
          client,
          path: { ...path, sessionId: a.id },
          query: { before: Number.MAX_SAFE_INTEGER },
          throwOnError: true,
        });

        const { parent, child } = await sessions();

        const replied = history.items.some(
          (item) => item.kind === "assistant" && item.text.includes(parentMarker),
        );

        const delivered =
          !!child &&
          history.items.some((item) => item.kind === "session_result" && item.childSessionId === child.id);

        return { replied, delivered, parentBusy: parent?.busy, childBusy: child?.busy };
      },
      { timeout: 15_000 },
    )
    .toEqual({ replied: true, delivered: true, parentBusy: false, childBusy: false });

  // When A's unread result is dismissed, B remains above A in visit order across reload.
  await app.open(`/b/${bot.id}`);
  await browser.locator('.dex-pane-titlebar [aria-label^="Sessions"]').click();
  const statusRowA = browser.locator(`#activity a[href="${pathA}"]`);
  await expect(statusRowA).toHaveAccessibleName(/Done|Failed/, { timeout: 15_000 });
  await browser.locator(`#activity a[href="${pathA}"] + button`).click();

  // Other E2E tests on the shared server can leave unread completions that fill the 5-row Recent budget.
  const markAllRead = browser.locator("#activity").getByRole("button", "Mark read", { exact: true });

  if ((await markAllRead.count()) > 0) await markAllRead.click();
  await order();
  await browser.reload();
  await order();
});

test.skip("reads finished work on open or by dismissal and keeps the history", async ({ app, browser }) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await browser.clock.install({ time: Date.now() });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: {
      name: `Results ${randomUUID().slice(0, 8)}`,
      provider: "faux",
      modelId: "echo",
    },
    throwOnError: true,
  });

  // Given two Sessions whose turns ended while the Owner was on another page.
  const finished = async (text: string) => {
    const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });

    await sendMessage({
      client,
      path: { botId: bot.id, sessionId: session.id },
      body: { id: randomUUID(), text },
      throwOnError: true,
    });

    let title = "";

    await expect
      .poll(
        async () => {
          const { data: board } = await getBoardAttention({ client, throwOnError: true });
          const done = board.sessions.find((item) => item.id === session.id && item.state === "done");

          title = done ? done.title.trim() || `Session #${done.id}` : "";

          return title;
        },
        { timeout: 15_000 },
      )
      .not.toBe("");

    return { id: session.id, title };
  };

  const opened = await finished("first result");
  const read = await finished("second result");

  // Both are unread in Activity -> Recent. Opening one marks it read automatically.
  await app.open(`/b/${bot.id}`);
  const openedPath = `/b/${bot.id}/s/${opened.id}`;
  const readPath = `/b/${bot.id}/s/${read.id}`;
  const panel = browser.locator("#activity");

  const recentRow = (path: string) => browser.locator(`#activity [aria-label="Recent"] a[href="${path}"]`);

  await browser.locator('.dex-pane-titlebar [aria-label^="Sessions"]').click();
  await expect(recentRow(openedPath)).toBeVisible();
  await expect(recentRow(readPath)).toBeVisible();
  await recentRow(openedPath).click();
  await expect(browser).toHaveURL(openedPath);
  await expect(panel.getByRole("button", `Mark ${opened.title} as read`, { exact: true })).toHaveCount(0, {
    timeout: 15_000,
  });

  // Mark the other unread row without navigating and reopen it from All sessions.
  await browser.locator(`#activity [aria-label="Recent"] a[href="${readPath}"] + button`).click();
  await expect(recentRow(readPath)).toHaveCount(0);
  await expect(browser).toHaveURL(openedPath);
  await panel.getByRole("link", "All sessions", { exact: true }).click();
  await browser.locator(`main a[href="${readPath}"]`).click();
  await expect(browser).toHaveURL(readPath);
  await panel.getByRole("link", "All sessions", { exact: true }).click();
  await browser.locator(`main a[href="${openedPath}"]`).click();
  await expect(browser).toHaveURL(openedPath);
});

test("finds a cross-Bot child once in history and opens it on its executing Bot", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: parent } = await createBot({
    client,
    body: { name: `Parent ${randomUUID().slice(0, 8)}`, provider: "faux", modelId: "tool" },
    throwOnError: true,
  });

  const { data: owner } = await createBot({
    client,
    body: { name: `Owner ${randomUUID().slice(0, 8)}`, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const { data: main } = await createBotSession({ client, path: { botId: parent.id }, throwOnError: true });
  const title = `${owner.name} child`;
  await sendMessage({
    client,
    path: { botId: parent.id, sessionId: main.id },
    body: {
      id: randomUUID(),
      text: `session_new ${JSON.stringify({ bot: owner.id, title, message: "Review" })}`,
    },
    throwOnError: true,
  });

  let childId: number | undefined;

  await expect
    .poll(
      async () => {
        const { data } = await listSessions({ client, path: { botId: parent.id }, throwOnError: true });
        childId = data.sessions.find(
          (item) => item.title === title && item.botId === owner.id && !item.busy,
        )?.id;

        return childId ?? 0;
      },
      { timeout: 15_000 },
    )
    .toBeGreaterThan(0);

  if (!childId) throw new Error("Missing child Session");
  const parentPath = { botId: parent.id, sessionId: main.id };

  await setSessionSettings({
    client,
    path: parentPath,
    body: { provider: "faux", modelId: "echo" },
    throwOnError: true,
  });
  await sendMessage({
    client,
    path: parentPath,
    body: { id: randomUUID(), text: "Parent follow-up" },
    throwOnError: true,
  });
  await expect
    .poll(
      async () => {
        const { data } = await listSessions({ client, path: { botId: parent.id }, throwOnError: true });

        return data.sessions.find(({ id }) => id === main.id)?.activity?.state;
      },
      { timeout: 15_000 },
    )
    .toBe("done");

  await Promise.all([
    markSessionSeen({ client, path: { botId: parent.id, sessionId: main.id }, throwOnError: true }),
    markSessionSeen({ client, path: { botId: owner.id, sessionId: childId }, throwOnError: true }),
  ]);
  const path = `/b/${owner.id}/s/${childId}`;
  // The legacy sessions URL routes to Board. The executing Bot owns the row in the Chat rail.
  await app.open("/sessions");
  await expect(browser).toHaveURL("/board");
  await app.open(`/b/${owner.id}/sessions`);
  await expect(browser).toHaveURL(`/board?bot=${owner.id}`);
  await app.open("/b/default");
  await expect(screen.getByRole("textbox", "Message Dex")).toBeVisible();
  const board = screen.getByTestId("session-rail");
  await board.getByRole("button", "Search Board").click();
  await board.getByRole("searchbox").fill(title);
  const link = browser.locator(`#chat-session-rail a[href="${path}"]`);
  await expect(link).toHaveCount(1);
  await link.click();
  await expect(browser).toHaveURL(path);
  await browser.reload();
  await screen.getByRole("textbox", `Message ${owner.name}`).fill("Owner follow-up");
  await screen.getByRole("button", "Send message", { exact: true }).click();
  await expect(screen.getByText("echo: Owner follow-up", { exact: true })).toBeVisible();
});

test("returns keyboard focus to search after Escape", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/board");
  const search = screen.getByRole("button", "Search workspace");
  await search.click();
  await expect(screen.getByRole("dialog", "Search workspace")).toBeVisible();
  await browser.keyboard.press("Escape");
  await expect
    .poll(() => browser.evaluate(() => document.activeElement?.getAttribute("aria-label")))
    .toBe("Search workspace");
});

test("opens automation settings directly without opening the main chat", async ({ app, browser, screen }) => {
  await app.open("/b/default/automations");
  await expect(screen.getByRole("heading", "Automations", { exact: true })).toBeVisible();
  await expect
    .poll(() => browser.evaluate(() => document.querySelectorAll("[inert] [data-chat-width]").length))
    .toBe(0);
});

test("keeps desktop tablet layout and composer focus while typing and rotating", async ({ app, browser }) => {
  // Given a touch tablet in portrait (768x1152, narrow desktop range).
  await app.open("/b/default");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: "Tablet", provider: "faux", modelId: "echo" },
    throwOnError: true,
  });

  const instance = await chromium.launch();

  try {
    const page = await instance.newPage({
      viewport: { width: 768, height: 1152 },
      hasTouch: true,
      colorScheme: "dark",
    });

    await page.goto(new URL(`/b/${bot.id}`, await browser.url()).href);
    const show = page.getByRole("button", { name: /^Show sidebar/ });
    await show.waitFor();
    expect(await page.locator('aside[aria-label="Sidebar"]').count()).toBe(0);

    const composer = page.getByRole("textbox", { name: /^Message / }).first();
    await composer.tap();

    // When the soft keyboard reduces the height below 500px, the tablet keeps desktop layout and focus.
    /* eslint-disable no-await-in-loop -- sequential viewport resizes on one page */
    for (const height of [671, 500, 499, 480, 1152]) {
      await page.setViewportSize({ width: 768, height });
      await page.evaluate(
        () =>
          new Promise<void>((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))),
      );
      expect(await page.locator(".dex-mobile-tabbar").count()).toBe(0);
      expect(await show.isVisible()).toBe(true);
      expect(await composer.evaluate((field) => field === document.activeElement)).toBe(true);
    }
    /* eslint-enable no-await-in-loop */

    // Rotating to landscape (>= 1024px) docks the desktop sidebar; rotating back to portrait collapses to 0px.
    await page.setViewportSize({ width: 1152, height: 768 });
    await page.locator("#desktop-sidebar").waitFor({ state: "visible" });
    await composer.tap();

    const session = await page.context().newCDPSession(page);
    await session.send("Emulation.setDeviceMetricsOverride", {
      width: 768,
      height: 480,
      screenWidth: 768,
      screenHeight: 1152,
      mobile: false,
      deviceScaleFactor: 1,
    });
    await show.waitFor({ timeout: 3000 });
    expect(await page.locator(".dex-mobile-tabbar").count()).toBe(0);
    expect(await composer.evaluate((field) => field === document.activeElement)).toBe(true);
    await session.send("Emulation.clearDeviceMetricsOverride");
    await page.setViewportSize({ width: 768, height: 1152 });
    await show.waitFor();
  } finally {
    await instance.close();
  }
});

test("hides desktop Bot settings gear until row hover or keyboard focus, while keeping dirty and touch visible", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/b/default");

  const gearSelector = '#desktop-sidebar a[aria-label="Bot settings for Dex"]';
  const rowSelector = '#desktop-sidebar nav[aria-label="Bots"] a[href="/b/default"]';

  const gearOpacity = () =>
    browser.evaluate((sel) => Number(getComputedStyle(document.querySelector(sel)!).opacity), gearSelector);

  // Idle desktop fine-pointer row hides the gear.
  await browser.mouse.move(10, 10);
  await expect.poll(gearOpacity).toBe(0);

  // Hovering the Bot row reveals the gear.
  const rowBox = await browser.evaluate((sel) => {
    const r = document.querySelector(sel)!.getBoundingClientRect();

    return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
  }, rowSelector);

  await browser.mouse.move(rowBox.x, rowBox.y);
  await expect.poll(gearOpacity).toBe(1);

  // Moving pointer away hides it again.
  await browser.mouse.move(10, 10);
  await expect.poll(gearOpacity).toBe(0);

  // Keyboard focus on the Bot row reveals the gear via focus-visible.
  await browser.evaluate(() => {
    document.querySelector<HTMLElement>('#desktop-sidebar a[href="/integrations"]')?.focus();
  });
  await browser.keyboard.press("Tab");
  await browser.keyboard.press("Tab");
  await expect
    .poll(() =>
      browser.evaluate((sel) => document.activeElement === document.querySelector(sel), rowSelector),
    )
    .toBe(true);
  await expect.poll(gearOpacity).toBe(1);

  // Tabbing onto the gear itself keeps it visible and clickable.
  await browser.keyboard.press("Tab");
  await expect
    .poll(() =>
      browser.evaluate((sel) => document.activeElement === document.querySelector(sel), gearSelector),
    )
    .toBe(true);
  await expect.poll(gearOpacity).toBe(1);
  await browser.keyboard.press("Enter");
  await expect(browser).toHaveURL("/b/default/bot");

  // Unsaved instructions draft keeps the gear and orange dot visible even when idle.
  const instructions = screen.getByRole("textbox", "Instructions");
  await instructions.fill("Unsaved draft for gear test");
  await browser.mouse.move(10, 10);
  await expect.poll(gearOpacity).toBe(1);
  await expect(screen.getByRole("img", "Unsaved draft")).toBeVisible();
});
