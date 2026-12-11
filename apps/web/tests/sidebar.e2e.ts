import { randomUUID } from "node:crypto";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { chromium } from "playwright-core";
import { createClient } from "../src/api/generated/client";
import {
  archiveSession,
  createBot,
  createBotSession,
  getBoardAttention,
  getMainSession,
  getSessionHistory,
  listSessions,
  sendMessage,
} from "../src/api/generated/sdk.gen";

const sidebarSelector = 'aside[aria-label="Sidebar"]';
const sidebarLink = (path: string) => `${sidebarSelector} a[href="${path}"]`;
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

test("lists a running Session under its Bot in the sidebar and drawer with an icon-only header trigger", async ({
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
  const path = `/b/${bot.id}/s/${session.id}`;
  const row = browser.locator(`#desktop-sidebar a[href="${path}"]`);
  let label = "";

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

    // Given the open wide sidebar, both the row under the Bot and the header status icon show.
    await app.open(`/b/${bot.id}`);
    await expect(row).toHaveAccessibleName(label, { timeout: 15_000 });
    const header = screen.getByRole("button", "Sessions: 1 running", { exact: true });
    await expect(header).toBeVisible();
    await expect(header).toHaveText("");
    await row.click();
    await expect(browser).toHaveURL(path);
    await expect(row).toHaveAttribute("aria-current", "page");

    // A narrow window keeps the running icon and also lists the active Session in the drawer.
    await browser.setViewport({ width: 390, height: 844 });
    await expect(screen.getByRole("button", "Sessions: 1 running", { exact: true })).toBeVisible();
    await screen.getByRole("button", /^Open navigation/).click();
    const drawer = screen.getByRole("dialog", "Navigation");
    await expect(drawer.getByText("Bots", { exact: true })).toBeVisible();
    const drawerRow = browser.locator(`[role="dialog"] ${sidebarLink(path)}`);
    await expect(drawerRow).toHaveAccessibleName(label);

    // A coarse-pointer phone still fits all actions when a draft shows the split run button.
    const phoneBrowser = await chromium.launch();

    try {
      const phone = await phoneBrowser.newPage({
        viewport: { width: 320, height: 760 },
        isMobile: true,
        hasTouch: true,
      });

      await phone.goto(new URL(path, await browser.url()).href);
      await phone.getByRole("textbox", { name: "Add to this run…", exact: true }).fill("Follow up");
      const settings = phone.getByRole("button", { name: "Session settings", exact: true });
      const send = phone.getByRole("button", { name: "Steer this run", exact: true });
      const [settingsBox, sendBox] = await Promise.all([settings.boundingBox(), send.boundingBox()]);

      if (!settingsBox || !sendBox) throw new Error("Composer actions not visible");
      expect(settingsBox.width).toBeGreaterThanOrEqual(44);
      expect(settingsBox.height).toBeGreaterThanOrEqual(44);
      expect(await phone.evaluate(() => document.documentElement.scrollWidth)).toBe(320);
      expect(settingsBox.x + settingsBox.width).toBeLessThanOrEqual(sendBox.x);
      await settings.click();
      await phone.getByRole("dialog", { name: "Session settings", exact: true }).waitFor();
    } finally {
      await phoneBrowser.close();
    }
  } finally {
    await rm(gate, { recursive: true, force: true });
  }

  await browser.setViewport({ width: 1280, height: 800 });
  const idleLabel = label.replace(/Running$/, "Idle");

  await expect(row).toHaveAccessibleName(idleLabel, { timeout: 15_000 });
  await app.open(`/b/${bot.id}`);
  await expect(row).toHaveAccessibleName(idleLabel);
  await row.click();
  await expect(browser).toHaveURL(path);
});

test("keeps sidebar order while work finishes, is read, and the page reloads", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1280, height: 800 });
  await app.open("/board");
  const client = createClient({ baseUrl: new URL(await browser.url()).origin });

  const { data: bot } = await createBot({
    client,
    body: { name: `Work ${randomUUID().slice(0, 8)}`, provider: "faux", modelId: "tool", runnerId: "local" },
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
  const rowA = browser.locator(sidebarLink(pathA));
  const rowB = browser.locator(sidebarLink(pathB));

  const order = () =>
    expect
      .poll(() =>
        browser.evaluate(
          ({ sidebar, prefix }) =>
            Array.from(document.querySelectorAll(`${sidebar} a[href^="${prefix}"]`), (row) =>
              row.getAttribute("href"),
            ),
          { sidebar: sidebarSelector, prefix: `/b/${bot.id}/s/` },
        ),
      )
      .toEqual([pathA, pathB]);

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
    await expect(rowA).toHaveAccessibleName(/, Running$/, { timeout: 15_000 });
    await rowB.click();
    await expect(browser).toHaveURL(pathB);
    await expect(rowB).toHaveAccessibleName(/, Idle$/, { timeout: 15_000 });
    await send('bash {"command":"echo newer work"}');
    await expect(screen.getByText("tool: newer work", { exact: true })).toBeVisible({ timeout: 15_000 });
    await expect(rowB).toHaveAccessibleName(/, Idle$/, { timeout: 15_000 });
    await order();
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

  // Either unread outcome is valid: the internal turn for the child result may fail in faux/tool.
  await expect(rowA).toHaveAccessibleName(/, (Done|Failed)$/, { timeout: 15_000 });
  await order();
  await rowA.hover();
  await browser.locator(`${sidebarLink(pathA)} + button`).click();
  await expect(rowA).toHaveAccessibleName(/, Idle$/, { timeout: 15_000 });
  await order();
  await rowA.click();
  await expect(browser).toHaveURL(pathA);
  await order();
  await browser.reload();
  await expect(browser).toHaveURL(pathA);
  await order();
});

test("keeps a finished Session in the sidebar when the Owner opens it or marks it as read", async ({
  app,
  browser,
  screen,
}) => {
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
  const read = await finished("second result");

  // Then both stay under the Bot as unread results.
  await app.open(`/b/${bot.id}`);
  const openedPath = `/b/${bot.id}/s/${opened.id}`;
  const readPath = `/b/${bot.id}/s/${read.id}`;
  const openedRow = browser.locator(sidebarLink(openedPath));
  const readRow = browser.locator(sidebarLink(readPath));

  await expect(openedRow).toHaveAccessibleName(`${opened.title}, Done`, { timeout: 15_000 });
  await expect(readRow).toHaveAccessibleName(`${read.title}, Done`);

  // When the Owner opens one, then the same row becomes idle.
  await openedRow.click();
  await expect(browser).toHaveURL(openedPath);
  await expect(openedRow).toHaveAccessibleName(`${opened.title}, Idle`, { timeout: 15_000 });

  // When the Owner marks the other as read, then it becomes idle without opening it.
  await readRow.hover();
  const markRead = browser.locator(`${sidebarLink(readPath)} + button`);

  await expect(markRead).toHaveAccessibleName(`Mark ${read.title} as read`);
  await markRead.click();
  await expect(readRow).toHaveAccessibleName(`${read.title}, Idle`, { timeout: 15_000 });
  await expect(browser).toHaveURL(openedPath);

  // An archived Session is outside both lists. Opening it from All sessions still selects it.
  await archiveSession({ client, path: { botId: bot.id, sessionId: read.id }, throwOnError: true });
  await screen.getByRole("button", "Sessions", { exact: true }).click();
  await screen.getByRole("link", "All sessions", { exact: true }).click();
  await screen.getByRole("button", "Show archived", { exact: true }).click();
  await browser.locator(`main a[href="${readPath}"]`).click();
  await expect(readRow).toHaveAccessibleName(read.title);
  await expect(readRow).toHaveAttribute("aria-current", "page");

  // The existing clock expires the idle row even when Board has not updated its cached candidates.
  await browser.clock.setSystemTime(Date.now() + 8 * 24 * 60 * 60 * 1000);
  await browser.clock.runFor(15_000);
  await expect(openedRow).toHaveCount(0);

  await screen.getByRole("button", "Sessions", { exact: true }).click();
  await screen.getByRole("link", "All sessions", { exact: true }).click();
  await screen
    .getByRole("region", "All sessions")
    .getByRole("link", /^first result/)
    .click();
  await expect(browser).toHaveURL(openedPath);
  await expect(openedRow).toHaveAttribute("aria-current", "page");
  await browser.reload();
  await expect(openedRow).toHaveAttribute("aria-current", "page");
  await app.open(`/b/${bot.id}`);
  await expect(openedRow).toHaveCount(0);
});

test("shows a background child only while open until the Owner sends it a message", async ({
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
  const row = browser.locator(sidebarLink(path));

  // Direct links and history can reopen the child without keeping it in the sidebar.
  await app.open(path);
  await expect(row).toHaveAttribute("aria-current", "page");
  await app.open(`/b/${parent.id}/sessions`);
  await expect(row).toHaveCount(0);
  await browser.locator(`main a[href="${path}"]`).click();
  await expect(browser).toHaveURL(path);
  await expect(row).toHaveAttribute("aria-current", "page");
  await browser.reload();
  await expect(row).toHaveAttribute("aria-current", "page");
  await app.open(`/b/${parent.id}/sessions`);
  await expect(row).toHaveCount(0);
  await browser.locator(`main a[href="${path}"]`).click();
  await expect(browser).toHaveURL(path);
  await screen.getByRole("textbox", `Message ${owner.name}`).fill("Owner follow-up");
  await screen.getByRole("button", "Send message", { exact: true }).click();
  await expect(screen.getByText("echo: Owner follow-up", { exact: true })).toBeVisible();
  await app.open(`/b/${parent.id}`);
  await expect(row).toHaveCount(1);
  await expect(
    browser.locator(`${sidebarSelector} div:has(> a[href="/b/${owner.id}"]) a[href="${path}"]`),
  ).toHaveCount(1);
  await expect(browser.locator(sidebarLink(`/b/${parent.id}/s/${childId}`))).toHaveCount(0);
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
