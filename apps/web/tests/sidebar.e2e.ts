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

test("phone Back returns from Chat to the Bots tab", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/bots");
  const tabs = screen.getByRole("navigation", "Primary navigation");
  await expect(tabs.getByRole("link", "Bots", { exact: true })).toHaveAttribute("aria-current", "page");
  await screen.getByRole("link", { name: /^Dex/ }).click();
  await expect(browser).toHaveURL("/b/default");
  await expect(tabs).toBeHidden();
  await expect(screen.getByRole("button", /^Open navigation/)).toBeHidden();
  await screen.getByRole("link", "Back to Bots").click();
  await expect(browser).toHaveURL("/bots");
  await expect(tabs).toBeVisible();
});

test("phone Chat keeps Bot settings in More for child Sessions", async ({ app, browser, screen }) => {
  await browser.setViewport({ width: 390, height: 844 });
  await app.open("/b/default");
  await screen.getByRole("button", { name: /^Switch session: Dex, Main chat$/ }).click();
  const sheet = screen.getByRole("dialog", "Search bots and sessions");
  await sheet.getByRole("button", { name: "New session", exact: true }).click();
  await expect(browser).toHaveURL(/\/b\/default\/s\/\d+$/);
  const session = await browser.url();
  const more = screen.getByRole("button", "More", { exact: true });
  await more.click();
  await screen.getByRole("menuitem", { name: "Artifacts", exact: true }).click();
  await expect(browser).toHaveURL(/\/artifacts\?bot=default$/);
  await browser.evaluate(() => history.back());
  await expect(browser).toHaveURL(session);
  await more.click();
  await screen.getByRole("menuitem", /^Bot settings/).click();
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
  await expect(links).toHaveCount(3);
  await expect(links.nth(0)).toContainText("Board");
  await expect(links.nth(1)).toHaveText("Artifacts");
  await expect(links.nth(2)).toHaveText("Integrations");

  await screen.getByRole("button", "More", { exact: true }).click();
  await screen.getByRole("menuitem", "Artifacts", { exact: true }).click();
  await expect(browser).toHaveURL("/artifacts?bot=default");
  const artifacts = workspace.getByRole("link", "Artifacts", { exact: true });
  await artifacts.click();
  await expect(browser).toHaveURL("/artifacts");
  await expect(artifacts).toHaveAttribute("aria-current", "page");
});

test("resizes the desktop sidebar and keeps its icon rail on tablet", async ({ app, browser, screen }) => {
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
  await expectWidth(52);
  const expand = await beginDrag();
  await browser.mouse.move(expand.left + 210, expand.y);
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

  const cancel = await beginDrag();
  await browser.mouse.move(cancel.left + 430, cancel.y);
  await expectWidth(380);
  await browser.mouse.move(cancel.left + 120, cancel.y);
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
  await screen.getByRole("button", /^Open navigation/).click();
  const drawer = screen.getByRole("dialog", "Navigation");
  await expect(drawer.getByText("Search", { exact: true })).toBeVisible();
  await expect(drawer.getByText("Bots", { exact: true })).toBeVisible();
  await expect(drawer.getByRole("button", "New bot")).toBeVisible();
  await expect(drawer.getByRole("link", /^Dex\b/)).toBeVisible();
  await expect(drawer.getByText("Integrations", { exact: true })).toBeVisible();
  await expect(drawer.getByRole("separator", "Resize sidebar")).toHaveCount(0);
  await browser.setViewport({ width: 390, height: 800 });
  await expect(drawer).toBeHidden();
  await expect(screen.getByRole("link", "Back to Bots")).toBeVisible();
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

    // The docked sidebar keeps the fixed footer; tapping Settings leaves the chat.
    await sidebar.getByRole("link", { name: "Settings", exact: true }).waitFor({ state: "visible" });
    await sidebar.getByRole("link", { name: "Settings", exact: true }).tap();
    await expect.poll(() => tablet.url()).toContain("/settings/general");
  } finally {
    await tabletBrowser.close();
  }
});

test("opens every Bot choice even when the current Bot has no child sessions", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });
  const prefix = `Switcher fixture ${randomUUID().slice(0, 8)}`;

  const bots = await Promise.all(
    Array.from({ length: 10 }, (_, index) =>
      createBot({
        client,
        body: { name: `${prefix} ${index}`, provider: "faux", modelId: "echo" },
        throwOnError: true,
      }),
    ),
  );

  const first = bots[0].data;

  await app.open(`/b/${first.id}`);
  await screen.getByRole("button", { name: `Switch session: ${first.name}, Main chat` }).click();
  const switcher = browser.locator('[data-testid="session-switcher"]');
  await expect(switcher.getByRole("link", { name: "All sessions · 0" })).toBeVisible();
  const options = screen.getByRole("button", { name: new RegExp(`^Show ${prefix}`) });
  await expect(options).toHaveCount(10);
  const scope = switcher.getByRole("group", "Bot scope");

  async function checkRows(columns: number) {
    const rows = await browser.evaluate(() => {
      const group = document.querySelector('[aria-label="Bot scope"]')!;
      const bounds = group.getBoundingClientRect();
      const lines = new Map<number, DOMRect[]>();

      for (const button of group.querySelectorAll("button")) {
        const rect = button.getBoundingClientRect();
        lines.set(rect.top, [...(lines.get(rect.top) ?? []), rect]);
      }

      return Array.from(lines.values(), (line) => ({
        count: line.length,
        offset: line[0]!.left + line.at(-1)!.right - bounds.left - bounds.right,
      }));
    });

    expect(rows[0]?.count).toBe(columns);
    expect(rows.length).toBeGreaterThan(1);

    for (const row of rows) expect(Math.abs(row.offset)).toBeLessThan(2);
  }

  const strip = await browser.evaluate(() => {
    const group = document.querySelector('[aria-label="Bot scope"]')!;
    const bounds = group.getBoundingClientRect();
    const buttons = Array.from(group.querySelectorAll("button"), (button) => button.getBoundingClientRect());

    return {
      lines: new Set(buttons.map((rect) => Math.round(rect.top))).size,
      height: bounds.height,
      buttonHeight: Math.max(...buttons.map((rect) => rect.height)),
      inside: buttons.every((rect) => rect.top >= bounds.top - 1 && rect.bottom <= bounds.bottom + 1),
      scrollable: group.scrollWidth > group.clientWidth,
    };
  });

  expect(strip.lines).toBe(1);
  expect(strip.height).toBeLessThanOrEqual(40);
  expect(strip.buttonHeight).toBeLessThanOrEqual(40);
  expect(strip.inside).toBe(true);
  expect(strip.scrollable).toBe(true);
  await browser.keyboard.press("Escape");
  await expect(switcher).toBeHidden();

  // Start at All. Locator clicks can scroll a clipped Bot into view.
  async function clickVisible(button: typeof scope) {
    const box = (await button.boundingBox())!;
    const x = box.x + box.width / 2;
    const y = box.y + box.height / 2;

    const hit = await browser.evaluate(
      (point) =>
        document.elementFromPoint(point.x, point.y)?.closest("button")?.getAttribute("aria-label") ?? null,
      { x, y },
    );

    expect(hit).toBe(await button.getAttribute("aria-label"));
    await browser.mouse.move(x, y);
    await browser.mouse.down();
    await browser.mouse.up();
  }

  async function pageTo(target: typeof scope, direction: "left" | "right") {
    const arrow = switcher.getByRole("button", `Scroll bots ${direction}`);
    await expect(arrow).toBeVisible();
    const bounds = (await scope.boundingBox())!;
    await expect
      .poll(async () => {
        const box = (await target.boundingBox())!;

        if (box.x >= bounds.x && box.x + box.width <= bounds.x + bounds.width) return true;

        await clickVisible(arrow);

        return false;
      })
      .toBe(true);
    await clickVisible(target);
    await expect(target).toHaveAttribute("aria-pressed", "true");
    await expect(switcher.getByRole("textbox")).toBeFocused();
  }

  await clickVisible(screen.getByRole("button", "Search bots and sessions"));
  const all = scope.getByRole("button", "Show all bots");
  await expect(all).toHaveAttribute("aria-pressed", "true");
  const end = scope.getByRole("button").last();
  const endName = (await end.textContent())!;
  const pinned = switcher.getByTestId("switcher-pinned-main");
  await pageTo(end, "right");
  await expect(pinned).toContainText(endName);
  await pageTo(all, "left");
  await expect(pinned).toContainText(first.name);
  await expect(switcher.getByRole("link", /^All sessions · /)).toHaveAttribute("href", "/sessions");
  await browser.keyboard.press("Escape");
  await expect(switcher).toBeHidden();

  await browser.setViewport({ width: 390, height: 844 });
  await app.open(`/b/${first.id}`);
  await screen.getByRole("button", { name: `Switch session: ${first.name}, Main chat` }).click();
  await checkRows(5);
  const input = switcher.getByRole("textbox");
  await input.press("Control+j");
  await input.press("ArrowLeft");
  const selected = browser.locator('[aria-label="Bot scope"] button[aria-pressed="true"]');
  await expect(selected).not.toHaveAttribute("aria-label", "Show all bots");
  const box = (await selected.boundingBox())!;
  const bounds = (await scope.boundingBox())!;
  expect(bounds.height).toBeLessThan(box.height * 3);
  expect(box.y).toBeGreaterThanOrEqual(bounds.y);
  expect(box.y + box.height).toBeLessThanOrEqual(bounds.y + bounds.height);
  expect(box.x).toBeGreaterThanOrEqual(0);
  expect(box.x + box.width).toBeLessThanOrEqual(390);
  const last = options.last();
  await last.click({ timeout: 5000 });
  await expect(last).toHaveAttribute("aria-pressed", "true");
  await expect(switcher.getByRole("textbox")).toBeFocused();
  await expect(switcher).toBeVisible();

  // A wide native window uses the desktop dialog with touch targets.
  await browser.addInitScript(() => {
    Object.defineProperty(navigator, "userAgent", { value: "DexWorkspace/1 DexPlatform/iOS DexShell/2" });
  });
  await browser.setViewport({ width: 844, height: 390 });
  await app.open(`/b/${first.id}`);
  await screen.getByRole("button", { name: `Switch session: ${first.name}, Main chat` }).press("Meta+k");
  await expect(browser.locator("html.dex-mobile")).toHaveCount(1);
  await expect(all).toHaveAttribute("aria-pressed", "true");

  async function checkTouchTarget(target: typeof scope) {
    const rect = (await target.boundingBox())!;
    expect(rect.width).toBeGreaterThanOrEqual(44);
    expect(rect.height).toBeGreaterThanOrEqual(44);

    const edges = await browser.evaluate(({ x, y, width, height }) => {
      const cx = x + width / 2;
      const cy = y + height / 2;
      const hit = (a: number, b: number) => document.elementFromPoint(a, b)?.closest("button, a");
      const center = hit(cx, cy);

      return (
        !!center &&
        [hit(cx - 21.5, cy), hit(cx + 21.5, cy), hit(cx, cy - 21.5), hit(cx, cy + 21.5)].every(
          (node) => node === center,
        )
      );
    }, rect);

    expect(edges).toBe(true);
  }

  await checkTouchTarget(switcher.getByRole("button", "Scroll bots right"));
  await checkTouchTarget(all);
  await checkTouchTarget(switcher.getByRole("link", /^All sessions · /));
  await pageTo(end, "right");
  await checkTouchTarget(end);
  await checkTouchTarget(switcher.getByRole("button", "Scroll bots left"));
  await pageTo(all, "left");
});

test("Session Switcher shows statuses, marks unread without navigating, and searches", async ({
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
    await screen.getByRole("button", { name: /^Switch session: Dex, Main chat$/ }).click();
    const switcher = browser.locator('[data-testid="session-switcher"]');
    await expect(switcher.getByRole("button", { name: "New session", exact: true })).toBeVisible();
    await expect(switcher.getByRole("link", "Back to Dex")).toHaveCount(0);
    const botOption = screen.getByRole("button", { name: `Show ${bot.name} sessions` });
    await botOption.click();
    await expect(switcher.getByRole("link", `Open ${bot.name}`)).toBeVisible();

    const runningRow = browser.locator(
      `[data-testid="session-switcher"] nav[aria-label="Sessions"] a[href="${runningPath}"]`,
    );

    const unreadRow = browser.locator(
      `[data-testid="session-switcher"] nav[aria-label="Sessions"] a[href="${unreadPath}"]`,
    );

    const recentRow = browser.locator(
      `[data-testid="session-switcher"] nav[aria-label="Sessions"] a[href="${recentPath}"]`,
    );

    await expect(runningRow).toBeVisible({ timeout: 15_000 });
    await expect(runningRow).toHaveAttribute("aria-label", /Running/);
    await expect(unreadRow).toHaveAttribute("aria-label", /Unread/);
    await expect(recentRow).toBeVisible();
    await expect(switcher.getByRole("link", { name: /All sessions · 3/ })).toHaveAttribute(
      "href",
      `/sessions?bot=${bot.id}`,
    );

    // One unread row can be marked read without leaving the current Session.
    const urlBefore = await browser.url();

    const singleButton = browser.locator(
      `[data-testid="session-switcher"] div:has(> a[href="${unreadPath}"]) > button[aria-label^="Mark "]`,
    );

    await singleButton.click();
    await expect(singleButton).toHaveCount(0, { timeout: 15_000 });
    await expect(unreadRow).not.toHaveAttribute("aria-label", /Unread/);
    expect(await browser.url()).toBe(urlBefore);

    // Search filters the same tree and returns every match, with a clear empty state.
    const search = switcher.getByRole("textbox", "Search bots and sessions");
    await search.fill(`Session #${running.id}`);
    await expect(runningRow).toBeVisible();

    await search.fill("no-such-session");
    await expect(switcher.getByText("No matching sessions.", { exact: true })).toBeVisible();
    await switcher.getByRole("button", "Clear search", { exact: true }).click();
    await expect(runningRow).toBeVisible();
    await sendWork(unreadSession.id, 'bash {"command":"echo another-unread-result"}');
    await awaitDone(unreadSession.id);
    await expect(unreadRow).toHaveAttribute("aria-label", /Unread/, { timeout: 15_000 });
    await expect(switcher.getByRole("button", /Mark all read/)).toBeVisible({ timeout: 15_000 });
    await switcher.getByRole("button", /Mark all read/).click();
    await expect(switcher.getByRole("button", /Mark all read/)).toHaveCount(0);
    await browser.keyboard.press("Escape");

    await expect(switcher).toHaveCount(0);

    // New session uses secondary emphasis and opens the created Session.
    await screen.getByRole("button", { name: /^Switch session: Dex, Main chat$/ }).click();
    await screen.getByRole("button", { name: `Show ${bot.name} sessions` }).click();

    const newSessionButton = browser
      .locator('[data-testid="session-switcher"]')
      .getByRole("button", { name: "New session", exact: true });

    await expect(newSessionButton).toHaveAttribute("data-emphasis", "secondary");
    await newSessionButton.click();
    await expect(browser).toHaveURL(new RegExp(`/b/${bot.id}/s/\\d+$`));
  } finally {
    await rm(gate, { recursive: true, force: true });
  }
});

test("Session Switcher opens from the title and supports the Bot Main link, ⌘[/⌘] cycling, and mobile Main return", async ({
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

  const trigger = screen.getByRole("button", { name: new RegExp(`^Switch session: ${botA.name}, `) });
  const switcher = browser.locator('[data-testid="session-switcher"]');

  // Clicking the title opens the focused palette. Escape restores the trigger.
  await trigger.click();
  await expect(switcher.getByTestId("switcher-pinned-main")).toBeVisible();
  await expect(switcher.getByRole("textbox", "Search bots and sessions")).toBeFocused();
  await browser.keyboard.press("Escape");
  await expect(switcher).toHaveCount(0);
  await expect(trigger).toBeFocused();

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

  await screen.getByRole("button", { name: new RegExp(`^Switch session: ${botA.name}, Main chat$`) }).click();
  await browser
    .locator(`[data-testid="session-switcher"] nav[aria-label="Sessions"] a[href="${pathD}"]`)
    .click();
  await expect(browser).toHaveURL(pathD);
  await expect(screen.getByRole("textbox", `Message ${botA.name}`)).toBeVisible();

  // Clicking the left Bot avatar/name link returns to Main chat in 1 step and clears the old cycle.
  await screen.getByRole("link", { name: `Back to ${botA.name} Main chat` }).click();
  await expect(browser).toHaveURL(`/b/${botA.id}`);
  await browser.keyboard.press("Control+[");
  await expect(browser).toHaveURL(pathD);

  // Mobile Bottom Sheet pins Main chat for 1-tap return from a non-Main session.
  await browser.setViewport({ width: 390, height: 844 });
  await app.open(pathB);
  await expect(screen.getByRole("textbox", `Message ${botA.name}`)).toBeVisible();
  await screen.getByRole("button", { name: new RegExp(`^Switch session: ${botA.name}, `) }).click();
  await expect(switcher.getByTestId("switcher-pinned-main")).toBeVisible();
  await switcher.getByTestId("switcher-pinned-main").getByRole("link").click();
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
    await expect(screen.getByRole("link", "Back to Bots")).toBeVisible();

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
  // Given a child that runs for another Bot, the parent filter still finds one row.
  await app.open("/sessions");
  const link = browser.locator(`main a[href="${path}"]`);
  await expect(link).toHaveCount(1);
  await app.open(`/b/${parent.id}/sessions`);
  await expect(browser).toHaveURL(`/sessions?bot=${parent.id}`);
  await expect(link).toHaveCount(1);
  await link.click();
  await expect(browser).toHaveURL(path);
  // The parent Bot's Session Switcher lists the cross-Bot child once and opens it on its
  // executing Bot.
  await app.open(`/b/${parent.id}`);
  await screen
    .getByRole("button", { name: new RegExp(`^Switch session: ${parent.name}, Main chat$`) })
    .click();
  const switcher = browser.locator('[data-testid="session-switcher"]');

  const childLink = browser.locator(
    `[data-testid="session-switcher"] nav[aria-label="Sessions"] a[href="${path}"]`,
  );

  const children = switcher.getByRole("button", { name: /1 child session$/ });
  await expect(children).toHaveAttribute("aria-expanded", "false");
  await expect(childLink).toHaveCount(0);
  await children.click();
  await expect(children).toHaveAttribute("aria-expanded", "true");
  await expect(childLink).toHaveCount(1);
  const input = switcher.getByRole("textbox", "Search bots and sessions");
  await input.fill(title);
  await expect(childLink).toHaveCount(1);
  await input.press("ArrowDown");
  await input.press("Enter");
  await expect(browser).toHaveURL(path);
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
  await expect(dialog.getByText(/Showing 30 of \d+ recent sessions/)).toBeVisible();
  await expect(dialog.getByRole("link", /A singular earlier example/)).toBeHidden();
  await dialog.getByRole("textbox", "Search bots and sessions").fill("singular earlier");
  await expect(dialog.getByRole("link", /A singular earlier example/)).toBeVisible();
});

test("keeps the portrait tablet sidebar choice while typing", async ({ app, browser }) => {
  // Given a touch tablet in portrait with the sidebar collapsed.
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
    const sidebar = page.locator('aside[aria-label="Sidebar"]:visible');
    const collapse = sidebar.getByRole("button", { name: "Collapse sidebar" });
    const show = page.getByRole("button", { name: "Show sidebar", exact: true });
    await collapse.tap();
    await show.waitFor();

    async function checkToggle() {
      const box = (await show.boundingBox())!;
      const search = (await sidebar.getByRole("button", { name: "Search bots and sessions" }).boundingBox())!;

      for (const item of [
        search,
        (await sidebar.locator('a[href="/board"]').boundingBox())!,
        (await sidebar.locator(`a[href="/b/${bot.id}"]`).boundingBox())!,
      ]) {
        expect(Math.abs(box.x + box.width / 2 - item.x - item.width / 2)).toBeLessThan(1);
      }

      expect(Math.min(box.width, box.height)).toBeGreaterThanOrEqual(44);
      expect(box.y + box.height).toBeLessThanOrEqual(search.y);
      const header = page.locator(".dex-chat-titlebar");
      const title = (await header.getByRole("button", { name: /^Switch session:/ }).boundingBox())!;
      const avatar = (await header.getByRole("link", { name: "Tablet Main chat" }).boundingBox())!;

      for (const item of [title, avatar]) {
        expect(Math.abs(box.y + box.height / 2 - item.y - item.height / 2)).toBeLessThanOrEqual(1);
      }
    }

    await checkToggle();
    // When the keyboard reduces the height, even below the tablet breakpoint.
    const composer = page.getByRole("textbox", { name: /^Message / }).first();

    async function checkHeight(height: number, width: number) {
      await page.setViewportSize({ width: 768, height });
      await page.evaluate(
        () =>
          new Promise<void>((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))),
      );
      // Then chat keeps focus and the sidebar keeps its width and toggle.
      expect((await sidebar.boundingBox())!.width).toBe(width);
      expect(await (width === 52 ? show : collapse).isVisible()).toBe(true);

      if (width === 52) await checkToggle();
      expect(await composer.evaluate((field) => field === document.activeElement)).toBe(true);
    }

    async function typeAtWidth(width: number) {
      await composer.tap();
      await checkHeight(671, width);
      await checkHeight(500, width);
      await checkHeight(499, width);
      await checkHeight(1152, width);
      await checkHeight(480, width);
      await checkHeight(1152, width);
    }

    await typeAtWidth(52);
    await show.tap();
    await typeAtWidth(320);
    await page.addStyleTag({ content: ":root { --dex-safe-top: 24px; --dex-safe-left: 20px; }" });
    const expanded = (await collapse.boundingBox())!;

    expect(expanded.x).toBeGreaterThanOrEqual(20);
    expect(expanded.y).toBeGreaterThanOrEqual(24);
    await collapse.tap();
    await checkToggle();
    await composer.tap();
    await checkHeight(671, 52);
    await checkHeight(1152, 52);
    await page.setViewportSize({ width: 960, height: 720 });
    await expect.poll(async () => (await sidebar.boundingBox())?.width).toBe(320);

    async function rotateToPortrait() {
      await composer.tap();

      // The screen rotates while the keyboard still covers the bottom of the page.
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
      expect(await composer.evaluate((field) => field === document.activeElement)).toBe(true);
      await session.send("Emulation.clearDeviceMetricsOverride");
    }

    await rotateToPortrait();
    await page.setViewportSize({ width: 1152, height: 768 });
    await rotateToPortrait();
    await page.setViewportSize({ width: 768, height: 1152 });
    await show.waitFor();
  } finally {
    await instance.close();
  }
});
