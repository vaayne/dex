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
  getMainSession,
  getSessionHistory,
  listSessions,
  sendMessage,
} from "../src/api/generated/sdk.gen";

const separatorSelector = '[aria-label="Resize sidebar"]';

test("phone Back dismisses navigation before leaving Chat", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/bots");
  await screen.getByRole("list", "Bots").getByRole("link", "Dex").click();
  await expect(browser).toHaveURL("/b/default");
  await screen.getByRole("button", /^Open navigation/).click();
  const drawer = screen.getByRole("dialog", "Navigation");
  const main = drawer.getByRole("link", "Main chat");
  await expect(main).toBeVisible();
  expect((await drawer.boundingBox())!.width).toBeLessThan(390);
  await drawer.getByText("Collapse", { exact: true }).click();
  await expect(main).toBeHidden();
  await expect(drawer.getByRole("link", "All sessions")).toBeVisible();
  await drawer.getByText("Expand", { exact: true }).click();
  await expect(main).toBeVisible();
  await browser.evaluate(() => history.back());
  await expect(drawer).toBeHidden();
  await expect(browser).toHaveURL("/b/default");
  await browser.evaluate(() => history.back());
  await expect(browser).toHaveURL("/bots");
});

test("phone Chat keeps Bot settings in More for child Sessions", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/b/default");
  const more = screen.getByRole("button", "More", { exact: true });
  await more.click();
  await screen.getByRole("menuitem", "New isolated session").click();
  await expect(browser).toHaveURL(/\/b\/default\/s\/\d+$/);
  const session = await browser.url();
  await screen.getByRole("button", /^Session artifacts/).click();
  const artifacts = screen.getByRole("link", "All artifacts");
  await expect(artifacts).toBeVisible();
  await browser.evaluate(() => history.back());
  await expect(artifacts).toBeHidden();
  await expect(browser).toHaveURL(session);
  await more.click();
  await screen.getByRole("menuitem", "Bot settings").click();
  await expect(browser).toHaveURL("/b/default/bot");
  await browser.evaluate(() => history.back());
  await expect(browser).toHaveURL(session);
});

test("resizes the desktop sidebar and keeps its icon rail out of the mobile drawer", async ({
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
    const { x, y } = await browser.evaluate((selector) => {
      const rect = document.querySelector(selector)!.getBoundingClientRect();

      return { x: rect.x + rect.width / 2, y: rect.y + 70 };
    }, separatorSelector);

    await browser.mouse.move(x, y);
    await browser.mouse.down();

    return y;
  };

  const dragTo = async (width: number) => {
    const y = await beginDrag();
    await browser.mouse.move(width, y);
    await browser.mouse.up();
  };

  await expect(separator).toBeVisible();
  await expectWidth(260);
  await dragTo(320);
  await expectWidth(320);
  await app.open("/b/default");
  await expectWidth(320);
  await dragTo(120);
  await expectWidth(52);
  const expandY = await beginDrag();
  await browser.mouse.move(210, expandY);
  await expectWidth(210);
  await expect.poll(() => browser.evaluate(() => localStorage.getItem("dex-sidebar-width"))).toBe("320");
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

  const cancelY = await beginDrag();
  await browser.mouse.move(430, cancelY);
  await expectWidth(380);
  await browser.mouse.move(120, cancelY);
  await expectWidth(52);
  await browser.evaluate((selector) => {
    document
      .querySelector(selector)!
      .dispatchEvent(new PointerEvent("pointercancel", { bubbles: true, pointerId: 1, isPrimary: true }));
  }, separatorSelector);
  await browser.mouse.up();
  await expectWidth(210);
  await expect.poll(() => browser.evaluate(() => localStorage.getItem("dex-sidebar-width"))).toBe("210");

  await dragTo(139);
  await expectWidth(52);
  await separator.dblclick();
  await expectWidth(260);
  await dragTo(150);
  await expectWidth(180);
  await separator.press("ArrowLeft");
  await expectWidth(52);
  await separator.press("ArrowRight");
  await expectWidth(180);
  await separator.press("ArrowRight");
  await expectWidth(200);
  await separator.press("End");
  await expectWidth(380);
  await separator.press("Home");
  await expectWidth(52);
  await separator.press("Enter");
  await expect(show).toBeVisible();
  await expect
    .poll(() => browser.evaluate(() => document.activeElement?.getAttribute("aria-label")))
    .toMatch(/^Show sidebar/);
  await show.click();
  await expectWidth(380);
  await expect
    .poll(() => browser.evaluate(() => document.activeElement?.getAttribute("aria-label")))
    .toBe("Hide sidebar");
  await dragTo(120);
  await expect
    .poll(() => browser.evaluate(() => document.activeElement?.getAttribute("aria-label")))
    .toBe("Hide sidebar");
  await sidebar.getByRole("button", "Hide sidebar").click();
  await expect(show).toBeVisible();
  await show.click();
  await expectWidth(380);
  await dragTo(120);

  await sidebar.getByRole("button", "Search bots and sessions").click();
  const search = screen.getByRole("dialog", "Search bots and sessions");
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
  await expectWidth(52);
  await browser.setViewport({ width: 1023, height: 800 });
  await expect(separator).toBeHidden();
  await expect(
    screen.getByRole("navigation", "Workspace", { exact: true }).getByRole("link", /^Board/),
  ).toBeVisible();
  await browser.setViewport({ width: 390, height: 800 });
  await screen.getByRole("button", /^Open navigation/).click();
  const drawer = screen.getByRole("dialog", "Navigation");
  await expect(drawer.getByText("Search", { exact: true })).toBeVisible();
  await expect(drawer.getByText("Bots", { exact: true })).toBeVisible();
  await expect(drawer.getByRole("button", "New bot")).toBeVisible();
  await expect(drawer.getByRole("link", /^Dex\b/)).toBeVisible();
  await expect(drawer.getByText("Integrations", { exact: true })).toBeVisible();
  await expect(drawer.getByRole("separator", "Resize sidebar")).toHaveCount(0);
  await browser.setViewport({ width: 1024, height: 800 });
  await expect(drawer).toBeHidden();
  await expectWidth(52);
});

test("docks the 320px sidebar on a touch tablet instead of the drawer", async ({ app, browser }) => {
  await app.open("/b/default");
  const origin = new URL(await browser.url()).origin;
  const tabletBrowser = await chromium.launch();

  try {
    const tablet = await tabletBrowser.newPage({
      viewport: { width: 768, height: 1024 },
      hasTouch: true,
    });

    await tablet.goto(origin + "/b/default");

    const index = await tablet.evaluate(() =>
      Array.from(document.querySelectorAll('aside[aria-label="Sidebar"]')).findIndex(
        (el) => el.getBoundingClientRect().width === 320,
      ),
    );

    if (index < 0) throw new Error("No 320px docked sidebar on the touch tablet");
    const sidebar = tablet.locator('aside[aria-label="Sidebar"]').nth(index);
    await sidebar.waitFor({ state: "visible" });
    const box = await sidebar.boundingBox();

    if (!box) throw new Error("Docked tablet sidebar not visible");
    expect(box.width).toBe(320);
    expect(await tablet.getByRole("button", { name: /^Open navigation/ }).count()).toBe(0);

    const board = sidebar.locator('a[href="/board"]');
    await board.waitFor({ state: "visible" });
    expect((await board.boundingBox())!.height).toBeGreaterThanOrEqual(44);

    // The docked sidebar carries the Sessions groups and the pinned
    // All sessions entry; tapping it leaves the tablet layout behind.
    await sidebar.getByRole("link", { name: "All sessions" }).waitFor({ state: "visible" });
    await sidebar.getByRole("link", { name: "All sessions" }).tap();
    await expect.poll(() => tablet.url()).toContain("/sessions");
  } finally {
    await tabletBrowser.close();
  }
});

test("groups sidebar sessions as Running, Unread, then Recent with status names", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: `Groups ${randomUUID().slice(0, 8)}`, provider: "faux", modelId: "tool" },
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

  // A second unread Session exercises the mobile drawer's touch targets below.
  const { data: drawerUnread } = await createBotSession({
    client,
    path: { botId: bot.id },
    throwOnError: true,
  });

  const drawerUnreadPath = `/b/${bot.id}/s/${drawerUnread.id}`;

  await sendWork(drawerUnread.id, 'bash {"command":"echo drawer-work"}');

  await awaitDone(drawerUnread.id);

  // Running: a gated command that stays busy until cleanup.
  const gate = await mkdtemp(join(tmpdir(), "dex-sidebar-groups-"));
  const { data: running } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  const runningPath = `/b/${bot.id}/s/${running.id}`;

  try {
    await sendWork(
      running.id,
      `bash ${JSON.stringify({ command: `deadline=$((SECONDS+45)); while test -d '${gate}'; do if (( SECONDS >= deadline )); then exit 1; fi; sleep 0.05; done` })}`,
    );

    await app.open("/b/default");
    const sidebar = screen.getByRole("complementary", "Sidebar");

    await expect(
      browser.locator(`#desktop-sidebar a[href="${runningPath}"][aria-label*="Running"]`),
    ).toBeVisible({ timeout: 15_000 });
    await expect(
      browser.locator(`#desktop-sidebar a[href="${unreadPath}"][aria-label*="Unread"]`),
    ).toBeVisible();
    await expect(browser.locator(`#desktop-sidebar a[href="${recentPath}"]`)).toBeVisible();

    const groupOrder = () =>
      browser.evaluate(() =>
        Array.from(document.querySelectorAll('#desktop-sidebar nav[aria-label="Sessions"] [aria-label]'))
          .map((node) => node.getAttribute("aria-label"))
          .filter(
            (label): label is string =>
              label !== null && ["Needs you", "Running", "Unread", "Recent"].includes(label),
          ),
      );

    await expect
      .poll(async () => {
        const labels = await groupOrder();
        const at = (label: string) => labels.indexOf(label);

        return at("Running") >= 0 && at("Running") < at("Unread") && at("Unread") < at("Recent");
      })
      .toBe(true);
    await expect(sidebar.getByRole("link", "All sessions", { exact: true })).toBeVisible();

    // Hierarchy: Bots and Sessions are parallel first-level headings; Running/Unread/Recent are
    // subgroups inside Sessions with no extra indent or left rule. Session rows carry only a
    // status glyph (no repeated Bot avatar), in a column as wide as the Bot avatar, so
    // session titles start exactly where Bot names start.
    await expect(sidebar.getByRole("heading", { name: "Bots" })).toBeVisible();
    await expect(sidebar.getByRole("heading", { name: "Sessions" })).toBeVisible();

    const hierarchy = await browser.evaluate(() => {
      const nav = document.querySelector('#desktop-sidebar nav[aria-label="Sessions"]');
      const runningSection = nav?.querySelector('section[aria-label="Running"]');
      const style = runningSection ? getComputedStyle(runningSection) : null;

      const botNameLeft = document
        .querySelector('#desktop-sidebar nav[aria-label="Bots"] a span.min-w-0')
        ?.getBoundingClientRect().left;

      const sessionTitleLeft = nav
        ?.querySelector('section[aria-label="Running"] a span.min-w-0')
        ?.getBoundingClientRect().left;

      const sidebarLeft = document.getElementById("desktop-sidebar")?.getBoundingClientRect().left;

      const sessionRowHeight = nav
        ?.querySelector('section[aria-label="Running"] a')
        ?.getBoundingClientRect().height;

      const botRowHeight = document
        .querySelector('#desktop-sidebar nav[aria-label="Bots"] a')
        ?.getBoundingClientRect().height;

      return {
        parent: nav?.querySelector("h2")?.textContent,
        subgroups: Array.from(nav?.querySelectorAll("section[aria-label]") ?? []).map((node) =>
          node.getAttribute("aria-label"),
        ),
        runningMarginLeft: style?.marginLeft,
        runningBorderLeftWidth: style?.borderLeftWidth,
        botNameLeft,
        sessionTitleLeft,
        sidebarLeft,
        sessionRowHeight,
        botRowHeight,
        sessionImages: nav?.querySelectorAll("img").length ?? -1,
      };
    });

    expect(hierarchy.parent).toBe("Sessions");
    expect(hierarchy.subgroups.indexOf("Running")).toBeGreaterThanOrEqual(0);
    expect(hierarchy.subgroups.indexOf("Running")).toBeLessThan(hierarchy.subgroups.indexOf("Unread"));
    expect(hierarchy.subgroups.indexOf("Unread")).toBeLessThan(hierarchy.subgroups.indexOf("Recent"));
    expect(hierarchy.runningMarginLeft).toBe("0px");
    expect(hierarchy.runningBorderLeftWidth).toBe("0px");
    expect(hierarchy.sessionImages).toBe(0);
    expect(Math.abs((hierarchy.sessionTitleLeft ?? -1) - (hierarchy.botNameLeft ?? -2))).toBeLessThan(1);
    // Desktop contract (T-101 §2): container 8 + row padding 8 + first column 20 + gap 10 = 46.
    expect(Math.abs((hierarchy.botNameLeft ?? -1) - (hierarchy.sidebarLeft ?? -2) - 46)).toBeLessThan(1);
    expect(Math.abs((hierarchy.sessionTitleLeft ?? -1) - (hierarchy.sidebarLeft ?? -2) - 46)).toBeLessThan(1);
    expect(hierarchy.sessionRowHeight).toBe(36);
    expect(hierarchy.botRowHeight).toBe(36);

    // Mobile drawer at 390px: session rows and both read actions keep 44px touch
    // targets, and tapping Mark read marks without opening the Session.
    await browser.setViewport({ width: 390, height: 844 });
    await app.open("/b/default");
    await screen.getByRole("button", /^Open navigation/).click();
    const drawer = screen.getByRole("dialog", "Navigation");

    await expect(drawer.getByText("Sessions", { exact: true })).toBeVisible({ timeout: 15_000 });

    const drawerRow = browser.locator(`[role="dialog"] a[href="${drawerUnreadPath}"]`);

    const singleButton = browser.locator(
      `[role="dialog"] div.group:has(> a[href="${drawerUnreadPath}"]) > button`,
    );

    const markAllButton = browser.locator('[role="dialog"] button[aria-label="Mark all as read"]');

    const allSessionsLink = browser.locator('[role="dialog"] a[href="/sessions"]');

    // Poll until the drawer's slide-in settles, then every measured target must
    // meet the 44px touch minimum in both dimensions.
    await expect
      .poll(async () => {
        const measured = await Promise.all(
          [drawerRow, singleButton, markAllButton, allSessionsLink].map((target) => target.boundingBox()),
        );

        return Math.min(...measured.map((box) => Math.min(box?.width ?? 0, box?.height ?? 0)));
      })
      .toBeGreaterThanOrEqual(44);

    const urlBefore = await browser.url();

    await singleButton.click();
    await expect(browser.locator(`[role="dialog"] a[href="${drawerUnreadPath}"]`)).toHaveCount(0, {
      timeout: 15_000,
    });
    expect(await browser.url()).toBe(urlBefore);

    await browser.setViewport({ width: 1280, height: 800 });
    await app.open("/b/default");

    // An unread row can be marked read without opening it; it leaves Unread immediately.
    await browser
      .locator(
        `#desktop-sidebar nav[aria-label="Sessions"] div.group:has(> a[href="${unreadPath}"]) > button`,
      )
      .click();
    await expect(browser.locator(`#desktop-sidebar a[href="${unreadPath}"]`)).toHaveCount(0, {
      timeout: 15_000,
    });

    // The compact rail keeps one labelled avatar link per session.
    const separator = sidebar.getByRole("separator", "Resize sidebar");
    await separator.press("Home");
    await expect
      .poll(() =>
        browser.evaluate(() => document.getElementById("desktop-sidebar")?.getBoundingClientRect().width),
      )
      .toBe(52);
    await expect(
      browser.locator(`#desktop-sidebar a[href="${runningPath}"][aria-label*="Running"]`),
    ).toBeVisible();
  } finally {
    await rm(gate, { recursive: true, force: true });
  }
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
    await screen.getByRole("button", /^Open navigation/).click();
    const drawer = screen.getByRole("dialog", "Navigation");
    await expect(drawer.getByText("Bots", { exact: true })).toBeVisible();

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

  const { data: main } = await getMainSession({ client, path: { botId: parent.id }, throwOnError: true });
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

  const path = `/b/${owner.id}/s/${childId}`;
  // Given a child that runs for another Bot, the parent filter still finds one row.
  await app.open("/sessions");
  const link = browser.locator(`main a[href="${path}"]`);
  await expect(link).toHaveCount(1);
  await app.open(`/b/${parent.id}/sessions`);
  await expect(browser).toHaveURL(`/sessions?bot=${parent.id}`);
  await expect(link).toHaveCount(1);
  await link.click();
  await expect(browser).toHaveURL(path);
  // Opening the child records a visit, so the sidebar Recent group now links to it once
  // (the hidden mobile drawer mounts a second copy, so count visible links only).
  // Recent excludes the currently open Session, so step away first, then come back.
  await app.open("/board");
  await expect
    .poll(() =>
      browser.evaluate(
        (href) =>
          [...document.querySelectorAll<HTMLAnchorElement>(`aside a[href="${href}"]`)].filter(
            (anchor) => anchor.getBoundingClientRect().width > 0,
          ).length,
        path,
      ),
    )
    .toBe(1);
  await app.open(path);
  await browser.reload();
  await screen.getByRole("textbox", `Message ${owner.name}`).fill("Owner follow-up");
  await screen.getByRole("button", "Send message", { exact: true }).click();
  await expect(screen.getByText("echo: Owner follow-up", { exact: true })).toBeVisible();
  await app.open(`/b/${parent.id}/sessions`);

  await expect(link).toHaveCount(1);
  await expect(browser.locator(`main li:has(a[href="${path}"])`).getByRole("button")).toHaveCount(0);
});

test("returns keyboard focus to search after Escape", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/board");
  const search = screen.getByRole("button", "Search bots and sessions");
  await search.click();
  await expect(screen.getByRole("dialog", "Search bots and sessions")).toBeVisible();
  await browser.keyboard.press("Escape");
  await expect
    .poll(() => browser.evaluate(() => document.activeElement?.getAttribute("aria-label")))
    .toBe("Search bots and sessions");
});

test("opens automation settings directly without opening the main chat", async ({ app, browser, screen }) => {
  await app.open("/b/default/automations");
  await expect(screen.getByRole("heading", "Automations", { exact: true })).toBeVisible();
  await expect
    .poll(() => browser.evaluate(() => document.querySelectorAll("[inert] [data-chat-width]").length))
    .toBe(0);
});

test("limits the recent picker without hiding older matches", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await browser.route("**/api/bots/default/sessions", (route) =>
    route.fulfill({
      json: {
        sessions: Array.from({ length: 45 }, (_, index) => ({
          id: 100 + index,
          title: index === 0 ? "A singular earlier example" : `Recent example ${index}`,
          channel: "web",
          main: false,
          cwd: "",
          createdAt: index,
          updatedAt: index,
          busy: false,
        })),
      },
    }),
  );
  await app.open("/board");
  await screen.getByRole("button", "Search bots and sessions").click();
  const dialog = screen.getByRole("dialog", "Search bots and sessions");
  await expect(dialog.getByText(/Showing 30 of \d+ sessions/)).toBeVisible();
  await expect(dialog.getByRole("option", /A singular earlier example/)).toBeHidden();
  await dialog.getByRole("combobox").fill("singular earlier");
  await expect(dialog.getByRole("option", /A singular earlier example/)).toBeVisible();
});
