import { randomUUID } from "node:crypto";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import { createBot, createBotSession, getBoardAttention, sendMessage } from "../src/api/generated/sdk.gen";

const separatorSelector = '[aria-label="Resize sidebar"]';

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
  await expect(drawer.getByText("Dex", { exact: true })).toBeVisible();
  await expect(drawer.getByText("Integrations", { exact: true })).toBeVisible();
  await expect(drawer.getByRole("separator", "Resize sidebar")).toHaveCount(0);
  await browser.setViewport({ width: 1024, height: 800 });
  await expect(drawer).toBeHidden();
  await expectWidth(52);
});

test("lists a running Session under its Bot in the sidebar and drawer while keeping the header pill", async ({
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
      runnerId: "local",
    },
    throwOnError: true,
  });

  const { data: session } = await createBotSession({ client, path: { botId: bot.id }, throwOnError: true });
  // A running Session does not add to the Board count that other tests read.
  const gate = await mkdtemp(join(tmpdir(), "dex-sidebar-e2e-"));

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

    // The title can be blank, so read the label from the same data the sidebar uses.
    let label = "";

    await expect
      .poll(
        async () => {
          const { data: board } = await getBoardAttention({ client, throwOnError: true });
          const running = board.sessions.find((item) => item.id === session.id && item.busy);

          label = running ? `${running.title.trim() || `Session #${running.id}`}, Running` : "";

          return label;
        },
        { timeout: 15_000 },
      )
      .not.toBe("");

    // Given the open wide sidebar, both the row under the Bot and the header running pill show.
    await app.open(`/b/${bot.id}`);
    const row = screen.getByRole("complementary", "Sidebar").getByRole("link", label, { exact: true });
    await expect(row).toBeVisible({ timeout: 15_000 });
    await expect(screen.getByRole("button", "Sessions: 1 running", { exact: true })).toBeVisible();
    await row.click();
    await expect(browser).toHaveURL(`/b/${bot.id}/s/${session.id}`);
    await expect(row).toHaveAttribute("aria-current", "page");

    // A narrow window keeps the running pill and also lists the active Session in the drawer.
    await browser.setViewport({ width: 390, height: 844 });
    await expect(screen.getByRole("button", "Sessions: 1 running", { exact: true })).toBeVisible();
    await screen.getByRole("button", /^Open navigation/).click();
    const drawer = screen.getByRole("dialog", "Navigation");
    await expect(drawer.getByText("Bots", { exact: true })).toBeVisible();
    await expect(drawer.getByRole("link", label, { exact: true })).toBeVisible();

    // A coarse-pointer phone still fits all actions when a draft shows the split run button.
    const phoneBrowser = await chromium.launch();

    try {
      const phone = await phoneBrowser.newPage({
        viewport: { width: 320, height: 760 },
        isMobile: true,
        hasTouch: true,
      });

      const path = new URL(await browser.url()).origin + `/b/${bot.id}/s/${session.id}`;
      await phone.goto(path);
      await phone.getByRole("textbox", { name: "Add to this run…", exact: true }).fill("Follow up");
      const settings = phone.getByRole("button", { name: "Session settings", exact: true });
      const send = phone.getByRole("button", { name: "Steer this run", exact: true });
      const [settingsBox, sendBox] = await Promise.all([settings.boundingBox(), send.boundingBox()]);

      if (!settingsBox || !sendBox) throw new Error("Composer actions not visible");
      expect(settingsBox.width).toBeGreaterThanOrEqual(44);
      expect(settingsBox.x + settingsBox.width).toBeLessThanOrEqual(sendBox.x);
      await settings.click();
      await phone.getByRole("dialog", { name: "Session settings", exact: true }).waitFor();
    } finally {
      await phoneBrowser.close();
    }
  } finally {
    await rm(gate, { recursive: true, force: true });
  }
});

test("keeps a finished Session in the sidebar until the Owner opens or dismisses it", async ({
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
      name: `Results ${randomUUID().slice(0, 8)}`,
      provider: "faux",
      modelId: "echo",
      runnerId: "local",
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
  const dismissed = await finished("second result");

  // Then both stay under the Bot as unread results.
  await app.open(`/b/${bot.id}`);
  const sidebar = screen.getByRole("complementary", "Sidebar");
  const openedRow = sidebar.getByRole("link", `${opened.title}, Done`, { exact: true });
  const dismissedRow = sidebar.getByRole("link", `${dismissed.title}, Done`, { exact: true });
  await expect(openedRow).toBeVisible({ timeout: 15_000 });
  await expect(dismissedRow).toBeVisible();

  // When the Owner opens one, then it leaves the sidebar.
  await openedRow.click();
  await expect(browser).toHaveURL(`/b/${bot.id}/s/${opened.id}`);
  await expect(openedRow).toHaveCount(0, { timeout: 15_000 });

  // When the Owner dismisses the other, then it leaves the sidebar without opening it.
  await dismissedRow.hover();
  await sidebar.getByRole("button", `Dismiss ${dismissed.title}`, { exact: true }).click();
  await expect(dismissedRow).toHaveCount(0, { timeout: 15_000 });
  await expect(browser).toHaveURL(`/b/${bot.id}/s/${opened.id}`);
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
          title: index === 0 ? "A singular archived example" : `Recent example ${index}`,
          channel: "web",
          main: false,
          readOnly: false,
          cwd: "",
          createdAt: index,
          updatedAt: index,
          busy: false,
          archivedAt: index === 0 ? 1 : 0,
        })),
      },
    }),
  );
  await app.open("/board");
  await screen.getByRole("button", "Search bots and sessions").click();
  const dialog = screen.getByRole("dialog", "Search bots and sessions");
  await expect(dialog.getByText(/Showing 30 of \d+ sessions/)).toBeVisible();
  await expect(dialog.getByRole("option", /A singular archived example/)).toBeHidden();
  await dialog.getByRole("combobox").fill("singular archived");
  await expect(dialog.getByRole("option", /A singular archived example/)).toBeVisible();
});
