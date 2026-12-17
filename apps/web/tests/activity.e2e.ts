import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { createClient } from "../src/api/generated/client";
import {
  createAutomation,
  createBot,
  createBotSession,
  getBoardAttention,
  listBots,
  runAutomation,
  sendMessage,
  updateBot,
} from "../src/api/generated/sdk.gen";

function fixture(url: string) {
  const client = createClient({ baseUrl: new URL(url).origin });

  const bot = async (name: string, modelId = "echo") =>
    (
      await createBot({
        client,
        body: { name, provider: "faux", modelId, runnerId: "local" },
        throwOnError: true,
      })
    ).data;

  const send = (botId: string, sessionId: number, content: string) =>
    sendMessage({
      client,
      path: { botId, sessionId },
      body: { id: crypto.randomUUID(), text: content },
      throwOnError: true,
    });

  const attention = async () => (await getBoardAttention({ client, throwOnError: true })).data;

  const newSession = async (botId: string, content: string, state: "done" | "failed" = "done") => {
    const { data: row } = await createBotSession({ client, path: { botId }, throwOnError: true });
    await send(botId, row.id, content);
    await expect
      .poll(
        async () =>
          (await attention()).sessions.find((session) => session.botId === botId && session.id === row.id)
            ?.state,
        { timeout: 15_000 },
      )
      .toBe(state);

    return { id: row.id, path: `/b/${botId}/s/${row.id}` };
  };

  return { client, bot, send, attention, newSession };
}

test("shows persistent top-bar Activity and unified chat header controls across viewports", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/board");
  const f = fixture(await browser.url());
  const bot = await f.bot("Headers");
  const row = await f.newSession(bot.id, "Review header controls");

  // Desktop expanded sidebar: sidebar omits Sessions and inline Bot actions; top bar always shows
  // [Bot ▾], New isolated session, 0-state Session artifacts, Wide reading width, and Sessions pill.
  await browser.setViewport({ width: 1440, height: 880 });
  await app.open(`/b/${bot.id}`);
  await expect(browser.locator('#desktop-sidebar nav[aria-label="Workspace"] a')).toHaveCount(4);
  await expect(browser.locator('#desktop-sidebar nav[aria-label="Sessions"]')).toHaveCount(0);
  await expect(browser.locator('.dex-pane-titlebar [aria-label^="Sessions"]')).toBeVisible();
  await expect(screen.getByRole("button", "New isolated session", { exact: true })).toBeVisible();
  await expect(screen.getByRole("button", "Session artifacts", { exact: true })).toBeVisible();
  await expect(screen.getByRole("button", "Use wide reading width", { exact: true })).toBeVisible();

  // 0-state Session artifacts opens empty state cleanly.
  await screen.getByRole("button", "Session artifacts", { exact: true }).click();
  await expect(screen.getByText("No artifacts in this session yet.")).toBeVisible();
  await browser.keyboard.press("Escape");

  // [Bot ▾] dropdown opens Main chat / Bot settings / Automations / All sessions.
  await screen.getByRole("button", bot.name, { exact: true }).click();
  await expect(screen.getByRole("menuitem", "Main chat")).toBeVisible();
  await expect(screen.getByRole("menuitem", "Bot settings")).toBeVisible();
  await expect(screen.getByRole("menuitem", "Automations")).toBeVisible();
  await expect(screen.getByRole("menuitem", "All sessions")).toBeVisible();
  await screen.getByRole("menuitem", "Bot settings").click();
  await expect(browser).toHaveURL(`/b/${bot.id}/bot`);
  // Non-chat Bot sub-pages hide chat actions while keeping the Sessions pill.
  await expect(screen.getByRole("button", "New isolated session", { exact: true })).toHaveCount(0);
  await expect(screen.getByRole("button", "Session artifacts", { exact: true })).toHaveCount(0);
  await expect(browser.locator('.dex-pane-titlebar [aria-label^="Sessions"]')).toBeVisible();
  await app.open(`/b/${bot.id}`);

  // Collapsing and re-expanding the desktop sidebar keeps the status pill visible.
  await screen.getByRole("button", "Hide sidebar").click();
  await expect(browser.locator('.dex-pane-titlebar [aria-label^="Sessions"]')).toBeVisible();
  await screen.getByRole("button", /^Show sidebar/).click();
  await expect(browser.locator('.dex-pane-titlebar [aria-label^="Sessions"]')).toBeVisible();

  // Phone and Pad viewports show the status pill and chat actions, while hiding Wide reading width.
  await browser.setViewport({ width: 375, height: 880 });
  await app.open(row.path);
  await expect(browser.locator('.dex-pane-titlebar [aria-label^="Sessions"]')).toBeVisible();
  await expect(screen.getByRole("button", "New isolated session", { exact: true })).toBeVisible();
  await expect(screen.getByRole("button", "Use wide reading width", { exact: true })).toBeHidden();

  await browser.setViewport({ width: 768, height: 880 });
  await app.open(row.path);
  await expect(browser.locator('.dex-pane-titlebar [aria-label^="Sessions"]')).toBeVisible();
  await expect(screen.getByRole("button", "Use wide reading width", { exact: true })).toBeHidden();
});

test("auto-expands Needs you in Activity panel and clears when answered", async ({
  app,
  browser,
  screen,
}) => {
  await browser.setViewport({ width: 1440, height: 840 });
  await app.open("/board");
  const f = fixture(await browser.url());
  const ops = await f.bot("Ops", "tool");
  const writer = await f.bot("Writer", "echo");

  await app.open(`/b/${writer.id}`);

  const { data: askSession } = await createBotSession({
    client: f.client,
    path: { botId: ops.id },
    throwOnError: true,
  });

  await f.send(
    ops.id,
    askSession.id,
    'ask_user {"question":"Approve the release?","options":["Ship","Hold"]}',
  );

  // Needs you appears on the top-bar status pill and auto-expands inside the panel.
  const pill = screen.getByRole("button", /^Sessions: \d+ needs you/);
  await expect(pill).toBeVisible({ timeout: 15_000 });
  const width = () => browser.evaluate(() => document.getElementById("main")!.clientWidth);
  const before = await width();
  await pill.click();
  await expect(pill).toHaveAttribute("aria-controls", "activity");
  await expect(pill).toHaveAttribute("aria-pressed", "true");
  await expect.poll(width).toBe(before - 300);
  await browser.reload();
  await expect(pill).toHaveAttribute("aria-pressed", "true");
  await browser.keyboard.press("Control+.");
  await expect(pill).toHaveAttribute("aria-pressed", "false");
  await browser.keyboard.press("Meta+.");

  const needsRegion = browser.locator('#activity [aria-label="Needs you"]');
  await expect(needsRegion).toBeVisible();

  const link = browser.locator(
    `#activity [aria-label="Needs you"] a[href="/b/${ops.id}/s/${askSession.id}"]`,
  );

  await expect(link).toBeVisible();

  const background = () =>
    browser.evaluate(
      (href) => getComputedStyle(document.querySelector(`#activity a[href="${href}"]`)!).backgroundColor,
      `/b/${ops.id}/s/${askSession.id}`,
    );

  const inactive = await background();

  // Switch the faux bot to echo so the answer turn settles cleanly, then answer from the session.
  await updateBot({
    client: f.client,
    path: { botId: ops.id },
    body: { ...ops, provider: "faux", modelId: "echo" },
    throwOnError: true,
  });
  await link.click();
  await expect(browser).toHaveURL(`/b/${ops.id}/s/${askSession.id}`);
  await expect(link).toHaveAttribute("aria-current", "page");
  await browser.locator("#activity h2").hover();
  await expect.poll(background).not.toBe(inactive);
  await browser.setViewport({ width: 1024, height: 840 });
  const overlayWidth = await width();
  await browser.keyboard.press("Escape");
  await expect(needsRegion).toHaveCount(0);
  await expect.poll(width).toBe(overlayWidth);
  await pill.click();
  await browser.locator('[aria-label="Dismiss Activity"]').click();
  await expect(needsRegion).toHaveCount(0);
  await pill.click();
  await link.click();
  await expect(needsRegion).toHaveCount(0);
  await screen.getByRole("button", /Ship/).click();
  await expect(screen.getByRole("button", /Ship/)).toHaveCount(0, { timeout: 15_000 });
  await browser.locator('.dex-pane-titlebar [aria-label^="Sessions"]').click();
  await expect(link).toHaveCount(0, { timeout: 15_000 });
});

test("routes Automations globally, syncs Wide reading width between header and Settings, and supports mobile sheet", async ({
  app,
  browser,
  screen,
}) => {
  await app.open("/b/default");
  const f = fixture(await browser.url());
  const bot = await f.bot(`Bot actions ${crypto.randomUUID().slice(0, 6)}`, "tool");
  const row = await f.newSession(bot.id, 'bash {"command":"echo Child header fixture"}');
  const botPath = { botId: bot.id };

  const { data: automation } = await createAutomation({
    client: f.client,
    path: botPath,
    body: {
      name: "Global automations failed run",
      prompt: 'automation_report {"outcome":"failed","summary":"Synthetic failure"}',
      schedule: { kind: "daily", time: "09:00" },
      timeZone: "UTC",
      session: "new",
      enabled: true,
      notification: { mode: "none" },
    },
    throwOnError: true,
  });

  await runAutomation({
    client: f.client,
    path: { ...botPath, automationId: automation.id },
    throwOnError: true,
  });
  await expect
    .poll(
      async () => {
        const { data } = await listBots({ client: f.client, throwOnError: true });

        return data.bots.find((item) => item.id === bot.id)?.activity?.automationFailed;
      },
      { timeout: 15_000 },
    )
    .toBe(true);

  await browser.setViewport({ width: 1440, height: 880 });
  await app.open(row.path);

  // Automations link in top global nav shows red failure dot and opens /automations.
  await expect(
    browser.locator('#desktop-sidebar nav[aria-label="Workspace"] a[href="/automations"] .bg-red'),
  ).toBeVisible({ timeout: 15_000 });
  await browser.locator('#desktop-sidebar nav[aria-label="Workspace"] a[href="/automations"]').click();
  await expect(browser).toHaveURL("/automations");
  await expect(screen.getByRole("heading", "Automations", { exact: true })).toBeVisible();

  // Legacy /b/$botId/automations redirects to /automations?bot=$botId.
  await app.open(`/b/${bot.id}/automations`);
  await expect(browser).toHaveURL(`/automations?bot=${bot.id}`);

  // Wide reading width toggles in Desktop chat header and stays synced with Settings -> General.
  await app.open(row.path);
  const wideToggle = screen.getByRole("button", "Use wide reading width", { exact: true });
  await expect(wideToggle).toHaveAttribute("aria-pressed", "false");
  await wideToggle.click();
  await expect.poll(() => browser.evaluate(() => document.documentElement.dataset.chatWidth)).toBe("wide");
  await expect(screen.getByRole("button", "Use centered reading width", { exact: true })).toHaveAttribute(
    "aria-pressed",
    "true",
  );

  await app.open("/settings/general");
  const wideSwitch = screen.getByRole("switch", "Wide reading width");
  await expect(wideSwitch).toHaveAttribute("aria-checked", "true");
  await wideSwitch.click();
  await expect(wideSwitch).toHaveAttribute("aria-checked", "false");
  await expect.poll(() => browser.evaluate(() => document.documentElement.dataset.chatWidth)).toBeUndefined();

  // Mobile 375px: top-bar status pill opens the bottom sheet and links to /sessions.
  await browser.setViewport({ width: 375, height: 790 });
  await app.open(row.path);
  await browser.locator('.dex-pane-titlebar [aria-label^="Sessions"]').click();
  await expect(browser.locator('[data-slot="drawer-content"]')).toBeVisible();
  await screen.getByRole("link", "All sessions").click();
  await expect(browser).toHaveURL("/sessions");
  await expect(screen.getByRole("button", /^All bots/)).toHaveAttribute("aria-pressed", "true");
  await screen.getByRole("button", new RegExp(`^${bot.name}`)).click();
  const result = browser.locator(`main a[href="${row.path}"]`);
  await expect(result).toBeVisible();
});

for (const q of ["42", "true", "false"]) {
  test(`preserves the literal session search ${q}`, async ({ app, screen }) => {
    await app.open(`/sessions?q=${q}`);
    await expect(screen.getByRole("searchbox", "Search sessions")).toHaveValue(q);
  });
}
